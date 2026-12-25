// Package rpc 是节点的 JSON-RPC 2.0 接口，以及钱包使用的客户端。
//
// JSON 只用于接口展示。交易本身以规范 CBOR 的十六进制提交，
// 节点对它做的所有检查都基于那份字节。
package rpc

import (
	"errors"

	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/smt"
	"eondeed/internal/state"
	"eondeed/internal/types"
)

// 方法名。
const (
	MethodStatus      = "chain_status"
	MethodParams      = "chain_params"
	MethodAccount     = "account_get"
	MethodAccountKeys = "account_keys"
	MethodSubmit      = "tx_submit"
	MethodTx          = "tx_get"
	MethodBlock       = "block_get"
	MethodStateProof  = "state_proof"

	MethodAsset        = "asset_get"
	MethodAssetHistory = "asset_history"
	MethodAssetList    = "asset_list"

	MethodConsensus = "consensus_state"
	MethodNetInfo   = "net_info"
	MethodMetrics   = "node_metrics"
)

// 错误码。前四个是 JSON-RPC 2.0 规定的，后面是本项目自定义的。
const (
	CodeParse          = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	CodeTxRejected     = -32000
	CodeNotFound       = -32001
	CodeRateLimited    = -32002
)

// Error 是 JSON-RPC 错误对象。
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	// Data 是附加信息，大多数错误没有。
	Data *ErrorData `json:"data,omitempty"`
}

// ErrorData 是错误的附加信息。
type ErrorData struct {
	// Dropped 在查询交易得到“未找到”时出现：这笔交易曾在节点的交易池里，
	// 后来被移出，没有上链。内容是原因。
	Dropped string `json:"dropped,omitempty"`
	// Kind 是移出的种类，见下面的常量。
	Kind string `json:"kind,omitempty"`
	// Final 为 true 表示这笔交易在哪个节点上都不会再上链：它的序号已经被别的交易
	// 用掉，或者它要操作的仓单已经变了。为 false 时只是本节点不再保留它，别的节点
	// 可能还留着。调用方按这一项判断，不必认识 Kind 的每一种取值。
	Final bool `json:"final,omitempty"`
}

// 交易被移出交易池的种类。
const (
	// DroppedFailed：本节点打包时试执行没有通过，或者区块确认后发送者付不起它。
	DroppedFailed = "failed"
	// DroppedReplaced：它的序号已被另一笔上链的交易使用。
	DroppedReplaced = "replaced"
	// DroppedEvicted：池满时被挤出。
	DroppedEvicted = "evicted"
	// DroppedObsolete：它要操作的仓单已经变了，它不会再生效。
	DroppedObsolete = "obsolete"
)

func (e *Error) Error() string { return e.Message }

// Status 是 chain_status 的结果。
type Status struct {
	ChainID      string     `json:"chain_id"`
	GenesisHash  codec.Hash `json:"genesis_hash"`
	Height       uint64     `json:"height"`
	BlockID      codec.Hash `json:"block_id"`
	StateRoot    codec.Hash `json:"state_root"`
	TimeMs       int64      `json:"time_ms"`
	MempoolTxs   int        `json:"mempool_txs"`
	MempoolBytes int        `json:"mempool_bytes"`
	// Validators 是验证者个数，Peers 是本节点当前连着的节点个数。
	Validators int `json:"validators"`
	Peers      int `json:"peers"`
}

// ConsensusState 是 consensus_state 的结果：本节点正在进行的那个高度的共识状态。
type ConsensusState struct {
	consensus.Snapshot
	// Validator 是本节点的验证者地址。只跟随、不投票的节点为 null。
	Validator *types.Address `json:"validator"`
}

// Peer 描述一个对端节点。
type Peer struct {
	ID        string `json:"id"`
	Addr      string `json:"addr,omitempty"`
	Connected bool   `json:"connected"`
	// Height 是对方最近一次通告的已确认高度。
	Height uint64 `json:"height"`
}

// NetInfo 是 net_info 的结果。单节点运行、没有联网时 NodeID 为空。
type NetInfo struct {
	NodeID string   `json:"node_id"`
	Listen []string `json:"listen"`
	Peers  []Peer   `json:"peers"`
}

