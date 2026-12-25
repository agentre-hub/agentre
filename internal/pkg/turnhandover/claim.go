package turnhandover

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// claim.go:从队列里领走消息(撤回、恢复、丢弃)。一条消息只会交给一处,领取结果按领取号留着,
// 应答丢了的界面重试能拿到同一份。

const (
	// keptClaims 是每条会话留着的领取结果数。
	keptClaims = 8
	// keptFinished 是每条会话记着的刚了结的消息编号数。
	keptFinished = 32
)

// 领取的范围,同线上 RuntimeCancelSteerRequest.scope。
const (
	// ScopeQueued 撤回排队中的:引擎确认撤得回才交出。
	ScopeQueued = "queued"
	// ScopeUndelivered 领走未发送的。
	ScopeUndelivered = "undelivered"
)

// maxCallerIDBytes 是调用方给的消息编号与领取号的长度上限。
const maxCallerIDBytes = 128

// ValidCallerID 报告调用方给的消息编号或领取号能不能用。
func ValidCallerID(id string) bool { return strings.TrimSpace(id) != "" && len(id) <= maxCallerIDBytes }

// MessageIDs 是 msgs 的编号,次序不变。
func MessageIDs(msgs []Message) []string {
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	return ids
}

// Claimed 是一次领取的结果。
type Claimed struct {
	// Messages 是交回内容的几条,按收下的先后;只丢弃时为空。
	Messages []Message
	// Removed 是这一次移除的编号,丢弃的也在内。
	Removed []string
	// More 表示还有符合条件的因为一个应答装不下而没有领走。
	More bool
}

func (c Claimed) clone() Claimed {
	c.Messages, c.Removed = slices.Clone(c.Messages), slices.Clone(c.Removed)
	return c
}

type claimResult struct {
	id  string
	got Claimed
}

type claimLog struct {
	// mu 让同一条会话上的领取一个一个来;向引擎撤回期间一直拿着。
	mu      sync.Mutex
	results []claimResult
}

func (t *Table[T]) claimLogOf(sessionID int64) *claimLog {
	t.mu.Lock()
	defer t.mu.Unlock()
	log := t.claims[sessionID]
	if log == nil {
		log = &claimLog{}
		if t.claims == nil {
			t.claims = map[int64]*claimLog{}
		}
		t.claims[sessionID] = log
	}
	return log
}

// Claim 同 ClaimPage,用于应答装得下任意多条的宿主。
func (t *Table[T]) Claim(sessionID int64, claimID string, take func() ([]Message, error)) ([]Message, error) {
	got, err := t.ClaimPage(sessionID, claimID, func() (Claimed, error) {
		msgs, err := take()
		return Claimed{Messages: msgs}, err
	})
	return got.Messages, err
}

// ClaimPage 执行一次领取:take 把拿得到的几条移出队列并交回。同一条会话上的领取串行,后到的那次在队列里
// 已经看不见先到的拿走的。claimID 非空时记下结果,同一个 claimID 再来直接交回它,不再执行 take;
// take 出错的不记。
func (t *Table[T]) ClaimPage(sessionID int64, claimID string, take func() (Claimed, error)) (Claimed, error) {
	log := t.claimLogOf(sessionID)
	log.mu.Lock()
	defer log.mu.Unlock()
	if claimID != "" {
		if i := slices.IndexFunc(log.results, func(r claimResult) bool { return r.id == claimID }); i >= 0 {
			return log.results[i].got.clone(), nil
		}
	}
	got, err := take()
	if err != nil || claimID == "" {
		return got, err
	}
	log.results = append(log.results, claimResult{claimID, got.clone()})
	if len(log.results) > keptClaims {
		log.results = slices.Delete(log.results, 0, len(log.results)-keptClaims)
	}
	return got, nil
}

// ClaimAll 一批一批地领到没有剩下的,交回领到的全部;每一批的领取号由 claimID 推出来,重试时走的是同一串,
// 领过的几批原样再拿一次。中途有一批没领成时,前几批已经离开执行端,照样交回;unanswered 认出的错误说明
// 不知道那一批领没领到,返回错误,让调用方带同一个 claimID 再来。
func ClaimAll(claimID string, claim func(claimID string) (Claimed, error), unanswered func(error) bool) (msgs []Message, err error) {
	for page := 1; ; page++ {
		id := claimID
		if page > 1 {
			id = fmt.Sprintf("%s/%d", claimID, page)
		}
		got, err := claim(id)
		if err != nil {
			if page == 1 || unanswered(err) {
				return nil, err
			}
			return msgs, nil
		}
		msgs = append(msgs, got.Messages...)
		if !got.More || len(got.Removed) == 0 {
			return msgs, nil
		}
	}
}

// Claimable 按收下的先后列出此刻能领的;ids 空 = 这一类的全部。
func (t *Table[T]) Claimable(sessionID int64, scope string, ids []string) (out []Message) {
	add := func(m Message) {
		if len(ids) == 0 || slices.Contains(ids, m.ID) {
			out = append(out, m)
		}
	}
	t.locked(sessionID, func(s *session[T]) {
		if scope == ScopeUndelivered {
			for _, it := range s.undelivered {
				add(it.Message)
			}
			return
		}
		for _, it := range s.items {
			if it.accepted {
				add(it.Message)
			}
		}
	})
	return out
}

// TakeUndelivered 移除并交回「未发送」里的几条(不点名 = 全部),按队列顺序。
func (t *Table[T]) TakeUndelivered(sessionID int64, ids ...string) (taken []Message) {
	t.locked(sessionID, func(s *session[T]) {
		taken = s.removeUndelivered(func(it *item) bool { return len(ids) == 0 || slices.Contains(ids, it.ID) })
	})
	return taken
}

// Used 报告一个消息编号在这条会话上是否已经用过:排队中、未发送,或刚了结。没收下的不算。
func (t *Table[T]) Used(sessionID int64, id string) (used bool) {
	t.locked(sessionID, func(s *session[T]) {
		used = s.find(id) != nil || s.indexUndelivered(id) >= 0 || slices.Contains(t.finished[sessionID], id)
	})
	return used
}

// keepFinished 把这一次了结的编号记下来。调用方持 t.mu。
func (t *Table[T]) keepFinished(sessionID int64, ids []string) {
	if len(ids) == 0 {
		return
	}
	kept := append(t.finished[sessionID], ids...)
	if len(kept) > keptFinished {
		kept = slices.Delete(kept, 0, len(kept)-keptFinished)
	}
	if t.finished == nil {
		t.finished = map[int64][]string{}
	}
	t.finished[sessionID] = kept
}
