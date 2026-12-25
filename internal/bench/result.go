package bench

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"eondeed/internal/crypto"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

// 结果目录里的四个文件。
const (
	SummaryFile = "summary.json"
	TxCSV       = "tx.csv"
	BlocksCSV   = "blocks.csv"
	NodesCSV    = "nodes.csv"
)

// Latency 是一组确认时间的统计，单位毫秒。
type Latency struct {
	N    int     `json:"n"`
	Mean float64 `json:"mean"`
	P50  float64 `json:"p50"`
	P95  float64 `json:"p95"`
	P99  float64 `json:"p99"`
	Max  float64 `json:"max"`
}

func latencyOf(ms []float64) Latency {
	if len(ms) == 0 {
		return Latency{}
	}
	sort.Float64s(ms)
	var sum float64
	for _, v := range ms {
		sum += v
	}
	// 最近秩：第 p 百分位是排在 ceil(p×n) 位的值。
	rank := func(p float64) float64 {
		i := int(math.Ceil(p*float64(len(ms)))) - 1
		return ms[max(i, 0)]
	}
	return Latency{N: len(ms), Mean: sum / float64(len(ms)), P50: rank(0.50), P95: rank(0.95), P99: rank(0.99), Max: ms[len(ms)-1]}
}

// VerifyTotal 是测量窗口内全部节点在一个算法上的验签次数和耗时。
type VerifyTotal struct {
	Alg     string  `json:"alg"`
	Count   uint64  `json:"count"`
	TotalMs float64 `json:"total_ms"`
}

// ProtocolTotal 是测量窗口内全部节点在一个节点间协议上发出的字节数。
type ProtocolTotal struct {
	Protocol string `json:"protocol"`
	OutBytes uint64 `json:"out_bytes"`
}

