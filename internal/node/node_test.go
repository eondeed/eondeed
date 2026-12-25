package node_test

// 本文件在一个进程里启动多个完整的节点：真实的链、真实的签名记录、真实的
// libp2p 连接（走本机回环地址）。共识规则本身的各种故障场景已经在
// internal/consensus 的确定性仿真里测过，这里确认的是接上真实网络之后
// 同样成立：消息编码、广播、取块、追块、断线重连。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/crypto"
	"eondeed/internal/engine"
	"eondeed/internal/mempool"
	"eondeed/internal/node"
	"eondeed/internal/p2p"
	"eondeed/internal/store"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

const netChainID = "rwa-net-test-1"

// tlog 把节点日志转到测试输出，只留警告以上的。
type tlog struct {
	t    *testing.T
	name string
}

func (l tlog) Write(p []byte) (int, error) {
	l.t.Logf("[%s] %s", l.name, p)
	return len(p), nil
}

func (c *cluster) logger(name string) *slog.Logger {
	return slog.New(slog.NewTextHandler(tlog{c.t, name}, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

// recorder 站在只跟随的节点和网络之间，记下它收到的每一张投票和每一份提议，
// 检查有没有验证者在同一位置签出两份不同的内容。
type recorder struct {
	inner *engine.Engine

	mu        sync.Mutex
	seen      map[string]codec.Hash
	conflicts []string
	votes     int
}

// count 返回到目前为止记下的共识消息条数。观察节点还在收消息，要在锁里读。
func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.votes
}

func (r *recorder) note(kind string, val types.Address, height uint64, round uint32, id codec.Hash) {
	key := fmt.Sprintf("%s/%d/%d/%s", val, height, round, kind)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.votes++
	if old, ok := r.seen[key]; ok && old != id {
		r.conflicts = append(r.conflicts, fmt.Sprintf("验证者 %s 在高度 %d 第 %d 轮的 %s 先签了 %s，又签了 %s",
			val.Short(), height, round, kind, old.Short(), id.Short()))
	}
	r.seen[key] = id
}

func (r *recorder) DeliverProposal(p *types.Proposal, pol []*types.Vote) {
	r.note("proposal", p.Proposer, p.Height, p.Round, p.BlockID)
	r.inner.DeliverProposal(p, pol)
}

func (r *recorder) DeliverVote(v *types.Vote) {
	r.note(v.Type.String(), v.Validator, v.Height, v.Round, v.BlockID)
	r.inner.DeliverVote(v)
}

func (r *recorder) DeliverBlock(b *types.Block) { r.inner.DeliverBlock(b) }
func (r *recorder) DeliverCommitted(b *types.Block, c *types.Commit) error {
	return r.inner.DeliverCommitted(b, c)
}
func (r *recorder) Candidate(id codec.Hash) *types.Block { return r.inner.Candidate(id) }

// member 是集群里的一个验证者节点。
type member struct {
	key    *crypto.Signer
	addr   types.Address
	store  *store.Store
	node   *node.Node
	cancel context.CancelFunc
	done   chan error
}

// cluster 是一组跑在同一个进程里的节点，外加一个只跟随的观察节点。
type cluster struct {
	t     *testing.T
	gen   *types.Genesis
	vals  *types.ValidatorSet
	ccfg  consensus.Config
	peers []string // 各验证者节点的地址
	ids   []peer.ID
	pkeys []string // 各节点身份密钥的编码
	ports []int
	m     []*member
	users []*wallet.Account

	obs       *recorder
	obsStore  *store.Store
	obsChain  *chain.Chain
	obsNet    *p2p.Node
	obsCancel context.CancelFunc
	obsDone   chan error
}

func freePorts(t *testing.T, n int) []int {
	t.Helper()
	var ports []int
	var listeners []net.Listener
	for i := 0; i < n; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, l)
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}
	for _, l := range listeners {
		l.Close()
	}
	return ports
}

func (c *cluster) p2pConfig(listen string, key string, name string) *p2p.Config {
	k, err := p2p.DecodeKey(key)
	if err != nil {
		c.t.Fatal(err)
	}
	return &p2p.Config{
		Listen: listen, Peers: c.peers, Key: k, Log: c.logger(name),
		RedialInterval: 200 * time.Millisecond,
		PingInterval:   400 * time.Millisecond,
		PingTimeout:    400 * time.Millisecond,
		StatusInterval: 300 * time.Millisecond,
		SyncInterval:   200 * time.Millisecond,
		SyncGrace:      time.Second,
	}
}

