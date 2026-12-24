// Package bench 是实验台：生成预签名的仓单负载，按给定的到达率发给节点，
// 采集确认时间、区块长度和节点的资源用量。
//
// 负载由若干条互不依赖的序列组成。一条序列有两个账户甲和乙，反复走同一个
// 流程：甲签发一张仓单，甲把它转给乙，乙核销。序列之间没有共用的账户和
// 仓单，一笔交易出了问题只影响它所在的那一条。
//
// 同一份参数总是生成逐字节相同的负载：账户密钥由种子导出，签名是确定性的。
// A、B、C 三组的账户、仓单和操作顺序完全一样，只有链要求的签名集合不同。
package bench

import (
	"bufio"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// 负载目录里的三个文件。
const (
	ManifestFile = "manifest.json"
	AccountsFile = "accounts.json"
	TxsFile      = "txs.bin"

	formatVersion = 1
	txsMagic      = "RWAWL1\n"
)

// 一张仓单的三步。
const (
	StepIssue    = 0
	StepTransfer = 1
	StepRedeem   = 2

	stepsPerCycle = 3
)

// StepName 返回一步操作的名字。
func StepName(step uint8) string {
	switch step {
	case StepIssue:
		return "ISSUE"
	case StepTransfer:
		return "TRANSFER"
	case StepRedeem:
		return "REDEEM"
	default:
		return fmt.Sprintf("step(%d)", step)
	}
}

// Spec 是生成负载的全部参数。参数相同，生成的文件逐字节相同。
type Spec struct {
	ChainID string `json:"chain_id"`
	// DualSigMinDays 必须与实验链的创世参数一致：0 是 A 组（从不双签），
	// 1 是 B 组（总是双签），3650 是 C 组（按存证期限分级）。
	DualSigMinDays uint64 `json:"dual_sig_min_days"`
	BaseFee        uint64 `json:"base_fee"`
	// Lanes 是序列条数。每条序列同一时刻最多有一笔交易在途，
	// 所以它也是同时在途的交易笔数的上限。
	Lanes int `json:"lanes"`
	// Txs 是交易总笔数，向上取整到 Lanes 的倍数。
	Txs int `json:"txs"`
	// LongShare 是长期仓单的占比，0 到 1。每一轮（每条序列各一张仓单）里
	// 长期仓单的张数都是 round(LongShare × Lanes)，落在哪几条序列上由种子决定。
	LongShare float64 `json:"long_share"`
	LongDays  uint32  `json:"long_days"`
	ShortDays uint32  `json:"short_days"`
	Seed      uint64  `json:"seed"`
	// Balance 是每个账户的创世余额。
	Balance uint64 `json:"balance"`
}

// DefaultSpec 返回默认参数，调用方再改需要改的项。
func DefaultSpec() Spec {
	p := types.DefaultParams()
	return Spec{
		ChainID:        "rwa-bench-1",
		DualSigMinDays: p.DualSigMinDays,
		BaseFee:        p.BaseFee,
		Lanes:          2000,
		Txs:            6000,
		LongShare:      0.25,
		LongDays:       3650,
		ShortDays:      365,
		Seed:           1,
		Balance:        1000 * types.UnitsPerRWC,
	}
}

func (s *Spec) normalize() error {
	switch {
	case s.ChainID == "":
		return errors.New("链 ID 不能为空")
	case s.Lanes < 1 || s.Lanes > 20000:
		return errors.New("序列条数应在 1 到 20000 之间")
	case s.Txs < 1:
		return errors.New("交易笔数必须为正")
	case s.LongShare < 0 || s.LongShare > 1 || math.IsNaN(s.LongShare):
		return errors.New("长期仓单占比应在 0 到 1 之间")
	case s.LongDays == 0 || s.LongDays > types.MaxRetentionDays || s.ShortDays == 0 || s.ShortDays >= s.LongDays:
		return errors.New("存证天数应满足 0 < 短期 < 长期 ≤ 36500")
	case s.Balance == 0:
		return errors.New("创世余额必须为正")
	}
	if rem := s.Txs % s.Lanes; rem != 0 {
		s.Txs += s.Lanes - rem
	}
	return nil
}

// Entry 是负载里的一笔交易。
type Entry struct {
	Lane uint32
	Step uint8
	// Dual 表示这笔交易带双签，Long 表示它操作的是长期仓单。
	// A 组里长期仓单也是单签，B 组里短期仓单也是双签。
	Dual bool
	Long bool
	Raw  []byte
}

// SigBytes 返回这笔交易上签名的总字节数。
func (e *Entry) SigBytes() int {
	if e.Dual {
		return crypto.MLDSA44SigSize + crypto.SLHDSASigSize
	}
	return crypto.MLDSA44SigSize
}

// TierTotals 是负载里一个签名等级的合计。
type TierTotals struct {
	Txs      int    `json:"txs"`
	Bytes    uint64 `json:"bytes"`
	SigBytes uint64 `json:"sig_bytes"`
	Fees     uint64 `json:"fees"`
	// SignMeanMs 是钱包签一笔交易的平均耗时，含手续费估算和编码。
	// 生成时多个线程同时签名，数值比单线程略高。
	SignMeanMs float64 `json:"sign_mean_ms"`
}

// Manifest 记录负载的参数、合计和生成环境。
type Manifest struct {
	Format   int  `json:"format"`
	Spec     Spec `json:"spec"`
	Accounts int  `json:"accounts"`
	Txs      int  `json:"txs"`
	// LongTxs 是操作长期仓单的交易笔数。
	LongTxs int        `json:"long_txs"`
	Single  TierTotals `json:"single"`
	Dual    TierTotals `json:"dual"`

	TxsSHA256      string `json:"txs_sha256"`
	AccountsSHA256 string `json:"accounts_sha256"`
	// Checked 表示生成后在内存里的一条链上按顺序执行过全部交易，全部成功。
	Checked bool `json:"checked"`

	GeneratedAt     string            `json:"generated_at"`
	GoVersion       string            `json:"go_version"`
	OSArch          string            `json:"os_arch"`
	Modules         map[string]string `json:"modules"`
	Workers         int               `json:"workers"`
	KeygenSeconds   float64           `json:"keygen_seconds"`
	SigningSeconds  float64           `json:"signing_seconds"`
	LogicalCPUs     int               `json:"logical_cpus"`
	SigningMode     string            `json:"signing_mode"`
	AccountsPerLane int               `json:"accounts_per_lane"`
}

// Workload 是一份装进内存的负载。
type Workload struct {
	Manifest Manifest
	Accounts []types.GenesisAccount
	Entries  []Entry
}

func accountSeed(seed uint64, lane, role int) []byte {
	h := sha3.Sum256(fmt.Appendf(nil, "rwa-bench/account/%d/%d/%d", seed, lane, role))
	return h[:]
}

// longLanes 返回第 cycle 轮里哪些序列签发长期仓单。
func longLanes(spec *Spec, cycle int) []bool {
	n := int(math.Round(spec.LongShare * float64(spec.Lanes)))
	out := make([]bool, spec.Lanes)
	r := rand.New(rand.NewPCG(spec.Seed, uint64(cycle)+1))
	for j, lane := range r.Perm(spec.Lanes) {
		out[lane] = j < n
	}
	return out
}

// parallel 用 workers 个线程执行 fn(0..n-1)，返回第一个错误。
func parallel(n, workers int, fn func(i int) error, progress func(done int)) error {
	var next, done atomic.Int64
	var firstErr atomic.Pointer[error]
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= n || firstErr.Load() != nil {
					return
				}
				if err := fn(i); err != nil {
					firstErr.CompareAndSwap(nil, &err)
					return
				}
				if d := int(done.Add(1)); progress != nil {
					progress(d)
				}
			}
		}()
	}
	wg.Wait()
	if e := firstErr.Load(); e != nil {
		return *e
	}
	return nil
}

