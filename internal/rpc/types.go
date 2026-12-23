// Package rpc 是节点的 JSON-RPC 2.0 接口，以及钱包使用的客户端。
//
// JSON 只用于接口展示。交易本身以规范 CBOR 的十六进制提交，
// 节点对它做的所有检查都基于那份字节。
package rpc

import (
	"eondeed/internal/codec"
	"eondeed/internal/smt"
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
}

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
}

// ChainParams 是 chain_params 的结果。
type ChainParams struct {
	ChainID    string            `json:"chain_id"`
	Params     types.Params      `json:"params"`
	Validators []types.Validator `json:"validators"`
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
type SubmitResult struct {
	TxID codec.Hash `json:"txid"`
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

// BlockParam 是 block_get 的参数。Height 和 ID 二选一，都不给时返回链头区块。
type BlockParam struct {
	Height *uint64     `json:"height,omitempty"`
	ID     *codec.Hash `json:"id,omitempty"`
	Raw    bool        `json:"raw,omitempty"`
}

// Block 是 block_get 的结果。
type Block struct {
	ID      codec.Hash     `json:"id"`
	Header  types.Header   `json:"header"`
	TxCount int            `json:"tx_count"`
	TxBytes uint64         `json:"tx_bytes"`
	TxIDs   []codec.Hash   `json:"txids"`
	Raw     codec.HexBytes `json:"raw,omitempty"`
}

// StateProofParam 是 state_proof 的参数。不给 Height 时取链头。
type StateProofParam struct {
	Address types.Address `json:"address"`
	Height  *uint64       `json:"height,omitempty"`
}

// StateProof 是 state_proof 的结果，也是钱包保存证明文件的格式。
//
// 校验方法：用 Address 算出状态树路径，检查 Proof 能把 Value（为空表示账户
// 不存在）连到 StateRoot，再确认 StateRoot 就是 Height 那一块区块头里的状态根。
type StateProof struct {
	Address   types.Address  `json:"address"`
	Height    uint64         `json:"height"`
	StateRoot codec.Hash     `json:"state_root"`
	Value     codec.HexBytes `json:"value"`
	Proof     smt.Proof      `json:"proof"`
}
