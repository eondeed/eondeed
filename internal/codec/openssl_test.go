package codec

import (
	"bytes"
	"encoding/hex"
	"os/exec"
	"strings"
	"testing"
)

// sha3Of 用本机 OpenSSL 计算十六进制输入的 SHA3-384，作为独立实现的对照。
// 没有 OpenSSL 时跳过调用它的测试。
func sha3Of(t *testing.T, inputHex string) string {
	t.Helper()
	path, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("未找到 openssl，跳过跨实现核对")
	}
	in, err := hex.DecodeString(inputHex)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "dgst", "-sha3-384", "-r")
	cmd.Stdin = bytes.NewReader(in)
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("openssl 不支持 sha3-384: %v", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		t.Fatal("openssl 没有输出")
	}
	return fields[0]
}
