// rwad 是链的节点程序。
package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/crypto"
	"eondeed/internal/engine"
	"eondeed/internal/rpc"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "init":
		err = runInit(os.Args[2:])
	case "start":
		err = runStart(os.Args[2:])
	case "replay":
		err = runReplay(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `用法: rwad <子命令> [参数]

子命令:
  init      生成创世文件和本节点的共识密钥
  start     启动节点
  replay    把一个数据目录里的区块从创世起重新校验并执行到新目录

用 "rwad <子命令> -h" 查看参数。
`)
}

const (
	genesisFile      = "genesis.json"
	validatorKeyFile = "validator_key.json"
	dataDir          = "data"
)

// validatorKey 是节点本地保存的共识密钥。
type validatorKey struct {
	Algorithm string `json:"algorithm"`
	Seed      string `json:"seed"`
	PublicKey string `json:"public_key"`
}

type allocFlag []string

func (a *allocFlag) String() string     { return strings.Join(*a, ",") }
func (a *allocFlag) Set(v string) error { *a = append(*a, v); return nil }

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	home := fs.String("home", "", "节点目录（必填）")
	chainID := fs.String("chain-id", "rwa-lab-1", "链 ID")
	operator := fs.String("operator", "", "收取出块奖励的账户地址（必填）")
	var allocs allocFlag
	fs.Var(&allocs, "alloc", "创世分配，格式为 地址:金额，可重复。金额可写最小单位或带 rwc 后缀")
	defaults := types.DefaultParams()
	interval := fs.Uint64("block-interval-ms", defaults.BlockIntervalMs, "出块间隔（毫秒）")
	dualDays := fs.Uint64("dual-sig-min-days", defaults.DualSigMinDays, "触发双签的最小存证天数；0 表示从不双签，1 表示总是双签")
	maxBlock := fs.Uint64("max-block-bytes", defaults.MaxBlockBytes, "区块内交易字节数上限")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *home == "" || *operator == "" {
		return errors.New("--home 和 --operator 必填")
	}
	op, err := types.ParseAddress(*operator)
	if err != nil {
		return fmt.Errorf("--operator: %w", err)
	}
	genPath := filepath.Join(*home, genesisFile)
	if _, err := os.Stat(genPath); err == nil {
		return fmt.Errorf("%s 已存在，不会覆盖", genPath)
	}
	if err := os.MkdirAll(*home, 0o755); err != nil {
		return err
	}

	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		return err
	}
	vk := validatorKey{
		Algorithm: crypto.AlgMLDSA65.String(),
		Seed:      hex.EncodeToString(cons.Secret()),
		PublicKey: hex.EncodeToString(cons.Public()),
	}
	vkData, _ := json.MarshalIndent(vk, "", "  ")
	if err := os.WriteFile(filepath.Join(*home, validatorKeyFile), append(vkData, '\n'), 0o600); err != nil {
		return err
	}

	params := defaults
	params.BlockIntervalMs = *interval
	params.DualSigMinDays = *dualDays
	params.MaxBlockBytes = *maxBlock
	gen := &types.Genesis{
		ChainID:    *chainID,
		TimeMs:     time.Now().UnixMilli(),
		Params:     params,
		Alloc:      []types.GenesisAccount{},
		Validators: []types.Validator{{Operator: op, ConsensusPub: cons.Public(), Power: 1}},
	}
	for _, a := range allocs {
		addrStr, amountStr, ok := strings.Cut(a, ":")
		if !ok {
			return fmt.Errorf("--alloc %q 格式应为 地址:金额", a)
		}
		addr, err := types.ParseAddress(addrStr)
		if err != nil {
			return fmt.Errorf("--alloc %q: %w", a, err)
		}
		amount, err := types.ParseAmount(amountStr)
		if err != nil {
			return fmt.Errorf("--alloc %q: %w", a, err)
		}
		gen.Alloc = append(gen.Alloc, types.GenesisAccount{Address: addr, Balance: amount})
	}
	if err := gen.Validate(); err != nil {
		return fmt.Errorf("创世配置无效: %w", err)
	}
	if err := gen.Save(genPath); err != nil {
		return err
	}
	fmt.Printf("节点目录    %s\n", *home)
	fmt.Printf("链 ID       %s\n", gen.ChainID)
	fmt.Printf("创世哈希    %s\n", gen.Hash())
	fmt.Printf("创世分配    %d 个账户\n", len(gen.Alloc))
	fmt.Printf("出块账户    %s\n", op)
	return nil
}