// Summary 是一次运行的汇总。没有特别说明的项都只统计测量窗口。
type Summary struct {
	Labels    map[string]string `json:"labels"`
	StartedAt string            `json:"started_at"`

	// 负载和链。
	ChainID        string  `json:"chain_id"`
	DualSigMinDays uint64  `json:"dual_sig_min_days"`
	LongShare      float64 `json:"long_share"`
	Lanes          int     `json:"lanes"`
	Seed           uint64  `json:"seed"`
	WorkloadSHA256 string  `json:"workload_sha256"`
	Nodes          int     `json:"nodes"`
	Validators     int     `json:"validators"`
	BlockInterval  uint64  `json:"block_interval_ms"`
	MaxBlockBytes  uint64  `json:"max_block_bytes"`
	SigCacheSize   int     `json:"sigcache_size"`

	// 运行参数。
	RateTarget float64 `json:"rate_target_tps"`
	WarmupS    float64 `json:"warmup_s"`
	DurationS  float64 `json:"duration_s"`
	DrainS     float64 `json:"drain_s"`
	PollMs     float64 `json:"poll_ms"`

	// 发送：窗口内发出的交易最后怎样了。
	Sent      int     `json:"sent"`
	Accepted  int     `json:"accepted"`
	Rejected  int     `json:"rejected"`
	Confirmed int     `json:"confirmed"`
	TimedOut  int     `json:"timed_out"`
	SentTPS   float64 `json:"sent_tps"`
	// LostReplies 是提交请求没有得到答复的笔数：连接断了，或者答复读不出来。
	// 它数的是整个运行，预热和窗口之后的也在内：不为 0 就说明发送端和节点之间的
	// 连接出过问题，结果要慎用。
	// 这样的交易不算被拒绝。之后在区块里看到了，和得到了答复的一样算（被接受；
	// 提交它的节点也确认了就算确认，否则算超时）。到运行结束哪个节点的区块里都
	// 没有它，窗口内发出的记在 Unknown 里：不知道节点收到了没有。
	LostReplies int `json:"lost_replies"`
	Unknown     int `json:"unknown"`
	// RejectRate 是被节点拒绝的占已发出的比例，TimeoutRate 是被接受但到运行
	// 结束仍未确认的占已接受的比例。
	RejectRate  float64 `json:"reject_rate"`
	TimeoutRate float64 `json:"timeout_rate"`
	// StarvedSends 是到了该发的时刻却没有空闲序列、因而推迟的次数。
	// 不为 0 说明到达率已经超过链的处理能力，发送被确认速度拖住了。
	StarvedSends int `json:"starved_sends"`
	// WorkloadExhausted 表示负载在窗口结束前就发完了。
	WorkloadExhausted bool `json:"workload_exhausted"`
	// DeadLanes 是整个运行里停下来的序列数：交易被节点拒绝，或者提交没有得到
	// 答复、到运行结束也没有确认。
	DeadLanes int `json:"dead_lanes"`

	// 吞吐：窗口内确认的区块里属于负载的交易，除以这些区块占的时间。
	// 区块是一个一个确认的，窗口里落进几个区块有一个的出入，所以分母不用
	// 窗口的长度，而用"窗口里最后一个区块"与"窗口前最后一个区块"的确认时刻之差。
	ConfirmedInWindow int     `json:"confirmed_in_window"`
	ConfirmedTPS      float64 `json:"confirmed_tps"`
	ThroughputSpanS   float64 `json:"throughput_span_s"`
	ConfirmedSingle   int     `json:"confirmed_single"`
	ConfirmedDual     int     `json:"confirmed_dual"`

	// 确认时间：从发出提交请求到提交的那个节点确认所在区块。
	// First 和 All 分别算到第一个节点和最后一个节点确认。
	Latency       Latency `json:"latency_ms"`
	LatencySingle Latency `json:"latency_single_ms"`
	LatencyDual   Latency `json:"latency_dual_ms"`
	LatencyFirst  Latency `json:"latency_first_ms"`
	LatencyAll    Latency `json:"latency_all_ms"`

	// 字节和手续费，按窗口内确认的交易计。
	TxBytes     uint64  `json:"tx_bytes"`
	SigBytes    uint64  `json:"sig_bytes"`
	AvgTxBytes  float64 `json:"avg_tx_bytes"`
	AvgSigBytes float64 `json:"avg_sig_bytes"`
	Fees        uint64  `json:"fees"`
	AvgFee      float64 `json:"avg_fee"`

	// 区块，按窗口内确认的区块计。
	Blocks          int     `json:"blocks"`
	EmptyBlocks     int     `json:"empty_blocks"`
	LaterRoundBlock int     `json:"blocks_after_round_0"`
	AvgIntervalMs   float64 `json:"avg_block_interval_ms"`
	AvgBlockTxs     float64 `json:"avg_block_txs"`
	AvgBlockBytes   float64 `json:"avg_block_bytes"`
	MaxBlockSeen    int     `json:"max_block_bytes_seen"`
	// LedgerBytes 是这些区块的编码长度之和，即账本的增长。
	// CommitBytes 是其中提交证书占的部分。
	LedgerBytes   uint64  `json:"ledger_bytes"`
	CommitBytes   uint64  `json:"commit_bytes"`
	CommitShare   float64 `json:"commit_share"`
	LedgerPerTx   float64 `json:"ledger_bytes_per_tx"`
	AvgFill       float64 `json:"avg_block_fill"`
	MaxMempoolTxs int     `json:"max_mempool_txs"`

	// 节点资源，窗口两端相减。
	CPUCoresMean   float64 `json:"cpu_cores_mean"`
	CPUMsPerTx     float64 `json:"cpu_ms_per_tx"`
	DiskGrowthMean float64 `json:"disk_growth_bytes_mean"`
	// 每次同步写入平均等多久，以及各节点启动以来最久的一次。
	SyncMsMean      float64         `json:"sync_write_ms_mean"`
	SyncMsMax       uint64          `json:"sync_write_ms_max"`
	DBStalls        uint64          `json:"db_stalls"`
	P2POutBytes     uint64          `json:"p2p_out_bytes"`
	P2POutPerTx     float64         `json:"p2p_out_bytes_per_tx"`
	P2POutMbpsMean  float64         `json:"p2p_out_mbps_mean"`
	Protocols       []ProtocolTotal `json:"protocols"`
	Verify          []VerifyTotal   `json:"verify"`
	TxVerifyMsPerTx float64         `json:"tx_verify_ms_per_tx"`
	// TxVerifyCPUShare 是交易验签耗时与节点 CPU 时间之比。验签耗时是节点在验签
	// 调用前后读时钟得到的墙上时间，CPU 时间来自操作系统对进程的统计，两者口径
	// 不同：CPU 不够用时，验签线程等待调度的时间也算进了前者，这个比值会偏高，
	// 可以超过 1。它只适合在同一网络、同一负载强度下比较各组，不能当作
	// “验签占了百分之多少的 CPU”。
	TxVerifyCPUShare float64 `json:"tx_verify_cpu_share"`

	Env Env `json:"env"`
}

