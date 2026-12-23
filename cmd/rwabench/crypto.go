package main

import (
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"eondeed/internal/crypto"
)

type cryptoRow struct {
	alg, op    string
	samples    []time.Duration
	pubBytes   int
	sigBytes   int
	extraBytes int // KEM 密文长度
}

func runCrypto(args []string) error {
	fs := flag.NewFlagSet("crypto", flag.ExitOnError)
	out := fs.String("out", "bench/results/crypto-micro.csv", "CSV 输出路径")
	fastIters := fs.Int("iters", 200, "ML-DSA 和 ML-KEM 每项操作的重复次数")
	slowIters := fs.Int("slh-iters", 10, "SLH-DSA 密钥生成和签名的重复次数")
	msgSize := fs.Int("msg-bytes", 256, "被签名消息的长度")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *fastIters < 1 || *slowIters < 1 || *msgSize < 1 {
		return fmt.Errorf("重复次数和消息长度必须为正数")
	}

	msg := make([]byte, *msgSize)
	if _, err := rand.Read(msg); err != nil {
		return err
	}
	const ctx = "rwa/v1/tx-sig"

	var rows []cryptoRow
	for _, alg := range []crypto.AlgID{crypto.AlgMLDSA44, crypto.AlgMLDSA65, crypto.AlgSLHDSA128s} {
		keygenN, signN, verifyN := *fastIters, *fastIters, *fastIters
		if alg == crypto.AlgSLHDSA128s {
			keygenN, signN = *slowIters, *slowIters
		}
		fmt.Fprintf(os.Stderr, "测量 %s ...\n", alg)

		keygen := make([]time.Duration, 0, keygenN)
		var signer *crypto.Signer
		for i := 0; i < keygenN; i++ {
			t0 := time.Now()
			s, err := crypto.GenerateSigner(alg)
			keygen = append(keygen, time.Since(t0))
			if err != nil {
				return err
			}
			signer = s
		}

		sign := make([]time.Duration, 0, signN)
		var sig []byte
		for i := 0; i < signN; i++ {
			t0 := time.Now()
			s, err := signer.Sign(msg, ctx)
			sign = append(sign, time.Since(t0))
			if err != nil {
				return err
			}
			sig = s
		}

		// 验签包含公钥解析，与节点收到交易时的实际开销一致。
		pub := signer.Public()
		verify := make([]time.Duration, 0, verifyN)
		for i := 0; i < verifyN; i++ {
			t0 := time.Now()
			err := crypto.Verify(alg, pub, msg, sig, ctx)
			verify = append(verify, time.Since(t0))
			if err != nil {
				return fmt.Errorf("%s 验签失败: %w", alg, err)
			}
		}

		base := cryptoRow{alg: alg.String(), pubBytes: len(pub), sigBytes: len(sig)}
		for _, r := range []struct {
			op string
			s  []time.Duration
		}{{"keygen", keygen}, {"sign", sign}, {"verify", verify}} {
			row := base
			row.op, row.samples = r.op, r.s
			rows = append(rows, row)
		}
	}

	fmt.Fprintln(os.Stderr, "测量 ML-KEM-768 ...")
	kemKeygen := make([]time.Duration, 0, *fastIters)
	var kem *crypto.KEMKey
	for i := 0; i < *fastIters; i++ {
		t0 := time.Now()
		k, err := crypto.GenerateKEM()
		kemKeygen = append(kemKeygen, time.Since(t0))
		if err != nil {
			return err
		}
		kem = k
	}
	kemPub := kem.Public()
	encap := make([]time.Duration, 0, *fastIters)
	decap := make([]time.Duration, 0, *fastIters)
	var ctLen int
	for i := 0; i < *fastIters; i++ {
		t0 := time.Now()
		_, ct, err := crypto.Encapsulate(kemPub)
		encap = append(encap, time.Since(t0))
		if err != nil {
			return err
		}
		ctLen = len(ct)
		t0 = time.Now()
		_, err = kem.Decapsulate(ct)
		decap = append(decap, time.Since(t0))
		if err != nil {
			return err
		}
	}
	for _, r := range []struct {
		op string
		s  []time.Duration
	}{{"keygen", kemKeygen}, {"encapsulate", encap}, {"decapsulate", decap}} {
		rows = append(rows, cryptoRow{alg: "ML-KEM-768", op: r.op, samples: r.s, pubBytes: len(kemPub), extraBytes: ctLen})
	}

	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write([]string{"algorithm", "operation", "iterations", "mean_us", "median_us", "min_us", "max_us", "public_key_bytes", "signature_bytes", "ciphertext_bytes"})
	fmt.Printf("%-20s %-12s %6s %12s %12s %12s\n", "算法", "操作", "次数", "平均(µs)", "中位(µs)", "最小(µs)")
	for _, r := range rows {
		mean, median, lo, hi := summarize(r.samples)
		_ = w.Write([]string{
			r.alg, r.op, strconv.Itoa(len(r.samples)),
			us(mean), us(median), us(lo), us(hi),
			strconv.Itoa(r.pubBytes), strconv.Itoa(r.sigBytes), strconv.Itoa(r.extraBytes),
		})
		fmt.Printf("%-20s %-12s %6d %12s %12s %12s\n", r.alg, r.op, len(r.samples), us(mean), us(median), us(lo))
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}

	meta := map[string]any{
		"generated_at":  time.Now().UTC().Format(time.RFC3339),
		"go_version":    runtime.Version(),
		"os_arch":       runtime.GOOS + "/" + runtime.GOARCH,
		"logical_cpus":  runtime.NumCPU(),
		"message_bytes": *msgSize,
		"context":       ctx,
		"signing_mode":  "deterministic",
		"note":          "单线程顺序测量；验签耗时包含公钥解析",
		"modules":       moduleVersions(),
	}
	metaPath := strings.TrimSuffix(*out, filepath.Ext(*out)) + ".meta.json"
	mb, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(metaPath, append(mb, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "已写入 %s 和 %s\n", *out, metaPath)
	return nil
}

func summarize(s []time.Duration) (mean, median, lo, hi time.Duration) {
	sorted := append([]time.Duration(nil), s...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var total time.Duration
	for _, d := range sorted {
		total += d
	}
	n := len(sorted)
	median = sorted[n/2]
	if n%2 == 0 {
		median = (sorted[n/2-1] + sorted[n/2]) / 2
	}
	return total / time.Duration(n), median, sorted[0], sorted[n-1]
}

func us(d time.Duration) string {
	return strconv.FormatFloat(float64(d.Nanoseconds())/1e3, 'f', 1, 64)
}

// moduleVersions 返回与结果有关的依赖版本，写进元数据便于复现。
func moduleVersions() map[string]string {
	out := map[string]string{}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return out
	}
	for _, m := range info.Deps {
		if strings.Contains(m.Path, "circl") || strings.Contains(m.Path, "pebble") || strings.Contains(m.Path, "cbor") {
			out[m.Path] = m.Version
		}
	}
	return out
}
