package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	lcrypto "github.com/libp2p/go-libp2p/core/crypto"

	"eondeed/internal/consensus"
	"eondeed/internal/p2p"
	"eondeed/internal/types"
)

const (
	configFile  = "config.json"
	nodeKeyFile = "node_key.json"
)

// nodeConfig 是节点目录里的 config.json。文件不存在时节点不联网。
type nodeConfig struct {
	// P2PListen 是节点间网络的监听地址，例如 /ip4/0.0.0.0/tcp/26656。
	P2PListen string `json:"p2p_listen"`
	// Peers 是要保持连接的其他节点，每个地址以 /p2p/<节点 ID> 结尾。
	Peers     []string     `json:"peers"`
	Consensus timingConfig `json:"consensus"`
}

// timingConfig 是共识的超时参数，单位毫秒。为 0 的项取默认值。
// 同一条链上的节点应当使用相同的值。
type timingConfig struct {
	TimeoutProposeMs        uint64 `json:"timeout_propose_ms"`
	TimeoutProposeDeltaMs   uint64 `json:"timeout_propose_delta_ms"`
	TimeoutPrevoteMs        uint64 `json:"timeout_prevote_ms"`
	TimeoutPrevoteDeltaMs   uint64 `json:"timeout_prevote_delta_ms"`
	TimeoutPrecommitMs      uint64 `json:"timeout_precommit_ms"`
	TimeoutPrecommitDeltaMs uint64 `json:"timeout_precommit_delta_ms"`
	RebroadcastMs           uint64 `json:"rebroadcast_ms"`
	// MaxClockDriftMs 是提议的区块时间戳最多可以比本机时钟超前多少。
	MaxClockDriftMs uint64 `json:"max_clock_drift_ms"`
}

func defaultTiming() timingConfig {
	d := consensus.DefaultConfig("", 0)
	return timingConfig{
		TimeoutProposeMs:        uint64(d.TimeoutPropose.Milliseconds()),
		TimeoutProposeDeltaMs:   uint64(d.TimeoutProposeDelta.Milliseconds()),
		TimeoutPrevoteMs:        uint64(d.TimeoutPrevote.Milliseconds()),
		TimeoutPrevoteDeltaMs:   uint64(d.TimeoutPrevoteDelta.Milliseconds()),
		TimeoutPrecommitMs:      uint64(d.TimeoutPrecommit.Milliseconds()),
		TimeoutPrecommitDeltaMs: uint64(d.TimeoutPrecommitDelta.Milliseconds()),
		RebroadcastMs:           uint64(d.Rebroadcast.Milliseconds()),
		MaxClockDriftMs:         uint64(d.MaxClockDrift.Milliseconds()),
	}
}

// config 把文件里的毫秒数换成共识配置。
func (t timingConfig) config(gen *types.Genesis) consensus.Config {
	c := consensus.DefaultConfig(gen.ChainID, time.Duration(gen.Params.BlockIntervalMs)*time.Millisecond)
	set := func(dst *time.Duration, ms uint64) {
		if ms > 0 {
			*dst = time.Duration(ms) * time.Millisecond
		}
	}
	set(&c.TimeoutPropose, t.TimeoutProposeMs)
	set(&c.TimeoutProposeDelta, t.TimeoutProposeDeltaMs)
	set(&c.TimeoutPrevote, t.TimeoutPrevoteMs)
	set(&c.TimeoutPrevoteDelta, t.TimeoutPrevoteDeltaMs)
	set(&c.TimeoutPrecommit, t.TimeoutPrecommitMs)
	set(&c.TimeoutPrecommitDelta, t.TimeoutPrecommitDeltaMs)
	set(&c.Rebroadcast, t.RebroadcastMs)
	set(&c.MaxClockDrift, t.MaxClockDriftMs)
	return c
}