func loadValidatorKey(home string) (*crypto.Signer, error) {
	data, err := os.ReadFile(filepath.Join(home, validatorKeyFile))
	if err != nil {
		return nil, err
	}
	var vk validatorKey
	if err := json.Unmarshal(data, &vk); err != nil {
		return nil, fmt.Errorf("%s 格式错误: %w", validatorKeyFile, err)
	}
	seed, err := hex.DecodeString(vk.Seed)
	if err != nil {
		return nil, fmt.Errorf("%s 里的种子无效", validatorKeyFile)
	}
	return crypto.NewSigner(crypto.AlgMLDSA65, seed)
}

func runStart(args []string) error {
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	home := fs.String("home", "", "节点目录（必填）")
	rpcAddr := fs.String("rpc", "127.0.0.1:8545", "JSON-RPC 监听地址")
	sigCache := fs.Int("sigcache", chain.DefaultConfig().SigCacheSize, "验签缓存容量，0 表示关闭")
	rate := fs.Int("rpc-rate", 2000, "每个来源地址每秒允许的 RPC 请求数，0 表示不限")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *home == "" {
		return errors.New("--home 必填")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	gen, err := types.LoadGenesis(filepath.Join(*home, genesisFile))
	if err != nil {
		return err
	}
	cons, err := loadValidatorKey(*home)
	if err != nil {
		return err
	}
	var proposer types.Address
	found := false
	for _, v := range gen.Validators {
		if bytes.Equal(v.ConsensusPub, cons.Public()) {
			proposer, found = v.Operator, true
		}
	}
	if !found {
		return errors.New("本节点的共识公钥不在创世验证者集合中")
	}

	st, err := store.Open(filepath.Join(*home, dataDir))
	if err != nil {
		return err
	}
	defer st.Close()
	cfg := chain.DefaultConfig()
	cfg.SigCacheSize = *sigCache
	c, err := chain.Open(st, gen, cfg)
	if err != nil {
		return err
	}
	head := c.Head()
	log.Info("节点启动",
		"chain_id", gen.ChainID,
		"genesis", c.GenesisHash().Short(),
		"height", head.Height,
		"state", head.StateRoot.Short(),
		"proposer", proposer.Short())

	ln, err := net.Listen("tcp", *rpcAddr)
	if err != nil {
		return fmt.Errorf("无法监听 %s: %w", *rpcAddr, err)
	}
	srv := &http.Server{
		Handler:           rpc.NewServer(c, *rate, log),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("RPC 服务退出", "err", err)
		}
	}()
	log.Info("RPC 已监听", "addr", ln.Addr().String())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	eng := &engine.Solo{
		App:      c,
		Proposer: proposer,
		Interval: time.Duration(gen.Params.BlockIntervalMs) * time.Millisecond,
		Log:      log,
	}
	runErr := eng.Run(ctx)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Info("节点已停止", "height", c.Head().Height)
	return runErr
}

func runReplay(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	home := fs.String("home", "", "源节点目录（必填，节点需已停止）")
	out := fs.String("out", "", "重放结果写入的新目录（必填，必须不存在或为空）")
	verbose := fs.Bool("verbose", false, "逐高度打印区块 ID 和状态根")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *home == "" || *out == "" {
		return errors.New("--home 和 --out 必填")
	}
	gen, err := types.LoadGenesis(filepath.Join(*home, genesisFile))
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(*out); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s 不是空目录", *out)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}

	src, err := store.Open(filepath.Join(*home, dataDir))
	if err != nil {
		return fmt.Errorf("%w（节点仍在运行时无法打开它的数据目录，请先停止节点）", err)
	}
	defer src.Close()
	dstStore, err := store.Open(filepath.Join(*out, dataDir))
	if err != nil {
		return err
	}
	defer dstStore.Close()
	// 关闭验签缓存，每笔交易都重新验签。
	cfg := chain.DefaultConfig()
	cfg.SigCacheSize = 0
	dst, err := chain.Open(dstStore, gen, cfg)
	if err != nil {
		return err
	}
	if err := gen.Save(filepath.Join(*out, genesisFile)); err != nil {
		return err
	}

	start := time.Now()
	rep, err := chain.Replay(src, dst, func(h uint64) {
		if !*verbose {
			return
		}
		b, err := dst.BlockAt(h)
		if err != nil {
			return
		}
		fmt.Printf("高度 %-6d 交易 %-5d 区块 %s 状态根 %s\n", h, len(b.Txs), b.Header.ID().Short(), b.Header.StateRoot.Short())
	})
	if err != nil {
		return fmt.Errorf("重放失败: %w", err)
	}
	fmt.Printf("重放完成    %d 个区块，%d 笔交易，用时 %s\n", rep.Blocks, rep.Txs, time.Since(start).Round(time.Millisecond))
	fmt.Printf("链头区块    %s\n", rep.BlockID)
	fmt.Printf("链头状态根  %s\n", rep.StateRoot)
	fmt.Println("结果        每个高度的区块 ID 和状态根均与源链一致")
	return nil
}
