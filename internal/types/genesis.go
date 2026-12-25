package types

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"reflect"
	"sort"
	"strings"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
)

// UnitsPerRWC 是 1 RWC 对应的最小单位数。
const UnitsPerRWC = 1_000_000

// Params 是写进创世配置、随实验版本冻结的协议参数。
type Params struct {
	_ struct{} `cbor:",toarray"`
	// BaseFee 是每笔交易手续费的固定部分。最低手续费为 BaseFee 加交易字节数。
	BaseFee uint64 `json:"base_fee"`
	// RegisterFee 是 REGISTER 在最低手续费之上额外收取的登记费。
	RegisterFee uint64 `json:"register_fee"`
	// BlockReward 是每块新增并记给提议者的数量。
	BlockReward uint64 `json:"block_reward"`
	// MaxBlockBytes 是一个区块内交易字节数之和的上限。区块不限制笔数。
	MaxBlockBytes uint64 `json:"max_block_bytes"`
	// MaxTxBytes 是单笔交易的字节上限。
	MaxTxBytes uint64 `json:"max_tx_bytes"`
	// BlockIntervalMs 是目标出块间隔。
	BlockIntervalMs uint64 `json:"block_interval_ms"`
	// DualSigMinDays 是触发双签的最小存证天数。0 表示任何仓单都不要求双签
	// （实验 A 组），1 表示所有仓单都要求双签（B 组），3650 是分级策略（C 组）。
	DualSigMinDays uint64 `json:"dual_sig_min_days"`
}

// DefaultParams 返回实验默认参数。
func DefaultParams() Params {
	return Params{
		BaseFee:         1_000,
		RegisterFee:     10_000,
		BlockReward:     1 * UnitsPerRWC,
		MaxBlockBytes:   2 << 20,
		MaxTxBytes:      16 << 10,
		BlockIntervalMs: 2_000,
		DualSigMinDays:  3_650,
	}
}

// Validate 检查参数是否自洽。
func (p *Params) Validate() error {
	if p.MaxTxBytes < 14<<10 {
		// 双签的 REGISTER 约 12.9 KB，上限太小会让账户无法登记。
		return errors.New("max_tx_bytes 不能小于 14336")
	}
	if p.MaxBlockBytes < p.MaxTxBytes {
		return errors.New("max_block_bytes 不能小于 max_tx_bytes")
	}
	if p.BlockIntervalMs == 0 {
		return errors.New("block_interval_ms 必须为正")
	}
	// 一笔交易的最低手续费最多是这三项之和，它必须能用 64 位表示。
	// 否则加法回绕，最低手续费会变成一个很小的数。
	sum, c1 := bits.Add64(p.BaseFee, p.RegisterFee, 0)
	_, c2 := bits.Add64(sum, p.MaxTxBytes, 0)
	if c1|c2 != 0 {
		return errors.New("base_fee、register_fee 与 max_tx_bytes 之和超出 64 位")
	}
	return nil
}

// Validator 是一个验证者：收取奖励的操作账户、共识公钥（ML-DSA-65）和投票权。
type Validator struct {
	_            struct{}       `cbor:",toarray"`
	Operator     Address        `json:"operator"`
	ConsensusPub codec.HexBytes `json:"consensus_pubkey"`
	Power        uint64         `json:"power"`
}

// ValidatorSetHash 返回验证者集合的哈希。集合先按操作账户地址排序，
// 所以哈希与列表顺序无关。
func ValidatorSetHash(vals []Validator) codec.Hash {
	sorted := append([]Validator(nil), vals...)
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].Operator[:], sorted[j].Operator[:]) < 0
	})
	return codec.Sum(codec.TagValSet, codec.MustMarshal(sorted))
}

// GenesisAccount 是创世分配的一个账户。Keys 可省略，省略时账户只有余额，
// 之后需要自己发 REGISTER。
type GenesisAccount struct {
	_       struct{}     `cbor:",toarray"`
	Address Address      `json:"address"`
	Balance uint64       `json:"balance"`
	Keys    *AccountKeys `json:"keys,omitempty"`
}

// Genesis 是创世配置。文件用 JSON 保存便于阅读，哈希按规范编码计算。
type Genesis struct {
	_          struct{}         `cbor:",toarray"`
	ChainID    string           `json:"chain_id"`
	TimeMs     int64            `json:"genesis_time_ms"`
	Params     Params           `json:"params"`
	Alloc      []GenesisAccount `json:"alloc"`
	Validators []Validator      `json:"validators"`
}

// MaxValidators 是验证者集合的人数上限。
//
// 重新提议一个区块时，提议要附带它在更早一轮得到的全部预投票，最多每个验证者
// 一张，而一条广播消息不能超过 MaxGossipBytes。每张票约 3.4 KB（其中 ML-DSA-65
// 签名 3,309 字节），256 张约 0.87 MB，放得下；480 个验证者时三分之二多数的票
// 就已经超过 1 MiB，提议发不出去，锁在那个区块上的节点等不到别人跟上。
// 区块里的提交证书也是每个验证者一张预提交，受同一个上限约束。
const MaxValidators = 256

// MaxGossipBytes 是一条广播消息（提议、投票、交易）编码后的长度上限。
const MaxGossipBytes = 1 << 20

// RewardHorizon 是创世时要为出块奖励留足余量的区块数。
//
// 每个区块新发行一份出块奖励，总量只增不减，迟早会超过 64 位整数。创世配置
// 必须保证前 RewardHorizon 个区块之内不会：创世总量加上这么多份奖励不超过
// 2^64-1。这样在这个范围内，任何账户的余额、一个区块的手续费之和、提议者入账
// 的金额都不会溢出，不需要逐处再判断。2^32 个区块按 2 秒一块是 272 年。
const RewardHorizon = 1 << 32

