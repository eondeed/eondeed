// rwafaucet 给测试网的新账户发少量测试币，供官网的“领取测试币”页面使用。
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"eondeed/internal/cors"
	"eondeed/internal/faucet"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `用法: rwafaucet --password-file FILE [选项]

  --rpc URL            节点的 JSON-RPC 地址，默认 http://127.0.0.1:8545
  --keys DIR           密钥文件所在的目录，默认 keys
  --account NAME       用来发币的账户，默认 faucet
  --password-file FILE 存放账户口令的文件，必填
  --ledger FILE        领取记录，默认 claims.jsonl。重启后靠它恢复限额。同一份记录
                       只能由一个服务使用，旁边的 FILE.lock 是它的锁
  --listen ADDR        HTTP 监听地址，默认 127.0.0.1:8090
  --amount AMOUNT      每次发多少，默认 10rwc。余额已有这么多的地址不再发
  --per-ip N           同一 IP 24 小时内可以领几次，默认 10
  --daily AMOUNT       24 小时内总共发多少，默认 2000rwc
  --cors-origin LIST   允许跨域访问的来源，用逗号分隔
  --trust-proxy        从 X-Forwarded-For 取访客地址，只在前面有自己的 nginx 时使用

同一地址 24 小时内只能领一次。
`)
}

func run(args []string) error {
	fs := flag.NewFlagSet("rwafaucet", flag.ExitOnError)
	fs.Usage = usage
	node := fs.String("rpc", "http://127.0.0.1:8545", "")
	keys := fs.String("keys", "keys", "")
	name := fs.String("account", "faucet", "")
	passwordFile := fs.String("password-file", "", "")
	ledger := fs.String("ledger", "claims.jsonl", "")
	listen := fs.String("listen", "127.0.0.1:8090", "")
	amountSpec := fs.String("amount", "10rwc", "")
	perIP := fs.Int("per-ip", 10, "")
	dailySpec := fs.String("daily", "2000rwc", "")
	corsSpec := fs.String("cors-origin", "", "")
	trustProxy := fs.Bool("trust-proxy", false, "")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		usage()
		return fmt.Errorf("多余的参数 %q", fs.Arg(0))
	}
	amount, err := types.ParseAmount(*amountSpec)
	if err != nil {
		return fmt.Errorf("--amount: %w", err)
	}
	daily, err := types.ParseAmount(*dailySpec)
	if err != nil {
		return fmt.Errorf("--daily: %w", err)
	}
	origins, err := cors.Parse(*corsSpec)
	if err != nil {
		return fmt.Errorf("--cors-origin: %w", err)
	}
	if *passwordFile == "" {
		return errors.New("--password-file 必填")
	}
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return fmt.Errorf("无法读取口令文件: %w", err)
	}
	ks, err := wallet.OpenKeystore(*keys)
	if err != nil {
		return err
	}
	account, err := ks.Load(*name, bytes.TrimRight(password, "\r\n"))
	if err != nil {
		return err
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	f, err := faucet.New(faucet.Config{
		Node: rpc.NewClient(*node), Account: account, Amount: amount,
		Limits:     faucet.Limits{PerIP: *perIP, Total: daily},
		LedgerPath: *ledger, Log: log,
	})
	if err != nil {
		return err
	}
	defer f.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("无法监听 %s: %w", *listen, err)
	}
	srv := &http.Server{
		Handler:           f.Handler(faucet.HTTPOptions{CORSOrigins: origins, TrustProxy: *trustProxy}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
	}
	go func() {
		if f.EnsureRegistered(ctx, 5*time.Second) == nil {
			log.Info("发放账户可以转账", "address", account.Address)
		}
	}()
	// 等手上的领取做完再退出，不留下发了币却没记下的情况。
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()

	log.Info("领取服务已启动", "listen", "http://"+ln.Addr().String(), "node", *node,
		"amount", types.FormatAmount(amount), "per_ip", *perIP, "daily", types.FormatAmount(daily))
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-drained
	return nil
}
