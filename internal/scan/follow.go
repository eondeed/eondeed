package scan

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"eondeed/internal/codec"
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

	// stepMu 让同步一轮一轮地做：除了 Run，接口在回答前也可能来补一轮，见 CatchUp。
	stepMu sync.Mutex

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

// nearHead 是离链头多近算“跟得上”：这么近的区块逐块通知前端。
const nearHead = 8

// Step 做一轮同步：看一眼链头，把缺的区块补上。caughtUp 表示已追到链头。
func (f *Follower) Step() (caughtUp bool, err error) {
	f.stepMu.Lock()
	defer f.stepMu.Unlock()
	return f.step()
}

// CatchUp 在索引比 height 落后、一轮就补得上时马上补一轮，返回索引是否已经到了 height。
//
// 接口把节点的回答和索引里的内容放在一起给出去，而索引每隔 Poll 才看一次链头，
// 总比节点慢一点。节点说它在 height 上，接口就先让索引也到 height，两部分才对得上。
// 差得更多时（刚启动，或者在追一条很长的链）不在这里等。返回 false 时两部分对不上，
// 接口要在回答里说明，不能当作索引已经到了那里。
func (f *Follower) CatchUp(height uint64) bool {
	have := f.Index.Height()
	if have >= height {
		return true
	}
	if height-have > stepBatch {
		return false
	}
	f.stepMu.Lock()
	defer f.stepMu.Unlock()
	// 等锁的时候，别人可能已经补上了。
	if f.Index.Height() < height {
		// 出错不在这里处理：Run 的下一轮会遇到同样的错，由它记下来。
		_, _ = f.step()
	}
	return f.Index.Height() >= height
}

func (f *Follower) step() (caughtUp bool, err error) {
	var st rpc.Status
	if err := f.Src.Call(rpc.MethodStatus, nil, &st); err != nil {
		return false, err
	}
	f.mu.Lock()
	f.status = st
	f.mu.Unlock()

	_, genesis, _, ok := f.Index.Chain()
	height, last := f.Index.Head()
	// 高度相同、链头却不是同一块：同一份创世上的链被从头重放，正好又长到了这个高度。
	// 不比这一项的话，下面会当作已经追平，要等节点再出一块才看得出来。
	replayed := st.Height == height && height > 0 && st.BlockID != last
	if !ok || genesis != st.GenesisHash || st.Height < height || replayed {
		// 第一次同步，或者节点换了一条链，或者同一条链被从头重放。
		genesis, err := f.reset(st.Height)
		if err != nil {
			return false, err
		}
		if genesis != st.GenesisHash {
			// 取链头和取链参数之间节点换了链。刚才看到的链头不是这条链的，下一轮重新看。
			return false, nil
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
			if _, err := f.reset(st.Height); err != nil {
				return false, err
			}
			return false, nil
		}
		if err != nil {
			return false, err
		}
		// 追赶旧区块时不逐块通知，只在追到链头附近时才推送。
		if f.Hub != nil && st.Height-row.Height < nearHead {
			f.Hub.Publish(Event{Name: "block", Data: row})
		}
	}
	return false, nil
}

// reset 清空索引，换到节点现在的那条链上，返回它的创世哈希。head 只用来记日志。
//
// 链 ID、创世哈希、参数和验证者取自同一次 chain_params 的回答。分两次问再拼起来的话，
// 两次之间节点换了链，索引里就是一条链的名字和验证者配另一条链的创世和区块，
// 而且之后只比创世哈希，这个错不会自己纠正。
func (f *Follower) reset(head uint64) (codec.Hash, error) {
	var p rpc.ChainParams
	if err := f.Src.Call(rpc.MethodParams, nil, &p); err != nil {
		return codec.Hash{}, err
	}
	if p.GenesisHash.IsZero() {
		// 旧版本节点的 chain_params 里没有创世哈希，只能另问一次。这时至少要求
		// 两次回答说的是同一个链 ID。
		var st rpc.Status
		if err := f.Src.Call(rpc.MethodStatus, nil, &st); err != nil {
			return codec.Hash{}, err
		}
		if st.ChainID != p.ChainID {
			return codec.Hash{}, fmt.Errorf("节点在两次查询之间换了链：%s 变成 %s", p.ChainID, st.ChainID)
		}
		p.GenesisHash = st.GenesisHash
	}
	f.Index.Reset(p.ChainID, p.GenesisHash, p.Params, p.Validators)
	_, _, epoch, _ := f.Index.Chain()
	if f.Log != nil {
		f.Log.Info("开始同步", "chain_id", p.ChainID, "genesis", p.GenesisHash.Short(), "head", head)
	}
	if f.Hub != nil {
		f.Hub.Publish(Event{Name: "reset", Data: map[string]any{"chain_id": p.ChainID, "epoch": epoch}})
	}
	return p.GenesisHash, nil
}
