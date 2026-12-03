package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件管载荷带密钥的对象（carriesKey，今天只有供应商）。它们的 key 只住钥匙串，而钥匙串
// 与 SQLite 不能同进同退，所以落地与上行各多一条规矩：
//
//   - **落地**：动手之前先在暂缓队列留一条不带正文的标记（账号的这一版还没落地），整版
//     落地并记下版本号之后才撤掉。失败、或应用停在中间任何一步，标记都在；正文从账号重新
//     取，绝不用本机留着的副本。
//   - **上行**：有标记的行，本地增改一律不上行（删除照发）。账号那一版真正写入之前，没上行的
//     改动先记进「没能同步的改动」。没有标记但本机没有 key 的，先确认账号那一版也没有。
//
// 标记不按 30 天回收：账号那份完好，没有用户写的东西要丢弃；回收了只会让本机永远停在旧版，
// 还放行本地编辑去盖掉账号那一版。它留到这一行落地、收到更新的版本或删除为止。

// carriesKey 报告这个 kind 的载荷带不带密钥：与 syncwire.GuardPayload 放行 api_key 的范围一致。
func carriesKey(kind string) bool { return slices.Contains(keyedKinds, kind) }

var keyedKinds = []string{syncwire.KindLLMProvider}

// keyedAdapter 是带密钥的对象类型在 adapter 之外多给的。
type keyedAdapter interface {
	// keyStoreReady 报告这一行的密钥现在读不读得了。读不了就落不了地，也不必去取正文。
	keyStoreReady(ctx context.Context, syncID string) error
}

func (s *service) keyStoreReady(ctx context.Context, kind, syncID string) error {
	if ad, ok := s.adapters[kind].(keyedAdapter); ok {
		return ad.keyStoreReady(ctx, syncID)
	}
	return nil
}

func rowKey(kind, syncID string) string { return kind + ":" + syncID }

// enqueueInbound 是写暂缓队列的**唯一**入口：带密钥的对象不存正文，其它对象照存。
func (s *service) enqueueInbound(ctx context.Context, accountID int64, in *inbound) error {
	stored := *in
	if carriesKey(in.Kind) {
		stored.Payload = nil
	} else if len(in.Payload) > 0 {
		stored.Payload = json.RawMessage(withoutProviderKey(in.Kind, string(in.Payload)))
	}
	body, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	return syncqueue_repo.InboundQueue().ReplaceForEntity(ctx, &syncqueue_entity.InboundQueueItem{
		SyncAccountID: accountID,
		EntityType:    in.Kind,
		EntitySyncID:  in.SyncID,
		PayloadJSON:   string(body),
		ReceivedAt:    s.now(),
	})
}

func (s *service) release(ctx context.Context, accountID int64, in *inbound) error {
	return syncqueue_repo.InboundQueue().DeleteByEntity(ctx, accountID, in.Kind, in.SyncID)
}

// 标记里两个不是版本号的值。
const (
	// versionUnknown 不知道账号现在是哪一版：换了历史（forgetHeldVersions），或标记读不出来。
	versionUnknown int64 = 0
	// versionAbsent 账号里没有它，而本机这份又没有 key（dropAbsent）。
	versionAbsent int64 = -1
)

// heldRows 列出本机还没落地的带密钥的行（含没落地的墓碑）。读不出来的标记按 versionUnknown 算。
func (s *service) heldRows(ctx context.Context, accountID int64) ([]*inbound, error) {
	rows, err := syncqueue_repo.InboundQueue().ListByTypes(ctx, accountID, keyedKinds)
	if err != nil {
		return nil, err
	}
	out := make([]*inbound, 0, len(rows))
	for _, row := range rows {
		in := &inbound{}
		if err := json.Unmarshal([]byte(row.PayloadJSON), in); err != nil {
			in = &inbound{}
		}
		in.Kind, in.SyncID, in.Payload = row.EntityType, row.EntitySyncID, nil
		out = append(out, in)
	}
	return out, nil
}

// heldSet 是 heldRows 按 rowKey 的集合。
func (s *service) heldSet(ctx context.Context, accountID int64) (map[string]bool, error) {
	rows, err := s.heldRows(ctx, accountID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(rows))
	for _, in := range rows {
		out[rowKey(in.Kind, in.SyncID)] = true
	}
	return out, nil
}

