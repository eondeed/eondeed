package bench

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

// RunConfig 是一次压测的参数。
type RunConfig struct {
	// RPC 是各节点的 JSON-RPC 地址。序列 i 的交易固定提交给第 i mod n 个节点。
	RPC []string
	// Rate 是每秒发送的笔数，发送时刻等间隔。为 0 时不限速：有空闲的序列就发，
	// 用来测饱和吞吐。
	Rate float64
	// Warmup 期间照常发送，但这段时间发出的交易和出的块不计入结果。
	Warmup time.Duration
	// Duration 是测量窗口的长度。
	Duration time.Duration
	// Drain 是停止发送后最多再等多久。到时仍未确认的交易记为超时。
	Drain time.Duration
	// Poll 是查询各节点链头的间隔，也是确认时间的分辨率。
	Poll time.Duration
	// Workers 是同时进行的提交请求数的上限。
	Workers int
	// DistinctNodes 表示调用者保证 RPC 里的各个地址是不同的节点。没有接入网络的
	// 节点不报告节点 ID，列了几个地址时默认拒绝运行；测试里用互不相连的单节点
	// 搭场景时设它。
	DistinctNodes bool
	// Labels 原样写进结果，用来标明组别、占比、轮次和网络条件。
	Labels map[string]string
	// Logf 可为 nil。
	Logf func(format string, args ...any)
}

func (c *RunConfig) normalize() error {
	if len(c.RPC) == 0 {
		return errors.New("至少要有一个节点的 RPC 地址")
	}
	if c.Rate < 0 {
		return errors.New("到达率不能为负")
	}
	if c.Duration <= 0 {
		return errors.New("测量窗口的长度必须为正")
	}
	if c.Warmup < 0 || c.Drain < 0 {
		return errors.New("预热和等待时间不能为负")
	}
	if c.Poll <= 0 {
		c.Poll = 50 * time.Millisecond
	}
	if c.Workers <= 0 {
		c.Workers = 64
	}
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
	return nil
}

// txState 是一笔交易在本次运行里的经过。时间都是相对运行开始的偏移。
type txState struct {
	node   int
	sent   bool
	submit time.Duration // 发出提交请求之前的时刻
	ack    time.Duration // 节点应答的时刻
	acked  bool
	err    string
	// lost 表示提交请求没有得到答复：不知道节点收到了没有。
	lost   bool
	height uint64 // 所在区块的高度，0 表示还没确认
	// doneAll 表示所在区块已在所有节点上确认。
	doneAll bool
}

// blockState 是运行期间出的一个区块。
type blockState struct {
	info rpc.Block
	// seen[n] 是第一次看到节点 n 的链头达到这个高度的时刻，-1 表示还没看到。
	seen []time.Duration
	txs  []int // 区块里属于负载的交易
}

type runner struct {
	w       *Workload
	cfg     RunConfig
	clients []*rpc.Client
	start   time.Time
	ids     map[codec.Hash]int
	fees    []uint64

	mu          sync.Mutex
	tx          []txState
	laneNext    []int
	ready       chan int
	outstanding int // 已被节点接受（或者可能已被接受）、还没在所有节点上确认的笔数
	deadLanes   int
	lostReplies int // 没有得到答复的提交次数
	lostOpen    int // 其中那一笔到现在还没有在所有节点上确认的：它所在的序列在等

	blocks     map[uint64]*blockState
	base       uint64 // 运行开始时各节点链头的最小值
	fetched    uint64
	doneUpTo   uint64
	nodeHeight []uint64
	maxMempool []int
	measuring  bool
	fatal      error
}

func (r *runner) now() time.Duration { return time.Since(r.start) }

