package bench

import (
	"math/rand/v2"
	"testing"
)

// 百分位用最近秩：100 个数 1 到 100，第 p 百分位就是 p。
func TestLatencyOf(t *testing.T) {
	ms := make([]float64, 100)
	for i := range ms {
		ms[i] = float64(i + 1)
	}
	rand.New(rand.NewPCG(1, 2)).Shuffle(len(ms), func(i, j int) { ms[i], ms[j] = ms[j], ms[i] })
	l := latencyOf(ms)
	if l.N != 100 || l.P50 != 50 || l.P95 != 95 || l.P99 != 99 || l.Max != 100 || l.Mean != 50.5 {
		t.Fatalf("统计不对: %+v", l)
	}
	if one := latencyOf([]float64{7}); one.P50 != 7 || one.P95 != 7 || one.Max != 7 || one.N != 1 {
		t.Fatalf("只有一个数时各百分位都应是它: %+v", one)
	}
	if empty := latencyOf(nil); empty != (Latency{}) {
		t.Fatalf("没有数据时应全为 0: %+v", empty)
	}
	// 三个数：P50 是中间那个，P95 是最大的。
	if three := latencyOf([]float64{30, 10, 20}); three.P50 != 20 || three.P95 != 30 {
		t.Fatalf("三个数的百分位不对: %+v", three)
	}
}