// Backend 是 RPC 需要、而链本身不知道的那部分节点信息。
type Backend interface {
	// BroadcastTx 把一笔已经进入本节点交易池的交易广播给其他节点。
	BroadcastTx(raw []byte)
	// ConsensusState 在共识尚未启动时返回 nil。
	ConsensusState() *ConsensusState
	NetInfo() NetInfo
	Metrics() NodeMetrics
}

// NodeMetrics 是 node_metrics 的结果。各项都是进程启动以来的累计值，
// 实验工具在测量窗口的两端各取一次，相减得到窗口内的用量。
type NodeMetrics struct {
	UptimeMs uint64 `json:"uptime_ms"`
	// CPUUserMs 和 CPUSysMs 是进程占用的 CPU 时间，所有线程相加。
	CPUUserMs uint64 `json:"cpu_user_ms"`
	CPUSysMs  uint64 `json:"cpu_sys_ms"`
	CPUs      int    `json:"cpus"`
	// DiskBytes 是数据库在磁盘上占用的字节数。
	DiskBytes uint64 `json:"disk_bytes"`
	// P2PInBytes 和 P2POutBytes 是节点间各协议收发的字节数，
	// 不含加密和多路复用的开销，也不含 RPC。
	P2PInBytes  uint64          `json:"p2p_in_bytes"`
	P2POutBytes uint64          `json:"p2p_out_bytes"`
	Protocols   []ProtocolBytes `json:"protocols"`
	// SigVerify 是各算法的验签次数和累计耗时，包含共识消息的验签。
	SigVerify    []SigVerify `json:"sig_verify"`
	SigCacheSize int         `json:"sigcache_size"`
	// 磁盘同步写入：每个区块一次，每条共识签名记录一次。SyncMaxMs 是启动以来
	// 最久的一次，不能相减。DBStalls 是数据库因落盘跟不上而暂停写入的次数。
	SyncWrites uint64 `json:"sync_writes"`
	SyncMs     uint64 `json:"sync_ms"`
	SyncMaxMs  uint64 `json:"sync_max_ms"`
	DBStalls   uint64 `json:"db_stalls"`
	DBStallMs  uint64 `json:"db_stall_ms"`
}

// ProtocolBytes 是一个节点间协议收发的字节数。
type ProtocolBytes struct {
	Protocol string `json:"protocol"`
	In       uint64 `json:"in_bytes"`
	Out      uint64 `json:"out_bytes"`
}

// SigVerify 是一个签名算法的验签统计。
type SigVerify struct {
	Alg     string `json:"alg"`
	Count   uint64 `json:"count"`
	TotalUs uint64 `json:"total_us"`
}

// ChainParams 是 chain_params 的结果。
type ChainParams struct {
	ChainID string `json:"chain_id"`
	// GenesisHash 和链 ID 一起才确定一条链：两条链可以取同一个链 ID。
	GenesisHash codec.Hash        `json:"genesis_hash"`
	Params      types.Params      `json:"params"`
	Validators  []types.Validator `json:"validators"`
}

// AddressParam 是只带一个地址的参数。
type AddressParam struct {
	Address types.Address `json:"address"`
}

// Account 是 account_get 的结果。
type Account struct {
	Address types.Address `json:"address"`
	// Height 是读取这份状态时的链头高度。
	Height     uint64 `json:"height"`
	Nonce      uint64 `json:"nonce"`
	Balance    uint64 `json:"balance"`
	Registered bool   `json:"registered"`
	// PendingNonce 是下一笔新交易应使用的 Nonce，已计入交易池里排队的交易。
	PendingNonce uint64 `json:"pending_nonce"`
}

// SubmitParam 是 tx_submit 的参数。
type SubmitParam struct {
	// Tx 是完整签名交易的规范编码。
	Tx codec.HexBytes `json:"tx"`
}

// SubmitResult 是 tx_submit 的结果。
//
// 同一笔交易可以重复提交：提交者没收到上一次的答复时只能这样做。
// 节点已经有它时不报错，Status 说明它在哪里。
type SubmitResult struct {
	TxID codec.Hash `json:"txid"`
	// Status 在交易是新收下的时为空；交易早已在交易池里时是 pending，
	// 早已确认时是 confirmed。
	Status string `json:"status,omitempty"`
}

// TxParam 是 tx_get 的参数。
type TxParam struct {
	TxID codec.Hash `json:"txid"`
	// Raw 为 true 时在结果里带上交易的原始字节。
	Raw bool `json:"raw,omitempty"`
}