func loadConfig(home string) (*nodeConfig, error) {
	data, err := os.ReadFile(filepath.Join(home, configFile))
	if errors.Is(err, os.ErrNotExist) {
		return &nodeConfig{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c nodeConfig
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s 格式错误: %w", configFile, err)
	}
	return &c, nil
}

// nodeKey 是节点在网络上的身份密钥。它只用于节点之间的连接，与共识无关。
type nodeKey struct {
	Algorithm string `json:"algorithm"`
	Key       string `json:"key"`
	NodeID    string `json:"node_id"`
}

// generateNodeKey 生成一把节点身份密钥，以及它要写进节点目录的内容。只在内存里，不碰磁盘。
func generateNodeKey() (nodeKey, error) {
	k, err := p2p.GenerateKey()
	if err != nil {
		return nodeKey{}, err
	}
	enc, err := p2p.EncodeKey(k)
	if err != nil {
		return nodeKey{}, err
	}
	id, err := p2p.IDFromKey(k)
	if err != nil {
		return nodeKey{}, err
	}
	return nodeKey{Algorithm: "Ed25519", Key: enc, NodeID: id}, nil
}

func loadNodeKey(home string) (lcrypto.PrivKey, error) {
	data, err := os.ReadFile(filepath.Join(home, nodeKeyFile))
	if err != nil {
		return nil, fmt.Errorf("配置了节点间网络，但读不到节点身份密钥: %w", err)
	}
	var nk nodeKey
	if err := json.Unmarshal(data, &nk); err != nil {
		return nil, fmt.Errorf("%s 格式错误: %w", nodeKeyFile, err)
	}
	k, err := p2p.DecodeKey(nk.Key)
	if err != nil {
		return nil, fmt.Errorf("%s 里的密钥无效: %w", nodeKeyFile, err)
	}
	return k, nil
}

// peerAddr 返回别的节点连接 host:port 时用的地址。
func peerAddr(host string, port int, id string) string {
	proto := "dns4"
	if ip := net.ParseIP(host); ip != nil {
		proto = "ip4"
		if ip.To4() == nil {
			proto = "ip6"
		}
	}
	return fmt.Sprintf("/%s/%s/tcp/%d/p2p/%s", proto, host, port, id)
}

// assignPorts 给各节点定监听端口：起始端口加上排在它前面、与它同主机的节点数。
// 主机各不相同时都用起始端口，全部相同时依次加 1，混着的时候同一主机上的
// 节点互不相同。主机按写法逐字比较：同一台机器写成两个名字（例如 127.0.0.1 和
// localhost）认不出来。
func assignPorts(hosts []string, base int) ([]int, error) {
	if base < 1 || base > 65535 {
		return nil, fmt.Errorf("--p2p-port 应在 1 到 65535 之间，给的是 %d", base)
	}
	ports := make([]int, len(hosts))
	earlier := map[string]int{}
	for i, h := range hosts {
		ports[i] = base + earlier[h]
		earlier[h]++
		if ports[i] > 65535 {
			return nil, fmt.Errorf("节点 %d 是主机 %s 上的第 %d 个，端口 %d 超出了 65535：把 --p2p-port 调小", i, h, earlier[h], ports[i])
		}
	}
	return ports, nil
}

func runTestnet(args []string) error {
	fs := flag.NewFlagSet("testnet", flag.ExitOnError)
	out := fs.String("out", "", "输出目录（必填），每个节点一个子目录 node0、node1……")
	chainID := fs.String("chain-id", "rwa-lab-1", "链 ID")
	operators := fs.String("operators", "", "各验证者收取出块奖励的账户地址，逗号分隔（必填）。地址的个数就是验证者的个数")
	hosts := fs.String("hosts", "", "各节点的主机名或 IP，逗号分隔。省略时都用 127.0.0.1。同一台主机要写成同一个名字，端口才会错开")
	port := fs.Int("p2p-port", 26656, "节点间网络的起始端口。每个节点用起始端口加上排在它前面、与它同主机的节点数：主机各不相同时都用这个端口，同一主机上的依次加 1")
	proposeMs := fs.Uint64("timeout-propose-ms", 0, "等提议的时间（毫秒），写进各节点的 config.json。0 表示用默认值。区块大、网络慢时要调大")
	gf := addGenesisFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" || *operators == "" {
		return errors.New("--out 和 --operators 必填")
	}
	var ops []types.Address
	seen := map[types.Address]bool{}
	for _, s := range strings.Split(*operators, ",") {
		a, err := types.ParseAddress(strings.TrimSpace(s))
		if err != nil {
			return fmt.Errorf("--operators: %w", err)
		}
		if seen[a] {
			return fmt.Errorf("--operators: 地址 %s 重复", a.Short())
		}
		seen[a] = true
		ops = append(ops, a)
	}
	n := len(ops)
	hostList := make([]string, n)
	if *hosts == "" {
		for i := range hostList {
			hostList[i] = "127.0.0.1"
		}
	} else {
		parts := strings.Split(*hosts, ",")
		if len(parts) != n {
			return fmt.Errorf("--hosts 给了 %d 个，验证者有 %d 个", len(parts), n)
		}
		for i, h := range parts {
			hostList[i] = strings.TrimSpace(h)
		}
	}
	ports, err := assignPorts(hostList, *port)
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(*out); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s 不是空目录，不会覆盖", *out)
	}

	// 各节点的密钥、地址和创世配置先在内存里备好并校验，全部通过才建目录、写文件：
	// 参数写错时输出目录里什么都不留，改对了可以直接再执行。
	homes := make([]string, n)
	addrs := make([]string, n)
	consKeys := make([]validatorKey, n)
	nodeKeys := make([]nodeKey, n)
	vals := make([]types.Validator, n)
	for i := 0; i < n; i++ {
		homes[i] = filepath.Join(*out, fmt.Sprintf("node%d", i))
		cons, vk, err := generateValidatorKey()
		if err != nil {
			return err
		}
		consKeys[i] = vk
		vals[i] = types.Validator{Operator: ops[i], ConsensusPub: cons.Public(), Power: 1}
		if nodeKeys[i], err = generateNodeKey(); err != nil {
			return err
		}
		addrs[i] = peerAddr(hostList[i], ports[i], nodeKeys[i].NodeID)
	}
	gen, err := gf.genesis(*chainID, vals)
	if err != nil {
		return err
	}
	for i := 0; i < n; i++ {
		conf := nodeConfig{
			P2PListen: fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", ports[i]),
			Peers:     []string{},
			Consensus: defaultTiming(),
		}
		if *proposeMs > 0 {
			conf.Consensus.TimeoutProposeMs = *proposeMs
		}
		for j := 0; j < n; j++ {
			if j != i {
				conf.Peers = append(conf.Peers, addrs[j])
			}
		}
		if err := os.MkdirAll(homes[i], 0o755); err != nil {
			return err
		}
		if err := writeNewJSON(filepath.Join(homes[i], validatorKeyFile), consKeys[i], 0o600); err != nil {
			return err
		}
		if err := writeNewJSON(filepath.Join(homes[i], nodeKeyFile), nodeKeys[i], 0o600); err != nil {
			return err
		}
		if err := writeNewJSON(filepath.Join(homes[i], configFile), conf, 0o644); err != nil {
			return err
		}
		if err := gen.Save(filepath.Join(homes[i], genesisFile)); err != nil {
			return err
		}
	}

	fmt.Printf("链 ID       %s\n", gen.ChainID)
	fmt.Printf("创世哈希    %s\n", gen.Hash())
	fmt.Printf("创世分配    %d 个账户\n", len(gen.Alloc))
	fmt.Printf("验证者      %d 个，等权；确认一个区块需要超过三分之二的投票权\n", n)
	for i := 0; i < n; i++ {
		fmt.Printf("  node%-3d 出块账户 %s  地址 %s\n", i, ops[i].Short(), addrs[i])
	}
	fmt.Printf("节点目录    %s\n", *out)
	return nil
}