// Generate 按参数生成负载。workers 是签名线程数，不为正时取 CPU 核数。
// progress 可为 nil；阶段是 "keys" 或 "sign"。
func Generate(spec Spec, workers int, progress func(stage string, done, total int)) (*Workload, error) {
	if err := spec.normalize(); err != nil {
		return nil, err
	}
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	report := func(stage string, total int) func(int) {
		if progress == nil {
			return nil
		}
		return func(done int) { progress(stage, done, total) }
	}

	// 账户：序列 i 的甲是第 2i 个，乙是第 2i+1 个。
	t0 := time.Now()
	accts := make([]*wallet.Account, 2*spec.Lanes)
	err := parallel(len(accts), workers, func(i int) error {
		a, err := wallet.DeriveAccount(fmt.Sprintf("lane%d-%d", i/2, i%2), accountSeed(spec.Seed, i/2, i%2))
		accts[i] = a
		return err
	}, report("keys", len(accts)))
	if err != nil {
		return nil, err
	}
	keygen := time.Since(t0)

	w := &Workload{Entries: make([]Entry, spec.Txs)}
	for _, a := range accts {
		keys := a.Keys
		w.Accounts = append(w.Accounts, types.GenesisAccount{Address: a.Address, Balance: spec.Balance, Keys: &keys})
	}

	perCycle := stepsPerCycle * spec.Lanes
	cycles := (spec.Txs + perCycle - 1) / perCycle
	long := make([][]bool, cycles)
	for c := range long {
		long[c] = longLanes(&spec, c)
	}

	fees := wallet.FeeInputs{BaseFee: spec.BaseFee}
	txFee := make([]uint64, spec.Txs)
	signNs := make([]int64, spec.Txs)
	t1 := time.Now()
	err = parallel(spec.Txs, workers, func(g int) error {
		cycle, rest := g/perCycle, g%perCycle
		step, lane := uint8(rest/spec.Lanes), rest%spec.Lanes
		a, b := accts[2*lane], accts[2*lane+1]
		isLong := long[cycle][lane]
		days := spec.ShortDays
		if isLong {
			days = spec.LongDays
		}
		tier := types.TierFor(days, spec.DualSigMinDays)
		algs := tier.Algs()
		// 甲每轮用两个 Nonce（签发、转移），乙每轮用一个（核销）。
		issueNonce := uint64(2 * cycle)
		assetID := types.NewAssetID(spec.ChainID, a.Address, issueNonce)

		start := time.Now()
		var tx *types.Tx
		var err error
		switch step {
		case StepIssue:
			tx, err = a.Issue(spec.ChainID, issueNonce, types.IssuePayload{
				Holder:        a.Address,
				Commitment:    codec.Sum("rwa-bench/doc", fmt.Appendf(nil, "%d/%d/%d", spec.Seed, lane, cycle)),
				RetentionDays: days,
			}, algs, fees)
		case StepTransfer:
			tx, err = a.Transfer(spec.ChainID, issueNonce+1, types.TransferPayload{
				AssetID: assetID, To: b.Address, ExpectedVersion: 0,
			}, algs, fees)
		case StepRedeem:
			tx, err = b.Redeem(spec.ChainID, uint64(cycle), types.RedeemPayload{
				AssetID: assetID, ExpectedVersion: 1,
			}, algs, fees)
		}
		if err != nil {
			return fmt.Errorf("第 %d 笔（序列 %d，%s）: %w", g, lane, StepName(step), err)
		}
		signNs[g] = int64(time.Since(start))
		txFee[g] = tx.Body.Fee
		w.Entries[g] = Entry{Lane: uint32(lane), Step: step, Dual: tier == types.TierDual, Long: isLong, Raw: tx.Raw()}
		return nil
	}, report("sign", spec.Txs))
	if err != nil {
		return nil, err
	}

	m := &w.Manifest
	*m = Manifest{
		Format:          formatVersion,
		Spec:            spec,
		Accounts:        len(accts),
		Txs:             spec.Txs,
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		GoVersion:       runtime.Version(),
		OSArch:          runtime.GOOS + "/" + runtime.GOARCH,
		Modules:         Modules(),
		Workers:         workers,
		KeygenSeconds:   keygen.Seconds(),
		SigningSeconds:  time.Since(t1).Seconds(),
		LogicalCPUs:     runtime.NumCPU(),
		SigningMode:     "deterministic",
		AccountsPerLane: 2,
	}
	var singleNs, dualNs int64
	for g := range w.Entries {
		e := &w.Entries[g]
		t := &m.Single
		if e.Dual {
			t = &m.Dual
			dualNs += signNs[g]
		} else {
			singleNs += signNs[g]
		}
		t.Txs++
		t.Bytes += uint64(len(e.Raw))
		t.SigBytes += uint64(e.SigBytes())
		t.Fees += txFee[g]
		if e.Long {
			m.LongTxs++
		}
	}
	if m.Single.Txs > 0 {
		m.Single.SignMeanMs = float64(singleNs) / float64(m.Single.Txs) / 1e6
	}
	if m.Dual.Txs > 0 {
		m.Dual.SignMeanMs = float64(dualNs) / float64(m.Dual.Txs) / 1e6
	}
	return w, nil
}