// 交易状态。
const (
	TxPending   = "pending"
	TxConfirmed = "confirmed"
)

// Tx 是 tx_get 的结果。
type Tx struct {
	TxID    codec.Hash    `json:"txid"`
	WID     codec.Hash    `json:"wid"`
	Status  string        `json:"status"`
	Type    string        `json:"type"`
	Sender  types.Address `json:"sender"`
	Nonce   uint64        `json:"nonce"`
	Fee     uint64        `json:"fee"`
	Size    int           `json:"size"`
	SigAlgs []string      `json:"sig_algs"`
	Payload any           `json:"payload"`
	// 以下字段只在已确认时有值。
	Height  uint64       `json:"height,omitempty"`
	Index   uint32       `json:"index"`
	BlockID *codec.Hash  `json:"block_id,omitempty"`
	TxCount int          `json:"block_tx_count,omitempty"`
	Proof   []codec.Hash `json:"inclusion_proof,omitempty"`

	Raw codec.HexBytes `json:"raw,omitempty"`
}

// PayView 是 PAY 载荷的 JSON 形式。
type PayView struct {
	To     types.Address `json:"to"`
	Amount uint64        `json:"amount"`
}

// IssueView 是 ISSUE 载荷的 JSON 形式。资产 ID 和等级不在载荷里，
// 由节点算出后一并给出。
type IssueView struct {
	AssetID       codec.Hash    `json:"asset_id"`
	Holder        types.Address `json:"holder"`
	Commitment    codec.Hash    `json:"commitment"`
	RetentionDays uint32        `json:"retention_days"`
	Tier          string        `json:"tier"`
}

// TransferView 是 TRANSFER 载荷的 JSON 形式。
type TransferView struct {
	AssetID         codec.Hash    `json:"asset_id"`
	To              types.Address `json:"to"`
	ExpectedVersion uint64        `json:"expected_version"`
}

// RedeemView 是 REDEEM 载荷的 JSON 形式。
type RedeemView struct {
	AssetID         codec.Hash `json:"asset_id"`
	ExpectedVersion uint64     `json:"expected_version"`
}

// AssetParam 是 asset_get 的参数。不给 Height 时取链头。
type AssetParam struct {
	ID     codec.Hash `json:"id"`
	Height *uint64    `json:"height,omitempty"`
}

// Asset 是 asset_get 的结果，也是 asset_list 里的一项。
type Asset struct {
	ID codec.Hash `json:"id"`
	// Height 是读取这份状态时的高度。
	Height        uint64        `json:"height"`
	Issuer        types.Address `json:"issuer"`
	Holder        types.Address `json:"holder"`
	Commitment    codec.Hash    `json:"commitment"`
	RetentionDays uint32        `json:"retention_days"`
	PolicyVersion uint8         `json:"policy_version"`
	// Tier 是 single 或 dual，RequiredSigs 是该等级要求的签名算法。
	Tier         string   `json:"tier"`
	RequiredSigs []string `json:"required_sigs"`
	// Status 是 active 或 redeemed。
	Status  string `json:"status"`
	Version uint64 `json:"version"`
}

// NewAsset 把仓单记录转成 JSON 形式。
func NewAsset(id codec.Hash, height uint64, a *types.Asset) Asset {
	out := Asset{
		ID: id, Height: height,
		Issuer: a.Issuer, Holder: a.Holder, Commitment: a.Commitment,
		RetentionDays: a.RetentionDays, PolicyVersion: a.PolicyVersion,
		Tier: a.Tier.String(), Status: a.Status.String(), Version: a.Version,
	}
	for _, alg := range a.Tier.Algs() {
		out.RequiredSigs = append(out.RequiredSigs, alg.String())
	}
	return out
}

// MaxListLimit 是 asset_history 和 asset_list 一次最多返回的条数。
const MaxListLimit = 500

// AssetHistoryParam 是 asset_history 的参数。From 是起始版本号。
// Limit 为 0 时取 MaxListLimit。
type AssetHistoryParam struct {
	ID    codec.Hash `json:"id"`
	From  uint64     `json:"from,omitempty"`
	Limit int        `json:"limit,omitempty"`
}

