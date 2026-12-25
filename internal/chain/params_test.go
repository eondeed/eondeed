package chain

// 参数边界、创世规模和历史视图的测试。

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/state"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

// 手续费参数之和超出 64 位的创世配置在校验时就拒绝。
// 否则最低手续费的加法回绕，一笔几乎不付费的交易就能上链。
func TestFeeParamsCannotOverflow(t *testing.T) {
	for name, change := range map[string]func(*types.Params){
		"base_fee 取最大值":              func(p *types.Params) { p.BaseFee = math.MaxUint64 },
		"base_fee 加 register_fee 溢出": func(p *types.Params) { p.BaseFee = 1 << 63; p.RegisterFee = 1 << 63 },
		"再加 max_tx_bytes 才溢出":        func(p *types.Params) { p.BaseFee = math.MaxUint64 - p.RegisterFee - p.MaxTxBytes + 1 },
	} {
		p := types.DefaultParams()
		change(&p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s：参数应当被拒绝", name)
		}
	}
	// 刚好不溢出的参数可以用，最低手续费是如实算出来的大数。
	p := types.DefaultParams()
	p.BaseFee = math.MaxUint64 - p.RegisterFee - p.MaxTxBytes
	if err := p.Validate(); err != nil {
		t.Fatalf("刚好不溢出的参数被拒绝: %v", err)
	}

	// 即使参数没有经过校验，最低手续费也不会回绕成小数。
	a := newActor(t)
	e := newEnv(t, nil, []*actor{a})
	exec := &state.Executor{ChainID: testChainID, Params: e.gen.Params}
	exec.Params.BaseFee = math.MaxUint64
	tx := e.payTx(a, 0, e.proposer, 10)
	if got := exec.MinFee(tx); got != math.MaxUint64 {
		t.Fatalf("最低手续费回绕成了 %d", got)
	}
	if err := exec.CheckBasic(tx); err == nil {
		t.Fatal("手续费远低于最低值的交易通过了检查")
	}
}

// 校验通过的创世配置一定能存进数据库再读回来。
func TestGenesisAllocLimit(t *testing.T) {
	e := newEnv(t, nil, nil)
	for _, n := range []int{codec.MaxArrayElements, codec.MaxArrayElements + 1} {
		g := *e.gen
		g.Alloc = make([]types.GenesisAccount, n)
		for i := range g.Alloc {
			binary.BigEndian.PutUint64(g.Alloc[i].Address[:8], uint64(i+1))
			g.Alloc[i].Balance = 1
		}
		err := g.Validate()
		if n > codec.MaxArrayElements {
			if err == nil || !strings.Contains(err.Error(), "创世分配") {
				t.Fatalf("%d 条创世分配应当被拒绝，实际 %v", n, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%d 条创世分配应当可以用: %v", n, err)
		}
		var back types.Genesis
		if err := codec.Unmarshal(codec.MustMarshal(&g), &back); err != nil {
			t.Fatalf("%d 条创世分配通过了校验，却读不回来: %v", n, err)
		}
	}
}

// 账户在某个高度才登记公钥。更早高度的视图里，它没有公钥。
func TestKeysFollowHeight(t *testing.T) {
	a := newActor(t)
	e := newEnv(t, []*actor{a}, nil)
	e.mustSubmit(e.registerTx(a))
	e.mine()
	before, err := e.c.ViewAt(0)
	if err != nil {
		t.Fatal(err)
	}
	if keys, err := before.Keys(a.addr); err != nil || keys != nil {
		t.Fatalf("高度 0 上账户还没登记，却读到了公钥（%v）", err)
	}
	after, err := e.c.ViewAt(1)
	if err != nil {
		t.Fatal(err)
	}
	if keys, err := after.Keys(a.addr); err != nil || keys == nil || keys.Address() != a.addr {
		t.Fatalf("高度 1 上应当读到登记的公钥（%v）", err)
	}
	if keys, err := e.c.View().Keys(types.Address{7}); err != nil || keys != nil {
		t.Fatalf("不存在的账户不该有公钥（%v）", err)
	}
}

// 组块时就要查提议者是不是验证者。组出来的区块记在缓存里，CheckBlock 遇到它不再
// 重新校验；不在这里查的话，同一个区块 CheckBlock 说可以、独立校验说不行。
func TestBuildBlockRejectsNonValidator(t *testing.T) {
	a := newActor(t)
	e := newEnv(t, nil, []*actor{a})
	if b, err := e.c.BuildBlock(a.addr, e.now); err == nil {
		_, _, verr := e.c.ValidateBlock(b)
		t.Fatalf("不是验证者的账户组出了区块，CheckBlock 的结论是 %v，独立校验的结论是 %v", e.c.CheckBlock(b), verr)
	}
	b, err := e.c.BuildBlock(e.proposer, e.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.c.CheckBlock(b); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.c.ValidateBlock(b); err != nil {
		t.Fatalf("验证者组的区块应当通过独立校验，实际 %v", err)
	}
}

// 创世配置在打开链的时候校验：余额大到加一份出块奖励就溢出的，建不起链来。
func TestOpenRejectsGenesisWithoutRewardRoom(t *testing.T) {
	e := newEnv(t, nil, nil)
	g := *e.gen
	g.Alloc = []types.GenesisAccount{{Address: e.proposer, Balance: math.MaxUint64 - g.Params.BlockReward + 1}}
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, err = Open(st, &g, DefaultConfig())
	if err == nil {
		t.Fatal("余额加一份出块奖励就溢出的创世配置应当被拒绝")
	}
	if !strings.Contains(err.Error(), "出块奖励") {
		t.Fatalf("拒绝的原因不对: %v", err)
	}
}