// MaxGenesisTimeMs 是创世时间的上限：公元 9999 年底。区块的时间戳只要求比上一块
// 大，创世时间贴近 64 位整数上限的话，第 1 块的时间戳就无处可取。
const MaxGenesisTimeMs = 253402300799999

// Hash 返回创世哈希，第 1 块的 PrevHash 指向它。
func (g *Genesis) Hash() codec.Hash {
	return codec.Sum(codec.TagGenesis, codec.MustMarshal(g))
}

// Validate 检查创世配置。
func (g *Genesis) Validate() error {
	if len(g.ChainID) == 0 || len(g.ChainID) > MaxChainIDLen {
		return errors.New("chain_id 长度必须在 1 到 32 字节之间")
	}
	for _, c := range []byte(g.ChainID) {
		if c < 0x21 || c > 0x7e {
			return errors.New("chain_id 只能包含可见 ASCII 字符")
		}
	}
	if err := g.Params.Validate(); err != nil {
		return err
	}
	if g.TimeMs < 0 || g.TimeMs > MaxGenesisTimeMs {
		return errors.New("创世时间必须在公元 1970 年到 9999 年之间")
	}
	if len(g.Validators) == 0 {
		return errors.New("至少需要一个验证者")
	}
	if len(g.Validators) > MaxValidators {
		return fmt.Errorf("验证者不能超过 %d 个", MaxValidators)
	}
	// 创世配置要存进数据库再读回来，列表长度不能超过解码器接受的上限。
	if len(g.Alloc) > codec.MaxArrayElements {
		return fmt.Errorf("创世分配不能超过 %d 条", codec.MaxArrayElements)
	}
	seenOp := map[Address]bool{}
	seenKey := map[string]bool{}
	var totalPower uint64
	for i, v := range g.Validators {
		if v.Power == 0 {
			return fmt.Errorf("验证者 %d 的投票权为 0", i)
		}
		if seenOp[v.Operator] {
			return fmt.Errorf("验证者 %d 的操作账户重复", i)
		}
		seenOp[v.Operator] = true
		if err := crypto.ValidatePublicKey(crypto.AlgMLDSA65, v.ConsensusPub); err != nil {
			return fmt.Errorf("验证者 %d: %w", i, err)
		}
		if seenKey[string(v.ConsensusPub)] {
			return fmt.Errorf("验证者 %d 的共识公钥重复", i)
		}
		seenKey[string(v.ConsensusPub)] = true
		var carry uint64
		totalPower, carry = bits.Add64(totalPower, v.Power, 0)
		if carry != 0 {
			return errors.New("投票权总和溢出")
		}
	}
	seenAddr := map[Address]bool{}
	var supply uint64
	for i, a := range g.Alloc {
		if seenAddr[a.Address] {
			return fmt.Errorf("创世分配 %d 的地址重复", i)
		}
		seenAddr[a.Address] = true
		if a.Keys != nil {
			if err := a.Keys.Validate(); err != nil {
				return fmt.Errorf("创世分配 %d: %w", i, err)
			}
			if a.Keys.Address() != a.Address {
				return fmt.Errorf("创世分配 %d 的地址与公钥不符", i)
			}
		}
		var carry uint64
		supply, carry = bits.Add64(supply, a.Balance, 0)
		if carry != 0 {
			return errors.New("创世总量溢出")
		}
	}
	// 给出块奖励留余量，见 RewardHorizon。
	hi, minted := bits.Mul64(g.Params.BlockReward, RewardHorizon)
	if _, carry := bits.Add64(supply, minted, 0); hi != 0 || carry != 0 {
		return fmt.Errorf("创世总量加上 %d 个区块的出块奖励超过了 64 位整数的上限", uint64(RewardHorizon))
	}
	return nil
}

// LoadGenesis 读取并检查创世文件。
//
// params 里的协议参数必须全部写明。JSON 里没写的字段解码后是 0，而 0 对其中几项
// 是有意义的取值：dual_sig_min_days 为 0 表示从不双签，手续费和出块奖励为 0 也能
// 通过校验。所以“没写”不能当成“写了 0”：手写的创世文件漏掉一项，整条链就会
// 悄悄按另一套参数运行，而创世之后参数改不了。也不替它补上默认值：同一份文件
// 该算出哪个创世哈希，不应当取决于读它的程序是哪个版本。
func LoadGenesis(path string) (*Genesis, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var g Genesis
	if err := dec.Decode(&g); err != nil {
		return nil, fmt.Errorf("创世文件格式错误: %w", err)
	}
	missing, err := missingParams(data)
	if err != nil {
		return nil, fmt.Errorf("创世文件格式错误: %w", err)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("创世文件的 params 缺少 %s：协议参数要全部写明，没写的不会取默认值", strings.Join(missing, "、"))
	}
	if err := g.Validate(); err != nil {
		return nil, fmt.Errorf("创世配置无效: %w", err)
	}
	return &g, nil
}

// paramNames 返回各协议参数在创世文件里的键名，按 Params 里定义的顺序。
func paramNames() []string {
	t := reflect.TypeOf(Params{})
	var names []string
	for i := 0; i < t.NumField(); i++ {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}

// missingParams 返回创世文件的 params 里没有写的协议参数。写成 null 的也算没写：
// 它解码后同样是 0。键名要与规定的逐字相同。
func missingParams(data []byte) ([]string, error) {
	var raw struct {
		Params map[string]json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&raw); err != nil {
		return nil, err
	}
	var missing []string
	for _, name := range paramNames() {
		if v, ok := raw.Params[name]; !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			missing = append(missing, name)
		}
	}
	return missing, nil
}

// Save 把创世配置写成带缩进的 JSON。
func (g *Genesis) Save(path string) error {
	data, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