// forgetHeldVersions 清掉标记里的版本号：换了一套历史，它们指的就不是同一版了。标记本身留着
// ——快照可能中途被打断，这期间本机那一行仍然不能上行。墓碑不动：删除不因换历史而撤销。
func (s *service) forgetHeldVersions(ctx context.Context, accountID int64) error {
	rows, err := s.heldRows(ctx, accountID)
	if err != nil {
		return err
	}
	for _, in := range rows {
		if in.IsTombstone() || in.Version == versionUnknown {
			continue
		}
		in.Version = versionUnknown
		if err := s.enqueueInbound(ctx, accountID, in); err != nil {
			return err
		}
	}
	return nil
}

// applyKeyed 落地带密钥的一版。次序不能改：本地改动先记下（要读钥匙串，读不了就什么都不动，
// 改动还完好、留在出站队列）；标记先于写入；版本号记下之后才撤标记。
func (s *service) applyKeyed(
	ctx context.Context, accountID int64, ad adapter, in *inbound, resolved map[string]int64,
) (landing, string, error) {
	deleting, err := s.setAsideEdits(ctx, accountID, in, syncqueue_entity.ReasonOverwritten)
	if err != nil {
		return landingUnchanged, "", err
	}
	if deleting {
		// 用户刚在本机删掉它、删除还没上行：落地会把它建回来（R6）。等删除上行。
		return landingDeferred, "", nil
	}
	if err := s.enqueueInbound(ctx, accountID, in); err != nil {
		return landingUnchanged, "", err
	}
	if err := ad.apply(ctx, in, resolved); err != nil {
		return landingUnchanged, "", err
	}
	if err := s.saveInboundMeta(ctx, accountID, in); err != nil {
		return landingApplied, "", err
	}
	return landingApplied, "", s.release(ctx, accountID, in)
}

// setAsideEdits 在账号那一版写入之前，把这一行还没上行的本地改动记进「没能同步的改动」并
// 出队：写入之后本机就读不到它了，再上行的只会是账号自己那一份。记录里不留 key
// （stampLostChange）。
//
// 认领、重推这类「新建」不是用户的改动；内容与来的这一版一样时只出队、不记。
// 有一条删除还没上行时返回 true，队列不动。
func (s *service) setAsideEdits(
	ctx context.Context, accountID int64, in *inbound, reason string,
) (bool, error) {
	rows, err := syncqueue_repo.OutboundQueue().ListByAccount(ctx, accountID)
	if err != nil {
		return false, err
	}
	var edit *pending
	for _, p := range collapseQueue(rows) {
		if p.kind == in.Kind && p.syncID == in.SyncID {
			edit = p
		}
	}
	if edit == nil {
		return false, nil
	}
	if edit.op == OpDelete {
		return true, nil
	}
	out, err := s.adapters[in.Kind].load(ctx, in.SyncID)
	if err != nil {
		return false, err
	}
	if out != nil && (edit.op != OpCreate || !sameWithoutKey(in.Kind, out.Payload, in.Payload)) {
		if err := s.recordLostChange(ctx, accountID, &syncqueue_entity.LostChange{
			EntityType:          in.Kind,
			EntitySyncID:        in.SyncID,
			BaseVersion:         edit.baseVersion,
			Reason:              reason,
			PayloadJSON:         string(out.Payload),
			ScopeSyncID:         out.ScopeSyncID,
			AgentredFingerprint: out.AgentredFingerprint,
			OriginDevice:        originDeviceOf(in.OriginFingerprint),
			OccurredAt:          s.now(),
		}); err != nil {
			return false, err
		}
		logger.Ctx(ctx).Info("sync_svc.setAsideEdits: unsent local edit kept as a lost change",
			zap.String("kind", in.Kind), zap.String("syncId", in.SyncID), zap.String("reason", reason))
	}
	return false, s.dropQueueRows(ctx, edit.queueIDs)
}

