package scan

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"eondeed/internal/rpc"
)

// Source 是索引需要的节点接口。*rpc.Client 满足它。
type Source interface {
	Call(method string, params, result any) error
}

// Event 是推给前端的一条消息。
type Event struct {
	// Name 是 block 或 reset。
	Name string
	Data any
}

// Hub 把事件分发给所有订阅者。订阅者处理不过来时丢弃它的消息，不拖住别人：
// 前端收到任何一条都会去重新取数据，丢几条没有影响。
type Hub struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

// NewHub 返回一个空的分发器。
func NewHub() *Hub { return &Hub{subs: map[chan Event]struct{}{}} }

// Subscribe 登记一个订阅者。用完后必须调用返回的函数取消。
func (h *Hub) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 16)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

// Publish 把事件发给所有订阅者。
func (h *Hub) Publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Follower 跟随一个节点，把新区块加进索引。
type Follower struct {
	Src   Source
	Index *Index
	Hub   *Hub
	Log   *slog.Logger
	// Poll 是追上链头之后两次查询之间的间隔，默认 500 毫秒。
	Poll time.Duration

	mu     sync.RWMutex
	status rpc.Status // 最近一次取到的节点状态
	err    error      // 最近一次同步出的错，成功后清空
}

// Status 返回最近一次取到的节点状态，以及最近一次同步是否出错。
func (f *Follower) Status() (rpc.Status, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.status, f.err
}

func (f *Follower) setErr(err error) {
	f.mu.Lock()
	changed := (f.err == nil) != (err == nil)
	f.err = err
	f.mu.Unlock()
	if changed && f.Log != nil {
		if err != nil {
			f.Log.Warn("同步中断", "err", err)
		} else {
			f.Log.Info("同步恢复")
		}
	}
}

// Run 一直同步到 ctx 结束。节点连不上时每隔一会儿重试。
func (f *Follower) Run(ctx context.Context) {
	poll := f.Poll
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	for {
		caughtUp, err := f.Step()
		f.setErr(err)
		wait := poll
		switch {
		case err != nil:
			wait = 2 * time.Second
		case !caughtUp:
			wait = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// stepBatch 是一次 Step 最多处理的区块数。追赶很长的链时分批进行，
// 这样 Run 能及时响应退出。
const stepBatch = 256

// Step 做一轮同步：看一眼链头，把缺的区块补上。caughtUp 表示已追到链头。
func (f *Follower) Step() (caughtUp bool, err error) {
	var st rpc.Status
	if err := f.Src.Call(rpc.MethodStatus, nil, &st); err != nil {
		return false, err
	}
	f.mu.Lock()
	f.status = st
	f.mu.Unlock()

	_, genesis, _, ok := f.Index.Chain()
	if !ok || genesis != st.GenesisHash || st.Height < f.Index.Height() {
		// 第一次同步，或者节点换了一条链，或者同一条链被从头重放。
		if err := f.reset(); err != nil {
			return false, err
		}
	}

	for n := 0; n < stepBatch; n++ {
		next := f.Index.Height() + 1
		if next > st.Height {
			return true, nil
		}
		var rb rpc.Block
		if err := f.Src.Call(rpc.MethodBlock, rpc.BlockParam{Height: &next, Raw: true}, &rb); err != nil {
			return false, err
		}
		row, err := f.Index.Apply(&rb)
		if errors.Is(err, ErrChainChanged) {
			// 高度没有倒退，但区块接不上：链在两次查询之间被重置并且又长过了旧高度。
			if err := f.reset(); err != nil {
				return false, err
			}
			return false, nil
		}
		if err != nil {
			return false, err
		}
		// 追赶旧区块时不逐块通知，只在追到链头附近时才推送。
		if f.Hub != nil && st.Height-row.Height < 8 {
			f.Hub.Publish(Event{Name: "block", Data: row})
		}
	}
	return false, nil
}

func (f *Follower) reset() error {
	var p rpc.ChainParams
	if err := f.Src.Call(rpc.MethodParams, nil, &p); err != nil {
		return err
	}
	var st rpc.Status
	if err := f.Src.Call(rpc.MethodStatus, nil, &st); err != nil {
		return err
	}
	f.Index.Reset(p.ChainID, st.GenesisHash, p.Params, p.Validators)
	_, _, epoch, _ := f.Index.Chain()
	if f.Log != nil {
		f.Log.Info("开始同步", "chain_id", p.ChainID, "genesis", st.GenesisHash.Short(), "head", st.Height)
	}
	if f.Hub != nil {
		f.Hub.Publish(Event{Name: "reset", Data: map[string]any{"chain_id": p.ChainID, "epoch": epoch}})
	}
	return nil
}