// Run 把负载发给节点并采集指标。链必须刚从创世启动、还没执行过这份负载。
func Run(ctx context.Context, w *Workload, cfg RunConfig) (*Result, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	spec := &w.Manifest.Spec
	r := &runner{
		w: w, cfg: cfg,
		ids:        make(map[codec.Hash]int, len(w.Entries)),
		fees:       make([]uint64, len(w.Entries)),
		tx:         make([]txState, len(w.Entries)),
		laneNext:   make([]int, spec.Lanes),
		ready:      make(chan int, spec.Lanes),
		blocks:     map[uint64]*blockState{},
		nodeHeight: make([]uint64, len(cfg.RPC)),
		maxMempool: make([]int, len(cfg.RPC)),
	}
	for _, url := range cfg.RPC {
		r.clients = append(r.clients, rpc.NewClient(url))
	}
	// laneSenders[l] 是序列 l 第一笔交易的发送账户。序列 l 的第 k 笔是负载的第 l+k*Lanes 笔。
	var laneSenders []types.Address
	for g := range w.Entries {
		tx, err := types.DecodeTx(w.Entries[g].Raw)
		if err != nil {
			return nil, fmt.Errorf("负载的第 %d 笔无法解码: %w", g, err)
		}
		r.ids[tx.ID()] = g
		r.fees[g] = tx.Body.Fee
		r.tx[g].node = int(w.Entries[g].Lane) % len(cfg.RPC)
		if g < spec.Lanes {
			laneSenders = append(laneSenders, tx.Body.Sender)
		}
	}

	params, validators, err := r.preflight(laneSenders)
	if err != nil {
		return nil, err
	}
	if cfg.Rate > 0 {
		if need := int(cfg.Rate * (cfg.Warmup + cfg.Duration).Seconds()); need > len(w.Entries) {
			cfg.Logf("注意：按 %.0f 笔每秒发 %.0f 秒需要 %d 笔，负载只有 %d 笔，会提前发完",
				cfg.Rate, (cfg.Warmup + cfg.Duration).Seconds(), need, len(w.Entries))
		}
	}
	for lane := 0; lane < spec.Lanes; lane++ {
		r.ready <- lane
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.start = time.Now()
	startedAt := r.start.UTC()
	measureFrom, measureTo := cfg.Warmup, cfg.Warmup+cfg.Duration

	// 观察：每个节点一个轮询线程，一个线程汇总。
	obsCh := make(chan observation, 256)
	var pollers sync.WaitGroup
	for n := range r.clients {
		pollers.Add(1)
		go func() {
			defer pollers.Done()
			r.poll(ctx, n, obsCh)
		}()
	}
	collectorDone := make(chan struct{})
	go func() {
		defer close(collectorDone)
		for o := range obsCh {
			r.observe(o)
		}
	}()

	// 资源用量：测量窗口的两端各取一次。
	var before, after []rpc.NodeMetrics
	var metricsErr error
	metricsDone := make(chan struct{})
	go func() {
		defer close(metricsDone)
		if !sleepUntil(ctx, r.start.Add(measureFrom)) {
			return
		}
		r.mu.Lock()
		r.measuring = true
		r.mu.Unlock()
		if before, metricsErr = r.metrics(); metricsErr != nil {
			return
		}
		if !sleepUntil(ctx, r.start.Add(measureTo)) {
			return
		}
		after, metricsErr = r.metrics()
		r.mu.Lock()
		r.measuring = false
		r.mu.Unlock()
	}()

	// 发送。
	jobs := make(chan int, cfg.Workers)
	var workers sync.WaitGroup
	for i := 0; i < cfg.Workers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for g := range jobs {
				r.submit(g)
			}
		}()
	}
	starved, exhausted := r.dispatch(ctx, jobs, measureFrom, measureTo)
	close(jobs)
	workers.Wait()
	<-metricsDone

	// 等在途的交易确认。
	deadline := time.Now().Add(cfg.Drain)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		r.mu.Lock()
		left, fatal := r.outstanding, r.fatal
		r.mu.Unlock()
		if left == 0 || fatal != nil {
			break
		}
		time.Sleep(cfg.Poll)
	}
	cancel()
	pollers.Wait()
	close(obsCh)
	<-collectorDone

	if r.fatal != nil {
		return nil, r.fatal
	}
	if err := r.sameChain(); err != nil {
		return nil, err
	}
	if err := r.submittedFirst(); err != nil {
		return nil, err
	}
	if metricsErr != nil {
		return nil, fmt.Errorf("取节点指标失败: %w", metricsErr)
	}
	if before == nil || after == nil {
		return nil, errors.New("运行被中断，没有取到测量窗口两端的节点指标")
	}
	res := r.result(params, validators, before, after, measureFrom, measureTo)
	res.Summary.StartedAt = startedAt.Format(time.RFC3339)
	res.Summary.StarvedSends = starved
	res.Summary.WorkloadExhausted = exhausted
	return res, nil
}