// sameWithoutKey 比较两份载荷除密钥以外的内容。
func sameWithoutKey(kind string, a, b json.RawMessage) bool {
	var left, right any
	if json.Unmarshal([]byte(withoutProviderKey(kind, string(a))), &left) != nil ||
		json.Unmarshal([]byte(withoutProviderKey(kind, string(b))), &right) != nil {
		return false
	}
	return reflect.DeepEqual(left, right)
}

// keylessPayload 报告一份解得开的载荷里没有 key；解不开的不算，它可能带着。
func keylessPayload(payload json.RawMessage) bool {
	var p syncwire.LLMProviderPayload
	return json.Unmarshal(payload, &p) == nil && p.APIKey == ""
}

// lacksKey 报告一条上行项是带密钥的对象、却没有 key。
func lacksKey(item *syncwire.PushItem) bool {
	return carriesKey(item.Kind) && item.DeletedAt == 0 && keylessPayload(item.Payload)
}

// settleKeyed 在本轮已经拉到头之后收尾：retry 时重试没落地的行，再放行「账号那一版也没有
// key」的本地改动。
//
// **必须排在一次完整下行之后**：server 把空页当成「这台设备已经拉完」并刷新 30 天窗口
// （R6a），下面的单行查询与整份查找都可能拿到空页。
//
// retry 只在轮询与用户「立即重试」时为 true：本地编辑与通道信号也会各跑一轮，让它们也去取
// 就成了每次编辑、每条信号都是一串请求。
func (s *service) settleKeyed(
	ctx context.Context, accountID int64, originFingerprint devicefp.LastWriter, retry bool,
) error {
	released := false
	if retry {
		var err error
		if released, err = s.retryHeld(ctx, accountID); err != nil {
			return err
		}
	}
	confirmed, err := s.confirmKeyless(ctx, accountID)
	if err != nil {
		return err
	}
	if !released && len(confirmed) == 0 {
		return nil
	}
	return s.flushConfirmed(ctx, accountID, originFingerprint, confirmed)
}

// retryHeld 逐行重取账号现在那一版并落地；一行不成不影响别的行。钥匙串读不了的行一个请求
// 都不发。返回值是「有没有因为账号里没有它而撤掉的标记」，撤掉之后它可以上行。
func (s *service) retryHeld(ctx context.Context, accountID int64) (bool, error) {
	rows, err := s.heldRows(ctx, accountID)
	if err != nil || len(rows) == 0 {
		return false, err
	}
	landed := appliedKinds{}
	defer func() { s.announce(ctx, landed) }()

	released := false
	moved := map[string]*inbound{}
	for _, held := range rows {
		if held.IsTombstone() {
			continue // 删除不需要正文，由 replayDeferred 重试。
		}
		version, _, found, err := syncstate_repo.SyncState().FindVersion(ctx, held.Kind, held.SyncID)
		if err != nil {
			return false, err
		}
		if found && held.Version != versionUnknown && version > max(held.Version, 0) {
			// 本机已经站在更新的一版上（例如本机的删除上行成功了）。
			if err := s.release(ctx, accountID, held); err != nil {
				return false, err
			}
			continue
		}
		if err := s.keyStoreReady(ctx, held.Kind, held.SyncID); err != nil {
			logger.Ctx(ctx).Debug("sync_svc.retryHeld: key store unavailable, row stays held",
				zap.String("kind", held.Kind), zap.String("syncId", held.SyncID), zap.Error(err))
			continue
		}
		if held.Version == versionAbsent {
			dropped, err := s.dropAbsent(ctx, accountID, held)
			if err != nil {
				return false, err
			}
			released = released || dropped
			continue
		}
		in, err := s.fetchRow(ctx, held.Kind, held.SyncID, held.Version)
		if err != nil {
			if stopsRound(err) {
				return false, err
			}
			logger.Ctx(ctx).Warn("sync_svc.retryHeld: fetching the account's row failed, it stays held",
				zap.String("kind", held.Kind), zap.String("syncId", held.SyncID), zap.Error(err))
			continue
		}
		if in == nil {
			moved[rowKey(held.Kind, held.SyncID)] = held
			continue
		}
		if err := s.landAgain(ctx, accountID, held, in, landed); err != nil {
			return false, err
		}
	}
	if len(moved) == 0 || !s.lookupOff.due() {
		return released, nil
	}
	dropped, err := s.lookUpMoved(ctx, accountID, moved, landed)
	return released || dropped, err
}

