package codec

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

type sample struct {
	_    struct{} `cbor:",toarray"`
	A    uint64
	Name string
	Data []byte
	H    Hash
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGoldenEncoding(t *testing.T) {
	var h Hash
	for i := range h {
		h[i] = byte(i)
	}
	v := sample{A: 1000, Name: "rwa", Data: []byte{1, 2, 3}, H: h}
	got, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	// 84                4 元素数组
	// 19 03e8           无符号整数 1000
	// 63 727761         文本 "rwa"
	// 43 010203         字节串
	// 58 30 00..2f      48 字节字节串
	want := "84" + "1903e8" + "63727761" + "43010203" + "5830" + hex.EncodeToString(h[:])
	if hex.EncodeToString(got) != want {
		t.Fatalf("编码不符\n得到 %x\n期望 %s", got, want)
	}
	var back sample
	if err := Unmarshal(got, &back); err != nil {
		t.Fatal(err)
	}
	if back.A != v.A || back.Name != v.Name || !bytes.Equal(back.Data, v.Data) || back.H != v.H {
		t.Fatal("解码结果与原值不同")
	}
}

func TestNilAndEmptyEncodeTheSame(t *testing.T) {
	a := MustMarshal(sample{Data: nil})
	b := MustMarshal(sample{Data: []byte{}})
	if !bytes.Equal(a, b) {
		t.Fatal("nil 和空字节串的编码应相同")
	}
}

func TestStrictDecodingRejects(t *testing.T) {
	zeros := hex.EncodeToString(make([]byte, 48))
	cases := map[string]string{
		// 1000 用 4 字节整数编码，不是最短形式。
		"非最短整数": "84" + "1a000003e8" + "60" + "40" + "5830" + zeros,
		// 字节串字段写成 null。
		"null 代替空字节串": "84" + "00" + "60" + "f6" + "5830" + zeros,
		// 多一个元素。
		"多余字段": "85" + "00" + "60" + "40" + "5830" + zeros + "00",
		// 少一个元素。
		"缺少字段": "83" + "00" + "60" + "40",
		// 尾随字节。
		"尾随字节": "84" + "00" + "60" + "40" + "5830" + zeros + "00",
		// 不定长数组。
		"不定长数组": "9f" + "00" + "60" + "40" + "5830" + zeros + "ff",
		// 哈希只有 47 字节。
		"哈希长度不对": "84" + "00" + "60" + "40" + "582f" + zeros[:94],
		// 带标签的值。
		"带标签": "84" + "c100" + "60" + "40" + "5830" + zeros,
		// 浮点数。
		"浮点数": "84" + "f93c00" + "60" + "40" + "5830" + zeros,
	}
	for name, h := range cases {
		var v sample
		if err := Unmarshal(mustHex(t, h), &v); err == nil {
			t.Errorf("%s：应当被拒绝", name)
		}
	}
}

func TestNonCanonicalIsReported(t *testing.T) {
	zeros := hex.EncodeToString(make([]byte, 48))
	var v sample
	err := Unmarshal(mustHex(t, "84"+"1903e8"+"60"+"40"+"5830"+zeros), &v)
	if err != nil {
		t.Fatalf("规范输入不应失败: %v", err)
	}
	err = Unmarshal(mustHex(t, "84"+"1a000003e8"+"60"+"40"+"5830"+zeros), &v)
	if !errors.Is(err, ErrNonCanonical) {
		t.Fatalf("应返回 ErrNonCanonical，得到 %v", err)
	}
}

func TestSumDomainSeparation(t *testing.T) {
	a := Sum("tag-a", []byte("data"))
	b := Sum("tag-b", []byte("data"))
	if a == b {
		t.Fatal("不同用途标识应得到不同哈希")
	}
	// 分段方式不同，哈希也必须不同。
	c := Sum("t", []byte("ab"), []byte("c"))
	d := Sum("t", []byte("a"), []byte("bc"))
	e := Sum("t", []byte("abc"))
	if c == d || c == e || d == e {
		t.Fatal("不同分段应得到不同哈希")
	}
	if Sum("t", []byte("x")) != Sum("t", []byte("x")) {
		t.Fatal("相同输入应得到相同哈希")
	}
}

func TestSumKnownAnswer(t *testing.T) {
	// 用途标识 "t"、一段数据 "abc" 的输入字节为
	// 01 74 0000000000000003 616263，其 SHA3-384 由 OpenSSL 独立算出。
	got := Sum("t", []byte("abc")).String()
	want := sha3Of(t, "01"+"74"+"0000000000000003"+"616263")
	if got != want {
		t.Fatalf("哈希不符\n得到 %s\n期望 %s", got, want)
	}
}

func TestHashText(t *testing.T) {
	h := Sum("t", []byte("x"))
	text, _ := h.MarshalText()
	var back Hash
	if err := back.UnmarshalText(text); err != nil {
		t.Fatal(err)
	}
	if back != h {
		t.Fatal("十六进制往返不一致")
	}
	if _, err := ParseHash("abcd"); err == nil {
		t.Fatal("长度不足应报错")
	}
}
