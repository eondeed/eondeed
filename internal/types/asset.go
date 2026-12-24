package types

import (
	"encoding/binary"
	"errors"
	"fmt"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
)

// PolicyVersion 是当前签名策略的版本号，签发时写入仓单。
const PolicyVersion = 1

// MaxRetentionDays 是存证天数的上限（100 年）。
const MaxRetentionDays = 36_500

// SigTier 是仓单的签名等级。签发时由存证天数算出并写入仓单，之后不变。
type SigTier uint8

const (
	// TierSingle 只要求 ML-DSA-44。
	TierSingle SigTier = 1
	// TierDual 要求 ML-DSA-44 和 SLH-DSA-SHA2-128s 同时通过。
	TierDual SigTier = 2
)

// String 返回等级名。
func (t SigTier) String() string {
	switch t {
	case TierSingle:
		return "single"
	case TierDual:
		return "dual"
	default:
		return fmt.Sprintf("tier(%d)", uint8(t))
	}
}

// Algs 返回该等级要求的签名算法集合，升序。
func (t SigTier) Algs() []crypto.AlgID {
	if t == TierDual {
		return []crypto.AlgID{crypto.AlgMLDSA44, crypto.AlgSLHDSA128s}
	}
	return []crypto.AlgID{crypto.AlgMLDSA44}
}

// TierFor 按创世参数 dual_sig_min_days 算出存证天数对应的签名等级。
// 阈值为 0 表示关闭双签；否则天数达到阈值即为双签。
func TierFor(retentionDays uint32, dualSigMinDays uint64) SigTier {
	if dualSigMinDays > 0 && uint64(retentionDays) >= dualSigMinDays {
		return TierDual
	}
	return TierSingle
}

// AssetStatus 是仓单状态。
type AssetStatus uint8

const (
	// AssetActive 表示仓单有效，可以转移或核销。
	AssetActive AssetStatus = 1
	// AssetRedeemed 表示仓单已核销，不能再转移或核销。
	AssetRedeemed AssetStatus = 2
)

// String 返回状态名。
func (s AssetStatus) String() string {
	switch s {
	case AssetActive:
		return "active"
	case AssetRedeemed:
		return "redeemed"
	default:
		return fmt.Sprintf("status(%d)", uint8(s))
	}
}

// Asset 是状态树里的一张仓单。资产 ID 是它在状态树里的键，不在记录里重复。
type Asset struct {
	_      struct{} `cbor:",toarray"`
	Issuer Address
	Holder Address
	// Commitment 是链下资料的承诺。
	Commitment codec.Hash
	// RetentionDays 是发行人签署的存证天数。
	RetentionDays uint32
	PolicyVersion uint8
	Tier          SigTier
	Status        AssetStatus
	// Version 从 0 开始，每次转移或核销加 1。
	Version uint64
}

// DecodeAsset 解码状态证明里携带的仓单记录，并检查枚举字段。
func DecodeAsset(raw []byte) (*Asset, error) {
	var a Asset
	if err := codec.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("仓单记录无效: %w", err)
	}
	if a.Tier != TierSingle && a.Tier != TierDual {
		return nil, errors.New("仓单记录里的签名等级无效")
	}
	if a.Status != AssetActive && a.Status != AssetRedeemed {
		return nil, errors.New("仓单记录里的状态无效")
	}
	return &a, nil
}

// NewAssetID 由链 ID、发行人和发行人签发时的 Nonce 得出资产 ID。
// 钱包在签名前就能算出它；别人无法抢先占用，因为换一个发行人 ID 就不同。
func NewAssetID(chainID string, issuer Address, nonce uint64) codec.Hash {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], nonce)
	return codec.Sum(codec.TagAsset, []byte(chainID), issuer[:], n[:])
}

// IssuePayload 是 ISSUE 的载荷。资产 ID 和签名等级都不在载荷里：
// 前者由发行人和 Nonce 决定，后者由节点按存证天数算出。
type IssuePayload struct {
	_             struct{} `cbor:",toarray"`
	Holder        Address
	Commitment    codec.Hash
	RetentionDays uint32
}

// TransferPayload 是 TRANSFER 的载荷。
type TransferPayload struct {
	_       struct{} `cbor:",toarray"`
	AssetID codec.Hash
	To      Address
	// ExpectedVersion 必须等于仓单当前的版本号。签名覆盖它，
	// 所以一笔转移只能作用在持有人签名时看到的那个版本上。
	ExpectedVersion uint64
}

// RedeemPayload 是 REDEEM 的载荷。
type RedeemPayload struct {
	_               struct{} `cbor:",toarray"`
	AssetID         codec.Hash
	ExpectedVersion uint64
}
