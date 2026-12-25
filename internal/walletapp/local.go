package walletapp

import (
	"errors"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/types"
)

// Contact 是地址簿里的一条记录。地址簿只存在本机，用来给地址起名字，
// 并记下哪些地址是自己通过别的渠道核对过的。
type Contact struct {
	Address types.Address `json:"address"`
	Label   string        `json:"label"`
	// Verified 表示用户已经通过别的渠道（当面、电话、合同）核对过这个地址。
	Verified  bool   `json:"verified"`
	Note      string `json:"note,omitempty"`
	UpdatedMs int64  `json:"updated_ms"`
}

func (s *Service) loadBook() ([]Contact, error) {
	var list []Contact
	if err := readJSON(s.path("addressbook.json"), &list); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, AsError(err)
	}
	return list, nil
}

// BookList 返回地址簿，按名字排序。
func (s *Service) BookList() ([]Contact, error) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	list, err := s.loadBook()
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []Contact{}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Label < list[j].Label })
	return list, nil
}

// BookPut 新增或更新一条记录，以地址为准。
func (s *Service) BookPut(c Contact) (*Contact, error) {
	c.Label = strings.TrimSpace(c.Label)
	c.Note = strings.TrimSpace(c.Note)
	if c.Address.IsZero() {
		return nil, errf(CodeInvalid, "地址不能为空")
	}
	if c.Label == "" || len([]rune(c.Label)) > 40 {
		return nil, errf(CodeInvalid, "名字不能为空，也不能超过 40 个字")
	}
	if len([]rune(c.Note)) > 200 {
		return nil, errf(CodeInvalid, "备注不能超过 200 个字")
	}
	c.UpdatedMs = time.Now().UnixMilli()
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	list, err := s.loadBook()
	if err != nil {
		return nil, err
	}
	found := false
	for i := range list {
		if list[i].Address == c.Address {
			list[i], found = c, true
		}
	}
	if !found {
		list = append(list, c)
	}
	if err := writeJSON(s.path("addressbook.json"), list, 0o600); err != nil {
		return nil, AsError(err)
	}
	return &c, nil
}

// BookRemove 删掉一条记录。
func (s *Service) BookRemove(addr types.Address) error {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	list, err := s.loadBook()
	if err != nil {
		return err
	}
	out := list[:0]
	for _, c := range list {
		if c.Address != addr {
			out = append(out, c)
		}
	}
	return save(s.path("addressbook.json"), out)
}

// 活动的状态。
const (
	ActivityPending   = "pending"
	ActivityConfirmed = "confirmed"
	// ActivityRejected：节点拒绝了，交易没有上链。
	ActivityRejected = "rejected"
	// ActivityUnknown：已经发出或正要发出，还没有得到节点的答复。连接断了、
	// 钱包中途被关掉，都会停在这个状态。
	ActivityUnknown = "unknown"
)

// Activity 是这个钱包提交过的一笔交易。只存在本机。
type Activity struct {
	TxID codec.Hash `json:"txid"`
	// ChainID、Nonce 用来判断一笔结果未知的交易还有没有可能上链。
	ChainID string         `json:"chain_id,omitempty"`
	Nonce   uint64         `json:"nonce"`
	Kind    string         `json:"kind"`
	Account string         `json:"account"`
	Sender  types.Address  `json:"sender"`
	To      *types.Address `json:"to,omitempty"`
	Amount  *Amount        `json:"amount,omitempty"`
	AssetID *codec.Hash    `json:"asset_id,omitempty"`
	Tier    string         `json:"tier,omitempty"`
	Fee     Amount         `json:"fee"`
	Size    int            `json:"size"`
	SigAlgs []string       `json:"sig_algs"`
	TimeMs  int64          `json:"time_ms"`
	Status  string         `json:"status"`
	Height  uint64         `json:"height,omitempty"`
	Error   string         `json:"error,omitempty"`
	// NoReply 表示提交后没有得到节点的答复，而且还没有把后来的结果告诉用户。
	// 有这样的交易时，下一次签名之前要提醒。
	NoReply bool `json:"no_reply,omitempty"`
	// ErrorEN 是 Error 的英文，列出时现算，不存盘。
	ErrorEN string `json:"error_en,omitempty"`
}

// maxActivity 是活动记录保留的条数。
const maxActivity = 2000

func (s *Service) loadActivity() ([]Activity, error) {
	var list []Activity
	if err := readJSON(s.path("activity.json"), &list); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, AsError(err)
	}
	return list, nil
}

// record 把一笔活动放到记录的最前面。
//
// 同样的内容用同样的 Nonce 再发一次，签出来的是同一笔交易（签发除外，它每次用新的盐）。
// 这时只留新的一条。
func (s *Service) record(a Activity) error {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	list, err := s.loadActivity()
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(old Activity) bool { return old.TxID == a.TxID })
	list = append([]Activity{a}, list...)
	if len(list) > maxActivity {
		list = list[:maxActivity]
	}
	return save(s.path("activity.json"), list)
}

// settle 更新一笔活动的状态。
func (s *Service) settle(id codec.Hash, status string, height uint64) (*Activity, error) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	list, err := s.loadActivity()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].TxID == id && list[i].Status != ActivityRejected {
			list[i].Status, list[i].Height, list[i].Error = status, height, ""
			if err := writeJSON(s.path("activity.json"), list, 0o600); err != nil {
				return nil, AsError(err)
			}
			a := list[i]
			return &a, nil
		}
	}
	return nil, nil
}

// ActivityList 返回活动记录，最新的在前。account 不为空时只返回这个账户的。
func (s *Service) ActivityList(account string, limit int) ([]Activity, error) {
	s.fileMu.Lock()
	list, err := s.loadActivity()
	s.fileMu.Unlock()
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > maxActivity {
		limit = 200
	}
	out := make([]Activity, 0, min(limit, len(list)))
	for _, a := range list {
		if account != "" && a.Account != account {
			continue
		}
		a.ErrorEN = english(a.Error)
		if out = append(out, a); len(out) == limit {
			break
		}
	}
	return out, nil
}

// pendingActivity 返回还没有确认结果的活动的交易 ID。启动后用它接着等确认。
func (s *Service) pendingActivity() []codec.Hash {
	s.fileMu.Lock()
	list, _ := s.loadActivity()
	s.fileMu.Unlock()
	var out []codec.Hash
	for _, a := range list {
		if a.Status == ActivityPending || a.Status == ActivityUnknown {
			out = append(out, a.TxID)
		}
	}
	return out
}

// save 写一个只给本人读的 JSON 文件。成功时返回的是真正的 nil：
// 把 (*Error)(nil) 直接当 error 返回，调用方会把它当成出错。
func save(path string, v any) error {
	if err := writeJSON(path, v, 0o600); err != nil {
		return AsError(err)
	}
	return nil
}
