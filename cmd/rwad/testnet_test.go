package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"eondeed/internal/p2p"
)

func testOperators(n int) string {
	ops := make([]string, n)
	for i := range ops {
		ops[i] = testOperator(byte(i))
	}
	return strings.Join(ops, ",")
}

// 端口按主机分别计数：起始端口加上排在前面、与它同主机的节点数。
// 全部同主机、全部不同主机这两种原有的情形结果不变。
func TestAssignPortsPerHost(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hosts []string
		want  []int
	}{
		{"全部同主机", []string{"a", "a", "a", "a"}, []int{26656, 26657, 26658, 26659}},
		{"全部不同主机", []string{"a", "b", "c", "d"}, []int{26656, 26656, 26656, 26656}},
		{"前两个同主机", []string{"a", "a", "b"}, []int{26656, 26657, 26656}},
		{"同主机的不相邻", []string{"a", "b", "a", "b", "a"}, []int{26656, 26656, 26657, 26657, 26658}},
		{"只有一个节点", []string{"a"}, []int{26656}},
	} {
		got, err := assignPorts(tc.hosts, 26656)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s：主机 %v 的端口应为 %v，实际 %v（%v）", tc.name, tc.hosts, tc.want, got, err)
		}
	}
	// 加出来的端口不能超出范围。
	if _, err := assignPorts([]string{"a", "b"}, 65535); err != nil {
		t.Errorf("主机各不相同时都用起始端口，65535 应当可以: %v", err)
	}
	if _, err := assignPorts([]string{"a", "a"}, 65535); err == nil || !strings.Contains(err.Error(), "65535") {
		t.Errorf("同一主机上第二个节点的端口超出 65535，应当报错，实际 %v", err)
	}
	for _, base := range []int{0, -1, 65536} {
		if _, err := assignPorts([]string{"a"}, base); err == nil {
			t.Errorf("起始端口 %d 应当被拒绝", base)
		}
	}
}

// 三个节点里前两个在同一台主机上：生成的配置里它们的监听端口不同，
// 别的节点连它们用的地址也跟着不同。以前只分“全部同主机”和“不是”，
// 这种情形下三个节点都拿到同一个端口，同一台主机上的第二个节点起不来。
func TestTestnetMixedHosts(t *testing.T) {
	out := filepath.Join(t.TempDir(), "net")
	hosts := []string{"127.0.0.1", "127.0.0.1", "127.0.0.2"}
	if err := runTestnet([]string{"--out", out, "--operators", testOperators(3), "--hosts", strings.Join(hosts, ",")}); err != nil {
		t.Fatal(err)
	}
	wantPorts := []int{26656, 26657, 26656}
	ids := make([]string, 3)
	confs := make([]*nodeConfig, 3)
	var firstGenesis []byte
	for i := range confs {
		home := filepath.Join(out, fmt.Sprintf("node%d", i))
		conf, err := loadConfig(home)
		if err != nil {
			t.Fatal(err)
		}
		confs[i] = conf
		if want := fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", wantPorts[i]); conf.P2PListen != want {
			t.Errorf("node%d 的监听地址应为 %s，实际 %s", i, want, conf.P2PListen)
		}
		key, err := loadNodeKey(home)
		if err != nil {
			t.Fatal(err)
		}
		if ids[i], err = p2p.IDFromKey(key); err != nil {
			t.Fatal(err)
		}
		// 每个目录里的共识密钥都在创世文件里，各目录的创世文件是同一份。
		checkHome(t, home)
		genesis := mustRead(t, filepath.Join(home, genesisFile))
		if i == 0 {
			firstGenesis = genesis
		} else if !bytes.Equal(genesis, firstGenesis) {
			t.Errorf("node%d 的创世文件与 node0 的不同", i)
		}
	}
	// 同一台主机上的两个节点，监听的不能是同一个端口。
	if confs[0].P2PListen == confs[1].P2PListen {
		t.Fatal("同一台主机上的两个节点拿到了同一个监听端口")
	}
	// 每个节点的 peers 是另外两个节点对外的地址，端口与它们各自监听的一致。
	for i, conf := range confs {
		var want []string
		for j := range confs {
			if j != i {
				want = append(want, fmt.Sprintf("/ip4/%s/tcp/%d/p2p/%s", hosts[j], wantPorts[j], ids[j]))
			}
		}
		if !reflect.DeepEqual(conf.Peers, want) {
			t.Errorf("node%d 的 peers 应为 %v，实际 %v", i, want, conf.Peers)
		}
	}
}

// 不给 --hosts 时都在本机，端口依次加 1；主机各不相同时都用起始端口。
func TestTestnetPortsUnchangedForUniformHosts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hosts string
		want  []string
	}{
		{"省略", "", []string{"/ip4/0.0.0.0/tcp/30000", "/ip4/0.0.0.0/tcp/30001", "/ip4/0.0.0.0/tcp/30002"}},
		{"各不相同", "10.0.0.1,10.0.0.2,node3.example", []string{"/ip4/0.0.0.0/tcp/30000", "/ip4/0.0.0.0/tcp/30000", "/ip4/0.0.0.0/tcp/30000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "net")
			args := []string{"--out", out, "--operators", testOperators(3), "--p2p-port", "30000"}
			if tc.hosts != "" {
				args = append(args, "--hosts", tc.hosts)
			}
			if err := runTestnet(args); err != nil {
				t.Fatal(err)
			}
			for i, want := range tc.want {
				conf, err := loadConfig(filepath.Join(out, fmt.Sprintf("node%d", i)))
				if err != nil {
					t.Fatal(err)
				}
				if conf.P2PListen != want {
					t.Errorf("node%d 的监听地址应为 %s，实际 %s", i, want, conf.P2PListen)
				}
			}
		})
	}
}

// 参数写错时 testnet 什么都不留下。以前密钥先写、参数后校验，失败之后输出目录里
// 留着几个只有密钥的节点目录，改对了再执行会被“不是空目录”挡住。
func TestTestnetWritesNothingUntilValidated(t *testing.T) {
	out := filepath.Join(t.TempDir(), "net")
	for _, bad := range [][]string{
		{"--max-block-bytes", "100"},
		{"--p2p-port", "65535"}, // 都在本机，第二个节点的端口就超出范围了
	} {
		err := runTestnet(append([]string{"--out", out, "--operators", testOperators(2)}, bad...))
		if err == nil {
			t.Fatalf("参数 %v 应当被拒绝", bad)
		}
		if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
			entries, _ := os.ReadDir(out)
			t.Fatalf("参数 %v 被拒绝（%v）之后输出目录应当不存在，实际留下了 %d 项", bad, err, len(entries))
		}
	}
	if err := runTestnet([]string{"--out", out, "--operators", testOperators(2)}); err != nil {
		t.Fatalf("参数改对之后应当成功: %v", err)
	}
	for i := 0; i < 2; i++ {
		checkHome(t, filepath.Join(out, fmt.Sprintf("node%d", i)))
	}
}
