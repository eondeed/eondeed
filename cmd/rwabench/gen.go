package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"sync"
	"time"

	"eondeed/internal/bench"
	"eondeed/internal/types"
)

func runGen(args []string) error {
	spec := bench.DefaultSpec()
	fs := flag.NewFlagSet("gen", flag.ExitOnError)
	out := fs.String("out", "", "输出目录（必填，必须不存在或为空）")
	fs.StringVar(&spec.ChainID, "chain-id", spec.ChainID, "链 ID，必须与实验链一致")
	fs.Uint64Var(&spec.DualSigMinDays, "dual-sig-min-days", spec.DualSigMinDays, "实验链的签名策略：0 从不双签（A 组），1 总是双签（B 组），3650 按存证期限分级（C 组）")
	fs.Uint64Var(&spec.BaseFee, "base-fee", spec.BaseFee, "实验链的手续费固定部分")
	fs.IntVar(&spec.Lanes, "lanes", spec.Lanes, "互不依赖的序列条数，每条两个账户。它也是同时在途的交易笔数的上限")
	fs.IntVar(&spec.Txs, "txs", spec.Txs, "交易总笔数，向上取整到序列条数的倍数")
	fs.Float64Var(&spec.LongShare, "long-share", spec.LongShare, "长期仓单的占比，0 到 1")
	long := fs.Uint("long-days", uint(spec.LongDays), "长期仓单的存证天数")
	short := fs.Uint("short-days", uint(spec.ShortDays), "短期仓单的存证天数")
	fs.Uint64Var(&spec.Seed, "seed", spec.Seed, "随机种子。账户密钥、长期仓单落在哪些序列上都由它决定")
	balance := fs.String("balance", types.FormatAmount(spec.Balance), "每个账户的创世余额")
	workers := fs.Int("workers", 0, "签名线程数，0 表示用全部 CPU 核")
	noCheck := fs.Bool("no-check", false, "跳过生成后的重放检查")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, `用法: rwabench gen --out <目录> [参数]

生成一份预签名的仓单负载。每条序列有两个账户，反复走"签发、转移、核销"。
输出三个文件：
  accounts.json   负载用到的账户，交给 rwad init 或 rwad testnet 的 --alloc-file
  txs.bin         全部已签名的交易，按发送顺序排列
  manifest.json   参数、合计、文件哈希和生成环境

参数相同，输出逐字节相同。

`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return errors.New("--out 必填")
	}
	if entries, err := os.ReadDir(*out); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s 不是空目录，不会覆盖", *out)
	}
	spec.LongDays, spec.ShortDays = uint32(*long), uint32(*short)
	var err error
	if spec.Balance, err = types.ParseAmount(*balance); err != nil {
		return fmt.Errorf("--balance: %w", err)
	}

	start := time.Now()
	var mu sync.Mutex
	last := time.Now()
	progress := func(stage string, done, total int) {
		mu.Lock()
		defer mu.Unlock()
		if done != total && time.Since(last) < 5*time.Second {
			return
		}
		last = time.Now()
		name := map[string]string{"keys": "导出账户密钥", "sign": "签名"}[stage]
		fmt.Fprintf(os.Stderr, "  %s %d/%d（已用 %.0f 秒）\n", name, done, total, time.Since(start).Seconds())
	}
	w, err := bench.Generate(spec, *workers, progress)
	if err != nil {
		return err
	}
	if !*noCheck {
		t := time.Now()
		if err := w.Check(); err != nil {
			return fmt.Errorf("负载没有通过重放检查，没有写出文件: %w", err)
		}
		fmt.Fprintf(os.Stderr, "  重放检查通过：全部交易在一条内存链上按顺序执行成功（%.1f 秒）\n", time.Since(t).Seconds())
	}
	if err := w.Save(*out); err != nil {
		return err
	}

	m := &w.Manifest
	fmt.Printf("负载目录    %s\n", *out)
	fmt.Printf("链 ID       %s，dual_sig_min_days = %d\n", m.Spec.ChainID, m.Spec.DualSigMinDays)
	fmt.Printf("序列        %d 条，账户 %d 个\n", m.Spec.Lanes, m.Accounts)
	fmt.Printf("交易        %d 笔，其中操作长期仓单的 %d 笔（%.1f%%）\n", m.Txs, m.LongTxs, 100*float64(m.LongTxs)/float64(m.Txs))
	row := func(name string, t bench.TierTotals) {
		if t.Txs == 0 {
			fmt.Printf("  %s      0 笔\n", name)
			return
		}
		fmt.Printf("  %s      %d 笔，平均 %.0f 字节，其中签名 %d 字节；钱包签一笔平均 %.1f 毫秒\n",
			name, t.Txs, float64(t.Bytes)/float64(t.Txs), t.SigBytes/uint64(t.Txs), t.SignMeanMs)
	}
	row("单签", m.Single)
	row("双签", m.Dual)
	total := m.Single.SigBytes + m.Dual.SigBytes
	fmt.Printf("平均签名    %.1f 字节每笔\n", float64(total)/float64(m.Txs))
	fmt.Printf("用时        导出密钥 %.1f 秒，签名 %.1f 秒（%d 个线程）\n", m.KeygenSeconds, m.SigningSeconds, m.Workers)
	return nil
}