// AssetStep 是仓单历史里的一步。
type AssetStep struct {
	// Version 是这一步之后的资产版本号。0 是签发。
	Version uint64        `json:"version"`
	TxID    codec.Hash    `json:"txid"`
	Type    string        `json:"type"`
	Sender  types.Address `json:"sender"`
	SigAlgs []string      `json:"sig_algs"`
	Size    int           `json:"size"`
	Height  uint64        `json:"height"`
	Index   uint32        `json:"index"`
}

// AssetListParam 是 asset_list 的参数。
//
// 结果按资产 ID 升序，一次最多 MaxListLimit 张。返回的张数等于 Limit 时可能
// 还有更多：把最后一张的资产 ID 作为 After 再取下一页。每一页都是取它时
// 链头上的情况，页与页之间链头可能已经前进，各张仓单的 height 字段如实反映。
type AssetListParam struct {
	Holder types.Address `json:"holder"`
	Limit  int           `json:"limit,omitempty"`
	// After 不为空时，从这个资产 ID 之后开始。
	After *codec.Hash `json:"after,omitempty"`
}

// BlockParam 是 block_get 的参数。Height 和 ID 二选一，都不给时返回链头区块。
type BlockParam struct {
	Height *uint64     `json:"height,omitempty"`
	ID     *codec.Hash `json:"id,omitempty"`
	Raw    bool        `json:"raw,omitempty"`
}

// Block 是 block_get 的结果。
type Block struct {
	ID      codec.Hash   `json:"id"`
	Header  types.Header `json:"header"`
	TxCount int          `json:"tx_count"`
	TxBytes uint64       `json:"tx_bytes"`
	// BlockBytes 是整个区块的编码长度。LastCommitBytes 是其中上一块提交证书
	// 占的部分，第 1 块为 0。
	BlockBytes      int          `json:"block_bytes"`
	LastCommitBytes int          `json:"last_commit_bytes"`
	TxIDs           []codec.Hash `json:"txids"`
	// Commit 是确认这个区块的提交证书的摘要。证书本身在下一个区块里。
	Commit *BlockCommit   `json:"commit,omitempty"`
	Raw    codec.HexBytes `json:"raw,omitempty"`
}

// BlockCommit 是一份提交证书的摘要。
type BlockCommit struct {
	// Round 是区块得到确认的轮次，0 表示第一轮就确认了。
	Round   uint32          `json:"round"`
	Signers []types.Address `json:"signers"`
	// Power 是签名者的投票权之和，TotalPower 是全部验证者的投票权。
	Power      uint64 `json:"power"`
	TotalPower uint64 `json:"total_power"`
}

// StateProofParam 是 state_proof 的参数。Address 和 AssetID 给且只给一个，
// 分别取账户记录和仓单记录的证明。不给 Height 时取链头。
type StateProofParam struct {
	Address *types.Address `json:"address,omitempty"`
	AssetID *codec.Hash    `json:"asset_id,omitempty"`
	Height  *uint64        `json:"height,omitempty"`
}

// StateProof 是 state_proof 的结果，也是钱包保存证明文件的格式。
// Address 和 AssetID 有且只有一个，说明证明的是账户还是仓单。
//
// 校验方法：用 Address 或 AssetID 算出状态树路径，检查 Proof 能把 Value
// （为空表示记录不存在）连到 StateRoot，再确认 StateRoot 就是 Height 那一块
// 区块头里的状态根。
type StateProof struct {
	Address   *types.Address `json:"address,omitempty"`
	AssetID   *codec.Hash    `json:"asset_id,omitempty"`
	Height    uint64         `json:"height"`
	StateRoot codec.Hash     `json:"state_root"`
	Value     codec.HexBytes `json:"value"`
	Proof     smt.Proof      `json:"proof"`
}

// Path 返回证明对应的状态树路径。
func (p *StateProof) Path() (codec.Hash, error) {
	switch {
	case p.Address != nil && p.AssetID == nil:
		return state.AccountPath(*p.Address), nil
	case p.AssetID != nil && p.Address == nil:
		return state.AssetPath(*p.AssetID), nil
	default:
		return codec.Hash{}, errors.New("证明必须指明一个地址或一个资产 ID，且只能指明一个")
	}
}

// Verify 检查证明把记录连到了它声明的状态根。
// 它不检查状态根本身是否可信，那一步由调用方完成。
func (p *StateProof) Verify() error {
	path, err := p.Path()
	if err != nil {
		return err
	}
	return smt.VerifyProof(p.StateRoot, path, p.Value, &p.Proof)
}
