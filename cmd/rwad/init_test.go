package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

func testOperator(i byte) string { return (types.Address{i + 1}).String() }

// newValidatorKey 在节点目录里放一把共识密钥，像只做了一半的初始化留下的那样。
func newValidatorKey(home string) (*crypto.Signer, error) {
	cons, vk, err := generateValidatorKey()
	if err != nil {
		return nil, err
	}
	return cons, writeNewJSON(filepath.Join(home, validatorKeyFile), vk, 0o600)
}

// mustRead 读出一个文件，读不到就让测试失败。
func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// checkHome 确认节点目录里的共识密钥就是创世文件里那个验证者的密钥。
func checkHome(t *testing.T, home string) *types.Genesis {
	t.Helper()
	gen, err := types.LoadGenesis(filepath.Join(home, genesisFile))
	if err != nil {
		t.Fatalf("创世文件读不回来: %v", err)
	}
	key, err := loadValidatorKey(home)
	if err != nil {
		t.Fatalf("共识密钥读不回来: %v", err)
	}
	for _, v := range gen.Validators {
		if bytes.Equal(v.ConsensusPub, key.Public()) {
			return gen
		}
	}
	t.Fatalf("%s 里的共识密钥不属于创世文件里的任何一个验证者", home)
	return nil
}

// 节点目录里已经有共识密钥时，init 不动它：不论参数对不对，都拒绝并保持原样。
// 以前只看创世文件在不在，密钥在校验参数之前就被新的一把盖掉了。
func TestInitKeepsExistingValidatorKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"参数有效", nil},
		{"参数无效", []string{"--max-block-bytes", "100"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			keyPath := filepath.Join(home, validatorKeyFile)
			if _, err := newValidatorKey(home); err != nil {
				t.Fatal(err)
			}
			before := mustRead(t, keyPath)

			err := runInit(append([]string{"--home", home, "--operator", testOperator(0)}, tc.args...))
			if err == nil || !strings.Contains(err.Error(), "已存在，不会覆盖") || !strings.Contains(err.Error(), validatorKeyFile) {
				t.Fatalf("已有共识密钥时应当拒绝并说明是哪个文件，实际 %v", err)
			}
			if !bytes.Equal(before, mustRead(t, keyPath)) {
				t.Fatal("init 报了错，原有的共识密钥却被改写了")
			}
			if _, err := os.Stat(filepath.Join(home, genesisFile)); !os.IsNotExist(err) {
				t.Fatalf("init 报了错，却留下了创世文件（%v）", err)
			}
		})
	}
}

// 参数写错时 init 什么都不留下，改对了再执行就能成功，密钥和创世文件对得上。
func TestInitWritesNothingUntilValidated(t *testing.T) {
	home := filepath.Join(t.TempDir(), "node")
	err := runInit([]string{"--home", home, "--operator", testOperator(0), "--max-block-bytes", "100"})
	if err == nil || !strings.Contains(err.Error(), "创世配置无效") {
		t.Fatalf("区块上限小于单笔交易上限，应当报创世配置无效，实际 %v", err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		entries, _ := os.ReadDir(home)
		t.Fatalf("init 失败之后节点目录应当不存在，实际留下了 %d 个文件（%v）", len(entries), err)
	}

	if err := runInit([]string{"--home", home, "--operator", testOperator(0)}); err != nil {
		t.Fatalf("参数改对之后应当成功: %v", err)
	}
	gen := checkHome(t, home)
	if len(gen.Validators) != 1 || gen.Validators[0].Operator.String() != testOperator(0) {
		t.Fatalf("创世文件里应当只有 --operator 这一个验证者: %+v", gen.Validators)
	}
	if info, err := os.Stat(filepath.Join(home, validatorKeyFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("共识密钥应当只有本人可读写: %v %v", info, err)
	}

	// 已经初始化过的目录不能再初始化，两个文件都保持原样。
	key, genesis := mustRead(t, filepath.Join(home, validatorKeyFile)), mustRead(t, filepath.Join(home, genesisFile))
	err = runInit([]string{"--home", home, "--operator", testOperator(1)})
	if err == nil || !strings.Contains(err.Error(), "已存在，不会覆盖") {
		t.Fatalf("已经初始化过的目录应当拒绝，实际 %v", err)
	}
	if !bytes.Equal(key, mustRead(t, filepath.Join(home, validatorKeyFile))) || !bytes.Equal(genesis, mustRead(t, filepath.Join(home, genesisFile))) {
		t.Fatal("第二次 init 报了错，文件却变了")
	}
}

// 几个进程同时初始化同一个目录：只有一个成功，留下的密钥和创世文件是同一次生成的。
// 密钥文件以“不存在才创建”的方式写，后到的不会把先到的换掉。
func TestInitConcurrentOnlyOneWins(t *testing.T) {
	home := filepath.Join(t.TempDir(), "node")
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = runInit([]string{"--home", home, "--operator", testOperator(byte(i))})
		}()
	}
	close(start)
	wg.Wait()

	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !strings.Contains(err.Error(), "已存在，不会覆盖"):
			t.Fatalf("没抢到的应当报文件已存在，实际 %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("同时初始化同一个目录，应当正好一个成功，实际 %d 个", won)
	}
	checkHome(t, home)
}
