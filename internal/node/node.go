// Package node 把存储、链、签名器、共识引擎和网络层装配成一个节点。
// 节点程序 rwad 和多节点测试都从这里启动节点。
package node

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"syscall"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/crypto"
	"eondeed/internal/engine"
	"eondeed/internal/p2p"
	"eondeed/internal/privval"
	"eondeed/internal/rpc"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

// Config 是装配一个节点所需的全部输入。
type Config struct {
	Genesis *types.Genesis
	// Store 是已经打开的数据库。节点不负责关闭它。
	Store *store.Store
	Chain chain.Config
	// ValidatorKey 是共识私钥。为 nil 时节点只跟随，不提议也不投票。
	ValidatorKey *crypto.Signer
	// Consensus 是共识的时间参数。ChainID 为空时整体取默认值。
	Consensus consensus.Config
	// P2P 为 nil 时不联网，只适用于单个验证者的链。
	P2P *p2p.Config
	// ReadyTimeout 是启动共识之前等待其他节点连上的最长时间。
	ReadyTimeout time.Duration
	Log          *slog.Logger
}

// Node 是一个装配好的节点。
type Node struct {
	Chain  *chain.Chain
	Engine *engine.Engine
	// Net 在不联网时为 nil。
	Net *p2p.Node
	// Operator 是本节点作为验证者的操作账户地址，只跟随的节点为零值。
	Operator types.Address

	cfg     Config
	log     *slog.Logger
	started time.Time
}

// New 装配节点。网络层此时已开始监听，共识在 Run 里启动。
func New(cfg Config) (*Node, error) {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.ReadyTimeout <= 0 {
		cfg.ReadyTimeout = 3 * time.Second
	}
	gen := cfg.Genesis
	c, err := chain.Open(cfg.Store, gen, cfg.Chain)
	if err != nil {
		return nil, err
	}
	n := &Node{Chain: c, cfg: cfg, log: cfg.Log, started: time.Now()}

	var signer consensus.Signer
	if cfg.ValidatorKey != nil {
		val, ok := c.Validators().ByConsensusKey(cfg.ValidatorKey.Public())
		if !ok {
			return nil, errors.New("本节点的共识公钥不在创世验证者集合中")
		}
		// 签名记录和链放在同一个数据库里：区块提交时在同一个写入批次里清掉
		// 这个高度的记录。
		pv, err := privval.New(gen.ChainID, val.Operator, cfg.ValidatorKey, cfg.Store)
		if err != nil {
			return nil, err
		}
		signer, n.Operator = pv, val.Operator
	}
	if cfg.P2P == nil && (signer == nil || c.Validators().Len() > 1) {
		return nil, errors.New("链上不止一个验证者，或本节点不是验证者：必须配置网络")
	}

	ccfg := cfg.Consensus
	if ccfg.ChainID == "" {
		ccfg = consensus.DefaultConfig(gen.ChainID, time.Duration(gen.Params.BlockIntervalMs)*time.Millisecond)
	}
	n.Engine = engine.New(c, signer, nil, ccfg, cfg.Log)
	if cfg.P2P != nil {
		pcfg := *cfg.P2P
		if pcfg.Log == nil {
			pcfg.Log = cfg.Log
		}
		net, err := p2p.New(pcfg, c, n.Engine)
		if err != nil {
			return nil, err
		}
		n.Net = net
		n.Engine.SetNetwork(net)
	}
	return n, nil
}

// Run 启动网络和共识，直到 ctx 取消或共识遇到无法继续的错误。
func (n *Node) Run(ctx context.Context) error {
	if n.Net != nil {
		if err := n.Net.Start(); err != nil {
			return err
		}
		if !n.Net.WaitReady(ctx, n.cfg.ReadyTimeout) && ctx.Err() == nil {
			n.log.Warn("还有节点没连上，先启动共识")
		}
	}
	return n.Engine.Run(ctx)
}

// Close 关闭网络层。数据库由调用方关闭。
func (n *Node) Close() {
	if n.Net != nil {
		_ = n.Net.Close()
	}
}

// SubmitTx 把一笔交易放进本节点的交易池，并广播给其他节点。
func (n *Node) SubmitTx(raw []byte) (codec.Hash, error) {
	id, err := n.Chain.SubmitTx(raw)
	if err != nil {
		return codec.Hash{}, err
	}
	n.BroadcastTx(raw)
	return id, nil
}

// BroadcastTx 把一笔已在本节点交易池里的交易广播给其他节点。
func (n *Node) BroadcastTx(raw []byte) {
	if n.Net != nil {
		n.Net.BroadcastTx(raw)
	}
}

// ConsensusState 实现 rpc.Backend。共识尚未启动时返回 nil。
func (n *Node) ConsensusState() *rpc.ConsensusState {
	snap := n.Engine.Snapshot()
	if snap == nil {
		return nil
	}
	st := &rpc.ConsensusState{Snapshot: *snap}
	if !n.Operator.IsZero() {
		op := n.Operator
		st.Validator = &op
	}
	return st
}

// NetInfo 实现 rpc.Backend。
func (n *Node) NetInfo() rpc.NetInfo {
	if n.Net == nil {
		return rpc.NetInfo{}
	}
	info := rpc.NetInfo{NodeID: n.Net.ID().String(), Listen: n.Net.Addrs()}
	for _, p := range n.Net.Peers() {
		info.Peers = append(info.Peers, rpc.Peer{ID: p.ID, Addr: p.Addr, Connected: p.Connected, Height: p.Height})
	}
	return info
}

// Metrics 实现 rpc.Backend：进程启动以来的资源用量。
func (n *Node) Metrics() rpc.NodeMetrics {
	m := rpc.NodeMetrics{
		UptimeMs:     uint64(time.Since(n.started).Milliseconds()),
		CPUs:         runtime.GOMAXPROCS(0),
		DiskBytes:    n.cfg.Store.DiskUsage(),
		SigCacheSize: n.cfg.Chain.SigCacheSize,
		Protocols:    []rpc.ProtocolBytes{},
	}
	io := n.cfg.Store.IOStats()
	m.SyncWrites, m.SyncMs, m.SyncMaxMs = io.Syncs, uint64(io.SyncTime.Milliseconds()), uint64(io.SyncMax.Milliseconds())
	m.DBStalls, m.DBStallMs = io.Stalls, uint64(io.StallTime.Milliseconds())
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err == nil {
		m.CPUUserMs = uint64(ru.Utime.Sec)*1000 + uint64(ru.Utime.Usec)/1000
		m.CPUSysMs = uint64(ru.Stime.Sec)*1000 + uint64(ru.Stime.Usec)/1000
	}
	if n.Net != nil {
		var by []p2p.ProtocolTraffic
		m.P2PInBytes, m.P2POutBytes, by = n.Net.Traffic()
		for _, p := range by {
			m.Protocols = append(m.Protocols, rpc.ProtocolBytes{Protocol: p.Protocol, In: p.In, Out: p.Out})
		}
	}
	for _, v := range crypto.VerifyStats() {
		m.SigVerify = append(m.SigVerify, rpc.SigVerify{Alg: v.Alg.String(), Count: v.Count, TotalUs: v.Nanos / 1000})
	}
	return m
}