// newCluster 建立 n 个等权验证者的集群，节点尚未启动。
func newCluster(t *testing.T, n int) *cluster {
	t.Helper()
	c := &cluster{t: t}
	params := types.DefaultParams()
	params.BlockIntervalMs = 200
	c.gen = &types.Genesis{ChainID: netChainID, TimeMs: 1_000, Params: params}
	for i := 0; i < 2; i++ {
		u, err := wallet.NewAccount(fmt.Sprintf("user%d", i))
		if err != nil {
			t.Fatal(err)
		}
		keys := u.Keys
		c.users = append(c.users, u)
		c.gen.Alloc = append(c.gen.Alloc, types.GenesisAccount{Address: u.Address, Balance: 1000 * types.UnitsPerRWC, Keys: &keys})
	}
	c.ports = freePorts(t, n)
	for i := 0; i < n; i++ {
		key, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
		if err != nil {
			t.Fatal(err)
		}
		addr := types.Address(codec.Sum("test/operator", []byte{byte(i)}, key.Public()))
		c.gen.Validators = append(c.gen.Validators, types.Validator{Operator: addr, ConsensusPub: key.Public(), Power: 1})
		st, err := store.OpenMem()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		c.m = append(c.m, &member{key: key, addr: addr, store: st})

		pk, err := p2p.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		enc, _ := p2p.EncodeKey(pk)
		idStr, _ := p2p.IDFromKey(pk)
		id, err := peer.Decode(idStr)
		if err != nil {
			t.Fatal(err)
		}
		c.pkeys = append(c.pkeys, enc)
		c.ids = append(c.ids, id)
		c.peers = append(c.peers, fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", c.ports[i], idStr))
	}
	if err := c.gen.Validate(); err != nil {
		t.Fatal(err)
	}
	c.vals = types.NewValidatorSet(c.gen.Validators)
	c.ccfg = consensus.Config{
		ChainID:               netChainID,
		BlockInterval:         200 * time.Millisecond,
		TimeoutPropose:        800 * time.Millisecond,
		TimeoutProposeDelta:   200 * time.Millisecond,
		TimeoutPrevote:        300 * time.Millisecond,
		TimeoutPrevoteDelta:   100 * time.Millisecond,
		TimeoutPrecommit:      300 * time.Millisecond,
		TimeoutPrecommitDelta: 100 * time.Millisecond,
		Rebroadcast:           500 * time.Millisecond,
	}
	t.Cleanup(c.stopAll)
	return c
}

// start 启动（或重新启动）第 i 个验证者节点。
func (c *cluster) start(i int) {
	c.t.Helper()
	m := c.m[i]
	if m.cancel != nil {
		c.t.Fatalf("节点 %d 已在运行", i)
	}
	name := fmt.Sprintf("n%d", i)
	nd, err := node.New(node.Config{
		Genesis: c.gen, Store: m.store, Chain: chain.DefaultConfig(),
		ValidatorKey: m.key, Consensus: c.ccfg,
		P2P:          c.p2pConfig(fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", c.ports[i]), c.pkeys[i], name),
		ReadyTimeout: 2 * time.Second,
		Log:          c.logger(name),
	})
	if err != nil {
		c.t.Fatalf("节点 %d 启动失败: %v", i, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.node, m.cancel, m.done = nd, cancel, make(chan error, 1)
	go func() { m.done <- nd.Run(ctx) }()
}

// stop 停掉第 i 个节点。数据库保留，相当于磁盘还在。
func (c *cluster) stop(i int) {
	m := c.m[i]
	if m.cancel == nil {
		return
	}
	m.cancel()
	if err := <-m.done; err != nil {
		c.t.Errorf("节点 %d 的共识因错误停止: %v", i, err)
	}
	m.node.Close()
	m.cancel = nil
}

// startObserver 启动一个只跟随的节点，并记录它从网络上收到的全部共识消息。
func (c *cluster) startObserver() {
	c.t.Helper()
	st, err := store.OpenMem()
	if err != nil {
		c.t.Fatal(err)
	}
	// 数据库在 stopAll 里、共识循环停下之后才关。
	c.obsStore = st
	ch, err := chain.Open(st, c.gen, chain.DefaultConfig())
	if err != nil {
		c.t.Fatal(err)
	}
	eng := engine.New(ch, nil, nil, c.ccfg, c.logger("obs"))
	c.obs = &recorder{inner: eng, seen: map[string]codec.Hash{}}
	pk, err := p2p.GenerateKey()
	if err != nil {
		c.t.Fatal(err)
	}
	enc, _ := p2p.EncodeKey(pk)
	net, err := p2p.New(*c.p2pConfig("/ip4/127.0.0.1/tcp/0", enc, "obs"), ch, c.obs)
	if err != nil {
		c.t.Fatal(err)
	}
	eng.SetNetwork(net)
	if err := net.Start(); err != nil {
		c.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.obsChain, c.obsNet, c.obsCancel, c.obsDone = ch, net, cancel, make(chan error, 1)
	go func() { c.obsDone <- eng.Run(ctx) }()
}

func (c *cluster) stopAll() {
	for i := range c.m {
		c.stop(i)
	}
	if c.obsCancel != nil {
		c.obsCancel()
		<-c.obsDone
		c.obsNet.Close()
		c.obsStore.Close()
		c.obsCancel = nil
	}
}

func (c *cluster) startAll() {
	for i := range c.m {
		c.start(i)
	}
}

func (c *cluster) height(i int) uint64 { return c.m[i].node.Chain.Head().Height }

func (c *cluster) heights() []uint64 {
	out := make([]uint64, len(c.m))
	for i := range c.m {
		out[i] = c.height(i)
	}
	return out
}

func (c *cluster) maxHeight() uint64 {
	var m uint64
	for _, h := range c.heights() {
		if h > m {
			m = h
		}
	}
	return m
}

func (c *cluster) all() []int {
	out := make([]int, len(c.m))
	for i := range out {
		out[i] = i
	}
	return out
}

// waitHeight 等指定节点都确认到 target。
func (c *cluster) waitHeight(target uint64, limit time.Duration, nodes ...int) {
	c.t.Helper()
	deadline := time.Now().Add(limit)
	for {
		ok := true
		for _, i := range nodes {
			if c.height(i) < target {
				ok = false
			}
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			var states []string
			for i, m := range c.m {
				s := "已停止"
				if m.cancel != nil {
					if sn := m.node.ConsensusState(); sn != nil {
						s = fmt.Sprintf("高度 %d 轮 %d %s 预投票 %d 预提交 %d", sn.Height, sn.Round, sn.Step, sn.PrevotePower, sn.PrecommitPower)
					}
				}
				states = append(states, fmt.Sprintf("节点%d: %s", i, s))
			}
			c.t.Fatalf("%s 之内节点 %v 没有都确认到高度 %d，各节点高度 %v\n%v", limit, nodes, target, c.heights(), states)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// partition 把节点分成互相不通的两组。观察节点算在 a 组：广播网络会经由任何
// 连着两边的节点转发消息，留它在中间的话分区就形同虚设。
func (c *cluster) partition(a, b []int) {
	ids := func(group []int) []peer.ID {
		var out []peer.ID
		for _, j := range group {
			out = append(out, c.ids[j])
		}
		return out
	}
	aIDs, bIDs := ids(a), ids(b)
	if c.obsNet != nil {
		aIDs = append(aIDs, c.obsNet.ID())
		c.obsNet.SetBlocked(bIDs...)
	}
	for _, i := range a {
		c.m[i].node.Net.SetBlocked(bIDs...)
	}
	for _, i := range b {
		c.m[i].node.Net.SetBlocked(aIDs...)
	}
}

func (c *cluster) heal() {
	for _, m := range c.m {
		if m.cancel != nil {
			m.node.Net.SetBlocked()
		}
	}
	if c.obsNet != nil {
		c.obsNet.SetBlocked()
	}
}

// checkChains 确认各节点在 1 到 upTo 的每个高度上区块相同，
// 并且每个区块都带着上一块的有效提交证书。
func (c *cluster) checkChains(upTo uint64) {
	c.t.Helper()
	chains := []*chain.Chain{}
	for _, m := range c.m {
		chains = append(chains, m.node.Chain)
	}
	if c.obsChain != nil {
		chains = append(chains, c.obsChain)
	}
	var prev codec.Hash
	for h := uint64(1); h <= upTo; h++ {
		var ref *types.Block
		for i, ch := range chains {
			if ch.Head().Height < h {
				continue
			}
			b, err := ch.BlockAt(h)
			if err != nil {
				c.t.Fatalf("链 %d 读不到高度 %d: %v", i, h, err)
			}
			if ref == nil {
				ref = b
			} else if b.Header.ID() != ref.Header.ID() || b.Header.StateRoot != ref.Header.StateRoot {
				c.t.Fatalf("高度 %d：链 %d 的区块与其他节点不同", h, i)
			}
			// 每个节点保存的证书可以由不同的签名组成，但都必须有效。
			cm, err := ch.CommitAt(h)
			if err != nil {
				c.t.Fatalf("链 %d 没有高度 %d 的提交证书: %v", i, h, err)
			}
			if err := c.vals.VerifyCommit(netChainID, cm, h, b.Header.ID()); err != nil {
				c.t.Fatalf("链 %d 高度 %d 的提交证书无效: %v", i, h, err)
			}
		}
		if ref == nil {
			c.t.Fatalf("没有节点有高度 %d", h)
		}
		if h == 1 {
			if len(ref.LastCommit) != 0 {
				c.t.Fatal("第 1 块不应带提交证书")
			}
		} else {
			lc, err := types.DecodeCommit(ref.LastCommit)
			if err != nil {
				c.t.Fatalf("高度 %d 带的提交证书无法解码: %v", h, err)
			}
			if err := c.vals.VerifyCommit(netChainID, lc, h-1, prev); err != nil {
				c.t.Fatalf("高度 %d 带的上一块提交证书无效: %v", h, err)
			}
			if types.CommitHash(ref.LastCommit) != ref.Header.LastCommitHash {
				c.t.Fatalf("高度 %d 区块头里的证书哈希与证书不符", h)
			}
		}
		prev = ref.Header.ID()
	}
}

func (c *cluster) noEquivocation() {
	c.t.Helper()
	c.obs.mu.Lock()
	defer c.obs.mu.Unlock()
	if c.obs.votes == 0 { // 已经持锁，直接读

		c.t.Fatal("观察节点一条共识消息都没有收到")
	}
	for _, s := range c.obs.conflicts {
		c.t.Error(s)
	}
}

func (c *cluster) pay(from *wallet.Account, nonce uint64, to types.Address, amount uint64) *types.Tx {
	c.t.Helper()
	p := c.gen.Params
	tx, err := from.Pay(netChainID, nonce, to, amount, wallet.FeeInputs{BaseFee: p.BaseFee, RegisterFee: p.RegisterFee})
	if err != nil {
		c.t.Fatal(err)
	}
	return tx
}

// 四个验证者正常出块：交易从任意一个节点提交，经广播进入其他节点的交易池，
// 被当轮提议者打包；每个区块带着上一块的提交证书；只跟随的节点也能同步。
func TestNetworkHappyPath(t *testing.T) {
	c := newCluster(t, 4)
	c.startAll()
	c.startObserver()
	c.waitHeight(2, 30*time.Second, c.all()...)

	// 三笔交易分别提交给三个不同的节点。
	alice, bob := c.users[0], c.users[1]
	var ids []codec.Hash
	for i := 0; i < 3; i++ {
		tx := c.pay(alice, uint64(i), bob.Address, 5*types.UnitsPerRWC)
		id, err := c.m[i].node.SubmitTx(tx.Raw())
		if err != nil {
			t.Fatalf("节点 %d 拒绝了交易: %v", i, err)
		}
		ids = append(ids, id)
		time.Sleep(300 * time.Millisecond)
	}

	const target = 16
	c.waitHeight(target, 60*time.Second, c.all()...)
	deadline := time.Now().Add(20 * time.Second)
	for c.obsChain.Head().Height < target {
		if time.Now().After(deadline) {
			t.Fatalf("只跟随的节点停在高度 %d，没有跟到 %d", c.obsChain.Head().Height, target)
		}
		time.Sleep(20 * time.Millisecond)
	}
	c.checkChains(target)

	for i, m := range c.m {
		for _, id := range ids {
			info, err := m.node.Chain.Tx(id)
			if err != nil || !info.Confirmed {
				t.Fatalf("节点 %d 上交易 %s 没有确认: %v", i, id.Short(), err)
			}
		}
		view, err := m.node.Chain.ViewAt(target)
		if err != nil {
			t.Fatal(err)
		}
		acc, err := view.Account(bob.Address)
		if err != nil {
			t.Fatal(err)
		}
		if want := uint64(1015 * types.UnitsPerRWC); acc.Balance != want {
			t.Fatalf("节点 %d 上收款人余额为 %d，应为 %d", i, acc.Balance, want)
		}
	}

	proposed := map[types.Address]int{}
	rounds := 0
	for h := uint64(1); h <= target; h++ {
		b, _ := c.m[0].node.Chain.BlockAt(h)
		proposed[b.Header.Proposer]++
		cm, _ := c.m[0].node.Chain.CommitAt(h)
		if cm.Round > 0 {
			rounds++
		}
	}
	for i, m := range c.m {
		if proposed[m.addr] == 0 {
			t.Fatalf("节点 %d 在 %d 个区块里一次都没有提议", i, target)
		}
	}
	c.noEquivocation()
	t.Logf("%d 个区块里有 %d 个不是在第 0 轮确认的；观察节点共收到 %d 条共识消息", target, rounds, c.obs.count())
}

// M3 通过条件：停掉当轮提议者可换轮继续。
// 交易提交给一个节点后要广播给其他节点：别的节点出块时也能把它打包。
//
// 做法：把交易提交给刚出过块的那个验证者。四个验证者轮流提议，它下一次
// 提议在四个高度之后。广播正常时，交易会进接下来由别人提议的区块；
// 广播不通时，交易只能等它自己再轮到，所在区块的提议者就是它自己。
func TestNetworkTxGossip(t *testing.T) {
	c := newCluster(t, 4)
	c.startAll()
	c.waitHeight(2, 30*time.Second, c.all()...)
	alice, bob := c.users[0], c.users[1]

	for nonce := uint64(0); nonce < 4; nonce++ {
		head, err := c.m[0].node.Chain.BlockAt(c.m[0].node.Chain.Head().Height)
		if err != nil {
			t.Fatal(err)
		}
		submitter := -1
		for i, m := range c.m {
			if m.node.Operator == head.Header.Proposer {
				submitter = i
			}
		}
		if submitter < 0 {
			t.Fatal("链头区块的提议者不是任何一个节点")
		}
		tx := c.pay(alice, nonce, bob.Address, types.UnitsPerRWC)
		id, err := c.m[submitter].node.SubmitTx(tx.Raw())
		if err != nil {
			t.Fatalf("节点 %d 拒绝了交易: %v", submitter, err)
		}
		// 广播是即时的：不用等出块，别的节点的交易池里很快就该有它。
		deadline := time.Now().Add(10 * time.Second)
		for {
			info, err := c.m[submitter].node.Chain.Tx(id)
			if err == nil && info.Confirmed {
				b, err := c.m[submitter].node.Chain.BlockAt(info.Height)
				if err != nil {
					t.Fatal(err)
				}
				if b.Header.Proposer == c.m[submitter].node.Operator {
					t.Fatalf("第 %d 笔交易提交给节点 %d，只在它自己提议的区块（高度 %d）里才被打包：交易没有广播给其他节点",
						nonce, submitter, info.Height)
				}
				t.Logf("第 %d 笔提交给节点 %d（刚提议过高度 %d），在别的节点提议的高度 %d 被打包",
					nonce, submitter, head.Header.Height, info.Height)
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("第 %d 笔交易 10 秒内没有确认", nonce)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	c.stopAll()
}

func TestNetworkProposerDown(t *testing.T) {
	c := newCluster(t, 4)
	c.startAll()
	c.waitHeight(3, 30*time.Second, c.all()...)

	victim := -1
	from := c.maxHeight() + 3
	for i, m := range c.m {
		if c.vals.Proposer(from, 0) == m.addr {
			victim = i
		}
	}
	c.stop(victim)
	var rest []int
	for i := range c.m {
		if i != victim {
			rest = append(rest, i)
		}
	}
	const span = 8
	c.waitHeight(from+span, 90*time.Second, rest...)
	missed := 0
	for h := from; h <= from+span; h++ {
		if c.vals.Proposer(h, 0) != c.m[victim].addr {
			continue
		}
		missed++
		cm, err := c.m[rest[0]].node.Chain.CommitAt(h)
		if err != nil {
			t.Fatal(err)
		}
		if cm.Round == 0 {
			t.Fatalf("高度 %d 的第 0 轮提议者已停止，却在第 0 轮确认了", h)
		}
		b, _ := c.m[rest[0]].node.Chain.BlockAt(h)
		if b.Header.Proposer == c.m[victim].addr {
			t.Fatalf("高度 %d 的区块仍然出自已停止的节点", h)
		}
	}
	if missed < 2 {
		t.Fatalf("这段高度里应有至少 2 个轮到已停止的节点提议，实际 %d 个", missed)
	}
	stoppedAt := c.height(victim)

	// 重新启动后它从别的节点取回缺的区块。
	c.start(victim)
	target := c.maxHeight() + 4
	c.waitHeight(target, 60*time.Second, c.all()...)
	c.checkChains(target)
	t.Logf("节点 %d 停在高度 %d，其余节点继续到 %d，其中 %d 个高度换了轮；重启后追到 %d", victim, stoppedAt, from+span, missed, target)
}

// M3 通过条件：2 对 2 分区停止确认，恢复后各节点收敛。
func TestNetworkPartition(t *testing.T) {
	c := newCluster(t, 4)
	c.startAll()
	c.startObserver()
	c.waitHeight(4, 30*time.Second, c.all()...)

	c.partition([]int{0, 1}, []int{2, 3})
	time.Sleep(2 * time.Second) // 分区那一刻已经凑够票的高度可以确认完
	before := c.heights()
	time.Sleep(6 * time.Second)
	after := c.heights()
	for i := range before {
		if after[i] != before[i] {
			t.Fatalf("分区期间节点 %d 从高度 %d 涨到了 %d：两边各只有一半投票权，都不应确认区块", i, before[i], after[i])
		}
	}

	c.heal()
	healed := time.Now()
	target := c.maxHeight() + 5
	c.waitHeight(target, 60*time.Second, c.all()...)
	c.checkChains(target)
	c.noEquivocation()
	t.Logf("分区后各节点停在高度 %v；恢复后 %s 内全部确认到 %d", before, time.Since(healed).Round(100*time.Millisecond), target)
}

// M3 通过条件：重启不双投。节点轮流被停掉再启动，签名记录留在数据库里。
// 观察节点记录网络上出现过的每一张票，同一位置不能有两份不同的内容。
func TestNetworkRestarts(t *testing.T) {
	c := newCluster(t, 4)
	c.startAll()
	c.startObserver()
	c.waitHeight(3, 30*time.Second, c.all()...)

	for cycle := 0; cycle < 8; cycle++ {
		i := cycle % len(c.m)
		// 停在各个不同的时刻：提议前后、投票前后。
		time.Sleep(time.Duration(50+cycle*37) * time.Millisecond)
		c.stop(i)
		time.Sleep(150 * time.Millisecond)
		c.start(i)
		c.waitHeight(c.maxHeight()+1, 60*time.Second, c.all()...)
	}
	target := c.maxHeight() + 4
	c.waitHeight(target, 60*time.Second, c.all()...)
	c.checkChains(target)
	c.noEquivocation()
	t.Logf("8 次重启后全部节点确认到高度 %d；观察节点共收到 %d 条共识消息，没有矛盾", target, c.obs.count())
}

// 节点断开期间收下的交易，重新连上之后会补发出去。
//
// 用只跟随的节点来测：它从不提议，收下的交易只有传给验证者才可能上链。
// 交易只在进入交易池时广播一次的话，这笔交易会永远留在它自己的池里。
func TestNetworkResendAfterReconnect(t *testing.T) {
	c := newCluster(t, 4)
	c.startObserver()
	c.startAll()
	c.waitHeight(2, 30*time.Second, c.all()...)
	alice, bob := c.users[0], c.users[1]

	// 把只跟随的节点单独隔开，再把交易交给它。
	c.partition(nil, c.all())
	time.Sleep(2 * time.Second)
	tx := c.pay(alice, 0, bob.Address, types.UnitsPerRWC)
	id, err := c.obsChain.SubmitTx(tx.Raw())
	if err != nil {
		t.Fatal(err)
	}
	c.obsNet.BroadcastTx(tx.Raw())
	// 隔得够久，广播层自己留着的最近消息也过期了。
	time.Sleep(8 * time.Second)
	for i := range c.m {
		if c.m[i].node.Chain.Pool().Get(id) != nil {
			t.Fatalf("场景没有搭起来：隔开期间节点 %d 收到了这笔交易", i)
		}
	}

	c.heal()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if info, err := c.m[0].node.Chain.Tx(id); err == nil && info.Confirmed {
			t.Logf("重新连上之后，交易在高度 %d 确认", info.Height)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("重新连上 30 秒后，断开期间收下的交易仍然没有传到验证者")
		}
		time.Sleep(50 * time.Millisecond)
	}
	c.stopAll()
}

// 只跟随的节点收下的交易，在连接一直正常的情况下也可能传不到验证者。交易只在
// 进池的那一刻广播一次，而那一刻验证者未必肯收；重新连上时的补发只发一次、
// 只发当时排得上的、一次最多 256 笔。下面三种情况里，都有交易既赶不上头一次
// 广播、又不在那一次补发里。它们要靠“有空位却没被打包就重新广播”传出去。
func TestNetworkFollowerTxsReachValidators(t *testing.T) {
	// mustConfirm 等一笔交易在验证者那里确认。
	mustConfirm := func(t *testing.T, c *cluster, tx *types.Tx, what string) {
		t.Helper()
		deadline := time.Now().Add(40 * time.Second)
		for {
			if info, err := c.m[0].node.Chain.Tx(tx.ID()); err == nil && info.Confirmed {
				if what != "" {
					t.Logf("%s在高度 %d 确认", what, info.Height)
				}
				return
			}
			if time.Now().After(deadline) {
				pool, _ := c.obsChain.Pool().Stats()
				t.Fatalf("%s 40 秒后仍然没有传到验证者：验证者高度 %d，只跟随的节点池里还有 %d 笔", what, c.height(0), pool)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	take := func(t *testing.T, c *cluster, tx *types.Tx) {
		t.Helper()
		if _, err := c.obsChain.SubmitTx(tx.Raw()); err != nil {
			t.Fatal(err)
		}
		c.obsNet.BroadcastTx(tx.Raw())
	}
	// settle 等“连上之后的那一次补发”过去：它在连上 2 秒后进行，每秒检查一次。
	// 不等的话，200 毫秒一块的链 2 秒内就到了下面要等的高度，交易是被那一次补发
	// 顺路带过去的，这里要测的“连接一直好着、却没有人再发”就没有测到：
	// 少了这一步，前两个场景在加重新广播之前的代码上也能通过。
	settle := func() { time.Sleep(4 * time.Second) }

	// 发送者还没有登记公钥。登记和付款几乎同时广播出去，验证者先收到付款的话，
	// 验不了它的签名，只能拒绝；登记上链之后没有人再把付款发给它。
	t.Run("登记和付款一起提交", func(t *testing.T) {
		c := newCluster(t, 1)
		c.gen.Alloc[0].Keys = nil
		from, to := c.users[0], c.users[1].Address
		fees := wallet.FeeInputs{BaseFee: c.gen.Params.BaseFee, RegisterFee: c.gen.Params.RegisterFee}
		register, err := from.Register(netChainID, 0, fees)
		if err != nil {
			t.Fatal(err)
		}
		c.startObserver()
		c.startAll()
		c.waitHeight(5, 30*time.Second, c.all()...)
		settle()
		// 付款先广播，保证验证者先看到的是它验不了的那一笔。
		pay := c.pay(from, 1, to, 100)
		if _, err := c.obsChain.SubmitTx(register.Raw()); err != nil {
			t.Fatal(err)
		}
		if _, err := c.obsChain.SubmitTx(pay.Raw()); err != nil {
			t.Fatal(err)
		}
		c.obsNet.BroadcastTx(pay.Raw())
		time.Sleep(300 * time.Millisecond)
		if c.m[0].node.Chain.Pool().Get(pay.ID()) != nil {
			t.Fatal("场景没有搭起来：发送者还没登记，验证者却收下了付款")
		}
		c.obsNet.BroadcastTx(register.Raw())
		mustConfirm(t, c, pay, "排在登记后面的付款")
		c.stopAll()
	})

	// 序号 1 的交易先到，那时一个节点都没连上。连上时它还悬空，不在补发之列；
	// 序号 0 的到了之后它才排得上。
	t.Run("序号靠后的先到", func(t *testing.T) {
		c := newCluster(t, 1)
		c.startObserver()
		from, to := c.users[0], c.users[1].Address
		first, second := c.pay(from, 0, to, 100), c.pay(from, 1, to, 200)
		take(t, c, second)
		// 等得够久，广播层自己留着的最近消息也过期了。
		time.Sleep(8 * time.Second)
		c.startAll()
		c.waitHeight(10, 30*time.Second, c.all()...)
		settle()
		if c.m[0].node.Chain.Pool().Get(second.ID()) != nil {
			t.Fatal("场景没有搭起来：验证者已经有序号靠后的那一笔了")
		}
		take(t, c, first)
		mustConfirm(t, c, second, "先到的那一笔（序号 1）")
		c.stopAll()
	})

	// 连上之前攒了 257 笔，比一次补发的上限多一笔。
	t.Run("攒下的交易超过一次补发的笔数", func(t *testing.T) {
		c := newCluster(t, 1)
		for i := len(c.users); i < 5; i++ {
			u, err := wallet.NewAccount(fmt.Sprintf("user%d", i))
			if err != nil {
				t.Fatal(err)
			}
			keys := u.Keys
			c.users = append(c.users, u)
			c.gen.Alloc = append(c.gen.Alloc, types.GenesisAccount{Address: u.Address, Balance: 1000 * types.UnitsPerRWC, Keys: &keys})
		}
		c.startObserver()
		var txs []*types.Tx
		for i := 0; i < 257; i++ {
			tx := c.pay(c.users[i/64], uint64(i%64), c.m[0].addr, 100)
			take(t, c, tx)
			txs = append(txs, tx)
		}
		time.Sleep(8 * time.Second)
		c.startAll()
		for _, tx := range txs {
			mustConfirm(t, c, tx, "")
		}
		c.stopAll()
	})
}

// 四个节点一起停下，只回来三个：不论缺的是哪一个，剩下的三个都能继续出块；
// 第四个回来之后追上，全程没有节点对同一位置签出不同内容。
//
// 停下的时刻各不相同，有的落在提议之后、确认之前，那时节点各自带着锁。
// 锁定区块的提议者没回来时，其余节点要靠自己记下的区块正文把它重新提出来。
// 各种锁的状态由共识仿真测试逐一构造，这里是在真实的网络和存储上走一遍。
//
// 每一轮停下之前提交一笔交易，让正在进行的区块不是空的。这笔交易不一定在这一轮
// 里确认：交易池只在内存里，四个验证者一起停下时它如果还没进一个被锁定的区块，
// 验证者这边就没有它了。只跟随的那个节点没有停，它的交易池里还留着，过后会重新
// 广播（先是连上之后的那次补发，再是“有空位却没被带上”的重新广播），所以它可能
// 在后面某一轮才确认，也可能在下一轮提交的那一刻正好已经回到这个节点的交易池里。
// 所以这里不要求它们都确认，只要求各节点在同一个高度上对确认了几笔的结论一致。
func TestNetworkAllRestartOneMissing(t *testing.T) {
	c := newCluster(t, 4)
	c.startAll()
	c.startObserver()
	c.waitHeight(3, 30*time.Second, c.all()...)
	alice, bob := c.users[0], c.users[1]
	nonceAt := func(i int) uint64 {
		acc, err := c.m[i].node.Chain.View().Account(alice.Address)
		if err != nil {
			t.Fatalf("读节点 %d 上的账户: %v", i, err)
		}
		return acc.Nonce
	}
	nonceAtHeight := func(i int, height uint64) uint64 {
		view, err := c.m[i].node.Chain.ViewAt(height)
		if err != nil {
			t.Fatalf("读节点 %d 在高度 %d 的状态: %v", i, height, err)
		}
		acc, err := view.Account(alice.Address)
		if err != nil {
			t.Fatalf("读节点 %d 上的账户: %v", i, err)
		}
		return acc.Nonce
	}

	for cycle := 0; cycle < 4; cycle++ {
		missing := cycle
		// 上一轮的交易可能没确认，序号以链上的为准。那样的话这一笔和上一轮的那一笔
		// 逐字节相同；它如果刚由只跟随的节点重新广播回来，已经在这个节点的交易池里，
		// 这一轮要的东西（一笔等着打包的交易）也就有了。
		tx := c.pay(alice, nonceAt((cycle+1)%4), bob.Address, types.UnitsPerRWC)
		switch _, err := c.m[(cycle+1)%4].node.SubmitTx(tx.Raw()); {
		case errors.Is(err, mempool.ErrKnown):
			t.Logf("第 %d 轮：上一轮没确认的那一笔已经回到节点 %d 的交易池里，不必再提交", cycle, (cycle+1)%4)
		case err != nil:
			t.Fatalf("第 %d 轮提交交易: %v", cycle, err)
		}
		// 等到有节点锁定了区块再一起停：这时区块得到了足够的预投票，还没有确认。
		// 锁定到确认只隔几毫秒，不一定每次都赶得上，赶不上时停在两个区块之间。
		locked := false
		for deadline := time.Now().Add(2 * time.Second); !locked && time.Now().Before(deadline); {
			for _, m := range c.m {
				if st := m.node.ConsensusState(); st != nil && st.LockedRound >= 0 {
					locked = true
				}
			}
			if !locked {
				time.Sleep(time.Millisecond)
			}
		}
		var wg sync.WaitGroup
		for i := range c.m {
			wg.Add(1)
			go func() { defer wg.Done(); c.stop(i) }()
		}
		wg.Wait()
		before := c.maxHeight()
		var back []int
		for i := range c.m {
			if i != missing {
				c.start(i)
				back = append(back, i)
			}
		}
		c.waitHeight(before+2, 120*time.Second, back...)
		c.start(missing)
		c.waitHeight(c.maxHeight()+1, 60*time.Second, c.all()...)
		t.Logf("第 %d 轮：停在高度 %d（停机前有节点锁定了区块：%v），节点 %d 缺席时其余三个继续出块，它回来后追上",
			cycle, before, locked, missing)
	}
	target := c.maxHeight() + 2
	c.waitHeight(target, 60*time.Second, c.all()...)
	c.checkChains(target)
	c.noEquivocation()
	// 在同一个高度上比：还没确认的交易随时可能由只跟随的节点重新广播回来、在某个
	// 节点上先一步确认，各节点当前的序号不一定是同一时刻的。
	confirmed := nonceAtHeight(0, target)
	for i := range c.m {
		if got := nonceAtHeight(i, target); got != confirmed {
			t.Fatalf("高度 %d 上，节点 0 确认了 %d 笔交易，节点 %d 是 %d 笔", target, confirmed, i, got)
		}
	}
	t.Logf("到高度 %d 为止，四笔交易里确认了 %d 笔", target, confirmed)
	c.stopAll()
}