// sameChain 在运行结束后确认各节点记下的是同一条链。
//
// 运行期间“某个区块在节点 n 上确认”是按节点 n 的链头高度判断的，区块内容
// 只从最先到达那个高度的节点取了一次。这样判断的前提是各节点同一高度上
// 是同一个区块。这里核对这个前提：取每个节点最后观察到的那个高度的区块，
// 它的 ID 要与运行中记下的相同。区块头含上一块的 ID，记下的区块在取回时
// 又逐块核对过前后相接，所以最后一块相同，之前的每一块就都相同。
func (r *runner) sameChain() error {
	for n := range r.clients {
		h := r.nodeHeight[n]
		if h <= r.base {
			continue
		}
		b, err := r.fetch(n, h)
		if err != nil {
			return fmt.Errorf("运行结束后取不到节点 %d 高度 %d 的区块: %w", n, h, err)
		}
		if want := r.blocks[h].info.ID; b.ID != want {
			return fmt.Errorf("节点 %d 在高度 %d 的区块是 %s，运行中记下的是 %s：各节点不在同一条链上，这次运行作废",
				n, h, b.ID.Short(), want.Short())
		}
	}
	return nil
}

// submittedFirst 在运行结束后确认：每一笔确认了的交易，都是本次运行先提交、
// 后在区块里看到的。
//
// 确认时间从发出提交请求之前算到看到交易所在的区块。交易如果在本次运行提交它
// 之前就已经进了区块——别的程序也在提交这份负载，或者链上留着上一次运行没有
// 清掉的交易——这样算出来的确认时间是负的，吞吐里也混进了不是本次运行发出的
// 交易。预检只看得到开始之前的账户状态，这里看的是运行当中实际发生的事。
//
// 只比较本机记下的两个时刻，不看节点对提交的答复：提交的答复丢了以后，同一笔
// 交易再交一次，节点答“已确认”是正常的，不能凭它作废。
//
// 负载里的一笔在区块里看到了，本次运行却根本没有提交过它，也是一样：窗口结束时还
// 没轮到的交易，被别的程序提交了。它不在逐笔的结果里，却算进了区块的笔数和字节数。
func (r *runner) submittedFirst() error {
	const why = "有别的程序在提交同一份负载，或者链上留着上一次运行的交易，这次运行作废"
	for g := range r.tx {
		st := &r.tx[g]
		if st.height == 0 {
			continue
		}
		if !st.sent {
			return fmt.Errorf("负载的第 %d 笔（序列 %d，账户 %s）在高度 %d 的区块里，本次运行却没有提交过它。%s",
				g, r.w.Entries[g].Lane, r.senderOf(g), st.height, why)
		}
		first := time.Duration(-1)
		for _, t := range r.blocks[st.height].seen {
			if t >= 0 && (first < 0 || t < first) {
				first = t
			}
		}
		if first < 0 || first >= st.submit {
			continue
		}
		return fmt.Errorf("负载的第 %d 笔（序列 %d，账户 %s）确认早于提交：本次运行在 %.1f 毫秒时才提交它，它所在的高度 %d 的区块在 %.1f 毫秒时就已经看到了。%s",
			g, r.w.Entries[g].Lane, r.senderOf(g), ms(st.submit), st.height, ms(first), why)
	}
	return nil
}