// TxRecord 是 tx.csv 的一行。时间是相对运行开始的毫秒数，没有的记 -1。
type TxRecord struct {
	Seq       int
	Lane      uint32
	Step      uint8
	Dual      bool
	Long      bool
	Bytes     int
	Fee       uint64
	Node      int
	Phase     string
	SubmitMs  float64
	AckMs     float64
	Error     string
	Height    uint64
	ConfirmMs float64
	FirstMs   float64
	AllMs     float64
}

// BlockRecord 是 blocks.csv 的一行。
type BlockRecord struct {
	Height      uint64
	HeaderMs    int64
	Round       uint32
	Proposer    string
	Txs         int
	WorkloadTxs int
	TxBytes     uint64
	BlockBytes  int
	CommitBytes int
	FirstMs     float64
	AllMs       float64
	SeenMs      []float64
	InWindow    bool
}

// NodeRecord 是 nodes.csv 的一行：一个节点在测量窗口内的资源用量。
type NodeRecord struct {
	Node        int
	URL         string
	WindowMs    uint64
	CPUMs       uint64
	CPUCores    float64
	DiskGrowth  int64
	P2PIn       uint64
	P2POut      uint64
	Verify      []VerifyTotal
	MaxMempool  int
	FinalHeight uint64
	// 磁盘同步写入。SyncMaxMs 是节点启动以来最久的一次，其余是窗口内的。
	SyncWrites uint64
	SyncMs     uint64
	SyncMaxMs  uint64
	DBStalls   uint64
	DBStallMs  uint64
}

// Result 是一次运行的全部结果。
type Result struct {
	Summary Summary
	Txs     []TxRecord
	Blocks  []BlockRecord
	Nodes   []NodeRecord
}

func ms(d time.Duration) float64 {
	if d < 0 {
		return -1
	}
	return float64(d) / float64(time.Millisecond)
}