// fetchRow 取账号里这一行现在的样子。下行按版本升序，所以从 version-1 起只取一条：这一行
// 仍是那一版时，第一条就是它。已经不是那一版、或不知道是哪一版时返回 nil。
func (s *service) fetchRow(ctx context.Context, kind, syncID string, version int64) (*inbound, error) {
	if version == versionUnknown {
		return nil, nil
	}
	page, err := s.getTransport().SyncPull(ctx, version-1, 1)
	if err != nil {
		return nil, err
	}
	if len(page.Items) > 0 && page.Items[0].Kind == kind && page.Items[0].SyncID == syncID {
		return inboundOf(page.Items[0]), nil
	}
	return nil, nil
}

// stopsRound 报告一次补取的失败要不要停下整轮：版本不一致、账号的历史换过。其它失败只影响
// 这一行，不能让它拖住整个同步的节奏。
func stopsRound(err error) bool {
	return isVersionMismatch(err) || errors.Is(err, localsync.ErrCursorUnknown)
}

// landAgain 落地刚从账号取回的一版。落不了地就留着标记等下一轮，标记跟到这一版。
func (s *service) landAgain(
	ctx context.Context, accountID int64, held, in *inbound, landed appliedKinds,
) error {
	in.Refetched = true
	outcome, _, err := s.land(ctx, accountID, in)
	if outcome == landingApplied {
		landed[in.Kind] = struct{}{}
	}
	if err == nil && outcome == landingApplied {
		logger.Ctx(ctx).Info("sync_svc.landAgain: held row landed",
			zap.String("kind", in.Kind), zap.String("syncId", in.SyncID), zap.Int64("version", in.Version))
		return nil
	}
	if err == nil && outcome == landingUnchanged {
		// 本机已经站在更新的一版上。
		return s.release(ctx, accountID, in)
	}
	if isVersionMismatch(err) {
		return err
	}
	if err != nil {
		logger.Ctx(ctx).Warn("sync_svc.landAgain: row still cannot land, it stays held",
			zap.String("kind", in.Kind), zap.String("syncId", in.SyncID),
			zap.Int64("version", in.Version), zap.Error(err))
	}
	if in.Version == held.Version && !in.IsTombstone() {
		return nil
	}
	// 标记跟到这一版：下一轮只补取它，不必再从头找。
	return s.enqueueInbound(ctx, accountID, in)
}

// lookUpMoved 从头翻一遍账号，找回标记那一版已经不在、而正常下行又没送来新版本的行。正常
// 情况走不到这里（新版本会随下行到达并换掉标记）：只有换过历史、墓碑已被回收、或标记读不
// 出来时才需要。找到了就落地；翻完也没有，就是账号里没有它。
//
// 没翻完就按 lookupOff 退让（最长 30 分钟一次），不会每 30 秒把整个账号重下一遍。
func (s *service) lookUpMoved(
	ctx context.Context, accountID int64, moved map[string]*inbound, landed appliedKinds,
) (bool, error) {
	var cursor int64
	for page, more := 0, true; more && len(moved) > 0; page++ {
		if page == maxPullPages {
			s.lookupOff.fail()
			return false, nil
		}
		p, err := s.getTransport().SyncPull(ctx, cursor, pullLimit)
		if err != nil {
			if stopsRound(err) {
				return false, err
			}
			s.lookupOff.fail()
			logger.Ctx(ctx).Warn("sync_svc.lookUpMoved: looking up held rows failed, backing off",
				zap.Int("rows", len(moved)), zap.Int("failStreak", s.lookupOff.streak), zap.Error(err))
			return false, nil
		}
		cursor, more = p.NextCursor, p.HasMore
		for i := range p.Items {
			key := rowKey(p.Items[i].Kind, p.Items[i].SyncID)
			held := moved[key]
			if held == nil {
				continue
			}
			delete(moved, key)
			if err := s.landAgain(ctx, accountID, held, inboundOf(p.Items[i]), landed); err != nil {
				return false, err
			}
		}
	}
	s.lookupOff.succeed()
	released := false
	for _, held := range moved {
		dropped, err := s.dropAbsent(ctx, accountID, held)
		if err != nil {
			return false, err
		}
		released = released || dropped
	}
	return released, nil
}