// senderOf 返回负载第 g 笔的账户，写在报错里。
func (r *runner) senderOf(g int) string {
	tx, err := types.DecodeTx(r.w.Entries[g].Raw)
	if err != nil {
		return "未知"
	}
	return tx.Body.Sender.String()
}

// preflight 确认各节点跑的是负载对应的那条链、是同一条链上的不同节点，
// 而且链还没执行过这份负载。laneSenders 是各条序列第一笔交易的发送账户。
func (r *runner) preflight(laneSenders []types.Address) (types.Params, int, error) {
	spec := &r.w.Manifest.Spec
	// 同一个节点列了两次的话，它的资源用量会算两遍，“全部节点确认”也少了一个节点。
	urls, nodeIDs := map[string]int{}, map[string]int{}
	for n, url := range r.cfg.RPC {
		key := strings.TrimRight(url, "/")
		if m, dup := urls[key]; dup {
			return types.Params{}, 0, fmt.Errorf("节点 %d 和节点 %d 的地址相同（%s）", m, n, url)
		}
		urls[key] = n
	}
	for n, url := range r.cfg.RPC {
		var ni rpc.NetInfo
		if err := r.clients[n].Call(rpc.MethodNetInfo, nil, &ni); err != nil || ni.NodeID == "" {
			// 没有接入网络的单节点不报告节点 ID。只测它一个时无所谓。列了几个地址时，
			// 没有节点 ID 就无法确认它们不是同一个节点换了个写法（多一段路径、
			// 换一个主机名），地址的字面比较防不住这个。
			if len(r.cfg.RPC) > 1 && !r.cfg.DistinctNodes {
				return types.Params{}, 0, fmt.Errorf("节点 %d（%s）没有报告节点 ID，无法确认它和别的地址不是同一个节点。测多个节点时，每个节点都要接入网络", n, url)
			}
			continue
		}
		if m, dup := nodeIDs[ni.NodeID]; dup {
			return types.Params{}, 0, fmt.Errorf("节点 %d 和节点 %d 是同一个节点（节点 ID %s）", m, n, ni.NodeID)
		}
		nodeIDs[ni.NodeID] = n
	}
	var cp rpc.ChainParams
	if err := r.clients[0].Call(rpc.MethodParams, nil, &cp); err != nil {
		return types.Params{}, 0, err
	}
	if cp.Params.DualSigMinDays != spec.DualSigMinDays || cp.Params.BaseFee != spec.BaseFee {
		return types.Params{}, 0, fmt.Errorf("链的参数（dual_sig_min_days=%d，base_fee=%d）与负载（%d，%d）不一致",
			cp.Params.DualSigMinDays, cp.Params.BaseFee, spec.DualSigMinDays, spec.BaseFee)
	}
	r.base = ^uint64(0)
	var genesis codec.Hash
	for n, c := range r.clients {
		var st rpc.Status
		if err := c.Call(rpc.MethodStatus, nil, &st); err != nil {
			return types.Params{}, 0, err
		}
		if st.ChainID != spec.ChainID {
			return types.Params{}, 0, fmt.Errorf("节点 %d 的链 ID 是 %s，负载是给 %s 生成的", n, st.ChainID, spec.ChainID)
		}
		// 链 ID 只是个名字。创世哈希相同才是同一条链。
		if n == 0 {
			genesis = st.GenesisHash
		} else if st.GenesisHash != genesis {
			return types.Params{}, 0, fmt.Errorf("节点 %d 的创世哈希与节点 0 不同：它们的链 ID 相同，却不是同一条链", n)
		}
		r.base = min(r.base, st.Height)
	}
	for n := range r.nodeHeight {
		r.nodeHeight[n] = r.base
	}
	r.fetched, r.doneUpTo = r.base, r.base

	if err := r.checkLanes(laneSenders); err != nil {
		return types.Params{}, 0, err
	}
	return cp.Params, len(cp.Validators), nil
}

