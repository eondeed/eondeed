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
	"eondeed/internal/node"
	"eondeed/internal/p2p"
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
	case "testnet":
		err = runTestnet(os.Args[2:])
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
  init      生成单节点的创世文件和共识密钥
  testnet   生成一组互相连接的验证者节点的目录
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

// dataPath 返回数据目录：没有另外指定时在节点目录下。
func dataPath(home, override string) string {
	if override != "" {
		return override
	}
	return filepath.Join(home, dataDir)
}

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
	gf := addGenesisFlags(fs)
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
	// 节点目录里已有的创世文件和共识密钥都不动：共识密钥换掉了就找不回来，
	// 验证者集合在创世时固定，丢了密钥的验证者再也回不到链上。
	genPath := filepath.Join(*home, genesisFile)
	keyPath := filepath.Join(*home, validatorKeyFile)
	for _, path := range []string{genPath, keyPath} {
		if err := refuseExisting(path); err != nil {
			return err
		}
	}

	// 密钥和创世配置先在内存里备好并校验，全部通过才动磁盘：
	// 参数写错时节点目录里什么都不留。
	cons, vk, err := generateValidatorKey()
	if err != nil {
		return err
	}
	gen, err := gf.genesis(*chainID, []types.Validator{{Operator: op, ConsensusPub: cons.Public(), Power: 1}})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*home, 0o755); err != nil {
		return err
	}
	if err := writeNewJSON(keyPath, vk, 0o600); err != nil {
		return err
	}
	if err := gen.Save(genPath); err != nil {
		// 密钥是这一次刚建的，创世文件没写成就一起撤掉，下一次执行不会被它挡住。
		_ = os.Remove(keyPath)
		return err
	}
	fmt.Printf("节点目录    %s\n", *home)
	fmt.Printf("链 ID       %s\n", gen.ChainID)
	fmt.Printf("创世哈希    %s\n", gen.Hash())
	fmt.Printf("创世分配    %d 个账户\n", len(gen.Alloc))
	fmt.Printf("出块账户    %s\n", op)
	return nil
}

// genesisFlags 是 init 和 testnet 共用的创世参数。
type genesisFlags struct {
	allocs    allocFlag
	allocFile *string
	interval  *uint64
	dualDays  *uint64
	maxBlock  *uint64
}

func addGenesisFlags(fs *flag.FlagSet) *genesisFlags {
	g := &genesisFlags{}
	defaults := types.DefaultParams()
	fs.Var(&g.allocs, "alloc", "创世分配，格式为 地址:金额，可重复。金额可写最小单位或带 rwc 后缀")
	g.allocFile = fs.String("alloc-file", "", "创世分配文件：JSON 数组，每项有 address、balance，可带 keys（带了的账户在创世即已登记）。rwabench gen 生成的 accounts.json 就是这个格式")
	g.interval = fs.Uint64("block-interval-ms", defaults.BlockIntervalMs, "出块间隔（毫秒）")
	g.dualDays = fs.Uint64("dual-sig-min-days", defaults.DualSigMinDays, "触发双签的最小存证天数；0 表示从不双签，1 表示总是双签")
	g.maxBlock = fs.Uint64("max-block-bytes", defaults.MaxBlockBytes, "区块内交易字节数上限")
	return g
}

// genesis 按参数和给定的验证者集合组出创世配置。
func (g *genesisFlags) genesis(chainID string, vals []types.Validator) (*types.Genesis, error) {
	params := types.DefaultParams()
	params.BlockIntervalMs = *g.interval
	params.DualSigMinDays = *g.dualDays
	params.MaxBlockBytes = *g.maxBlock
	gen := &types.Genesis{
		ChainID:    chainID,
		TimeMs:     time.Now().UnixMilli(),
		Params:     params,
		Alloc:      []types.GenesisAccount{},
		Validators: vals,
	}
	for _, a := range g.allocs {
		addrStr, amountStr, ok := strings.Cut(a, ":")
		if !ok {
			return nil, fmt.Errorf("--alloc %q 格式应为 地址:金额", a)
		}
		addr, err := types.ParseAddress(addrStr)
		if err != nil {
			return nil, fmt.Errorf("--alloc %q: %w", a, err)
		}
		amount, err := types.ParseAmount(amountStr)
		if err != nil {
			return nil, fmt.Errorf("--alloc %q: %w", a, err)
		}
		gen.Alloc = append(gen.Alloc, types.GenesisAccount{Address: addr, Balance: amount})
	}
	if *g.allocFile != "" {
		data, err := os.ReadFile(*g.allocFile)
		if err != nil {
			return nil, err
		}
		var extra []types.GenesisAccount
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&extra); err != nil {
			return nil, fmt.Errorf("--alloc-file %s 无法解析: %w", *g.allocFile, err)
		}
		gen.Alloc = append(gen.Alloc, extra...)
	}
	if err := gen.Validate(); err != nil {
		return nil, fmt.Errorf("创世配置无效: %w", err)
	}
	return gen, nil
}

