// rwascan 是区块浏览器的后端。它跟随一个节点，在内存里建索引，
// 并提供浏览器前端用的 HTTP 接口。节点不需要为它做任何改动。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"eondeed/internal/cors"
	"eondeed/internal/rpc"
	"eondeed/internal/scan"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `用法: rwascan [选项]

  --rpc URL[,URL...]   节点的 JSON-RPC 地址，默认 http://127.0.0.1:8545，也可用 RWA_RPC。
                       第一个用来建索引；全部都会出现在“节点”页上。
                       每一项可以写成 名字=URL，不写名字时依次叫 node0、node1……
  --listen ADDR        HTTP 监听地址，默认 127.0.0.1:8088
  --static DIR         前端构建产物的目录（eondeed/explorer 仓库的 dist）。不给时只提供接口
  --simulation-dir DIR 模拟器导出的公开目录，只读取账户名单和仓单摘要。不设置时关闭标记
  --cors-origin LIST   允许跨域访问接口的来源，用逗号分隔，* 表示任何来源
  --poll DURATION      追上链头后查询节点的间隔，默认 500ms
  --debug              输出调试日志

索引只在内存里，每次启动从第 1 块重新同步。
`)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func parseNodes(spec string) ([]scan.Node, error) {
	var out []scan.Node
	for i, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, url := fmt.Sprintf("node%d", i), item
		if k, v, ok := strings.Cut(item, "="); ok && !strings.Contains(k, "/") {
			name, url = k, v
		}
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			return nil, fmt.Errorf("节点地址 %q 必须以 http:// 或 https:// 开头", url)
		}
		out = append(out, scan.Node{Name: name, URL: url, Src: rpc.NewClient(url)})
	}
	if len(out) == 0 {
		return nil, errors.New("--rpc 至少要给一个节点地址")
	}
	return out, nil
}

func run(args []string) error {
	fs := flag.NewFlagSet("rwascan", flag.ExitOnError)
	fs.Usage = usage
	rpcSpec := fs.String("rpc", envOr("RWA_RPC", "http://127.0.0.1:8545"), "")
	listen := fs.String("listen", "127.0.0.1:8088", "")
	static := fs.String("static", "", "")
	simulationDir := fs.String("simulation-dir", "", "")
	corsSpec := fs.String("cors-origin", "", "")
	poll := fs.Duration("poll", 500*time.Millisecond, "")
	debug := fs.Bool("debug", false, "")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		usage()
		return fmt.Errorf("多余的参数 %q", fs.Arg(0))
	}

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	nodes, err := parseNodes(*rpcSpec)
	if err != nil {
		return err
	}
	origins, err := cors.Parse(*corsSpec)
	if err != nil {
		return fmt.Errorf("--cors-origin: %w", err)
	}
	if *static != "" {
		if st, err := os.Stat(*static); err != nil || !st.IsDir() {
			return fmt.Errorf("--static 指向的 %s 不是目录", *static)
		}
	}

	hub := scan.NewHub()
	index := scan.NewIndex()
	follower := &scan.Follower{Src: nodes[0].Src, Index: index, Hub: hub, Log: log, Poll: *poll}
	api := &scan.API{
		Index: index, Follower: follower, Hub: hub, Src: nodes[0].Src, Nodes: nodes,
		CORSOrigins: origins, StaticDir: *static, SimulationDir: *simulationDir,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("无法监听 %s: %w", *listen, err)
	}
	// 推送连接是长连接，所以不设写超时；只限制读请求头的时间。
	srv := &http.Server{Handler: api.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go follower.Run(ctx)
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()

	log.Info("浏览器后端已启动", "listen", "http://"+ln.Addr().String(), "index_from", nodes[0].URL, "nodes", len(nodes), "static", *static)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