// checkLanes 确认每条序列都还没有用过：它第一笔交易的发送账户在创世分配里，
// 序号是 0，交易池里也没有它的交易在等。
//
// 每条序列都要看。只看第一条的话，别的序列上留着以前提交的交易也会放行：那些
// 交易要么早已确认，本次运行再提交时等不到它出现在新的区块里，记成超时；要么
// 还在交易池里，先于本次运行的提交进了区块，确认时间算出来是负的。
//
// 序列的交易交给哪个节点，就问哪个节点：待处理序号是各节点自己交易池里的数。
// 同时在问的不超过 Workers 个，全部问完才返回，之后才开始计时和发送。
func (r *runner) checkLanes(laneSenders []types.Address) error {
	accounts := make([]rpc.Account, len(laneSenders))
	errs := make([]error, len(laneSenders))
	limit := make(chan struct{}, r.cfg.Workers)
	var wg sync.WaitGroup
	for lane := range laneSenders {
		limit <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-limit }()
			accounts[lane], errs[lane] = r.account(lane%len(r.clients), laneSenders[lane])
		}()
	}
	wg.Wait()

	// 报最靠前的那一条，这样同一种情况每次报的都一样；别的只报条数。
	bad, first := 0, -1
	for lane, acc := range accounts {
		if errs[lane] != nil {
			return fmt.Errorf("查不到序列 %d 的账户 %s: %w", lane, laneSenders[lane], errs[lane])
		}
		if !acc.Registered || acc.Nonce != 0 || acc.PendingNonce != 0 {
			if bad++; first < 0 {
				first = lane
			}
		}
	}
	if first < 0 {
		return nil
	}
	others := ""
	if bad > 1 {
		others = fmt.Sprintf("（另有 %d 条序列也不能用）", bad-1)
	}
	if acc := accounts[first]; acc.Registered {
		return fmt.Errorf("这条链已经用过这份负载：序列 %d 的账户 %s 序号是 %d、待处理序号是 %d，应当都是 0%s。"+
			"它的交易已经执行过，或者还在交易池里等着。每次运行要从创世重新启动",
			first, laneSenders[first], acc.Nonce, acc.PendingNonce, others)
	}
	return fmt.Errorf("负载的账户不在这条链的创世分配里：序列 %d 的账户 %s 没有登记%s。创世时要用负载目录里的 accounts.json",
		first, laneSenders[first], others)
}