func (r *runner) result(params types.Params, validators int, before, after []rpc.NodeMetrics, from, to time.Duration) *Result {
	spec := &r.w.Manifest.Spec
	cfg := &r.cfg
	res := &Result{}
	s := &res.Summary
	*s = Summary{
		Labels:         cfg.Labels,
		ChainID:        spec.ChainID,
		DualSigMinDays: spec.DualSigMinDays,
		LongShare:      spec.LongShare,
		Lanes:          spec.Lanes,
		Seed:           spec.Seed,
		WorkloadSHA256: r.w.Manifest.TxsSHA256,
		Nodes:          len(r.clients),
		Validators:     validators,
		BlockInterval:  params.BlockIntervalMs,
		MaxBlockBytes:  params.MaxBlockBytes,
		SigCacheSize:   after[0].SigCacheSize,
		RateTarget:     cfg.Rate,
		WarmupS:        cfg.Warmup.Seconds(),
		DurationS:      cfg.Duration.Seconds(),
		DrainS:         cfg.Drain.Seconds(),
		PollMs:         ms(cfg.Poll),
		DeadLanes:      r.deadLanes,
		LostReplies:    r.lostReplies,
		Env:            currentEnv(),
	}
	if s.Labels == nil {
		s.Labels = map[string]string{}
	}
	window := cfg.Duration.Seconds()

	// 区块。
	heights := make([]uint64, 0, len(r.blocks))
	for h := range r.blocks {
		heights = append(heights, h)
	}
	sort.Slice(heights, func(i, j int) bool { return heights[i] < heights[j] })
	inWindow := map[uint64]bool{}
	var prevFirst time.Duration = -1
	var spanFrom, spanTo time.Duration = -1, -1
	var intervals []float64
	for _, h := range heights {
		bs := r.blocks[h]
		first, all := time.Duration(-1), time.Duration(-1)
		complete := true
		for _, t := range bs.seen {
			if t < 0 {
				complete = false
				continue
			}
			if first < 0 || t < first {
				first = t
			}
			all = max(all, t)
		}
		if !complete {
			all = -1
		}
		rec := BlockRecord{
			Height: h, HeaderMs: bs.info.Header.TimeMs, Proposer: bs.info.Header.Proposer.String(),
			Txs: bs.info.TxCount, WorkloadTxs: len(bs.txs), TxBytes: bs.info.TxBytes,
			BlockBytes: bs.info.BlockBytes, CommitBytes: bs.info.LastCommitBytes,
			FirstMs: ms(first), AllMs: ms(all),
			InWindow: first >= from && first < to,
		}
		if bs.info.Commit != nil {
			rec.Round = bs.info.Commit.Round
		}
		for _, t := range bs.seen {
			rec.SeenMs = append(rec.SeenMs, ms(t))
		}
		res.Blocks = append(res.Blocks, rec)
		if !rec.InWindow {
			prevFirst = first
			continue
		}
		inWindow[h] = true
		s.Blocks++
		if rec.Txs == 0 {
			s.EmptyBlocks++
		}
		if rec.Round > 0 {
			s.LaterRoundBlock++
		}
		if prevFirst >= 0 {
			intervals = append(intervals, ms(first-prevFirst))
		}
		if spanTo < 0 {
			spanFrom = prevFirst
		}
		spanTo = first
		prevFirst = first
		s.LedgerBytes += uint64(rec.BlockBytes)
		s.CommitBytes += uint64(rec.CommitBytes)
		s.MaxBlockSeen = max(s.MaxBlockSeen, rec.BlockBytes)
		s.AvgBlockTxs += float64(rec.Txs)
		s.AvgFill += float64(rec.TxBytes) / float64(params.MaxBlockBytes)
	}
	if s.Blocks > 0 {
		s.AvgBlockTxs /= float64(s.Blocks)
		s.AvgFill /= float64(s.Blocks)
		s.AvgBlockBytes = float64(s.LedgerBytes) / float64(s.Blocks)
		s.CommitShare = float64(s.CommitBytes) / float64(s.LedgerBytes)
	}
	for _, v := range intervals {
		s.AvgIntervalMs += v / float64(len(intervals))
	}

	// 交易。
	var lat, latSingle, latDual, latFirst, latAll []float64
	for g := range r.tx {
		st := &r.tx[g]
		if !st.sent {
			continue
		}
		e := &r.w.Entries[g]
		rec := TxRecord{
			Seq: g, Lane: e.Lane, Step: e.Step, Dual: e.Dual, Long: e.Long, Bytes: len(e.Raw), Fee: r.fees[g],
			Node: st.node, Phase: "warmup", SubmitMs: ms(st.submit), AckMs: ms(st.ack), Error: st.err,
			Height: st.height, ConfirmMs: -1, FirstMs: -1, AllMs: -1,
		}
		measured := st.submit >= from && st.submit < to
		switch {
		case measured:
			rec.Phase = "measure"
		case st.submit >= to:
			// 窗口结束前已经排上队、窗口结束后才真正发出的交易。
			rec.Phase = "drain"
		}
		if st.height > 0 {
			bs := r.blocks[st.height]
			rec.ConfirmMs = ms(bs.seen[st.node])
			first, all := time.Duration(-1), time.Duration(-1)
			complete := true
			for _, t := range bs.seen {
				if t < 0 {
					complete = false
					continue
				}
				if first < 0 || t < first {
					first = t
				}
				all = max(all, t)
			}
			rec.FirstMs = ms(first)
			if complete {
				rec.AllMs = ms(all)
			}
			if inWindow[st.height] {
				s.ConfirmedInWindow++
				if e.Dual {
					s.ConfirmedDual++
				} else {
					s.ConfirmedSingle++
				}
				s.TxBytes += uint64(len(e.Raw))
				s.SigBytes += uint64(e.SigBytes())
				s.Fees += r.fees[g]
			}
		}
		if st.lost && st.height == 0 {
			s.DeadLanes++
		}
		if measured {
			s.Sent++
			switch {
			case st.err != "":
				s.Rejected++
			case st.lost && st.height == 0:
				s.Unknown++
			case rec.ConfirmMs < 0:
				s.Accepted++
				s.TimedOut++
			default:
				s.Accepted++
				s.Confirmed++
				l := rec.ConfirmMs - rec.SubmitMs
				lat = append(lat, l)
				if e.Dual {
					latDual = append(latDual, l)
				} else {
					latSingle = append(latSingle, l)
				}
				if rec.FirstMs >= 0 {
					latFirst = append(latFirst, rec.FirstMs-rec.SubmitMs)
				}
				if rec.AllMs >= 0 {
					latAll = append(latAll, rec.AllMs-rec.SubmitMs)
				}
			}
		}
		res.Txs = append(res.Txs, rec)
	}
	s.SentTPS = float64(s.Sent) / window
	s.ThroughputSpanS = window
	if spanFrom >= 0 && spanTo > spanFrom {
		s.ThroughputSpanS = (spanTo - spanFrom).Seconds()
	}
	s.ConfirmedTPS = float64(s.ConfirmedInWindow) / s.ThroughputSpanS
	if s.Sent > 0 {
		s.RejectRate = float64(s.Rejected) / float64(s.Sent)
	}
	if s.Accepted > 0 {
		s.TimeoutRate = float64(s.TimedOut) / float64(s.Accepted)
	}
	s.Latency, s.LatencySingle, s.LatencyDual = latencyOf(lat), latencyOf(latSingle), latencyOf(latDual)
	s.LatencyFirst, s.LatencyAll = latencyOf(latFirst), latencyOf(latAll)
	if n := float64(s.ConfirmedInWindow); n > 0 {
		s.AvgTxBytes = float64(s.TxBytes) / n
		s.AvgSigBytes = float64(s.SigBytes) / n
		s.AvgFee = float64(s.Fees) / n
		s.LedgerPerTx = float64(s.LedgerBytes) / n
	}

	// 节点资源。
	verify := map[string]*VerifyTotal{}
	protocols := map[string]uint64{}
	var cpuMsTotal float64
	var syncWrites, syncMs uint64
	for n := range r.clients {
		b, a := &before[n], &after[n]
		rec := NodeRecord{
			Node: n, URL: cfg.RPC[n],
			WindowMs:    a.UptimeMs - b.UptimeMs,
			CPUMs:       (a.CPUUserMs + a.CPUSysMs) - (b.CPUUserMs + b.CPUSysMs),
			DiskGrowth:  int64(a.DiskBytes) - int64(b.DiskBytes),
			P2PIn:       a.P2PInBytes - b.P2PInBytes,
			P2POut:      a.P2POutBytes - b.P2POutBytes,
			MaxMempool:  r.maxMempool[n],
			FinalHeight: r.nodeHeight[n],
			SyncWrites:  a.SyncWrites - b.SyncWrites,
			SyncMs:      a.SyncMs - b.SyncMs,
			SyncMaxMs:   a.SyncMaxMs,
			DBStalls:    a.DBStalls - b.DBStalls,
			DBStallMs:   a.DBStallMs - b.DBStallMs,
		}
		if rec.WindowMs > 0 {
			rec.CPUCores = float64(rec.CPUMs) / float64(rec.WindowMs)
		}
		earlier := map[string]rpc.SigVerify{}
		for _, v := range b.SigVerify {
			earlier[v.Alg] = v
		}
		for _, v := range a.SigVerify {
			d := VerifyTotal{Alg: v.Alg, Count: v.Count - earlier[v.Alg].Count, TotalMs: float64(v.TotalUs-earlier[v.Alg].TotalUs) / 1000}
			rec.Verify = append(rec.Verify, d)
			if verify[v.Alg] == nil {
				verify[v.Alg] = &VerifyTotal{Alg: v.Alg}
			}
			verify[v.Alg].Count += d.Count
			verify[v.Alg].TotalMs += d.TotalMs
		}
		earlierOut := map[string]uint64{}
		for _, p := range b.Protocols {
			earlierOut[p.Protocol] = p.Out
		}
		for _, p := range a.Protocols {
			protocols[p.Protocol] += p.Out - earlierOut[p.Protocol]
		}
		res.Nodes = append(res.Nodes, rec)

		nodes := float64(len(r.clients))
		s.CPUCoresMean += rec.CPUCores / nodes
		s.DiskGrowthMean += float64(rec.DiskGrowth) / nodes
		s.P2POutBytes += rec.P2POut
		s.P2POutMbpsMean += float64(rec.P2POut) * 8 / 1e6 / window / nodes
		s.MaxMempoolTxs = max(s.MaxMempoolTxs, rec.MaxMempool)
		syncWrites += rec.SyncWrites
		syncMs += rec.SyncMs
		s.SyncMsMax = max(s.SyncMsMax, rec.SyncMaxMs)
		s.DBStalls += rec.DBStalls
		cpuMsTotal += float64(rec.CPUMs)
	}
	// 交易只用 ML-DSA-44 和 SLH-DSA；ML-DSA-65 是共识消息的验签，不算在交易头上。
	var txVerifyMs float64
	for _, alg := range []crypto.AlgID{crypto.AlgMLDSA44, crypto.AlgSLHDSA128s, crypto.AlgMLDSA65} {
		if v := verify[alg.String()]; v != nil {
			s.Verify = append(s.Verify, *v)
			if alg != crypto.AlgMLDSA65 {
				txVerifyMs += v.TotalMs
			}
		}
	}
	names := make([]string, 0, len(protocols))
	for name := range protocols {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		s.Protocols = append(s.Protocols, ProtocolTotal{Protocol: name, OutBytes: protocols[name]})
	}
	// 资源是按时间取的（窗口两端相减），折算到每笔交易时除以"吞吐 × 窗口长度"，
	// 不除以窗口内确认的笔数：后者随窗口里落进几个区块有一个区块的出入。
	if n := s.ConfirmedTPS * window; n > 0 {
		s.CPUMsPerTx = cpuMsTotal / n
		s.P2POutPerTx = float64(s.P2POutBytes) / n
		s.TxVerifyMsPerTx = txVerifyMs / n
	}
	if cpuMsTotal > 0 {
		s.TxVerifyCPUShare = txVerifyMs / cpuMsTotal
	}
	if syncWrites > 0 {
		s.SyncMsMean = float64(syncMs) / float64(syncWrites)
	}
	return res
}

