// Package engine 决定“谁在什么时候出块”。
//
// 链本身（internal/chain）只负责组块、校验和提交，不关心区块是怎么被
// 确认的。本包通过 App 接口驱动它。单节点阶段的实现是 Solo：按固定间隔
// 自己组块、自己提交。多节点阶段换成 BFT 引擎，App 接口不变。
package engine

import (
	"context"
	"log/slog"
	"time"

	"eondeed/internal/types"
)

// App 是出块引擎对链的全部要求。
type App interface {
	// BuildBlock 在当前链头之上组一个候选区块。
	BuildBlock(proposer types.Address, nowMs int64) (*types.Block, error)
	// CommitBlock 校验（如果不是本节点刚组出的）并提交区块。
	CommitBlock(b *types.Block) error
}

// Engine 驱动出块，直到 ctx 取消或遇到无法继续的错误。
type Engine interface {
	Run(ctx context.Context) error
}

// Solo 是单节点定时出块引擎。没有交易时照常出空块。
type Solo struct {
	App      App
	Proposer types.Address
	Interval time.Duration
	Log      *slog.Logger
}

// Run 实现 Engine。
func (s *Solo) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			b, err := s.App.BuildBlock(s.Proposer, now.UnixMilli())
			if err != nil {
				return err
			}
			if err := s.App.CommitBlock(b); err != nil {
				return err
			}
			if s.Log != nil {
				s.Log.Info("出块",
					"height", b.Header.Height,
					"txs", len(b.Txs),
					"bytes", b.TxBytes(),
					"id", b.Header.ID().Short(),
					"state", b.Header.StateRoot.Short())
			}
		}
	}
}