// generateValidatorKey 生成一把共识密钥，以及它要写进节点目录的内容。只在内存里，不碰磁盘。
func generateValidatorKey() (*crypto.Signer, validatorKey, error) {
	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		return nil, validatorKey{}, err
	}
	return cons, validatorKey{
		Algorithm: crypto.AlgMLDSA65.String(),
		Seed:      hex.EncodeToString(cons.Secret()),
		PublicKey: hex.EncodeToString(cons.Public()),
	}, nil
}

// refuseExisting 在 path 已经存在时返回错误。别的原因查不出它在不在的，也返回错误。
func refuseExisting(path string) error {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return fmt.Errorf("%s 已存在，不会覆盖", path)
	case errors.Is(err, os.ErrNotExist):
		return nil
	default:
		return err
	}
}

// writeNewJSON 把 v 写成一个新文件。文件已经存在时不动它，返回错误：
// 两个进程同时初始化同一个目录，后到的那个不会把先到的密钥换掉。
func writeNewJSON(path string, v any, perm os.FileMode) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s 已存在，不会覆盖", path)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// 没写全的文件不留下：它是这一次新建的，删掉不会碰到别人的东西。
		_ = os.Remove(path)
	}
	return err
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
	data := fs.String("data", "", "数据目录，默认是节点目录下的 data。节点目录只读挂载时用它把数据放到别处")
	listen := fs.String("p2p-listen", "", "节点间网络的监听地址，覆盖 config.json 里的值")
	peers := fs.String("peers", "", "要连接的节点地址，逗号分隔，覆盖 config.json 里的值")
	debug := fs.Bool("debug", false, "输出调试日志")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *home == "" {
		return errors.New("--home 必填")
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	gen, err := types.LoadGenesis(filepath.Join(*home, genesisFile))
	if err != nil {
		return err
	}
	conf, err := loadConfig(*home)
	if err != nil {
		return err
	}
	if *listen != "" {
		conf.P2PListen = *listen
	}
	if *peers != "" {
		conf.Peers = strings.Split(*peers, ",")
	}

	// 有共识密钥的节点是验证者；没有的只跟随，不提议也不投票。
	cons, err := loadValidatorKey(*home)
	if errors.Is(err, os.ErrNotExist) {
		cons = nil
	} else if err != nil {
		return err
	}
	var pcfg *p2p.Config
	if conf.P2PListen != "" || len(conf.Peers) > 0 {
		key, err := loadNodeKey(*home)
		if err != nil {
			return err
		}
		pcfg = &p2p.Config{Listen: conf.P2PListen, Peers: conf.Peers, Key: key}
	}

	st, err := store.Open(dataPath(*home, *data))
	if err != nil {
		return err
	}
	defer st.Close()
	st.SetLogger(log)
	ccfg := chain.DefaultConfig()
	ccfg.SigCacheSize = *sigCache
	nd, err := node.New(node.Config{
		Genesis:      gen,
		Store:        st,
		Chain:        ccfg,
		ValidatorKey: cons,
		Consensus:    conf.Consensus.config(gen),
		P2P:          pcfg,
		Log:          log,
	})
	if err != nil {
		return err
	}
	defer nd.Close()
	c := nd.Chain
	head := c.Head()
	role := "只跟随"
	if !nd.Operator.IsZero() {
		role = "验证者 " + nd.Operator.Short()
	}
	log.Info("节点启动",
		"chain_id", gen.ChainID,
		"genesis", c.GenesisHash().Short(),
		"height", head.Height,
		"state", head.StateRoot.Short(),
		"validators", c.Validators().Len(),
		"role", role)
	if nd.Net != nil {
		log.Info("网络已监听", "node_id", nd.Net.ID().String(), "addrs", nd.Net.Addrs(), "peers", len(conf.Peers))
	}

	ln, err := net.Listen("tcp", *rpcAddr)
	if err != nil {
		return fmt.Errorf("无法监听 %s: %w", *rpcAddr, err)
	}
	rpcSrv := rpc.NewServer(c, *rate, log)
	rpcSrv.SetBackend(nd)
	srv := &http.Server{
		Handler:           rpcSrv,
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
	runErr := nd.Run(ctx)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Info("节点已停止", "height", c.Head().Height)
	return runErr
}

func runReplay(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	home := fs.String("home", "", "源节点目录（必填，节点需已停止）")
	data := fs.String("data", "", "源节点的数据目录，默认是节点目录下的 data")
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

	src, err := store.Open(dataPath(*home, *data))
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
