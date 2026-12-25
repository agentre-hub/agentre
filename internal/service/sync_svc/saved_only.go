package sync_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
)

// savedOnly 是「会话保存到账号之后才能上行」的对象类型（今天只有会话关联）。它们不在每轮开头
// 随别的类型认领，而是由 claimSaved 问过账号之后才归入账号、上行；会话什么时候保存都不影响：
// 还没归入的行下一轮照样在候选里。
type savedOnly interface {
	// unclaimed 列出还不属于 accountID 的存活行。
	unclaimed(ctx context.Context, accountID int64) ([]savedOnlyRow, error)
	// claim 把这些行归入 accountID。
	claim(ctx context.Context, accountID int64, rows []savedOnlyRow) error
	// releaseUnversioned 把归了 accountID、账号却没有的行退回未归属。
	releaseUnversioned(ctx context.Context, accountID int64) error
}

type savedOnlyRow struct {
	localID        int64
	syncID         string
	conversationID string
}

// claimSaved 认领会话已保存的那些行并排进出站队列（flushAgain 让这一轮就送出去）。排在完整的
// 下行之后：账号里已经有同一对的，本机那行已经改用账号里的同步标识，不再另推一条。
//
// retry 在周期同步与「立即重试」时为 true，那时才重问上次答「没保存」的会话；别的轮次只问没
// 问过的，否则每次本地编辑、每条通道信号都是一次请求。
//
// 问不到只记日志：它不能拖住别的对象的同步，下一轮再问。
func (s *service) claimSaved(ctx context.Context, accountID int64, retry bool) error {
	for _, kind := range syncKinds {
		ad, ok := s.adapters[kind].(savedOnly)
		if !ok {
			continue
		}
		rows, err := ad.unclaimed(ctx, accountID)
		if err != nil {
			return err
		}
		saved, err := s.savedAmong(ctx, rows, retry)
		if err != nil {
			logger.Ctx(ctx).Warn("sync_svc.claimSaved: asking which sessions are saved failed, the next round asks again",
				zap.String("kind", kind), zap.Int("rows", len(rows)), zap.Error(err))
			continue
		}
		claimed := make([]savedOnlyRow, 0, len(rows))
		var queue []*syncqueue_entity.OutboundQueueItem
		for _, row := range rows {
			if !saved[row.conversationID] {
				continue
			}
			built, err := s.buildQueueRows(ctx, accountID, LocalChange{
				Kind: kind, LocalID: row.localID, Op: OpCreate,
				Meta: syncmeta_entity.SyncMeta{SyncID: row.syncID, SyncAccountID: accountID},
			})
			if err != nil {
				return err
			}
			claimed, queue = append(claimed, row), append(queue, built...)
		}
		if len(claimed) == 0 {
			continue
		}
		// 先入队再改归属：停在中间时这些行仍是候选，重复入队会折叠；反过来就再也没有人推它们。
		if err := syncqueue_repo.OutboundQueue().CreateMany(ctx, queue); err != nil {
			return err
		}
		if err := ad.claim(ctx, accountID, claimed); err != nil {
			return err
		}
		s.flushAgain = true
		logger.Ctx(ctx).Info("sync_svc.claimSaved: uploading rows whose sessions are saved",
			zap.String("kind", kind), zap.Int("count", len(claimed)))
	}
	return nil
}

// savedAmong 问这些行的会话里哪些已保存。答「没保存」的记下来，供非 retry 的轮次跳过。
func (s *service) savedAmong(ctx context.Context, rows []savedOnlyRow, retry bool) (map[string]bool, error) {
	lookup, ok := s.getTransport().(SavedConversationLookup)
	if !ok {
		return nil, nil
	}
	var ask []string
	seen := map[string]bool{}
	for _, row := range rows {
		id := row.conversationID
		if seen[id] || !retry && s.knownUnsaved[id] {
			continue
		}
		seen[id] = true
		ask = append(ask, id)
	}
	if len(ask) == 0 {
		return nil, nil
	}
	saved, err := lookup.SavedConversations(ctx, ask)
	if err != nil {
		return nil, err
	}
	if s.knownUnsaved == nil {
		s.knownUnsaved = map[string]bool{}
	}
	for _, id := range ask {
		if saved[id] {
			delete(s.knownUnsaved, id)
		} else {
			s.knownUnsaved[id] = true
		}
	}
	return saved, nil
}
