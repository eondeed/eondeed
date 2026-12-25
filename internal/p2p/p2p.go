// Package p2p 是节点之间的网络层。
//
// 连接：静态节点列表加全互联，不做节点发现。传输用 TCP，握手和加密用 Noise，
// 多路复用用 yamux，节点身份是一把 Ed25519 密钥。这些都是经典密码学：
// 传输层不在本项目的后量子范围之内，共识消息和交易各自带着后量子签名。
//
// 广播：GossipSub，两个主题。共识主题传提议、投票和高度通告，交易主题传交易。
// 提议只带区块 ID，区块正文由收到提议的节点通过请求应答协议来取，
// 这样 2 MiB 的区块不会被广播网络重复转发。
//
// 广播不保证送达。断开期间发出的消息不会在重连后自动补上，所以共识那一层
// 在没有进展时重发自己的消息，这一层负责让落后的节点按高度取回已确认的区块。
package p2p

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
	"github.com/libp2p/go-libp2p/core/control"
	lcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/metrics"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/types"
)

// Config 是网络层的配置。时间参数为零时取默认值。
type Config struct {
	// Listen 是监听地址，multiaddr 格式，例如 /ip4/0.0.0.0/tcp/26656。
	Listen string
	// Peers 是要保持连接的节点，multiaddr 格式并以 /p2p/<节点 ID> 结尾。
	Peers []string
	// Key 是节点的身份密钥。
	Key lcrypto.PrivKey
	Log *slog.Logger

	// RedialInterval 是检查并重连断开节点的间隔。
	RedialInterval time.Duration
	// PingInterval 是探测已连接节点是否还活着的间隔。连续两次探测失败就断开，
	// 交给重连去恢复：一条不通的 TCP 连接自己要很久才会报错。
	PingInterval time.Duration
	PingTimeout  time.Duration
	// StatusInterval 是广播本节点高度的间隔。
	StatusInterval time.Duration
	// SyncInterval 是检查自己是否落后的间隔。
	SyncInterval time.Duration
	// SyncGrace 是只落后一个高度时，等多久才去取块。正常出块时别的节点总会
	// 先一步确认，这点差距靠共识自己就能补上。
	SyncGrace time.Duration
}

func (c *Config) setDefaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&c.RedialInterval, time.Second)
	def(&c.PingInterval, 2*time.Second)
	def(&c.PingTimeout, 2*time.Second)
	def(&c.StatusInterval, time.Second)
	def(&c.SyncInterval, 500*time.Millisecond)
	def(&c.SyncGrace, 3*time.Second)
}

// Consensus 是网络层对共识引擎的全部要求。
type Consensus interface {
	DeliverProposal(p *types.Proposal, pol []*types.Vote)
	DeliverVote(v *types.Vote)
	DeliverBlock(b *types.Block)
	DeliverCommitted(b *types.Block, c *types.Commit) error
	Candidate(id codec.Hash) *types.Block
}

// GenerateKey 生成一把新的节点身份密钥。
func GenerateKey() (lcrypto.PrivKey, error) {
	k, _, err := lcrypto.GenerateEd25519Key(rand.Reader)
	return k, err
}

