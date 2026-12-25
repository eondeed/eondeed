package engine

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/consensus"
)

// 状态机报告“先前校验没有通过的区块重新校验通过了”时，引擎记一条警告，
// 里面有高度、轮次、区块和先前没有通过的原因。状态机自己不写日志，
// 引擎不接这个输出的话，这件事就没有人看得见。
func TestRecheckedBlockIsLoggedAsWarning(t *testing.T) {
	var buf bytes.Buffer
	e := New(nil, nil, nil, consensus.Config{}, slog.New(slog.NewTextHandler(&buf, nil)))
	id := codec.Sum("test/block", []byte("x"))
	e.execute([]consensus.Output{consensus.Rechecked{Height: 7, Round: 2, BlockID: id, Err: errors.New("磁盘读不出来")}})

	line := buf.String()
	for _, want := range []string{"level=WARN", "重新校验通过", "height=7", "round=2", "id=" + id.Short(), "磁盘读不出来"} {
		if !strings.Contains(line, want) {
			t.Errorf("日志里应当有 %q，实际：%s", want, line)
		}
	}
	if n := strings.Count(line, "\n"); n != 1 {
		t.Errorf("应当正好记一条日志，实际 %d 条：%s", n, line)
	}
}
