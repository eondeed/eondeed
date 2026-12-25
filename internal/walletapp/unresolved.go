package walletapp

import (
	"eondeed/internal/codec"
	"eondeed/internal/rpc"
)

// 本文件处理“提交后没有等到答复”的交易：连接断了，或者钱包中途被关掉、崩溃。
//
// 这时节点可能已经收到，也可能没有。用户多半会重新填一遍再发，而那是另一笔新交易：
// 上一笔其实已经生效的话，就会付两次款，或者签发两张仓单。所以下一次签名之前，
// 先向节点问清楚上一笔的情况，和摘要一起给用户看，由用户决定要不要再发。

// unresolved 返回这个账户没有等到答复、还要提醒用户的交易。Status 是现在向节点问到的结果：
//
//	confirmed  已经上链
//	pending    节点已收到，在交易池里
//	unknown    节点没有这一笔，但它的序号还没被用掉，别的节点收到了的话仍可能上链
//
// 序号已经被别的交易用掉的，不可能再上链，直接记成没有上链，不再提醒。
func (s *Service) unresolved(p *plan) ([]Activity, error) {
	s.fileMu.Lock()
	list, err := s.loadActivity()
	s.fileMu.Unlock()
	if err != nil {
		return nil, err
	}
	var out []Activity
	for _, a := range list {
		// 发给别的链的交易，这个节点答不了，也不会在这条链上生效。
		if !a.NoReply || a.Sender != p.entry.Address || a.ChainID != p.chainID {
			continue
		}
		var info rpc.Tx
		err := s.rpc().Call(rpc.MethodTx, rpc.TxParam{TxID: a.TxID}, &info)
		switch {
		case err == nil && info.Status == rpc.TxConfirmed:
			if _, err := s.settle(a.TxID, ActivityConfirmed, info.Height); err != nil {
				return nil, err
			}
			a.Status, a.Height, a.Error = ActivityConfirmed, info.Height, ""
		case err == nil:
			a.Status, a.Error = ActivityPending, ""
		case !isNotFound(err):
			return nil, nodeErr(err)
		case p.account.Nonce > a.Nonce:
			// 账户状态是在这次查询之前取的：用掉序号的要是这一笔，刚才就该查得到。
			if err := s.updateActivity(a.TxID, func(a *Activity) {
				a.Status, a.NoReply = ActivityRejected, false
				a.Error = "没有上链：它的序号已经被另一笔交易用掉"
			}); err != nil {
				return nil, err
			}
			continue
		default:
			a.Status = ActivityUnknown
		}
		out = append(out, a)
	}
	return out, nil
}

// told 记下用户已经知道这些交易的结果，之后不再提醒。结果仍然未知的不算。
func (s *Service) told(list []Activity) {
	for _, a := range list {
		if a.Status != ActivityUnknown {
			_ = s.updateActivity(a.TxID, func(a *Activity) { a.NoReply = false })
		}
	}
}

// updateActivity 改一条活动记录。没有这条记录时什么也不做。
func (s *Service) updateActivity(id codec.Hash, change func(*Activity)) error {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	list, err := s.loadActivity()
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].TxID == id {
			change(&list[i])
			return save(s.path("activity.json"), list)
		}
	}
	return nil
}