// account 向节点 n 查一个账户。节点答“请求过于频繁”时等一会儿再问：预检要把
// 每条序列问一遍，问得密，开着限速的节点可能一时答不过来。
func (r *runner) account(n int, addr types.Address) (rpc.Account, error) {
	var acc rpc.Account
	var err error
	for attempt := 0; attempt < 50; attempt++ {
		err = r.clients[n].Call(rpc.MethodAccount, rpc.AddressParam{Address: addr}, &acc)
		var limited *rpc.Error
		if !errors.As(err, &limited) || limited.Code != rpc.CodeRateLimited {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return acc, err
}

// dispatch 按到达率把交易分给提交线程，直到测量窗口结束或负载发完。
// 返回因为没有空闲序列而推迟的发送次数，以及负载是否提前发完。
func (r *runner) dispatch(ctx context.Context, jobs chan<- int, measureFrom, measureTo time.Duration) (starved int, exhausted bool) {
	lanes := r.w.Manifest.Spec.Lanes
	end := r.start.Add(measureTo)
	finished := 0
	stop := time.NewTimer(time.Until(end))
	defer stop.Stop()
	for sent := 0; ; {
		if r.cfg.Rate > 0 {
			due := r.start.Add(time.Duration(float64(sent) / r.cfg.Rate * float64(time.Second)))
			if !due.Before(end) {
				return starved, r.spent(finished, lanes)
			}
			if !sleepUntil(ctx, due) {
				return starved, false
			}
		}
		var lane int
		select {
		case lane = <-r.ready:
		default:
			// 所有序列都有交易在途。等其中一条确认。
			if r.cfg.Rate > 0 && r.now() >= measureFrom {
				starved++
			}
			select {
			case lane = <-r.ready:
			case <-stop.C:
				return starved, r.spent(finished, lanes)
			case <-ctx.Done():
				return starved, false
			}
		}
		if !time.Now().Before(end) {
			return starved, r.spent(finished, lanes)
		}
		g := lane + r.laneNext[lane]*lanes
		if g >= len(r.w.Entries) {
			if finished++; finished == lanes-r.dead() {
				return starved, true
			}
			continue
		}
		r.laneNext[lane]++
		select {
		case jobs <- g:
			sent++
		case <-ctx.Done():
			return starved, false
		}
	}
}

// spent 在窗口结束时判断负载是不是其实已经发完了：有序列发完了，其余的都停着，
// 不会再发。停着的有两种：交易被节点拒绝的；提交没有得到答复、那一笔到现在也没有
// 确认的。后一种在运行中途不算停下（它可能马上就确认），所以只在窗口结束时看。
func (r *runner) spent(finished, lanes int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return finished > 0 && finished+r.deadLanes+r.lostOpen >= lanes
}

func (r *runner) dead() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.deadLanes
}

func sleepUntil(ctx context.Context, t time.Time) bool {
	d := time.Until(t)
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// submit 提交一笔交易。
//
// 被节点明确拒绝时，它所在的序列不再继续。请求没有得到答复时（连接断了、答复
// 读不出来），不知道节点收到了没有：不算拒绝，当作可能已被接受，等着在区块里
// 看到它。看到了，序列照常继续；到运行结束也没看到，记为结果未知。
func (r *runner) submit(g int) {
	st := &r.tx[g]
	e := &r.w.Entries[g]
	submit := r.now()
	var res rpc.SubmitResult
	err := r.clients[st.node].Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: e.Raw}, &res)
	ack := r.now()

	r.mu.Lock()
	defer r.mu.Unlock()
	st.sent, st.submit, st.ack, st.acked = true, submit, ack, true
	var rejected *rpc.Error
	switch {
	case errors.As(err, &rejected):
		st.err = err.Error()
		r.deadLanes++
		return
	case err != nil:
		st.lost, st.ack = true, -1
		r.lostReplies++
		if r.lostReplies == 1 {
			r.cfg.Logf("节点 %d 的一次提交没有得到答复，交易可能已经到了节点: %v", st.node, err)
		}
	}
	if st.doneAll {
		r.ready <- int(e.Lane)
		return
	}
	r.outstanding++
	if st.lost {
		r.lostOpen++
	}
}

type observation struct {
	node    int
	at      time.Duration
	height  uint64
	blockID codec.Hash // 这个节点链头的区块 ID
	mempool int
}

