package types

import (
	"errors"
	"fmt"
	"sort"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
)

// TxVersion 是当前交易格式版本。
const TxVersion = 1

// MaxChainIDLen 是链 ID 的最大长度（字节）。
const MaxChainIDLen = 32

// TxType 是交易类型。
type TxType uint8

const (
	// TxRegister 登记账户的三把公钥。
	TxRegister TxType = 1
	// TxPay 转移测试币。
	TxPay TxType = 2
	// TxIssue 签发一张仓单。
	TxIssue TxType = 3
	// TxTransfer 把仓单转给另一个账户。
	TxTransfer TxType = 4
	// TxRedeem 核销仓单。
	TxRedeem TxType = 5
)

// String 返回交易类型名。
func (t TxType) String() string {
	switch t {
	case TxRegister:
		return "REGISTER"
	case TxPay:
		return "PAY"
	case TxIssue:
		return "ISSUE"
	case TxTransfer:
		return "TRANSFER"
	case TxRedeem:
		return "REDEEM"
	default:
		return fmt.Sprintf("type(%d)", uint8(t))
	}
}

// TxBody 是被签名的交易正文。签名覆盖它的规范编码。
type TxBody struct {
	_       struct{} `cbor:",toarray"`
	Version uint8
	ChainID string
	Type    TxType
	Sender  Address
	Nonce   uint64
	Fee     uint64
	// Payload 是载荷的规范编码，按 Type 解释。
	Payload []byte
}

// Signature 是一项签名。
type Signature struct {
	_   struct{} `cbor:",toarray"`
	Alg crypto.AlgID
	Sig []byte
}

// SignedTx 是带签名的完整交易。签名列表按算法标识升序排列且不重复。
type SignedTx struct {
	_    struct{} `cbor:",toarray"`
	Body TxBody
	Sigs []Signature
}

// PayPayload 是 PAY 的载荷。
type PayPayload struct {
	_      struct{} `cbor:",toarray"`
	To     Address
	Amount uint64
}

// Tx 是解码后的交易，缓存了原始字节和两个哈希。
//
//   - ID 只覆盖正文，用于查询和去重。同一正文换一份签名，ID 不变。
//   - WID 覆盖含签名的完整字节，是区块交易根的叶子。
type Tx struct {
	SignedTx
	raw       []byte
	signBytes []byte
	id        codec.Hash
	wid       codec.Hash
	payload   any
}

// Raw 返回交易的完整规范编码。调用方不得修改。
func (t *Tx) Raw() []byte { return t.raw }

// Size 返回完整编码的字节数，是计费和区块限额的依据。
func (t *Tx) Size() int { return len(t.raw) }

// SignBytes 返回被签名的字节，即正文的规范编码。
func (t *Tx) SignBytes() []byte { return t.signBytes }

// ID 返回交易 ID。
func (t *Tx) ID() codec.Hash { return t.id }

// WID 返回覆盖签名的哈希。
func (t *Tx) WID() codec.Hash { return t.wid }

// Register 返回 REGISTER 的载荷，类型不符时返回 nil。
func (t *Tx) Register() *AccountKeys {
	p, _ := t.payload.(*AccountKeys)
	return p
}

// Pay 返回 PAY 的载荷，类型不符时返回 nil。
func (t *Tx) Pay() *PayPayload {
	p, _ := t.payload.(*PayPayload)
	return p
}

// Issue 返回 ISSUE 的载荷，类型不符时返回 nil。
func (t *Tx) Issue() *IssuePayload {
	p, _ := t.payload.(*IssuePayload)
	return p
}

// Transfer 返回 TRANSFER 的载荷，类型不符时返回 nil。
func (t *Tx) Transfer() *TransferPayload {
	p, _ := t.payload.(*TransferPayload)
	return p
}

// Redeem 返回 REDEEM 的载荷，类型不符时返回 nil。
func (t *Tx) Redeem() *RedeemPayload {
	p, _ := t.payload.(*RedeemPayload)
	return p
}

// AssetID 返回仓单交易作用的资产 ID。ISSUE 的资产 ID 由发行人和 Nonce 得出。
// 其他类型的交易返回 false。
func (t *Tx) AssetID() (codec.Hash, bool) {
	switch p := t.payload.(type) {
	case *IssuePayload:
		return NewAssetID(t.Body.ChainID, t.Body.Sender, t.Body.Nonce), true
	case *TransferPayload:
		return p.AssetID, true
	case *RedeemPayload:
		return p.AssetID, true
	default:
		return codec.Hash{}, false
	}
}

// SigAlgs 返回交易携带的签名算法，按升序。
func (t *Tx) SigAlgs() []crypto.AlgID {
	out := make([]crypto.AlgID, len(t.Sigs))
	for i, s := range t.Sigs {
		out[i] = s.Alg
	}
	return out
}