// Save 把结果写进目录 dir：汇总和三份原始数据。
func (res *Result) Save(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// summary.json 最后写，而且是先写临时文件再改名：别的脚本看到它，就可以认为
	// 这次运行的几个文件都已写全。重写一个已有的目录时先把旧的拿掉，
	// 免得中途失败后留下旧的汇总配着新的明细。
	summaryPath := filepath.Join(dir, SummaryFile)
	if err := os.Remove(summaryPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	data, err := json.MarshalIndent(&res.Summary, "", "  ")
	if err != nil {
		return err
	}

	f1 := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	b := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	rows := [][]string{{"seq", "lane", "step", "dual", "long", "bytes", "fee", "node", "phase",
		"submit_ms", "ack_ms", "error", "height", "confirm_ms", "confirm_first_ms", "confirm_all_ms"}}
	for _, t := range res.Txs {
		rows = append(rows, []string{
			strconv.Itoa(t.Seq), strconv.Itoa(int(t.Lane)), StepName(t.Step), b(t.Dual), b(t.Long),
			strconv.Itoa(t.Bytes), strconv.FormatUint(t.Fee, 10), strconv.Itoa(t.Node), t.Phase,
			f1(t.SubmitMs), f1(t.AckMs), t.Error, strconv.FormatUint(t.Height, 10),
			f1(t.ConfirmMs), f1(t.FirstMs), f1(t.AllMs),
		})
	}
	if err := writeCSV(filepath.Join(dir, TxCSV), rows); err != nil {
		return err
	}

	head := []string{"height", "header_time_ms", "round", "proposer", "txs", "workload_txs", "tx_bytes",
		"block_bytes", "last_commit_bytes", "seen_first_ms", "seen_all_ms", "in_window"}
	for n := range res.Nodes {
		head = append(head, fmt.Sprintf("seen_node%d_ms", n))
	}
	rows = [][]string{head}
	for _, k := range res.Blocks {
		row := []string{
			strconv.FormatUint(k.Height, 10), strconv.FormatInt(k.HeaderMs, 10), strconv.Itoa(int(k.Round)), k.Proposer,
			strconv.Itoa(k.Txs), strconv.Itoa(k.WorkloadTxs), strconv.FormatUint(k.TxBytes, 10),
			strconv.Itoa(k.BlockBytes), strconv.Itoa(k.CommitBytes), f1(k.FirstMs), f1(k.AllMs), b(k.InWindow),
		}
		for _, v := range k.SeenMs {
			row = append(row, f1(v))
		}
		rows = append(rows, row)
	}
	if err := writeCSV(filepath.Join(dir, BlocksCSV), rows); err != nil {
		return err
	}

	head = []string{"node", "url", "window_ms", "cpu_ms", "cpu_cores", "disk_growth_bytes",
		"p2p_in_bytes", "p2p_out_bytes", "max_mempool_txs", "final_height",
		"sync_writes", "sync_ms", "sync_max_ms_since_start", "db_stalls", "db_stall_ms"}
	algs := []string{}
	if len(res.Nodes) > 0 {
		for _, v := range res.Nodes[0].Verify {
			algs = append(algs, v.Alg)
			head = append(head, "verify_"+v.Alg+"_count", "verify_"+v.Alg+"_ms")
		}
	}
	rows = [][]string{head}
	for _, n := range res.Nodes {
		row := []string{
			strconv.Itoa(n.Node), n.URL, strconv.FormatUint(n.WindowMs, 10), strconv.FormatUint(n.CPUMs, 10),
			strconv.FormatFloat(n.CPUCores, 'f', 3, 64), strconv.FormatInt(n.DiskGrowth, 10),
			strconv.FormatUint(n.P2PIn, 10), strconv.FormatUint(n.P2POut, 10),
			strconv.Itoa(n.MaxMempool), strconv.FormatUint(n.FinalHeight, 10),
			strconv.FormatUint(n.SyncWrites, 10), strconv.FormatUint(n.SyncMs, 10), strconv.FormatUint(n.SyncMaxMs, 10),
			strconv.FormatUint(n.DBStalls, 10), strconv.FormatUint(n.DBStallMs, 10),
		}
		for i := range algs {
			row = append(row, strconv.FormatUint(n.Verify[i].Count, 10), f1(n.Verify[i].TotalMs))
		}
		rows = append(rows, row)
	}
	if err := writeCSV(filepath.Join(dir, NodesCSV), rows); err != nil {
		return err
	}
	tmp := summaryPath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, summaryPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func writeCSV(path string, rows [][]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.WriteAll(rows); err != nil {
		return err
	}
	return f.Close()
}
