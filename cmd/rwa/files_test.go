package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eondeed/internal/material"
)

// 命令行签发带附件的仓单，再核验并把附件存出来。
func TestIssueAndVerifyFiles(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	e.ap.rpcURL = n.url
	doc := e.writeDoc("doc.json", `{"qty":20}`)
	a, b := e.writeDoc("a.txt", "第一个附件"), e.writeDoc("b.txt", "第二个附件")
	sent := e.mustRun("asset", "issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", doc, "--file", a, "--file", b)
	n.mine()
	path, _ := sent["package"].(string)
	if pkg, err := material.LoadPackage(path); err != nil || pkg.Version != material.PackageVersionFiles || len(pkg.Files) != 2 {
		t.Fatalf("资料包里应有两个附件: %v", err)
	}
	out := t.TempDir()
	res := e.mustRun("doc", "verify", "--package", path, "--as", "alice", "--files-dir", out)
	if files, _ := res["files"].([]any); len(files) != 2 {
		t.Fatalf("核验没有列出附件: %v", res)
	}
	if data, _ := os.ReadFile(filepath.Join(out, "b.txt")); string(data) != "第二个附件" {
		t.Fatalf("存出的附件不对: %q", data)
	}

	// 明文资料里只有附件清单，核验时要说清附件没有核对。
	plain := filepath.Join(out, "plain.json")
	e.mustRun("doc", "verify", "--package", path, "--as", "alice", "--out", plain)
	if res := e.mustRun("doc", "verify", "--plain", plain); res["files_unchecked"] != float64(2) {
		t.Fatalf("应说明有 2 个附件没有核对: %v", res)
	}

	// 声明了模板的资料要按模板检查。
	bad := e.writeDoc("bad.json", `{"schema":"eondeed/warehouse-receipt/1"}`)
	if _, err := e.run("asset", "issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", bad); err == nil || !strings.Contains(err.Error(), "receipt.number") {
		t.Fatalf("没填全的仓单应被拒绝，实际 %v", err)
	}
}
