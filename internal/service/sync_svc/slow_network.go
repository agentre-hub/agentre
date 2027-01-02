package sync_svc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件管「请求慢、应答可能送不到」带来的几件事。这里的状态都由 syncing 保护。

// uploadError 是一次上行没有拿到应答：可能没送到，也可能 server 已经落库、只是应答丢了。
type uploadError struct{ err error }

func (e *uploadError) Error() string { return e.err.Error() }
func (e *uploadError) Unwrap() error { return e.err }

// adaptiveLimit 是一次请求带多少条。请求失败就减半，成功再翻倍放回上限：一批在时限内传不完时，
// 原样重试永远传不完。零值按上限算。
type adaptiveLimit struct{ current int }

func (l *adaptiveLimit) get(ceiling int) int {
	if l.current <= 0 || l.current > ceiling {
		return ceiling
	}
	return l.current
}

// failed 按这一次实际带的条数减半。
func (l *adaptiveLimit) failed(sent int) { l.current = max(1, sent/2) }

func (l *adaptiveLimit) succeeded(ceiling int) { l.current = min(ceiling, l.get(ceiling)*2) }

// pullDespite 在上行没成时照样把别人的改动拉下来，否则上行一直不通，这台机器也就一直收不到
// 东西。本机还没上行的修改不会被盖掉（heldByQueuedEdit）。
//
// 只在确定没有超过墓碑窗口时才拉：超窗口只有上行那一刻认得出来，而一次完整下行会让 server
// 刷新窗口，随后的上行就可能把已经回收的删除推回去。
func (s *service) pullDespite(ctx context.Context, accountID int64, flushErr error) {
	var upload *uploadError
	if !errors.As(flushErr, &upload) {
		return
	}
	st, err := s.loadCursor(ctx, accountID)
	if err != nil || st.LastSuccessAt <= 0 || s.now()-st.LastSuccessAt > TombstoneWindow.Milliseconds() {
		return
	}
	if _, err := s.pull(ctx, accountID); err != nil {
		logger.Ctx(ctx).Debug("sync_svc.pullDespite: download failed as well", zap.Error(err))
	}
}

// requestEditSync 安排一轮同步把刚入队的改动送出去。还没开跑的那一轮会带上它，就不再另排：
// 网络慢时每次编辑各排一轮，会变成一串接连超时的请求。
func (s *service) requestEditSync(ctx context.Context, kind string) {
	s.mu.Lock()
	queued := s.editSyncQueued
	s.editSyncQueued = true
	s.mu.Unlock()
	if queued {
		return
	}
	s.background(func() {
		err := s.syncOnceStarting(ctx, false, func() {
			s.mu.Lock()
			s.editSyncQueued = false
			s.mu.Unlock()
		})
		if err != nil {
			logger.Ctx(ctx).Debug("sync_svc.requestEditSync: push failed, staying queued",
				zap.String("kind", kind), zap.Error(err))
		}
	})
}

// contentDigest 是一份载荷的内容摘要：键序与空白不算（server 的 JSON 列会改它们）。
type contentDigest [sha256.Size]byte

func digestOf(payload json.RawMessage) (contentDigest, bool) {
	var v any
	if json.Unmarshal(payload, &v) != nil {
		return contentDigest{}, false
	}
	canonical, err := json.Marshal(v)
	if err != nil {
		return contentDigest{}, false
	}
	return sha256.Sum256(canonical), true
}

// rememberUnanswered 记下一批没拿到应答的上行内容。只留摘要：供应商的正文里有密钥。
func (s *service) rememberUnanswered(items []syncwire.PushItem) {
	if s.unanswered == nil {
		s.unanswered = map[string]map[contentDigest]bool{}
	}
	for _, item := range items {
		digest, ok := digestOf(item.Payload)
		if !ok {
			continue
		}
		key := rowKey(item.Kind, item.SyncID)
		if s.unanswered[key] == nil {
			s.unanswered[key] = map[contentDigest]bool{}
		}
		s.unanswered[key][digest] = true
	}
}

// overwroteOurOwn 报告一条冲突盖掉的是不是本机先前那次没拿到应答的上行：那次其实已经落库。
func (s *service) overwroteOurOwn(p *pending, res syncwire.PushResult, self devicefp.LastWriter) bool {
	if devicefp.LastWriter(res.OverwrittenOriginFingerprint) != self {
		return false
	}
	digest, ok := digestOf(res.OverwrittenPayload)
	return ok && s.unanswered[rowKey(p.kind, p.syncID)][digest]
}

// adoptVersions 让请求还在路上时新入队的改动接在刚受理的那一版上。它们入队时行上还是旧版本号，
// 照原样上行会被当成跟自己冲突。versions 是 rowKey → 刚受理的版本。
func (s *service) adoptVersions(ctx context.Context, accountID int64, versions map[string]int64) error {
	rows, err := syncqueue_repo.OutboundQueue().ListByAccount(ctx, accountID)
	if err != nil {
		return err
	}
	stale := map[int64][]int64{}
	for _, row := range rows {
		version, ok := versions[rowKey(row.EntityType, row.EntitySyncID)]
		if ok && row.BaseVersion != version {
			stale[version] = append(stale[version], row.ID)
		}
	}
	for version, ids := range stale {
		if err := syncqueue_repo.OutboundQueue().SetBaseVersion(ctx, ids, version); err != nil {
			return err
		}
	}
	return nil
}