// EncodeKey 把节点身份密钥编码成十六进制。
func EncodeKey(k lcrypto.PrivKey) (string, error) {
	raw, err := lcrypto.MarshalPrivateKey(k)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// DecodeKey 是 EncodeKey 的逆操作。
func DecodeKey(s string) (lcrypto.PrivKey, error) {
	raw, err := hex.DecodeString(s)
	if err != nil {
		return nil, err
	}
	return lcrypto.UnmarshalPrivateKey(raw)
}

// IDFromKey 返回密钥对应的节点 ID。
func IDFromKey(k lcrypto.PrivKey) (string, error) {
	id, err := peer.IDFromPrivateKey(k)
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// 共识主题上的消息种类。
const (
	kindProposal = 1
	kindVote     = 2
	kindStatus   = 3
)

type wireMsg struct {
	_    struct{} `cbor:",toarray"`
	Kind uint8
	Body []byte
}

type wireProposal struct {
	_        struct{} `cbor:",toarray"`
	Proposal types.Proposal
	POL      []types.Vote
}

type wireStatus struct {
	_      struct{} `cbor:",toarray"`
	Height uint64
}

// blockReq 是取块请求。ByID 为 true 时按区块 ID 取候选区块，否则按高度取
// 已确认的区块和它的提交证书。
type blockReq struct {
	_      struct{} `cbor:",toarray"`
	ByID   bool
	Height uint64
	ID     codec.Hash
}

type blockResp struct {
	_      struct{} `cbor:",toarray"`
	Found  bool
	Block  []byte
	Commit []byte
}

// decoded 是一条通过了检查的共识消息。
type decoded struct {
	proposal *types.Proposal
	pol      []*types.Vote
	vote     *types.Vote
	status   *wireStatus
}

const (
	maxGossipBytes = types.MaxGossipBytes
	maxReqBytes    = 256
	streamTimeout  = 20 * time.Second
	dialTimeout    = 3 * time.Second
	// maxSyncBatch 是一次追块最多取几个区块。
	maxSyncBatch = 64
	maxServing   = 32
)

// gater 按节点 ID 拒绝连接。正常运行时名单是空的；测试用它在进程内模拟网络分区。
type gater struct {
	mu      sync.RWMutex
	blocked map[peer.ID]bool
}

func (g *gater) allowed(p peer.ID) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return !g.blocked[p]
}

func (g *gater) InterceptPeerDial(p peer.ID) bool                                { return g.allowed(p) }
func (g *gater) InterceptAddrDial(p peer.ID, _ ma.Multiaddr) bool                { return g.allowed(p) }
func (g *gater) InterceptAccept(network.ConnMultiaddrs) bool                     { return true }
func (g *gater) InterceptUpgraded(network.Conn) (bool, control.DisconnectReason) { return true, 0 }
func (g *gater) InterceptSecured(_ network.Direction, p peer.ID, _ network.ConnMultiaddrs) bool {
	return g.allowed(p)
}

type outMsg struct {
	topic *pubsub.Topic
	data  []byte
}

// Node 是一个节点的网络层。它实现 engine.Network。
type Node struct {
	cfg     Config
	log     *slog.Logger
	chain   *chain.Chain
	cons    Consensus
	vals    *types.ValidatorSet
	chainID string

	host       host.Host
	gate       *gater
	consTopic  *pubsub.Topic
	txTopic    *pubsub.Topic
	blockProto protocol.ID
	static     []peer.AddrInfo
	maxResp    int

	out     chan outMsg
	serving chan struct{}
	traffic *metrics.BandwidthCounter
	dropped atomic.Uint64
	// resendAt 是下一次补发交易的时刻（纳秒），0 表示没有安排。
	resendAt atomic.Int64
	// connAt 是最近一次有节点连上的时刻（纳秒）。
	connAt atomic.Int64

	mu       sync.Mutex
	heights  map[peer.ID]uint64
	valPeer  map[types.Address]peer.ID
	fetching map[codec.Hash]bool
	dialing  map[peer.ID]bool
	pingFail map[peer.ID]int

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New 建立网络层并开始监听，但还不连接别的节点。Start 之后才开始收发。
func New(cfg Config, c *chain.Chain, cons Consensus) (*Node, error) {
	cfg.setDefaults()
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Key == nil {
		return nil, errors.New("缺少节点身份密钥")
	}
	gen := c.Genesis()
	n := &Node{
		cfg: cfg, log: cfg.Log, chain: c, cons: cons,
		vals: c.Validators(), chainID: gen.ChainID,
		gate:     &gater{blocked: map[peer.ID]bool{}},
		out:      make(chan outMsg, 4096),
		serving:  make(chan struct{}, maxServing),
		traffic:  metrics.NewBandwidthCounter(),
		heights:  map[peer.ID]uint64{},
		valPeer:  map[types.Address]peer.ID{},
		fetching: map[codec.Hash]bool{},
		dialing:  map[peer.ID]bool{},
		pingFail: map[peer.ID]int{},
	}
	// 区块里除了交易还有上一块的提交证书，应答里再带一份本块的证书。
	n.maxResp = int(gen.Params.MaxBlockBytes) + 2*n.vals.Len()*4096 + (1 << 20)

	opts := []libp2p.Option{
		libp2p.Identity(cfg.Key),
		libp2p.Transport(tcp.NewTCPTransport),
		libp2p.Security(noise.ID, noise.New),
		libp2p.Muxer(yamux.ID, yamux.DefaultTransport),
		libp2p.ConnectionGater(n.gate),
		libp2p.DisableRelay(),
		libp2p.DisableMetrics(),
		libp2p.BandwidthReporter(n.traffic),
		libp2p.WithDialTimeout(dialTimeout),
		libp2p.UserAgent("rwad"),
	}
	if cfg.Listen != "" {
		opts = append(opts, libp2p.ListenAddrStrings(cfg.Listen))
	} else {
		opts = append(opts, libp2p.NoListenAddrs)
	}
	h, err := libp2p.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("启动网络层失败: %w", err)
	}
	n.host = h
	n.ctx, n.cancel = context.WithCancel(context.Background())
	// 每次有节点连上，过一会儿把交易池里还没上链的交易补发一次，见 resendPending。
	h.Network().Notify(&network.NotifyBundle{
		ConnectedF: func(network.Network, network.Conn) {
			now := time.Now()
			n.connAt.Store(now.UnixNano())
			n.resendAt.CompareAndSwap(0, now.Add(txResendDelay).UnixNano())
		},
	})

	for _, s := range cfg.Peers {
		info, err := peer.AddrInfoFromString(s)
		if err != nil {
			n.Close()
			return nil, fmt.Errorf("节点地址 %q 无效: %w", s, err)
		}
		if info.ID == h.ID() {
			continue
		}
		h.Peerstore().AddAddrs(info.ID, info.Addrs, peerstore.PermanentAddrTTL)
		n.static = append(n.static, *info)
	}

	// 主题和协议名带上创世哈希：创世不同的节点即使连上了也互不理会。
	scope := "/rwa/" + c.GenesisHash().String()[:16]
	n.blockProto = protocol.ID(scope + "/block/1")
	ps, err := pubsub.NewGossipSub(n.ctx, h,
		pubsub.WithMessageSignaturePolicy(pubsub.StrictSign),
		pubsub.WithFloodPublish(true),
		pubsub.WithMaxMessageSize(maxGossipBytes),
		pubsub.WithValidateQueueSize(4096),
		pubsub.WithPeerOutboundQueueSize(1024),
	)
	if err != nil {
		n.Close()
		return nil, err
	}
	consName, txName := scope+"/consensus/1", scope+"/tx/1"
	if err := ps.RegisterTopicValidator(consName, n.validateConsensus); err != nil {
		n.Close()
		return nil, err
	}
	if err := ps.RegisterTopicValidator(txName, n.validateTx); err != nil {
		n.Close()
		return nil, err
	}
	if n.consTopic, err = ps.Join(consName); err != nil {
		n.Close()
		return nil, err
	}
	if n.txTopic, err = ps.Join(txName); err != nil {
		n.Close()
		return nil, err
	}
	h.SetStreamHandler(n.blockProto, n.serveBlock)
	return n, nil
}

// ID 返回本节点的节点 ID。
func (n *Node) ID() peer.ID { return n.host.ID() }

// Addrs 返回本节点可供别人连接的地址，带节点 ID。
func (n *Node) Addrs() []string {
	var out []string
	for _, a := range n.host.Addrs() {
		out = append(out, fmt.Sprintf("%s/p2p/%s", a, n.host.ID()))
	}
	return out
}

// Start 订阅主题并启动后台任务。
func (n *Node) Start() error {
	consSub, err := n.consTopic.Subscribe(pubsub.WithBufferSize(4096))
	if err != nil {
		return err
	}
	txSub, err := n.txTopic.Subscribe(pubsub.WithBufferSize(4096))
	if err != nil {
		return err
	}
	n.goLoop(func() { n.readConsensus(consSub) })
	n.goLoop(func() { drain(n.ctx, txSub) })
	n.goLoop(n.publishLoop)
	n.goLoop(func() { n.every(time.Second, false, n.resendTxs) })
	n.goLoop(func() { n.every(n.cfg.RedialInterval, true, n.redial) })
	n.goLoop(func() { n.every(n.cfg.PingInterval, false, n.pingAll) })
	n.goLoop(func() { n.every(n.cfg.StatusInterval, false, n.publishStatus) })
	n.goLoop(n.syncLoop)
	return nil
}

func (n *Node) goLoop(fn func()) {
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		fn()
	}()
}

