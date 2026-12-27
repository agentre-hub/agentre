package sync_svc

import (
	"cmp"
	"context"
	"slices"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
)

// reaskLimit 是一轮里最多重问多少个上次答「没保存」的会话。会话可能永远不保存，待定的只会越积
// 越多；取 server 一次查询的条数上限，每个周期因此至多为它们多发一次请求。
const reaskLimit = 500

// savedOnly 是「至少一端的会话保存到账号之后才能上行」的对象类型。它们不在每轮开头随别的类型
// 认领，而是由 claimSaved 问过账号之后才归入账号、上行；会话什么时候保存都不影响：还没确认
// 的下一轮照样在候选里。
type savedOnly interface {
	// candidates 列出还有东西可能要往 accountID 上传的存活行。
	candidates(ctx context.Context, accountID int64) ([]savedOnlyRow, error)
	// claim 把这些行归入 accountID，并记下它们已确认保存的那几端。
	claim(ctx context.Context, accountID int64, rows []savedOnlyRow) error
	// releaseUnversioned 把归了 accountID、账号却没有的行退回未归属。
	releaseUnversioned(ctx context.Context, accountID int64) error
}

type savedOnlyRow struct {
	localID int64
	syncID  string
	// claimed 是它已经归在这个账号里，version 是它在账号里的版本号；没归入的都是零值。
	claimed bool
	version int64
	// changed 是归入之后本机又改过、还没排去上行。
	changed bool
	ends    []sessionEnd
}

// sessionEnd 是一行引用的一条会话。
type sessionEnd struct {
	conversationID string
	// saved 是已确认保存在这个账号里。
	saved bool
}

// confirm 记下刚查到已保存的那几端，报告这一行现在要不要上行。
func (r *savedOnlyRow) confirm(saved map[string]bool) bool {
	push := r.claimed && r.changed
	for i := range r.ends {
		if end := &r.ends[i]; !end.saved && saved[end.conversationID] {
			end.saved, push = true, true
		}
	}
	return push
}

func (s *service) isSavedOnly(kind string) bool {
	_, ok := s.adapters[kind].(savedOnly)
	return ok
}

// claimSaved 认领会话已保存的那些行并排进出站队列（flushAgain 让这一轮就送出去）。排在完整的
// 下行之后：账号里已经有同一对的，本机那行已经改用账号里的同步标识，不再另推一条。
//
// retry 在周期同步与「立即重试」时为 true，那时才重问上次答「没保存」的会话；别的轮次只问没
// 问过的，否则每次本地编辑、每条通道信号都是一次请求。
//
// 问不到只记日志：它不能拖住别的对象的同步，下一轮再问。
func (s *service) claimSaved(ctx context.Context, accountID int64, retry bool) error {
	type candidates struct {
		kind string
		ad   savedOnly
		rows []savedOnlyRow
	}
	var all []candidates
	var unconfirmed []string
	for _, kind := range syncKinds {
		ad, ok := s.adapters[kind].(savedOnly)
		if !ok {
			continue
		}
		rows, err := ad.candidates(ctx, accountID)
		if err != nil {
			return err
		}
		all = append(all, candidates{kind: kind, ad: ad, rows: rows})
		for _, row := range rows {
			for _, end := range row.ends {
				if !end.saved {
					unconfirmed = append(unconfirmed, end.conversationID)
				}
			}
		}
	}
	saved, err := s.savedAmong(ctx, unconfirmed, retry)
	if err != nil {
		// 归入过的行有改动的照样上行，它们带的是之前确认过的那几端。
		logger.Ctx(ctx).Warn("sync_svc.claimSaved: asking which sessions are saved failed, the next round asks again",
			zap.Int("sessions", len(unconfirmed)), zap.Error(err))
	}
	for _, c := range all {
		if err := s.uploadConfirmed(ctx, accountID, c.kind, c.ad, c.rows, saved); err != nil {
			return err
		}
	}
	return nil
}

// uploadConfirmed 把一种对象里该上行的行排进队列并认领。
func (s *service) uploadConfirmed(
	ctx context.Context, accountID int64, kind string, ad savedOnly, rows []savedOnlyRow, saved map[string]bool,
) error {
	var uploads []savedOnlyRow
	var queue []*syncqueue_entity.OutboundQueueItem
	for _, row := range rows {
		if !row.confirm(saved) {
			continue
		}
		op := OpCreate
		if row.claimed {
			op = OpUpdate
		}
		built, err := s.buildQueueRows(ctx, accountID, LocalChange{
			Kind: kind, LocalID: row.localID, Op: op,
			Meta: syncmeta_entity.SyncMeta{SyncID: row.syncID, SyncAccountID: accountID, SyncVersion: row.version},
		})
		if err != nil {
			return err
		}
		uploads, queue = append(uploads, row), append(queue, built...)
	}
	if len(uploads) == 0 {
		return nil
	}
	// 同一个事务：只入了队而没认领，下一轮会按上一个账号确认过的那几端上行；只认领而没入队，
	// 就再也没有人推它们。
	if err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := syncqueue_repo.OutboundQueue().CreateMany(ctx, queue); err != nil {
			return err
		}
		return ad.claim(ctx, accountID, uploads)
	}); err != nil {
		return err
	}
	s.flushAgain = true
	logger.Ctx(ctx).Info("sync_svc.claimSaved: uploading rows whose sessions are saved",
		zap.String("kind", kind), zap.Int("count", len(uploads)))
	return nil
}

// savedAmong 问这些会话里哪些已保存。没问过的都问；上次答「没保存」的只在 retry 时重问，最久没
// 问的在前，一轮至多 reaskLimit 个。
func (s *service) savedAmong(ctx context.Context, conversationIDs []string, retry bool) (map[string]bool, error) {
	lookup, ok := s.getTransport().(SavedConversationLookup)
	if !ok {
		return nil, nil
	}
	var ask, again []string
	seen := map[string]bool{}
	for _, id := range conversationIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if _, asked := s.knownUnsaved[id]; !asked {
			ask = append(ask, id)
		} else if retry {
			again = append(again, id)
		}
	}
	slices.SortStableFunc(again, func(a, b string) int { return cmp.Compare(s.knownUnsaved[a], s.knownUnsaved[b]) })
	ask = append(ask, again[:min(len(again), reaskLimit)]...)
	if len(ask) == 0 {
		return nil, nil
	}
	saved, err := lookup.SavedConversations(ctx, ask)
	if err != nil {
		return nil, err
	}
	if s.knownUnsaved == nil {
		s.knownUnsaved = map[string]int64{}
	}
	s.savedLookups++
	for _, id := range ask {
		if saved[id] {
			delete(s.knownUnsaved, id)
		} else {
			s.knownUnsaved[id] = s.savedLookups
		}
	}
	return saved, nil
}
