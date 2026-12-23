package state

import (
	"sync"

	"eondeed/internal/codec"
)

// SigCache 记住最近验过签的交易，键是覆盖签名的 WID。
// 交易进入交易池时验一次，打包和重放区块时命中缓存就不再重复验签。
// 容量满后按先进先出淘汰。
//
// 缓存只按 WID 判断是否安全，依据是：WID 覆盖了正文和全部签名，而验签用的
// 公钥由发送者地址唯一确定（地址是公钥的哈希，登记后不可更换）。
type SigCache struct {
	mu   sync.Mutex
	set  map[codec.Hash]struct{}
	ring []codec.Hash
	next int
}

// NewSigCache 创建容量为 n 的缓存。n 不为正时返回 nil，表示不使用缓存。
func NewSigCache(n int) *SigCache {
	if n <= 0 {
		return nil
	}
	return &SigCache{set: make(map[codec.Hash]struct{}, n), ring: make([]codec.Hash, n)}
}

// Has 报告交易是否已验过签。对 nil 调用返回 false。
func (c *SigCache) Has(wid codec.Hash) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	_, ok := c.set[wid]
	c.mu.Unlock()
	return ok
}

// Add 记录一笔验签通过的交易。对 nil 调用无效果。
func (c *SigCache) Add(wid codec.Hash) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.set[wid]; ok {
		return
	}
	old := c.ring[c.next]
	if !old.IsZero() {
		delete(c.set, old)
	}
	c.ring[c.next] = wid
	c.set[wid] = struct{}{}
	c.next = (c.next + 1) % len(c.ring)
}
