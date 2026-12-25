package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"eondeed/internal/bench"
)

type labelFlag map[string]string

func (l labelFlag) String() string { return fmt.Sprint(map[string]string(l)) }
func (l labelFlag) Set(v string) error {
	for _, kv := range strings.Split(v, ",") {
		k, val, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok || k == "" {
			return fmt.Errorf("标签 %q 应写成 名字=值", kv)
		}
		l[k] = val
	}
	return nil
}

func runRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	dir := fs.String("workload", "", "负载目录（必填），由 rwabench gen 生成")
	rpcs := fs.String("rpc", "http://127.0.0.1:8545", "各节点的 JSON-RPC 地址，逗号分隔。交易按序列轮流提交给各节点")
	rate := fs.Float64("rate", 50, "每秒发送的笔数，等间隔。0 表示不限速：有空闲的序列就发，用来测饱和吞吐")
	warmup := fs.Duration("warmup", 10*time.Second, "预热时长。这段时间发出的交易和出的块不计入结果")
	duration := fs.Duration("duration", 60*time.Second, "测量窗口的长度")
	drain := fs.Duration("drain", 30*time.Second, "停止发送后最多再等多久。到时仍未确认的交易记为超时")
	poll := fs.Duration("poll", 50*time.Millisecond, "查询各节点链头的间隔，也是确认时间的分辨率")
	workers := fs.Int("workers", 64, "同时进行的提交请求数的上限")
	out := fs.String("out", "", "结果目录（必填，必须不存在或为空）")
	labels := labelFlag{}
	fs.Var(labels, "label", "写进结果的标签，格式为 名字=值，可用逗号分隔或重复给出。例如 group=C,share=25,round=1")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, `用法: rwabench run --workload <目录> --out <目录> [参数]

把负载发给节点并采集指标。链必须刚从创世启动，创世分配里要有负载的账户
（rwad init 或 rwad testnet 的 --alloc-file），签名策略要与负载一致。

同一条序列的下一笔交易要等上一笔在所有节点上确认之后才发。到达率低于链的
处理能力时，发送时刻不受确认的影响；高于时，发送会被确认速度拖住，结果里
的 starved_sends 不为 0。

输出四个文件：
  summary.json   汇总：吞吐、确认时间、字节、区块、节点资源
  tx.csv         每笔交易的提交和确认时刻
  blocks.csv     每个区块的长度和各节点确认它的时刻
  nodes.csv      每个节点在测量窗口内的 CPU、磁盘、流量和验签

`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *out == "" {
		return errors.New("--workload 和 --out 必填")
	}
	if entries, err := os.ReadDir(*out); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s 不是空目录，不会覆盖", *out)
	}
	cfg := bench.RunConfig{
		Rate: *rate, Warmup: *warmup, Duration: *duration, Drain: *drain, Poll: *poll, Workers: *workers,
		Labels: labels,
		Logf:   func(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) },
	}
	for _, u := range strings.Split(*rpcs, ",") {
		if u = strings.TrimSpace(u); u != "" {
			cfg.RPC = append(cfg.RPC, u)
		}
	}

	w, err := bench.Load(*dir)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := bench.Run(ctx, w, cfg)
	if err != nil {
		return err
	}
	if err := res.Save(*out); err != nil {
		return err
	}

	s := &res.Summary
	rateText := "不限速"
	if s.RateTarget > 0 {
		rateText = fmt.Sprintf("%.0f 笔每秒", s.RateTarget)
	}
	fmt.Printf("结果目录    %s\n", *out)
	fmt.Printf("链          %s，dual_sig_min_days = %d，%d 个节点\n", s.ChainID, s.DualSigMinDays, s.Nodes)
	fmt.Printf("发送        目标 %s，窗口 %.0f 秒内发出 %d 笔（%.1f 笔每秒）\n", rateText, s.DurationS, s.Sent, s.SentTPS)
	fmt.Printf("            被拒绝 %d 笔，超时 %d 笔，因没有空闲序列而推迟 %d 次\n", s.Rejected, s.TimedOut, s.StarvedSends)
	fmt.Printf("吞吐        窗口内确认 %d 笔，%.1f 笔每秒（单签 %d，双签 %d）\n", s.ConfirmedInWindow, s.ConfirmedTPS, s.ConfirmedSingle, s.ConfirmedDual)
	lat := func(name string, l bench.Latency) {
		if l.N > 0 {
			fmt.Printf("  %s P50 %.0f 毫秒，P95 %.0f 毫秒，最大 %.0f 毫秒（%d 笔）\n", name, l.P50, l.P95, l.Max, l.N)
		}
	}
	fmt.Println("确认时间")
	lat("全部", s.Latency)
	lat("单签", s.LatencySingle)
	lat("双签", s.LatencyDual)
	fmt.Printf("字节        平均每笔 %.0f，其中签名 %.0f\n", s.AvgTxBytes, s.AvgSigBytes)
	fmt.Printf("区块        %d 个（空块 %d，换过轮的 %d），平均 %.0f 笔、%.0f 字节，装满程度 %.0f%%，证书占 %.2f%%\n",
		s.Blocks, s.EmptyBlocks, s.LaterRoundBlock, s.AvgBlockTxs, s.AvgBlockBytes, 100*s.AvgFill, 100*s.CommitShare)
	fmt.Printf("节点        平均占用 %.2f 个核，节点间发出 %.2f Mbit/s；每笔交易 %.0f 字节流量、%.2f 毫秒验签\n",
		s.CPUCoresMean, s.P2POutMbpsMean, s.P2POutPerTx, s.TxVerifyMsPerTx)
	if s.LostReplies > 0 {
		fmt.Printf("注意        有 %d 次提交没有得到节点的答复，其中窗口内发出、到结束也没有在区块里出现的 %d 笔（结果未知）。\n"+
			"            发送端和节点之间的连接出过问题，这次的结果要慎用\n", s.LostReplies, s.Unknown)
	}
	if s.DeadLanes > 0 {
		fmt.Printf("注意        有 %d 条序列中途停下了（交易被拒绝，或者提交没有得到答复、到结束也没有确认），发送量因此偏低\n", s.DeadLanes)
	}
	if s.WorkloadExhausted {
		fmt.Println("注意        负载在窗口结束前就发完了，吞吐和发送速率偏低。生成负载时把 --txs 调大")
	}
	return nil
}