// Modules 返回与结果有关的依赖版本。
func Modules() map[string]string {
	out := map[string]string{}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return out
	}
	want := map[string]bool{
		"github.com/cloudflare/circl":        true,
		"github.com/cockroachdb/pebble/v2":   true,
		"github.com/fxamacker/cbor/v2":       true,
		"github.com/libp2p/go-libp2p":        true,
		"github.com/libp2p/go-libp2p-pubsub": true,
	}
	for _, d := range info.Deps {
		if want[d.Path] {
			out[d.Path] = d.Version
		}
	}
	return out
}

// Save 把负载写进目录 dir。目录必须不存在或为空。
func (w *Workload) Save(dir string) error {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s 不是空目录，不会覆盖", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	accounts, err := json.Marshal(w.Accounts)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(accounts)
	w.Manifest.AccountsSHA256 = hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(dir, AccountsFile), accounts, 0o644); err != nil {
		return err
	}

	f, err := os.Create(filepath.Join(dir, TxsFile))
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	bw := bufio.NewWriterSize(io.MultiWriter(f, h), 1<<20)
	bw.WriteString(txsMagic)
	var head [12]byte
	for i := range w.Entries {
		e := &w.Entries[i]
		binary.BigEndian.PutUint32(head[0:], e.Lane)
		head[4], head[5], head[6], head[7] = e.Step, flag(e.Dual), flag(e.Long), 0
		binary.BigEndian.PutUint32(head[8:], uint32(len(e.Raw)))
		bw.Write(head[:])
		bw.Write(e.Raw)
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	w.Manifest.TxsSHA256 = hex.EncodeToString(h.Sum(nil))

	manifest, err := json.MarshalIndent(&w.Manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ManifestFile), append(manifest, '\n'), 0o644)
}

