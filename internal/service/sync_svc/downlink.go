package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// appliedKinds 是一轮下行里**真正落地**的对象类型。用集合而不是计数：界面据此
// 决定重拉哪几份数据，落了几条它不关心。
type appliedKinds map[string]struct{}

// announce 把这一轮的收获交给上层。没落地任何东西就不吭声 —— 30 秒一轮的轮询
// 大多数轮次都是空转，每轮都喊等于让界面每 30 秒白拉一遍项目树。
func (s *service) announce(ctx context.Context, landed appliedKinds) {
	if len(landed) == 0 {
		return
	}
	emit := s.getEmitter()
	if emit == nil {
		return
	}
	kinds := make([]string, 0, len(landed))
	for kind := range landed {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	logger.Ctx(ctx).Debug("sync_svc.announce: inbound landed", zap.Strings("kinds", kinds))
	emit(kinds)
}

// pull 按本端游标增量下行（30 秒一轮）。返回值见 pullFrom。
func (s *service) pull(ctx context.Context, accountID int64) (bool, error) {
	st, err := s.loadCursor(ctx, accountID)
	if err != nil {
		return false, err
	}
	return s.pullFrom(ctx, accountID, st.Cursor)
}

// pullFrom 从给定游标开始翻页下行；cursor = 0 就是一份全量快照（超窗口后的重同步）。
//
// 每一页落地完就推进游标：中途失败下次从这里继续，已经落地的行不会再来一遍
// （即便来了也被版本守卫挡掉）。
//
// 返回值是「拉到头了没有」：只有看见空页才算，翻页到上限的那种不算。
func (s *service) pullFrom(ctx context.Context, accountID, cursor int64) (bool, error) {
	transport := s.getTransport()
	if transport == nil {
		return false, nil
	}
	// 这一轮到底改变了本机什么。收工时交给 emitter —— 界面没有别的办法知道另一台
	// 设备刚建了个项目（项目树没有推送通道）。
	//
	// 中途被打断也要交：已经落地的行下次会被版本守卫当成重复投递跳过，不会再通知一次。
	// 放在 defer 里，迟到重放（replayDeferred）落地的那些行也算这一轮的收获。
	landed := appliedKinds{}
	defer func() { s.announce(ctx, landed) }()

	caughtUp, losses, err := s.pullPages(ctx, transport, accountID, cursor, landed)
	if err == nil {
		err = s.replayDeferred(ctx, accountID, landed)
	}
	// 被打断也要判：已删掉的那一行下次不会再经过 captureMergeLoss，这是唯一的机会。
	if lerr := s.recordMergeLosses(ctx, accountID, losses); lerr != nil {
		err = errors.Join(err, lerr)
	}
	if err != nil {
		return false, err
	}
	if err := s.gcDeferred(ctx, accountID); err != nil {
		return false, err
	}
	return caughtUp, s.gcLostChanges(ctx, accountID)
}

// pullPages 逐页落地，并报告有没有拉到空页。出错时也交回已经留证的合并落败
// （见 recordMergeLosses）。
func (s *service) pullPages(
	ctx context.Context, transport Transport, accountID, cursor int64, landed appliedKinds,
) (bool, []*mergeLoss, error) {
	var losses []*mergeLoss
	for page := 0; page < maxPullPages; page++ {
		limit := s.pullSize.get(pullLimit)
		p, err := transport.SyncPull(ctx, cursor, limit)
		if err != nil {
			if !stopsRound(err) {
				s.pullSize.failed(limit)
			}
			return false, losses, err
		}
		s.pullSize.succeeded(pullLimit)
		for i := range p.Items {
			in := inboundOf(p.Items[i])
			loss, err := s.captureMergeLoss(ctx, in)
			if err != nil {
				return false, losses, err
			}
			applied, err := s.applyInbound(ctx, accountID, in)
			if applied {
				landed[in.Kind] = struct{}{}
			}
			if err != nil {
				if isVersionMismatch(err) {
					// 版本不一致不是这一条的失败：不能暂缓、不能推进游标。恢复后
					// 从同一页重新拉，已落地的行由版本守卫跳过。
					return false, losses, err
				}
				// 单条隔离：一行落不了地不该把整页连同游标一起卡住，否则下一轮
				// 从同一个游标拉回同一页、在同一行再断一次，那台机器从此收不到
				// 任何下行。留进暂缓队列：下一轮照常重试，30 天等不到就
				// 进「没能同步的改动」，一行也不会被悄悄丢掉（带密钥的行另有规矩，见 keyed.go）。
				if derr := s.deferFailed(ctx, accountID, in, err); derr != nil {
					return false, losses, derr
				}
				continue
			}
			if loss != nil {
				losses = append(losses, loss)
			}
		}
		cursor = p.NextCursor
		if err := s.saveCursor(ctx, cursorState{
			AccountID: accountID, Cursor: cursor, LastSuccessAt: s.now(),
		}); err != nil {
			return false, losses, err
		}
		// 拉到**空页**才收工，而不是拉到 HasMore=false 就收工。
		//
		// server 把「这一页一行都没有」当作「这台设备的游标已经站在账号序列的头上」，
		// 并且只在那一刻刷新它的 last_sync_at；超窗口判定读的正是那个值。停在
		// 「最后一页非空」上，server 就永远看不到这台设备赶上进度 —— 对正常设备无所谓
		// （下一个周期的 pull 会拉回一个空页），但超窗口的设备等不到那个周期：flush
		// 失败就 return，pull 排在它后面，而 flush 正是因为超窗口才失败的。结果是
		// 「上行被拒 → 重同步 → 窗口没刷新 → 重试再被拒」的死循环，队列一条都出不去。
		//
		// 代价是每次真有增量的下行多一次往返（返回空页那一次）；空转的那些周期
		// 第一页就是空的，不受影响。翻页上限 maxPullPages 仍是兜底。
		if !p.HasMore && len(p.Items) == 0 {
			return true, losses, nil
		}
	}
	return false, losses, nil
}

// naturalKeyed 是「账号内除同步标识之外还有一个自然键」的对象类型——只有
// 路径记录（项目同步标识, agentred 指纹）。合并落败判定要问它：
// 这个自然键上现在站着的是哪一个同步标识。
type naturalKeyed interface {
	syncIDAtNaturalKey(ctx context.Context, in *inbound) (string, error)
}

// mergeLoss 是一条**可能**因自然键合并而被删掉的路径记录。
type mergeLoss struct {
	kind          string
	syncID        string
	projectSyncID string
	fingerprint   devicefp.Carrier
	payload       json.RawMessage
}

// captureMergeLoss 在墓碑落地**之前**留住这一行的正文与自然键。
//
// 落败那一份的主人是另一台桌面端：server 只把 MergedSyncID 回给推上来的那一端，
// 它这边收到的仅仅是一份墓碑，和一次普通的远端删除长得一模一样。要分辨只能等
// 胜者也落地——所以这里只做「留证」，判定推迟到整轮下行结束（recordMergeLosses）。
func (s *service) captureMergeLoss(ctx context.Context, in *inbound) (*mergeLoss, error) {
	if !in.IsTombstone() {
		return nil, nil
	}
	ad, ok := s.adapters[in.Kind].(naturalKeyed)
	if !ok || ad == nil {
		return nil, nil
	}
	out, err := s.adapters[in.Kind].load(ctx, in.SyncID)
	if err != nil || out == nil {
		return nil, err
	}
	return &mergeLoss{
		kind: in.Kind, syncID: in.SyncID,
		projectSyncID: out.ScopeSyncID, fingerprint: out.AgentredFingerprint,
		payload: out.Payload,
	}, nil
}

// recordMergeLosses 落实自然键合并在**落败方**这一端的那一半：整轮下行结束后，如果那个
// 自然键上站着的已经是**另一个**同步标识的活行，本端刚被删掉的这一份就是被合并
// 掉的，记一条「被覆盖」。
//
// 判定放在整轮之后而不是逐条：server 一次合并写两行——墓碑拿较小版本、胜者拿较大
// 版本，胜者可能落在下一页。自然键上没有别人站着就只是一次普通的远端删除，什么都
// 不记（「列表为空是常态」）。
func (s *service) recordMergeLosses(ctx context.Context, accountID int64, losses []*mergeLoss) error {
	for _, loss := range losses {
		ad, ok := s.adapters[loss.kind].(naturalKeyed)
		if !ok {
			continue
		}
		holder, err := ad.syncIDAtNaturalKey(ctx, &inbound{
			Kind: loss.kind, ScopeSyncID: loss.projectSyncID, AgentredFingerprint: loss.fingerprint,
		})
		if err != nil {
			return err
		}
		if holder == "" || holder == loss.syncID {
			continue
		}
		logger.Ctx(ctx).Info("sync_svc.recordMergeLosses: row lost the natural key merge",
			zap.String("kind", loss.kind), zap.String("syncId", loss.syncID),
			zap.String("keptSyncId", holder))
		if err := s.recordLostChange(ctx, accountID, &syncqueue_entity.LostChange{
			EntityType:          loss.kind,
			EntitySyncID:        loss.syncID,
			Reason:              syncqueue_entity.ReasonOverwritten,
			PayloadJSON:         string(loss.payload),
			ScopeSyncID:         loss.projectSyncID,
			AgentredFingerprint: loss.fingerprint,
			OccurredAt:          s.now(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// gcLostChanges 「没能同步的改动」保留 30 天，到期回收。与暂缓行的
// 回收同一个窗口、同一个节奏——两者都是 30 天承诺的一半，缺哪一半那句承诺都不成立。
//
// 只读到期的行、一条语句删掉：列表里躺着的未到期记录一行都不读回来。
func (s *service) gcLostChanges(ctx context.Context, accountID int64) error {
	cutoff := s.now() - TombstoneWindow.Milliseconds()
	rows, err := syncqueue_repo.LostChange().ListExpired(ctx, accountID, cutoff)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if err := syncqueue_repo.LostChange().DeleteMany(ctx, ids); err != nil {
		return err
	}
	for _, row := range rows {
		logger.Ctx(ctx).Info("sync_svc.gcLostChanges: lost change expired",
			zap.String("kind", row.EntityType), zap.String("syncId", row.EntitySyncID),
			zap.String("reason", row.Reason))
	}
	return nil
}

// applyInbound 落地一条下行项。
//
// 两道闸：**版本守卫**（本机已有同版本或更新的版本就不再落——重复投递只应用一次，
// 任意到达顺序下结果相同）与**引用守卫**（引用目标还没到就暂缓落地，绝不写
// 悬空引用）。引用守卫只管落地，不管删除——见下面 in.IsTombstone() 那一段。
// 返回值是「本机有没有真的因此改变」：版本守卫挡下的重复投递、无处可删的墓碑、
// 等引用而暂缓的那些都是 false —— 界面据此决定要不要重拉，空转的轮次不该惊动它。
func (s *service) applyInbound(ctx context.Context, accountID int64, in *inbound) (bool, error) {
	outcome, missing, err := s.land(ctx, accountID, in)
	if outcome == landingDeferred && err == nil {
		return false, s.defer_(ctx, accountID, in, missing)
	}
	return outcome == landingApplied, err
}

// landing 是一条下行项走完两道闸之后的去向。
type landing int

const (
	// landingUnchanged 本机没有因此改变，也不必再等：版本守卫挡下的重复投递、
	// 无处可删的墓碑。
	landingUnchanged landing = iota
	// landingApplied 本机真的因此改变。
	landingApplied
	// landingDeferred 引用目标还没到，这一行要等。land 自己不写暂缓队列：下行那条路
	// 由 applyInbound 挂进去（替换掉同一个同步标识的旧副本），重放手里那一行本身就是
	// 暂缓行，原样留着即可，也不算这一轮的进展。
	landingDeferred
)

// land 是 applyInbound 的本体，另外交出「要暂缓」这一种去向；missing 是暂缓时缺的
// 那个引用（只进调试日志，可能为空）。
func (s *service) land(ctx context.Context, accountID int64, in *inbound) (landing, string, error) {
	ad := s.adapters[in.Kind]
	if ad == nil {
		return landingUnchanged, "", nil
	}
	version, _, found, err := syncstate_repo.SyncState().FindVersion(ctx, in.Kind, in.SyncID)
	if err != nil {
		return landingUnchanged, "", err
	}
	if found && (version > in.Version || version == in.Version && !in.Refetched) {
		return landingUnchanged, "", nil
	}
	if in.IsTombstone() {
		held, err := s.tombstoneHeldByQueuedEdit(ctx, accountID, in, found)
		if err != nil {
			return landingUnchanged, "", err
		}
		if held {
			return landingDeferred, "", nil
		}
		return s.landTombstone(ctx, accountID, ad, in, found)
	}

	// 必填字段与上行同一份规则：缺一个就不落库，走这一页的失败处理（暂缓 + 重试）。
	if err := syncwire.RequirePayloadFields(in.Kind, in.Payload); err != nil {
		return landingUnchanged, "", err
	}

	resolved, missing, err := resolveRefs(ctx, ad.refs(in))
	if errors.Is(err, errRefMissing) {
		return landingDeferred, missing.key(), nil
	}
	if err != nil {
		return landingUnchanged, "", err
	}

	if carriesKey(in.Kind) {
		return s.applyKeyed(ctx, accountID, ad, in, resolved)
	}
	held, err := s.heldByQueuedEdit(ctx, accountID, ad, in)
	if err != nil {
		return landingUnchanged, "", err
	}
	if held {
		return landingDeferred, "", nil
	}
	if s.snapshotWins {
		// 有一条删除还没上行时队列不动，照旧由 reevaluateAfterResync 判去留。
		if _, err := s.setAsideEdits(ctx, accountID, in, syncqueue_entity.ReasonRejected); err != nil {
			return landingUnchanged, "", err
		}
	}
	if _, ok := ad.(*pluginAdapter); ok {
		if err := s.landPlugin(ctx, accountID, in); err != nil {
			return landingUnchanged, "", err
		}
		return landingApplied, "", nil
	}
	if err := ad.apply(ctx, in, resolved); err != nil {
		if errors.Is(err, errRefMissing) {
			return landingDeferred, "", nil
		}
		return landingUnchanged, "", err
	}
	return landingApplied, "", s.saveInboundMeta(ctx, accountID, in)
}

// landTombstone 落地一条删除，然后让同一个同步标识压在暂缓队列里的旧副本作废。
//
// 少了作废这一步就有一条永久的复活路径：成员关系、路径记录这类是硬删，行没了之后
// SaveMeta 那条 `UPDATE … WHERE sync_id = ?` 命中 0 行，同步元数据落不下去，
// 版本守卫对它们失忆；此后重放那份旧副本会把删掉的行原样建回来，而游标早已
// 越过这两版，谁也不会再纠正它（删除不被复活）。
//
// 作废排在删除成功**之后**：重放里的墓碑自己就躺在队列里，先作废再删，删失败时这条
// 删除就没了。下行里删失败的那一条由 deferFailed 换掉旧副本，旧副本同样留不下来。
func (s *service) landTombstone(
	ctx context.Context, accountID int64, ad adapter, in *inbound, found bool,
) (landing, string, error) {
	if !found {
		// 本机从来没有这一行：墓碑没有可删的东西，也不必为它等引用目标到达
		// ——把删除挂进暂缓队列只会白等 30 天。
		return landingUnchanged, "", s.release(ctx, accountID, in)
	}
	if carriesKey(in.Kind) || s.snapshotWins {
		if _, err := s.setAsideEdits(ctx, accountID, in, syncqueue_entity.ReasonRejected); err != nil {
			return landingUnchanged, "", err
		}
	}
	// 删除不过引用守卫：adapter.remove 只按同步标识找本机那一行，一个引用也
	// 不写（resolved 它根本不收）。让它等引用目标到达，等于本机没配对那台
	// agentred 时一条 backend 的墓碑要在暂缓队列里空等 30 天再被当成「引用
	// 丢失」丢掉——那一行在本机永远删不掉，而删除必须到达各端。
	if err := ad.remove(ctx, in); err != nil {
		return landingUnchanged, "", err
	}
	if err := s.saveInboundMeta(ctx, accountID, in); err != nil {
		return landingApplied, "", err
	}
	return landingApplied, "", s.release(ctx, accountID, in)
}

// saveInboundMeta 记下这一行已经消费到哪一版（版本守卫下一次靠它）。
func (s *service) saveInboundMeta(ctx context.Context, accountID int64, in *inbound) error {
	return syncstate_repo.SyncState().SaveMeta(ctx, in.Kind, in.SyncID, syncmeta_entity.SyncMeta{
		SyncID:                in.SyncID,
		SyncAccountID:         accountID,
		SyncVersion:           in.Version,
		SyncUpdatedAt:         in.UpdatedAt,
		SyncOriginFingerprint: in.OriginFingerprint,
		// 删除时刻由发起端记下、随下行原样到达：server 不把墓碑压成布尔，
		// 本端也就不必在落地时另编一个「现在」。
		SyncDeletedAt: in.DeletedAt,
	})
}

// defer_ 把一条暂缓落地的行存进入站队列：保留 30 天，等引用目标到达后完成。
// 同一个同步标识只留最新的一份，收到时间保留最早一次的：30 天窗口从「第一次等不到」
// 开始算（ReplaceForEntity 在同一个事务里完成这三件事）。
// missing identifies the deferred reference for debug logging; replay retries all rows.
func (s *service) defer_(ctx context.Context, accountID int64, in *inbound, missing string) error {
	logger.Ctx(ctx).Debug("sync_svc.defer: reference has not arrived, holding row",
		zap.String("kind", in.Kind), zap.String("syncId", in.SyncID),
		zap.String("missingRef", missing))
	return s.enqueueInbound(ctx, accountID, in)
}

// replayDeferred 重试暂缓落地的行：引用目标可能刚刚随这一轮下行到达。一轮里只要
// 有一条落地成功，就再来一轮——A 依赖 B、B 依赖 C 的链条靠这个补齐。
//
// 它走的是与 applyInbound 同一条路（同样的版本守卫、同样的引用守卫、同样的删除
// 例外），区别只在失败之后：暂缓的行**留在队列里**等下一轮，不往上抛——一条重试
// 不成功的行不该把同一轮里其它行的重放也一起中断。
//
// 一轮只读一次队列：还差引用的行原样留着——它就是这个同步标识在队列里唯一的那份，
// 正文与重新暂缓时写出的一字不差，收到时间本来就是最早那次，换一份只会为每一行多一次
// 读和一次写；可以出队的行攒到这一轮末尾一条语句删掉——每条写语句在桌面端都要取一次写锁。
func (s *service) replayDeferred(ctx context.Context, accountID int64, landed appliedKinds) error {
	for round := 0; round < 8; round++ {
		rows, err := syncqueue_repo.InboundQueue().ListByAccount(ctx, accountID)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		progressed := false
		done := make([]int64, 0, len(rows))
		for _, row := range rows {
			in := &inbound{}
			err := json.Unmarshal([]byte(row.PayloadJSON), in)
			if carriesKey(row.EntityType) && (err != nil || !in.IsTombstone()) {
				// 带密钥的行只留着标记，没有正文可重放：由 retryHeld 从账号重新取。
				continue
			}
			if err != nil {
				// 存坏了的行没有重试价值，直接丢。
				done = append(done, row.ID)
				continue
			}
			if s.adapters[in.Kind] == nil {
				continue
			}
			// 走 land 而不是自己再解析一遍引用：版本守卫也因此对重放生效。
			// 少了它，一次迟到的重放会把已经落地的更新版本盖回旧版本，而游标早已
			// 越过那一版——被盖掉的内容再也不会被重新投递，回退是永久的。
			outcome, _, aerr := s.land(ctx, accountID, in)
			if outcome == landingApplied {
				landed[in.Kind] = struct{}{}
			}
			if aerr != nil {
				if isVersionMismatch(aerr) {
					// 重放里遇到版本不一致：行原样留在队列，整轮停下等恢复。
					return aerr
				}
				logger.Ctx(ctx).Error("sync_svc.replayDeferred: row still cannot land, keeping it queued",
					zap.String("kind", in.Kind), zap.String("syncId", in.SyncID), zap.Error(aerr))
				continue
			}
			if outcome == landingDeferred {
				// 引用目标还是没到：这一行原样留在队列里（最早那次的 ReceivedAt 就在它
				// 身上），不出队，也不算进展。
				continue
			}
			done = append(done, row.ID)
			progressed = true
		}
		if err := syncqueue_repo.InboundQueue().DeleteMany(ctx, done); err != nil {
			return err
		}
		if !progressed {
			return nil
		}
	}
	return nil
}

// deferFailed 把一条落不了地的下行行留进暂缓队列，让整页的其余部分继续。
//
// 不是「丢掉」：下一轮 replayDeferred 照常重试，30 天还落不了地就进
// 「没能同步的改动」——用户看得见，一行也没有被悄悄吞掉。带密钥的行只留标记、由
// retryHeld 重新取正文，也不按 30 天回收（见 keyed.go）。
func (s *service) deferFailed(ctx context.Context, accountID int64, in *inbound, cause error) error {
	logger.Ctx(ctx).Error("sync_svc.pullFrom: row failed to land, holding it and continuing the page",
		zap.String("kind", in.Kind), zap.String("syncId", in.SyncID),
		zap.Int64("version", in.Version), zap.Error(cause))
	return s.defer_(ctx, accountID, in, "")
}

// gcDeferred 超过 30 天仍然等不到引用目标的行整行丢弃，并以「引用丢失」进
// 「没能同步的改动」列表。
//
// 只读到期的行；丢失记录与出队交给仓储在一个事务里同进同退（DiscardToLostChanges）：
// 记录落不下去时一行都不出队，下一轮整批再来——一行也不会被悄悄丢掉；出队失败时
// 记录也随之回滚，下一轮不会把同一行再记一遍。
func (s *service) gcDeferred(ctx context.Context, accountID int64) error {
	cutoff := s.now() - TombstoneWindow.Milliseconds()
	rows, err := syncqueue_repo.InboundQueue().ListExpired(ctx, accountID, cutoff)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(rows))
	discarded := make([]*syncqueue_entity.LostChange, 0, len(rows))
	for _, row := range rows {
		if carriesKey(row.EntityType) {
			continue // 不回收，见 keyed.go。
		}
		lost := &syncqueue_entity.LostChange{
			EntityType:   row.EntityType,
			EntitySyncID: row.EntitySyncID,
			Reason:       syncqueue_entity.ReasonDiscarded,
			OccurredAt:   s.now(),
		}
		// 入站队列存的是整个 inbound 信封；列表要展示与恢复的是**正文**，恢复走的
		// 又是 adapter.apply——把信封喂给它只会解出一个空对象。这里拆一次信封，
		// 顺带留住不在正文里的那两项自然键。
		var env inbound
		if err := json.Unmarshal([]byte(row.PayloadJSON), &env); err == nil {
			lost.PayloadJSON = string(env.Payload)
			lost.ScopeSyncID, lost.AgentredFingerprint = env.ScopeSyncID, env.AgentredFingerprint
			lost.BaseVersion = env.Version
		} else {
			lost.PayloadJSON = row.PayloadJSON
		}
		s.stampLostChange(accountID, lost)
		ids = append(ids, row.ID)
		discarded = append(discarded, lost)
	}
	if err := syncqueue_repo.InboundQueue().DiscardToLostChanges(ctx, ids, discarded); err != nil {
		return err
	}
	for _, row := range discarded {
		logger.Ctx(ctx).Info("sync_svc.gcDeferred: deferred row expired",
			zap.String("kind", row.EntityType), zap.String("syncId", row.EntitySyncID))
	}
	return nil
}

// ── 账号级实时通道：第二个下行触发源 ───────────────────────────────────────

// watchAccountChannel 把账号级实时通道（中继连接上的保留信号通道）接成
// 30 秒轮询之外的**第二个**下行触发源。通道上只流信号「这个账号的同步版本推进了」，
// 不流对象内容，因此收到之后照常走 SyncOnce。
//
// 这条通道的设计前提就是它可以不可靠：
//
//   - 出入口根本没有它（单机构建、测试替身）：直接返回，只剩轮询，
//     而那本身是一个完整可用的形态；
//   - 连不上 / 断开：隔 accountChannelRetry 再试一次，不重试到底、不阻塞任何操作；
//   - 建连成功（首次与重连一视同仁）：立刻主动 Pull 一次，而不是等服务端补发——
//     通道不保存未送达的信号，断线期间的变更由这一次 Pull 补齐；
//   - 漏帧、乱序、重复：都无害。版本号只用于「该拉了」的判断，拉哪些由本端自己的
//     游标决定（cursor.go），重复信号最多多拉一页空的。
func (s *service) watchAccountChannel(ctx context.Context) {
	dialer, ok := s.getTransport().(AccountChannelDialer)
	if !ok {
		return
	}
	for ctx.Err() == nil {
		// 每一次拨号挂在自己的 ctx 上，DropAccountChannel 据此把**这一条**连接踢掉：
		// 连接在建起来的那一刻就把服务端地址与设备凭据钉死了，登录身份一变它就该走。
		dialCtx, cancel := context.WithCancel(ctx)
		s.setChannelCancel(cancel)
		signals, err := dialer.DialAccountChannel(dialCtx)
		if err != nil {
			cancel()
			// 连不上不是同步失败：不进 lastErr、不影响轮询的退避，界面上什么都不该变。
			logger.Ctx(ctx).Debug("sync_svc.watchAccountChannel: unavailable, polling only",
				zap.Error(err))
			if !s.waitBeforeRedial(ctx) {
				return
			}
			continue
		}
		requestSync, finishSyncs := s.startSignalSyncs()
		s.notifyChannelConnected(ctx)
		requestSync(ctx, "connected")
		s.consumeAccountSignals(dialCtx, signals, requestSync)
		finishSyncs()
		cancel()
		if !s.waitBeforeRedial(ctx) {
			return
		}
	}
}

// OnAccountChannelConnected 见 AccountChannelObserver。
func (s *service) OnAccountChannelConnected(fn func(ctx context.Context)) {
	s.mu.Lock()
	s.connectListeners = append(s.connectListeners, fn)
	s.mu.Unlock()
}

// notifyChannelConnected 在后台通知每一个旁听者:它们做的事(探测、上报)不能拖住
// 这条通道的下行。
func (s *service) notifyChannelConnected(ctx context.Context) {
	s.mu.Lock()
	listeners := append([]func(context.Context){}, s.connectListeners...)
	s.mu.Unlock()
	for _, fn := range listeners {
		go fn(ctx)
	}
}

// OnDevicePresence 见 DevicePresenceObserver。
func (s *service) OnDevicePresence(fn func()) {
	s.mu.Lock()
	s.presenceListeners = append(s.presenceListeners, fn)
	s.mu.Unlock()
}

// notifyDevicePresence 在后台通知每一个旁听者:它们不能拖住这条通道的下行。
func (s *service) notifyDevicePresence() {
	s.mu.Lock()
	listeners := append([]func(){}, s.presenceListeners...)
	s.mu.Unlock()
	for _, fn := range listeners {
		s.background(fn)
	}
}

// OnAutomationInbox 见 AutomationInboxObserver。
func (s *service) OnAutomationInbox(fn func(ctx context.Context)) {
	s.mu.Lock()
	s.inboxListeners = append(s.inboxListeners, fn)
	s.mu.Unlock()
}

// notifyAutomationInbox 在后台通知每一个旁听者:拉收件箱可能要跑脚本、开会话,不能挡住
// 这条常连的信号流。旁听者的 panic 只记日志:一条旁听者的错误不该让实时下行整个死掉。
// 这里不带具体设备指纹与事件内容,日志里也就没有可泄的东西。
func (s *service) notifyAutomationInbox(ctx context.Context) {
	s.mu.Lock()
	listeners := append([]func(context.Context){}, s.inboxListeners...)
	s.mu.Unlock()
	for _, fn := range listeners {
		s.background(func() {
			defer func() {
				if r := recover(); r != nil {
					logger.Ctx(ctx).Warn("sync_svc.notifyAutomationInbox: listener panicked", zap.Any("panic", r))
				}
			}()
			fn(ctx)
		})
	}
}

// inboxSignalNamesThisDevice 报告一条收件箱提醒是否点名了本机。空列表不指向任何设备;
// 本机指纹读不到时当作不点名 —— 提醒只是优化,同步节奏上的兜底拉取仍在。
func (s *service) inboxSignalNamesThisDevice(ctx context.Context, fingerprints []string) bool {
	if len(fingerprints) == 0 {
		return false
	}
	self, err := localAutomationFingerprint(ctx)
	if err != nil {
		logger.Ctx(ctx).Debug("sync_svc.inboxSignalNamesThisDevice: local device fingerprint unavailable, ignoring the inbox signal",
			zap.Error(err))
		return false
	}
	for _, fp := range fingerprints {
		if devicefp.Carrier(fp) == self {
			return true
		}
	}
	return false
}

// setChannelCancel 记下当前这一条连接的取消钩子，替换掉上一条的。
func (s *service) setChannelCancel(cancel context.CancelFunc) {
	s.mu.Lock()
	s.channelCancel = cancel
	s.mu.Unlock()
}

// DropAccountChannel 断开当前的账号级实时通道并立刻重连。
//
// 登录状态一变就要调它（app 层在 logged_in / logged_out 上调，与中继登记同一处）：
// 通道拨号时钉死的地址与凭据都跟着变了，而 gorilla 的读循环只认连接断开，不认
// 「身份过期」——不主动踢，这条常连会一直挂在上一套 server 上,新 server 的通道
// 永远拨不起来，实时下行静默退化成 30 秒轮询。
//
// 重连不等那 30 秒的重连窗口：这次断开不是故障，而是我们自己知道该换一条了。
func (s *service) DropAccountChannel() {
	s.mu.Lock()
	cancel := s.channelCancel
	s.channelCancel = nil
	s.channelRedialNow = true
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// takeRedialNow 取走并清掉「立刻重连」的标记。
func (s *service) takeRedialNow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.channelRedialNow
	s.channelRedialNow = false
	return now
}

// consumeAccountSignals 消费一条已经建起来的信号流，直到它断开或收工。两种信号各走各的：
// 上线通知只告诉旁听者；sync_version 才要求同步，而且不等它跑完（见 startSignalSyncs）。
func (s *service) consumeAccountSignals(
	ctx context.Context, signals <-chan localsync.AccountChannelFrame,
	requestSync func(ctx context.Context, cause string),
) {
	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-signals:
			if !ok {
				// 断开。回到外层重连，重连成功会再主动 Pull 一次补齐这段空窗。
				return
			}
			switch frame.Type {
			case localsync.AccountChannelDevicePresence:
				s.notifyDevicePresence()
			case localsync.AccountChannelAutomationInbox:
				// 只叫醒点名本机的那些旁听者:别的设备上的收件箱事件不归这台机器拉。
				if s.inboxSignalNamesThisDevice(ctx, frame.DeviceFingerprints) {
					s.notifyAutomationInbox(ctx)
				}
			case localsync.AccountChannelSyncVersion:
				requestSync(ctx, "signal")
			case localsync.AccountChannelUsageUpdated:
				usage_svc.NotifyAccountUsageChanged()
			default:
				// 通道日后会承载别的通知，帧上带类型标记正是为此：不认识的种类忽略，
				// 但**不断连**——多出别的通知不该把这条连接踢下线。
			}
		}
	}
}

// startSignalSyncs 给一条连接起后台同步：一次慢的下行不能挡住信号流。最多一次在跑、一次在
// 等——等着的那次从当时的游标拉起，看得到之前的全部变化，再多几条信号也不用多跑。finish
// 等两者都结束才返回，Stop 之后因此不会还有后台写入。
func (s *service) startSignalSyncs() (request func(ctx context.Context, cause string), finish func()) {
	waiting := make(chan func(), 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for run := range waiting {
			run()
		}
	}()
	request = func(ctx context.Context, cause string) {
		select {
		case waiting <- func() {
			if ctx.Err() == nil {
				s.syncOnceForSignal(ctx, cause)
			}
		}:
		default:
		}
	}
	return request, func() {
		close(waiting)
		<-done
	}
}

// syncOnceForSignal 跑一次通道触发的同步。失败只记日志：轮询会照常再试，通道上的
// 一次失败没有资格打断这条常连。
func (s *service) syncOnceForSignal(ctx context.Context, cause string) {
	if err := s.syncOnce(ctx, false); err != nil {
		logger.Ctx(ctx).Debug("sync_svc.watchAccountChannel: triggered sync failed",
			zap.String("cause", cause), zap.Error(err))
	}
}

// waitBeforeRedial 等到该重连了；返回 false 表示该收工。
//
// DropAccountChannel 要求的重连不等：那次断开是我们自己发起的，等一个为「故障」
// 设计的窗口只会让新身份白白晚 30 秒才连上。
func (s *service) waitBeforeRedial(ctx context.Context) bool {
	if s.takeRedialNow() {
		return ctx.Err() == nil
	}
	if wait := s.channelRetryWait; wait != nil {
		return wait(ctx)
	}
	return waitAccountChannelRetry(ctx)
}

// waitAccountChannelRetry 是两次拨号之间的等待（生产时钟）。
func waitAccountChannelRetry(ctx context.Context) bool {
	timer := time.NewTimer(accountChannelRetry)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// accountChannelRetry 是通道断开或连不上之后，隔多久再试一次。与轮询周期同一个
// 节奏：通道只是优化，重连不该比兜底本身还急。
const accountChannelRetry = PollInterval
