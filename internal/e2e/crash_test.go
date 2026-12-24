// Package e2e 用真实的节点进程做端到端测试。
package e2e

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/smt"
	"eondeed/internal/state"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// buildNode 把 rwad 编译到临时目录。
// 环境变量 RWA_E2E_RACE=1 时带竞态检测编译，节点日志里出现竞态报告即判失败。
func buildNode(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "rwad")
	args := []string{"build"}
	if os.Getenv("RWA_E2E_RACE") == "1" {
		args = append(args, "-race")
	}
	args = append(args, "-o", bin, "eondeed/cmd/rwad")
	out, err := exec.Command("go", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("编译 rwad 失败: %v\n%s", err, out)
	}
	return bin
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// node 是一个正在运行的 rwad 进程。
type node struct {
	cmd    *exec.Cmd
	client *rpc.Client
	log    *strings.Builder
}

func startNode(t *testing.T, bin, home, addr string) *node {
	t.Helper()
	logBuf := &strings.Builder{}
	lw := &lockedWriter{b: logBuf}
	cmd := exec.Command(bin, "start", "--home", home, "--rpc", addr, "--rpc-rate", "0")
	cmd.Stderr = lw
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if log := lw.String(); strings.Contains(log, "DATA RACE") {
			t.Errorf("节点报告了数据竞态:\n%s", log)
		}
	})
	n := &node{cmd: cmd, client: rpc.NewClient("http://" + addr), log: logBuf}
	deadline := time.Now().Add(15 * time.Second)
	for {
		var s rpc.Status
		if err := n.client.Call(rpc.MethodStatus, nil, &s); err == nil {
			return n
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("节点 15 秒内没有就绪。日志:\n%s", logBuf.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type lockedWriter struct {
	mu sync.Mutex
	b  *strings.Builder
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// kill 用 SIGKILL 结束节点，模拟断电或进程被强杀。
func (n *node) kill() {
	_ = n.cmd.Process.Signal(syscall.SIGKILL)
	_ = n.cmd.Wait()
}

// stop 用 SIGTERM 让节点正常退出。
func (n *node) stop(t *testing.T) {
	t.Helper()
	_ = n.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- n.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = n.cmd.Process.Kill()
		t.Fatal("节点 10 秒内没有正常退出")
	}
}

// observed 是崩溃前通过 RPC 看到的已确认区块。
type observed struct {
	id        codec.Hash
	stateRoot codec.Hash
	txids     []codec.Hash
}

// 验收项 4 和 5：
// 负载进行中用 kill -9 杀掉节点，重启后高度不回退、崩溃前见过的每个区块和
// 每笔已确认交易都还在、状态根不变、总量守恒，并且节点能继续出块。
// 连续崩溃三次之后，把整个数据目录从创世重放一遍，结果必须一致。
func TestCrashRecoveryAndReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("-short 模式下跳过端到端测试")
	}
	bin := buildNode(t)
	home := filepath.Join(t.TempDir(), "node")

	// 8 个在创世时就已登记的账户，外加一个收取出块奖励的账户。
	const numAccounts = 8
	const initial = 1000 * types.UnitsPerRWC
	accounts := make([]*wallet.Account, numAccounts)
	for i := range accounts {
		a, err := wallet.NewAccount(fmt.Sprintf("acct%d", i))
		if err != nil {
			t.Fatal(err)
		}
		accounts[i] = a
	}
	operator, _ := wallet.NewAccount("operator")

	out, err := exec.Command(bin, "init", "--home", home, "--chain-id", "rwa-e2e-1",
		"--operator", operator.Address.String(), "--block-interval-ms", "150").CombinedOutput()
	if err != nil {
		t.Fatalf("rwad init 失败: %v\n%s", err, out)
	}
	genPath := filepath.Join(home, "genesis.json")
	gen, err := types.LoadGenesis(genPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accounts {
		keys := a.Keys
		gen.Alloc = append(gen.Alloc, types.GenesisAccount{Address: a.Address, Balance: initial, Keys: &keys})
	}
	if err := gen.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := gen.Save(genPath); err != nil {
		t.Fatal(err)
	}
	fees := wallet.FeeInputs{BaseFee: gen.Params.BaseFee, RegisterFee: gen.Params.RegisterFee}
	supply := uint64(numAccounts) * initial

	addr := freePort(t)
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	seen := map[uint64]observed{}
	var maxSeen uint64
	totalConfirmed := 0

	for round := 1; round <= 3; round++ {
		n := startNode(t, bin, home, addr)

		// 重启后先核对崩溃前见过的一切。
		var status rpc.Status
		if err := n.client.Call(rpc.MethodStatus, nil, &status); err != nil {
			t.Fatal(err)
		}
		if status.Height < maxSeen {
			t.Fatalf("第 %d 轮：重启后高度 %d，低于崩溃前见过的 %d", round, status.Height, maxSeen)
		}
		for h, ob := range seen {
			var b rpc.Block
			if err := n.client.Call(rpc.MethodBlock, rpc.BlockParam{Height: &h}, &b); err != nil {
				t.Fatalf("第 %d 轮：重启后查不到高度 %d 的区块: %v", round, h, err)
			}
			if b.ID != ob.id || b.Header.StateRoot != ob.stateRoot {
				t.Fatalf("第 %d 轮：高度 %d 的区块 ID 或状态根在重启后变了", round, h)
			}
			for _, id := range ob.txids {
				var info rpc.Tx
				if err := n.client.Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &info); err != nil {
					t.Fatalf("第 %d 轮：已确认交易 %s 在重启后查不到: %v", round, id.Short(), err)
				}
				if info.Status != rpc.TxConfirmed || info.Height != h {
					t.Fatalf("第 %d 轮：交易 %s 的确认状态在重启后变了", round, id.Short())
				}
			}
		}
		checkSupply(t, n.client, accounts, operator, supply, gen.Params.BlockReward)

		// 施加负载：每个账户不停地向下一个账户转账。
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		for i, a := range accounts {
			wg.Add(1)
			go func(a *wallet.Account, to types.Address) {
				defer wg.Done()
				sendLoop(ctx, n.client, gen.ChainID, a, to, fees)
			}(a, accounts[(i+1)%numAccounts].Address)
		}

		// 观察者：记录每个新高度的区块 ID、状态根和交易列表。
		killAt := time.Now().Add(time.Duration(1500+rng.Intn(1500)) * time.Millisecond)
		next := status.Height + 1
		for time.Now().Before(killAt) {
			var s rpc.Status
			if err := n.client.Call(rpc.MethodStatus, nil, &s); err != nil {
				t.Fatalf("第 %d 轮：节点在负载下意外失去响应: %v\n%s", round, err, n.log.String())
			}
			for ; next <= s.Height; next++ {
				h := next
				var b rpc.Block
				if err := n.client.Call(rpc.MethodBlock, rpc.BlockParam{Height: &h}, &b); err != nil {
					t.Fatal(err)
				}
				seen[h] = observed{id: b.ID, stateRoot: b.Header.StateRoot, txids: b.TxIDs}
				totalConfirmed += len(b.TxIDs)
				maxSeen = h
			}
			time.Sleep(10 * time.Millisecond)
		}

		// 负载仍在进行时强杀。
		n.kill()
		cancel()
		wg.Wait()
	}
	if totalConfirmed < 100 {
		t.Fatalf("三轮里只观察到 %d 笔已确认交易，负载太轻，测试没有说服力", totalConfirmed)
	}

	// 最后一次重启：核对、确认还能继续出块和收交易，然后正常停止。
	n := startNode(t, bin, home, addr)
	var status rpc.Status
	if err := n.client.Call(rpc.MethodStatus, nil, &status); err != nil {
		t.Fatal(err)
	}
	if status.Height < maxSeen {
		t.Fatalf("最后一次重启后高度 %d，低于崩溃前见过的 %d", status.Height, maxSeen)
	}
	for h, ob := range seen {
		var b rpc.Block
		if err := n.client.Call(rpc.MethodBlock, rpc.BlockParam{Height: &h}, &b); err != nil || b.ID != ob.id || b.Header.StateRoot != ob.stateRoot {
			t.Fatalf("最后一次重启后高度 %d 的区块不一致: %v", h, err)
		}
	}
	checkSupply(t, n.client, accounts, operator, supply, gen.Params.BlockReward)

	var acc rpc.Account
	if err := n.client.Call(rpc.MethodAccount, rpc.AddressParam{Address: accounts[0].Address}, &acc); err != nil {
		t.Fatal(err)
	}
	tx, err := accounts[0].Pay(gen.ChainID, acc.PendingNonce, accounts[1].Address, 1, fees)
	if err != nil {
		t.Fatal(err)
	}
	var sub rpc.SubmitResult
	if err := n.client.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, &sub); err != nil {
		t.Fatalf("重启后的节点拒绝了新交易: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var info rpc.Tx
		if err := n.client.Call(rpc.MethodTx, rpc.TxParam{TxID: sub.TxID}, &info); err == nil && info.Status == rpc.TxConfirmed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("重启后的节点没有在 10 秒内确认新交易")
		}
		time.Sleep(50 * time.Millisecond)
	}
	n.stop(t)

	// 把经历过三次强杀的数据目录从创世重放。
	replayHome := filepath.Join(t.TempDir(), "replay")
	out, err = exec.Command(bin, "replay", "--home", home, "--out", replayHome).CombinedOutput()
	if err != nil {
		t.Fatalf("重放失败: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "均与源链一致") {
		t.Fatalf("重放输出里没有一致性结论:\n%s", out)
	}
	t.Logf("三次强杀，崩溃前共观察到 %d 个区块、%d 笔已确认交易，全部保留\n%s", len(seen), totalConfirmed, strings.TrimSpace(string(out)))
}

// sendLoop 让一个账户持续发 PAY，直到 ctx 取消或节点失去响应。
func sendLoop(ctx context.Context, c *rpc.Client, chainID string, from *wallet.Account, to types.Address, fees wallet.FeeInputs) {
	var acc rpc.Account
	if err := c.Call(rpc.MethodAccount, rpc.AddressParam{Address: from.Address}, &acc); err != nil {
		return
	}
	nonce := acc.PendingNonce
	for ctx.Err() == nil {
		tx, err := from.Pay(chainID, nonce, to, 1000, fees)
		if err != nil {
			return
		}
		var res rpc.SubmitResult
		err = c.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, &res)
		var rpcErr *rpc.Error
		switch {
		case err == nil:
			nonce++
		case errors.As(err, &rpcErr):
			// 排队已满等情况：稍等再试同一个 Nonce。
			time.Sleep(20 * time.Millisecond)
		default:
			return // 节点已被杀掉
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// checkSupply 在同一个高度上为每个账户取状态证明，逐个校验后把余额相加。
// 总量必须等于创世总量加上已出块数乘以出块奖励：手续费只是转给提议者，
// 不增不减。
func checkSupply(t *testing.T, c *rpc.Client, accounts []*wallet.Account, operator *wallet.Account, genesisSupply, reward uint64) {
	t.Helper()
	var status rpc.Status
	if err := c.Call(rpc.MethodStatus, nil, &status); err != nil {
		t.Fatal(err)
	}
	h := status.Height
	addrs := []types.Address{operator.Address}
	for _, a := range accounts {
		addrs = append(addrs, a.Address)
	}
	var total uint64
	for _, addr := range addrs {
		addr := addr
		var p rpc.StateProof
		if err := c.Call(rpc.MethodStateProof, rpc.StateProofParam{Address: &addr, Height: &h}, &p); err != nil {
			t.Fatal(err)
		}
		if p.StateRoot != status.StateRoot && p.Height == status.Height {
			t.Fatal("状态证明的状态根与链头不符")
		}
		if err := smt.VerifyProof(p.StateRoot, state.AccountPath(addr), p.Value, &p.Proof); err != nil {
			t.Fatalf("账户 %s 的状态证明未通过: %v", addr.Short(), err)
		}
		acc, err := state.DecodeAccount(p.Value)
		if err != nil {
			t.Fatal(err)
		}
		total += acc.Balance
	}
	if want := genesisSupply + h*reward; total != want {
		t.Fatalf("高度 %d 的总量为 %d，应为 %d", h, total, want)
	}
}

func TestMain(m *testing.M) {
	// 端到端测试需要 go 命令来编译节点。
	if _, err := exec.LookPath("go"); err != nil {
		fmt.Fprintln(os.Stderr, "未找到 go 命令，跳过端到端测试")
		os.Exit(0)
	}
	os.Exit(m.Run())
}