func flag(b bool) byte {
	if b {
		return 1
	}
	return 0
}

// LoadManifest 只读负载的清单。
func LoadManifest(dir string) (*Manifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s 无法解析: %w", ManifestFile, err)
	}
	if m.Format != formatVersion {
		return nil, fmt.Errorf("负载格式版本是 %d，本程序只认 %d", m.Format, formatVersion)
	}
	return &m, nil
}

// Load 读入目录 dir 里的负载，并核对文件的哈希与清单一致。
func Load(dir string) (*Workload, error) {
	m, err := LoadManifest(dir)
	if err != nil {
		return nil, err
	}
	w := &Workload{Manifest: *m}

	accounts, err := os.ReadFile(filepath.Join(dir, AccountsFile))
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(accounts); hex.EncodeToString(sum[:]) != m.AccountsSHA256 {
		return nil, fmt.Errorf("%s 与清单里的哈希不符", AccountsFile)
	}
	if err := json.Unmarshal(accounts, &w.Accounts); err != nil {
		return nil, err
	}

	data, err := os.ReadFile(filepath.Join(dir, TxsFile))
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != m.TxsSHA256 {
		return nil, fmt.Errorf("%s 与清单里的哈希不符", TxsFile)
	}
	if len(data) < len(txsMagic) || string(data[:len(txsMagic)]) != txsMagic {
		return nil, fmt.Errorf("%s 不是负载文件", TxsFile)
	}
	data = data[len(txsMagic):]
	w.Entries = make([]Entry, 0, m.Txs)
	for len(data) > 0 {
		if len(data) < 12 {
			return nil, fmt.Errorf("%s 在记录头中间截断", TxsFile)
		}
		n := int(binary.BigEndian.Uint32(data[8:]))
		if len(data) < 12+n {
			return nil, fmt.Errorf("%s 在交易中间截断", TxsFile)
		}
		w.Entries = append(w.Entries, Entry{
			Lane: binary.BigEndian.Uint32(data[0:]),
			Step: data[4],
			Dual: data[5] == 1,
			Long: data[6] == 1,
			Raw:  data[12 : 12+n : 12+n],
		})
		data = data[12+n:]
	}
	if len(w.Entries) != m.Txs {
		return nil, fmt.Errorf("%s 里有 %d 笔交易，清单写的是 %d", TxsFile, len(w.Entries), m.Txs)
	}
	return w, nil
}
