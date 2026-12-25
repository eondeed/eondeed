package types

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
)

// ParseAmount 解析金额。纯数字按最小单位解释；带 rwc 后缀时按 RWC 解释，
// 最多 6 位小数。例如 "1500000" 和 "1.5rwc" 是同一个数。
// 全程使用整数运算。
func ParseAmount(s string) (uint64, error) {
	orig := s
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, errors.New("金额为空")
	}
	if !strings.HasSuffix(s, "rwc") {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("金额无效: %q", s)
		}
		return v, nil
	}
	s = strings.TrimSpace(strings.TrimSuffix(s, "rwc"))
	whole, frac, _ := strings.Cut(s, ".")
	// 小数点两边至少一边有数字：只写单位、或者只有一个小数点的，不当作 0。
	if whole == "" && frac == "" {
		return 0, fmt.Errorf("金额无效: %q", orig)
	}
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 6 {
		return 0, errors.New("RWC 最多 6 位小数")
	}
	frac += strings.Repeat("0", 6-len(frac))
	w, err := strconv.ParseUint(whole, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return 0, errors.New("金额超出范围")
		}
		return 0, fmt.Errorf("金额无效: %q", orig)
	}
	f, err := strconv.ParseUint(frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("金额无效: %q", orig)
	}
	// 整数部分和小数部分合起来不超过 64 位才行，FormatAmount 能写出来的都能读回来。
	hi, lo := bits.Mul64(w, UnitsPerRWC)
	sum, carry := bits.Add64(lo, f, 0)
	if hi != 0 || carry != 0 {
		return 0, errors.New("金额超出范围")
	}
	return sum, nil
}

// FormatAmount 把最小单位格式化为 RWC，例如 1500000 显示为 "1.5 RWC"。
func FormatAmount(units uint64) string {
	whole, frac := units/UnitsPerRWC, units%UnitsPerRWC
	if frac == 0 {
		return fmt.Sprintf("%d RWC", whole)
	}
	s := strings.TrimRight(fmt.Sprintf("%06d", frac), "0")
	return fmt.Sprintf("%d.%s RWC", whole, s)
}