func (r *runner) poll(ctx context.Context, n int, out chan<- observation) {
	ticker := time.NewTicker(r.cfg.Poll)
	defer ticker.Stop()
	failures := 0
	for {
		var st rpc.Status
		err := r.clients[n].Call(rpc.MethodStatus, nil, &st)
		at := r.now()
		if err != nil {
			if failures++; failures == 20 && ctx.Err() == nil {
				r.cfg.Logf("节点 %d 连续 20 次查询失败: %v", n, err)
			}
		} else {
			failures = 0
			select {
			case out <- observation{node: n, at: at, height: st.Height, blockID: st.BlockID, mempool: st.MempoolTxs}:
			case <-ctx.Done():
				return
			}
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// observe 处理一次链头观察：取回新出的区块，记下各节点确认它的时刻，
// 区块在所有节点上都确认之后，放行里面各笔交易所在的序列。
func (r *runner) observe(o observation) {
	r.mu.Lock()
	if r.measuring && o.mempool > r.maxMempool[o.node] {
		r.maxMempool[o.node] = o.mempool
	}
	fatal := r.fatal
	r.mu.Unlock()
	if fatal != nil || o.height <= r.nodeHeight[o.node] {
		return
	}
	for h := r.fetched + 1; h <= o.height; h++ {
		b, err := r.fetch(o.node, h)
		if err != nil {
			r.mu.Lock()
			r.fatal = fmt.Errorf("取不到高度 %d 的区块: %w", h, err)
			r.mu.Unlock()
			return
		}
		if prev := r.blocks[h-1]; prev != nil && b.Header.PrevHash != prev.info.ID {
			r.mu.Lock()
			r.fatal = fmt.Errorf("节点 %d 高度 %d 的区块接不上已记下的高度 %d 的区块：各节点不在同一条链上，这次运行作废", o.node, h, h-1)
			r.mu.Unlock()
			return
		}
		bs := &blockState{info: *b, seen: make([]time.Duration, len(r.clients))}
		for n := range bs.seen {
			bs.seen[n] = -1
		}
		r.mu.Lock()
		for _, id := range b.TxIDs {
			if g, ok := r.ids[id]; ok {
				r.tx[g].height = h
				bs.txs = append(bs.txs, g)
			}
		}
		r.mu.Unlock()
		r.blocks[h] = bs
		r.fetched = h
	}
	// 这个节点的链头要与记下的同一高度的区块是同一个。不是的话，按高度算出的
	// “在各节点上确认的时刻”就没有意义。
	if want := r.blocks[o.height].info.ID; o.blockID != want {
		r.mu.Lock()
		r.fatal = fmt.Errorf("节点 %d 在高度 %d 的区块是 %s，别的节点是 %s：各节点不在同一条链上，这次运行作废",
			o.node, o.height, o.blockID.Short(), want.Short())
		r.mu.Unlock()
		return
	}
	for h := r.nodeHeight[o.node] + 1; h <= o.height; h++ {
		r.blocks[h].seen[o.node] = o.at
	}
	r.nodeHeight[o.node] = o.height

	lowest := o.height
	for _, h := range r.nodeHeight {
		lowest = min(lowest, h)
	}
	if lowest <= r.doneUpTo {
		return
	}
	r.mu.Lock()
	for h := r.doneUpTo + 1; h <= lowest; h++ {
		for _, g := range r.blocks[h].txs {
			st := &r.tx[g]
			st.doneAll = true
			if st.acked && st.err == "" {
				r.outstanding--
				if st.lost {
					r.lostOpen--
				}
				r.ready <- int(r.w.Entries[g].Lane)
			}
		}
	}
	r.mu.Unlock()
	r.doneUpTo = lowest
}

func (r *runner) fetch(node int, height uint64) (*rpc.Block, error) {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		var b rpc.Block
		if err = r.clients[node].Call(rpc.MethodBlock, rpc.BlockParam{Height: &height}, &b); err == nil {
			return &b, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, err
}

func (r *runner) metrics() ([]rpc.NodeMetrics, error) {
	out := make([]rpc.NodeMetrics, len(r.clients))
	errs := make([]error, len(r.clients))
	var wg sync.WaitGroup
	for n, c := range r.clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[n] = c.Call(rpc.MethodMetrics, nil, &out[n])
		}()
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

// Env 是运行压测工具的环境。
type Env struct {
	GoVersion   string            `json:"go_version"`
	OSArch      string            `json:"os_arch"`
	LogicalCPUs int               `json:"logical_cpus"`
	Modules     map[string]string `json:"modules"`
}

func currentEnv() Env {
	return Env{GoVersion: runtime.Version(), OSArch: runtime.GOOS + "/" + runtime.GOARCH, LogicalCPUs: runtime.NumCPU(), Modules: Modules()}
}