// dropAbsent 处理「账号里没有它」的标记，返回标记撤了没有。
//
//   - 本机这一行带着版本号：它曾经在账号里，删除之后墓碑也回收了。没上行的改动按 R6a
//     记下、不上行，不把删掉的东西推回去。
//   - 没有版本号：这套历史从没见过它，当新建上行——但本机这份没有 key 时不行，那会盖掉另一台
//     设备还留着的完整一份。标记改成 versionAbsent 留着（不再去找），直到账号里有了它、或
//     用户补上 key。
func (s *service) dropAbsent(ctx context.Context, accountID int64, held *inbound) (bool, error) {
	version, _, found, err := syncstate_repo.SyncState().FindVersion(ctx, held.Kind, held.SyncID)
	if err != nil {
		return false, err
	}
	if found && version > 0 {
		if _, err := s.setAsideEdits(ctx, accountID, held, syncqueue_entity.ReasonRejected); err != nil {
			return false, err
		}
	} else if found {
		out, err := s.adapters[held.Kind].load(ctx, held.SyncID)
		if err != nil {
			return false, err
		}
		if out != nil && keylessPayload(out.Payload) {
			if held.Version == versionAbsent {
				return false, nil
			}
			held.Version = versionAbsent
			return false, s.enqueueInbound(ctx, accountID, held)
		}
	}
	logger.Ctx(ctx).Warn("sync_svc.dropAbsent: the account does not have a held row",
		zap.String("kind", held.Kind), zap.String("syncId", held.SyncID), zap.Int64("localVersion", version))
	return true, s.release(ctx, accountID, held)
}

// confirmKeyless 找出可以不带 key 上行的本地改动。本机没有 key 有两种：这家供应商本来就没有，
// 或者本机把它弄丢了（钥匙串条目没了、换了电脑）；后一种上行会清掉账号里那把，所有设备都丢。
//
// 已经拉到头之后：账号没见过的行（没有版本号）直接放行；别的行看账号现在那一版——它也没有
// key 才放行，有 key 或已经不是这一版就留一条标记，等下一轮重新落地。
func (s *service) confirmKeyless(ctx context.Context, accountID int64) (map[string]bool, error) {
	rows, err := syncqueue_repo.OutboundQueue().ListByAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	var (
		held      map[string]bool
		confirmed = map[string]bool{}
	)
	for _, p := range collapseQueue(rows) {
		if !carriesKey(p.kind) || p.op == OpDelete {
			continue
		}
		if held == nil {
			if held, err = s.heldSet(ctx, accountID); err != nil {
				return nil, err
			}
		}
		key := rowKey(p.kind, p.syncID)
		if held[key] {
			continue
		}
		item, ok, err := s.buildPushItem(ctx, p)
		if errors.Is(err, llm_provider_repo.ErrKeychainUnavailable) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !ok || !lacksKey(item) {
			continue
		}
		version, _, _, err := syncstate_repo.SyncState().FindVersion(ctx, p.kind, p.syncID)
		if err != nil {
			return nil, err
		}
		if version == 0 {
			confirmed[key] = true
			continue
		}
		in, err := s.fetchRow(ctx, p.kind, p.syncID, version)
		if err != nil {
			if stopsRound(err) {
				return nil, err
			}
			logger.Ctx(ctx).Warn("sync_svc.confirmKeyless: fetching the account's row failed, the edit stays queued",
				zap.String("kind", p.kind), zap.String("syncId", p.syncID), zap.Error(err))
			continue
		}
		if in != nil && in.Version == version && !in.IsTombstone() && keylessPayload(in.Payload) {
			confirmed[key] = true
			continue
		}
		mark := &inbound{Kind: p.kind, SyncID: p.syncID}
		if in != nil {
			mark.Version = in.Version
		}
		logger.Ctx(ctx).Warn("sync_svc.confirmKeyless: the key is missing on this device, the edit is not uploaded",
			zap.String("kind", p.kind), zap.String("syncId", p.syncID), zap.Int64("version", version))
		if err := s.enqueueInbound(ctx, accountID, mark); err != nil {
			return nil, err
		}
	}
	return confirmed, nil
}