// DecodeTx 严格解码一笔交易并做不依赖状态的结构检查：
// 版本、类型、链 ID 长度、签名列表的顺序与长度、载荷格式。
// 它不验签，也不检查链 ID 是否与本链一致。
func DecodeTx(raw []byte) (*Tx, error) {
	var st SignedTx
	if err := codec.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return finishTx(st, append([]byte(nil), raw...))
}

func finishTx(st SignedTx, raw []byte) (*Tx, error) {
	b := &st.Body
	if b.Version != TxVersion {
		return nil, fmt.Errorf("不支持的交易版本 %d", b.Version)
	}
	if len(b.ChainID) == 0 || len(b.ChainID) > MaxChainIDLen {
		return nil, errors.New("链 ID 长度无效")
	}
	if len(st.Sigs) == 0 {
		return nil, errors.New("交易没有签名")
	}
	for i, s := range st.Sigs {
		if s.Alg != crypto.AlgMLDSA44 && s.Alg != crypto.AlgSLHDSA128s {
			return nil, fmt.Errorf("交易不接受签名算法 %s", s.Alg)
		}
		if i > 0 && st.Sigs[i-1].Alg >= s.Alg {
			return nil, errors.New("签名项必须按算法标识升序且不重复")
		}
		if len(s.Sig) != s.Alg.SigSize() {
			return nil, fmt.Errorf("%s 签名长度应为 %d，实际 %d", s.Alg, s.Alg.SigSize(), len(s.Sig))
		}
	}

	tx := &Tx{SignedTx: st, raw: raw}
	switch b.Type {
	case TxRegister:
		var p AccountKeys
		if err := codec.Unmarshal(b.Payload, &p); err != nil {
			return nil, fmt.Errorf("REGISTER 载荷无效: %w", err)
		}
		tx.payload = &p
	case TxPay:
		var p PayPayload
		if err := codec.Unmarshal(b.Payload, &p); err != nil {
			return nil, fmt.Errorf("PAY 载荷无效: %w", err)
		}
		tx.payload = &p
	case TxIssue:
		var p IssuePayload
		if err := codec.Unmarshal(b.Payload, &p); err != nil {
			return nil, fmt.Errorf("ISSUE 载荷无效: %w", err)
		}
		tx.payload = &p
	case TxTransfer:
		var p TransferPayload
		if err := codec.Unmarshal(b.Payload, &p); err != nil {
			return nil, fmt.Errorf("TRANSFER 载荷无效: %w", err)
		}
		tx.payload = &p
	case TxRedeem:
		var p RedeemPayload
		if err := codec.Unmarshal(b.Payload, &p); err != nil {
			return nil, fmt.Errorf("REDEEM 载荷无效: %w", err)
		}
		tx.payload = &p
	default:
		return nil, fmt.Errorf("未知的交易类型 %d", uint8(b.Type))
	}

	tx.signBytes = codec.MustMarshal(st.Body)
	tx.id = codec.Sum(codec.TagTxID, tx.signBytes)
	tx.wid = codec.Sum(codec.TagWTx, raw)
	return tx, nil
}

// SignTx 用给定的签名器对正文签名并组装成交易。
func SignTx(body TxBody, signers ...*crypto.Signer) (*Tx, error) {
	if len(signers) == 0 {
		return nil, errors.New("至少需要一个签名器")
	}
	signBytes, err := codec.Marshal(body)
	if err != nil {
		return nil, err
	}
	st := SignedTx{Body: body}
	for _, s := range signers {
		sig, err := s.Sign(signBytes, codec.CtxTx)
		if err != nil {
			return nil, err
		}
		st.Sigs = append(st.Sigs, Signature{Alg: s.Alg(), Sig: sig})
	}
	sort.Slice(st.Sigs, func(i, j int) bool { return st.Sigs[i].Alg < st.Sigs[j].Alg })
	raw, err := codec.Marshal(st)
	if err != nil {
		return nil, err
	}
	return finishTx(st, raw)
}

// SignedSize 返回正文配上指定算法的签名后的完整编码长度，不做实际签名。
// 钱包用它在签名前估算手续费。
func SignedSize(body TxBody, algs ...crypto.AlgID) (int, error) {
	st := SignedTx{Body: body}
	sorted := append([]crypto.AlgID(nil), algs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	for _, a := range sorted {
		if a.SigSize() == 0 {
			return 0, crypto.ErrUnknownAlg
		}
		st.Sigs = append(st.Sigs, Signature{Alg: a, Sig: make([]byte, a.SigSize())})
	}
	raw, err := codec.Marshal(st)
	if err != nil {
		return 0, err
	}
	return len(raw), nil
}