// every 每隔 d 调用一次 fn，直到网络层关闭。
func (n *Node) every(d time.Duration, immediately bool, fn func()) {
	if immediately {
		fn()
	}
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}

// Close 关闭网络层。
func (n *Node) Close() error {
	n.cancel()
	err := n.host.Close()
	n.wg.Wait()
	return err
}

// WaitReady 等到全部静态节点都能收到本节点的共识消息，或者超时。
// 刚连上的节点要过一小会儿才交换完订阅信息，在那之前发出的消息会丢。
func (n *Node) WaitReady(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if len(n.consTopic.ListPeers()) >= len(n.static) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-n.ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// SetBlocked 把连接拒绝名单换成给定的节点，并断开与它们的现有连接。
// 不带参数调用就是清空名单。只供测试模拟网络分区。
func (n *Node) SetBlocked(ids ...peer.ID) {
	n.gate.mu.Lock()
	n.gate.blocked = map[peer.ID]bool{}
	for _, id := range ids {
		n.gate.blocked[id] = true
	}
	n.gate.mu.Unlock()
	for _, id := range ids {
		_ = n.host.Network().ClosePeer(id)
	}
}

// PeerInfo 描述一个对端节点。
type PeerInfo struct {
	ID        string `json:"id"`
	Addr      string `json:"addr,omitempty"`
	Connected bool   `json:"connected"`
	// Height 是对方最近一次通告的已确认高度。
	Height uint64 `json:"height"`
}

// ProtocolTraffic 是一个协议收发的字节数。
type ProtocolTraffic struct {
	Protocol string
	In, Out  uint64
}

// Traffic 返回启动以来节点间各协议收发的字节数，按协议名排序。
// 计的是协议流上的字节，不含加密、多路复用和 TCP 的开销。
func (n *Node) Traffic() (in, out uint64, byProtocol []ProtocolTraffic) {
	total := n.traffic.GetBandwidthTotals()
	for id, st := range n.traffic.GetBandwidthByProtocol() {
		byProtocol = append(byProtocol, ProtocolTraffic{Protocol: string(id), In: uint64(st.TotalIn), Out: uint64(st.TotalOut)})
	}
	sort.Slice(byProtocol, func(i, j int) bool { return byProtocol[i].Protocol < byProtocol[j].Protocol })
	return uint64(total.TotalIn), uint64(total.TotalOut), byProtocol
}

// Peers 返回静态节点和其他已连接节点的情况。
func (n *Node) Peers() []PeerInfo {
	n.mu.Lock()
	heights := make(map[peer.ID]uint64, len(n.heights))
	for id, h := range n.heights {
		heights[id] = h
	}
	n.mu.Unlock()

	seen := map[peer.ID]bool{}
	var out []PeerInfo
	add := func(id peer.ID) {
		if seen[id] {
			return
		}
		seen[id] = true
		info := PeerInfo{ID: id.String(), Height: heights[id]}
		conns := n.host.Network().ConnsToPeer(id)
		if len(conns) > 0 {
			info.Connected = true
			info.Addr = conns[0].RemoteMultiaddr().String()
		} else if addrs := n.host.Peerstore().Addrs(id); len(addrs) > 0 {
			info.Addr = addrs[0].String()
		}
		out = append(out, info)
	}
	for _, p := range n.static {
		add(p.ID)
	}
	for _, id := range n.host.Network().Peers() {
		add(id)
	}
	return out
}

// ---- 广播 ----

func (n *Node) enqueue(t *pubsub.Topic, data []byte) {
	select {
	case n.out <- outMsg{t, data}:
	default:
		n.dropped.Add(1)
	}
}

// 补发交易。
const (
	// txResendDelay 是连上之后等多久再补发，让对方先完成主题的订阅。
	txResendDelay = 2 * time.Second
	// txResendMax 是一次最多补发多少笔。
	txResendMax = 256
)

// resendTxs 每秒执行一次，补发交易池里没能传出去的交易。两种情况：刚连上别的
// 节点（resendPending）；连着节点，交易却迟迟没有被打包（resendOverdue）。
func (n *Node) resendTxs() {
	n.resendPending()
	n.resendOverdue()
}

// resendOverdue 重新广播那些本可以进块、却连着几个区块没有被打包的交易。
// 哪些交易算、多久一次，由交易池决定，见 mempool.Pool 的 noteMissed。
//
// resendPending 管不到它们：它只在连上节点的那一刻发一次，一次最多 txResendMax
// 笔，而且只发当时排得上的。那之后才排得上的交易（排在前面的那一笔后到），
// 对方当时不认的交易（发送者的登记交易还没上链），超出笔数的交易，都落在这里。
func (n *Node) resendOverdue() {
	if len(n.host.Network().Peers()) == 0 {
		return // 没有可发的对象，留到连上之后
	}
	// 刚连上的节点还没有订阅完主题，这时发出去它收不到，等待的区块数却照样翻倍。
	if time.Now().UnixNano() < n.connAt.Load()+int64(txResendDelay) {
		return
	}
	for _, raw := range n.chain.Pool().Overdue(txResendMax) {
		n.enqueue(n.txTopic, raw)
	}
}

// resendPending 在有节点连上之后，把本节点交易池里马上能打包的交易补发一次。
//
// 交易只在进入交易池的那一刻广播一次。那一刻本节点如果正好没连着别的节点
// （断网，或者刚启动），交易就只留在自己的池里：是验证者的话要等自己轮到提议，
// 只跟随的节点则永远传不出去。对方已经有的交易会被当作重复的忽略，不再转发。
//
// 已经安排了一次补发、还没到时间时又连上一个节点，这一次补发对它来说可能太早。
// 所以补发之后看一眼最近一次连上是什么时候：不足 txResendDelay 的，为它再安排一次。
func (n *Node) resendPending() {
	now := time.Now().UnixNano()
	at := n.resendAt.Load()
	if at == 0 || now < at {
		return
	}
	// 先清掉安排，再读最近一次连上的时刻。此后才连上的节点会自己安排下一次；
	// 此前连上的，下面读得到。
	n.resendAt.Store(0)
	if late := n.connAt.Load() + int64(txResendDelay); late > now {
		n.resendAt.CompareAndSwap(0, late)
	}
	for _, raw := range n.chain.Pool().Pending(txResendMax) {
		n.enqueue(n.txTopic, raw)
	}
}

func (n *Node) publishLoop() {
	for {
		select {
		case <-n.ctx.Done():
			return
		case m := <-n.out:
			if err := m.topic.Publish(n.ctx, m.data); err != nil && n.ctx.Err() == nil {
				n.log.Debug("广播失败", "err", err)
			}
		}
	}
}

func encodeConsensus(kind uint8, body any) []byte {
	return codec.MustMarshal(&wireMsg{Kind: kind, Body: codec.MustMarshal(body)})
}

// SendProposal 实现 engine.Network。
func (n *Node) SendProposal(p *types.Proposal, pol []*types.Vote) {
	w := &wireProposal{Proposal: *p, POL: make([]types.Vote, len(pol))}
	for i, v := range pol {
		w.POL[i] = *v
	}
	n.enqueue(n.consTopic, encodeConsensus(kindProposal, w))
}

// SendVote 实现 engine.Network。
func (n *Node) SendVote(v *types.Vote) {
	n.enqueue(n.consTopic, encodeConsensus(kindVote, v))
}

// Committed 实现 engine.Network：提交新区块后立刻通告高度，让落后的节点尽早知道。
func (n *Node) Committed(uint64) { n.publishStatus() }

func (n *Node) publishStatus() {
	n.enqueue(n.consTopic, encodeConsensus(kindStatus, &wireStatus{Height: n.chain.Head().Height}))
}

// BroadcastTx 把一笔已经进入本节点交易池的交易广播出去。
func (n *Node) BroadcastTx(raw []byte) { n.enqueue(n.txTopic, raw) }

func decodeConsensus(data []byte) (*decoded, error) {
	var w wireMsg
	if err := codec.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	switch w.Kind {
	case kindProposal:
		var p wireProposal
		if err := codec.Unmarshal(w.Body, &p); err != nil {
			return nil, err
		}
		d := &decoded{proposal: &p.Proposal}
		for i := range p.POL {
			d.pol = append(d.pol, &p.POL[i])
		}
		return d, nil
	case kindVote:
		var v types.Vote
		if err := codec.Unmarshal(w.Body, &v); err != nil {
			return nil, err
		}
		return &decoded{vote: &v}, nil
	case kindStatus:
		var s wireStatus
		if err := codec.Unmarshal(w.Body, &s); err != nil {
			return nil, err
		}
		return &decoded{status: &s}, nil
	}
	return nil, errors.New("未知的消息种类")
}

// own 报告一条消息是不是本节点自己发布的。
//
// 不能用 msg.Local 判断：它只在用"仅本地投递"选项发布时为真，正常发布的
// 消息即使出自本节点也是假。
func (n *Node) own(msg *pubsub.Message) bool { return msg.ReceivedFrom == n.host.ID() }

// validateConsensus 决定一条共识消息是否值得转发和处理。签名不对的消息到此为止。
func (n *Node) validateConsensus(_ context.Context, _ peer.ID, msg *pubsub.Message) pubsub.ValidationResult {
	d, err := decodeConsensus(msg.Data)
	if err != nil {
		return pubsub.ValidationReject
	}
	msg.ValidatorData = d
	if n.own(msg) {
		return pubsub.ValidationAccept
	}
	switch {
	case d.vote != nil:
		if n.vals.VerifyVote(n.chainID, d.vote) != nil {
			return pubsub.ValidationReject
		}
	case d.proposal != nil:
		if len(d.pol) > n.vals.Len() || n.vals.VerifyProposal(n.chainID, d.proposal) != nil {
			return pubsub.ValidationReject
		}
	}
	return pubsub.ValidationAccept
}

// validateTx 把收到的交易放进本节点的交易池。放不进去的不转发：可能是重复的，
// 也可能只是本节点的状态暂时还不接受它。
func (n *Node) validateTx(_ context.Context, _ peer.ID, msg *pubsub.Message) pubsub.ValidationResult {
	// 本节点发布的交易已经在自己的交易池里。再走一遍入池检查会被当成重复的
	// 而丢弃，发布随之中止，交易就到不了别的节点。
	if n.own(msg) {
		return pubsub.ValidationAccept
	}
	if _, err := n.chain.SubmitTx(msg.Data); err != nil {
		return pubsub.ValidationIgnore
	}
	return pubsub.ValidationAccept
}

func drain(ctx context.Context, sub *pubsub.Subscription) {
	for {
		if _, err := sub.Next(ctx); err != nil {
			return
		}
	}
}

func (n *Node) readConsensus(sub *pubsub.Subscription) {
	for {
		msg, err := sub.Next(n.ctx)
		if err != nil {
			return
		}
		d, _ := msg.ValidatorData.(*decoded)
		if d == nil || n.own(msg) {
			continue
		}
		origin := msg.GetFrom()
		switch {
		case d.vote != nil:
			n.noteValidator(d.vote.Validator, origin)
			n.cons.DeliverVote(d.vote)
		case d.proposal != nil:
			n.noteValidator(d.proposal.Proposer, origin)
			n.cons.DeliverProposal(d.proposal, d.pol)
		case d.status != nil:
			n.mu.Lock()
			n.heights[origin] = d.status.Height
			n.mu.Unlock()
		}
	}
}

// noteValidator 记下某个验证者的消息是从哪个节点发出来的，取块时优先问它。
func (n *Node) noteValidator(v types.Address, p peer.ID) {
	n.mu.Lock()
	n.valPeer[v] = p
	n.mu.Unlock()
}

// ---- 取块 ----

func writeFrame(w io.Writer, v any) error {
	data := codec.MustMarshal(v)
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}

func readFrame(r io.Reader, max int, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(hdr[:])
	if size > uint32(max) {
		return fmt.Errorf("消息长度 %d 超过上限 %d", size, max)
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return codec.Unmarshal(buf, v)
}

func (n *Node) serveBlock(s network.Stream) {
	select {
	case n.serving <- struct{}{}:
		defer func() { <-n.serving }()
	default:
		_ = s.Reset()
		return
	}
	_ = s.SetDeadline(time.Now().Add(streamTimeout))
	var req blockReq
	if err := readFrame(s, maxReqBytes, &req); err != nil {
		_ = s.Reset()
		return
	}
	if err := writeFrame(s, n.lookup(&req)); err != nil {
		_ = s.Reset()
		return
	}
	_ = s.Close()
}

func (n *Node) lookup(req *blockReq) *blockResp {
	if req.ByID {
		if b := n.cons.Candidate(req.ID); b != nil {
			return &blockResp{Found: true, Block: b.Encode()}
		}
		// 对方还在等的候选区块，本节点可能已经确认了。
		b, err := n.chain.BlockByID(req.ID)
		if err != nil {
			return &blockResp{}
		}
		return &blockResp{Found: true, Block: b.Encode()}
	}
	b, err := n.chain.BlockAt(req.Height)
	if err != nil {
		return &blockResp{}
	}
	c, err := n.chain.CommitAt(req.Height)
	if err != nil {
		return &blockResp{}
	}
	return &blockResp{Found: true, Block: b.Encode(), Commit: c.Encode()}
}

func (n *Node) request(p peer.ID, req *blockReq) (*blockResp, error) {
	ctx, cancel := context.WithTimeout(n.ctx, streamTimeout)
	defer cancel()
	s, err := n.host.NewStream(ctx, p, n.blockProto)
	if err != nil {
		return nil, err
	}
	_ = s.SetDeadline(time.Now().Add(streamTimeout))
	if err := writeFrame(s, req); err != nil {
		_ = s.Reset()
		return nil, err
	}
	_ = s.CloseWrite()
	var resp blockResp
	if err := readFrame(s, n.maxResp, &resp); err != nil {
		_ = s.Reset()
		return nil, err
	}
	_ = s.Close()
	return &resp, nil
}

func (n *Node) connected() []peer.ID {
	peers := n.host.Network().Peers()
	sort.Slice(peers, func(i, j int) bool { return peers[i] < peers[j] })
	return peers
}

// FetchBlock 实现 engine.Network：在后台向别的节点要一个候选区块的正文。
func (n *Node) FetchBlock(height uint64, id codec.Hash, holders []types.Address) {
	n.mu.Lock()
	if n.fetching[id] {
		n.mu.Unlock()
		return
	}
	n.fetching[id] = true
	// 先问已知持有它的验证者所在的节点，再问其他已连接的节点。
	var order []peer.ID
	seen := map[peer.ID]bool{}
	for _, v := range holders {
		if p, ok := n.valPeer[v]; ok && !seen[p] {
			seen[p] = true
			order = append(order, p)
		}
	}
	n.mu.Unlock()
	for _, p := range n.connected() {
		if !seen[p] {
			seen[p] = true
			order = append(order, p)
		}
	}

	n.goLoop(func() {
		defer func() {
			n.mu.Lock()
			delete(n.fetching, id)
			n.mu.Unlock()
		}()
		for _, p := range order {
			if n.ctx.Err() != nil {
				return
			}
			if n.host.Network().Connectedness(p) != network.Connected {
				continue
			}
			resp, err := n.request(p, &blockReq{ByID: true, Height: height, ID: id})
			if err != nil || !resp.Found {
				continue
			}
			b, err := types.DecodeBlock(resp.Block)
			if err != nil || b.Header.ID() != id {
				continue
			}
			n.cons.DeliverBlock(b)
			return
		}
		// 都没有：共识那一层在没有进展时会再要一次。
	})
}

// syncLoop 在本节点落后时，按高度向别的节点取已确认的区块。
func (n *Node) syncLoop() {
	t := time.NewTicker(n.cfg.SyncInterval)
	defer t.Stop()
	lastHeight := n.chain.Head().Height
	lastChange := time.Now()
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-t.C:
		}
		head := n.chain.Head().Height
		if head != lastHeight {
			lastHeight, lastChange = head, time.Now()
		}
		type cand struct {
			id     peer.ID
			height uint64
		}
		var cands []cand
		n.mu.Lock()
		for id, h := range n.heights {
			if h > head {
				cands = append(cands, cand{id, h})
			}
		}
		n.mu.Unlock()
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].height != cands[j].height {
				return cands[i].height > cands[j].height
			}
			return cands[i].id < cands[j].id
		})
		for _, c := range cands {
			if n.host.Network().Connectedness(c.id) != network.Connected {
				continue
			}
			if c.height == head+1 && time.Since(lastChange) < n.cfg.SyncGrace {
				continue
			}
			got := n.syncFrom(c.id, head, c.height)
			if got > 0 {
				n.log.Info("追块", "from", head+1, "to", head+uint64(got), "peer", c.id.String())
				break
			}
			// 这个节点给不出它声称有的区块。在它下次通告之前不再找它。
			n.mu.Lock()
			if n.heights[c.id] == c.height {
				n.heights[c.id] = 0
			}
			n.mu.Unlock()
		}
	}
}

// syncFrom 从一个节点依次取 head 之后的区块，返回成功提交了几个。
func (n *Node) syncFrom(p peer.ID, head, target uint64) int {
	got := 0
	for h := head + 1; h <= target && got < maxSyncBatch; h++ {
		if n.ctx.Err() != nil {
			break
		}
		resp, err := n.request(p, &blockReq{Height: h})
		if err != nil || !resp.Found {
			break
		}
		b, err := types.DecodeBlock(resp.Block)
		if err != nil || b.Header.Height != h {
			break
		}
		c, err := types.DecodeCommit(resp.Commit)
		if err != nil {
			break
		}
		if err := n.cons.DeliverCommitted(b, c); err != nil {
			n.log.Warn("取回的区块没有通过校验", "height", h, "peer", p.String(), "err", err)
			break
		}
		if n.chain.Head().Height < h {
			break
		}
		got++
	}
	return got
}

// ---- 连接维护 ----

// redial 重连断开的静态节点。
func (n *Node) redial() {
	sw, _ := n.host.Network().(*swarm.Swarm)
	for _, info := range n.static {
		if n.host.Network().Connectedness(info.ID) == network.Connected || !n.gate.allowed(info.ID) {
			continue
		}
		n.mu.Lock()
		busy := n.dialing[info.ID]
		n.dialing[info.ID] = true
		n.mu.Unlock()
		if busy {
			continue
		}
		info := info
		n.goLoop(func() {
			defer func() {
				n.mu.Lock()
				delete(n.dialing, info.ID)
				n.mu.Unlock()
			}()
			// 拨号失败后 libp2p 会暂时不再尝试同一个地址。节点数很少而且地址固定，
			// 这里每次都清掉这个退避，让分区恢复后能立刻连上。
			if sw != nil {
				sw.Backoff().Clear(info.ID)
			}
			ctx, cancel := context.WithTimeout(n.ctx, dialTimeout)
			defer cancel()
			if err := n.host.Connect(ctx, info); err == nil {
				n.log.Info("已连接节点", "peer", info.ID.String())
			}
		})
	}
}

// pingAll 探测每个已连接的节点，连续两次没有回应就断开。
func (n *Node) pingAll() {
	for _, id := range n.connected() {
		id := id
		n.goLoop(func() {
			ctx, cancel := context.WithTimeout(n.ctx, n.cfg.PingTimeout)
			defer cancel()
			ok := false
			select {
			case res := <-ping.Ping(ctx, n.host, id):
				ok = res.Error == nil
			case <-ctx.Done():
			}
			n.mu.Lock()
			if ok {
				delete(n.pingFail, id)
				n.mu.Unlock()
				return
			}
			n.pingFail[id]++
			fails := n.pingFail[id]
			if fails >= 2 {
				delete(n.pingFail, id)
			}
			n.mu.Unlock()
			if fails >= 2 && n.ctx.Err() == nil {
				n.log.Info("节点没有回应，断开连接", "peer", id.String())
				_ = n.host.Network().ClosePeer(id)
			}
		})
	}
}
