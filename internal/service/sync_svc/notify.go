package sync_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// NotifyLocalChange 入队 + 当场触发一次上行（R3）。
//
// 入队是同步的（一次小写，进程立刻退出也不丢改动），推送在后台（R8：用户的编辑
// 不因同步未完成而被阻塞或回滚）。任何失败只记日志——本地写入已经成功了，同步层
// 没有资格让它失败。
func (s *service) NotifyLocalChange(ctx context.Context, ch LocalChange) {
	if !kindKnown(ch.Kind) || ch.Meta.SyncID == "" {
		return
	}
	// 本机删除的连带清理不属于同步：未登录时同样要跑（R12 说的是不上云，不是不清理）。
	// 排在入队之前，children 因此看到的是「本机刚软删、墓碑还没送达」的那些行，能
	// 按它们自己的同步标识把墓碑一并入队；连带改写过同步内容的行（例如删任务清掉
	// 审阅的 issue_sync_id）则随这一批以 OpUpdate 入队。
	var cascadeUpdates []relatedRow
	if ch.Op == OpDelete {
		cascadeUpdates = s.cascadeLocalDelete(ctx, ch)
	}
	accountID, _, _, _, ok := s.account(ctx)
	s.trackProvisional(ctx, ch)
	// 这一行不参与**当前账号**的同步：要么没登录（R12），要么登录的是另一个账号
	// 而它属于上一个账号（R13a）。
	if !ok || !ch.Meta.EligibleForSync(accountID) {
		// 删除是这两条规则共同的例外。一行已经归属某个账号，就意味着 server 上有
		// 它的副本；把它删掉，这条删除欠着**那个**账号一个墓碑（R6：删除必须到达
		// 各端）。排进那个账号的出站队列，等它自己登回来时送达。
		//
		// 当场丢掉的后果不是「晚一点再同步」，而是**这次删除永远不会发生**：本地
		// 行只是 status = DELETE，sync_account_id 与 sync_version 都还在，此后
		// ClaimForAccount 收不到它（只收**存活**的行），ListUnversioned 也收不到
		// 它（只认 sync_version = 0 的存活行）。那个账号的其它端于是永远看得见一个
		// 这台机器上早已删掉的对象。
		//
		// 这不违反 R13a。R13a 说的是这些行不上行到**当前**账号，而 flush 只取当前
		// 登录账号的队列行——排在别的账号名下的这一条，一个字节也不会发给现在登录
		// 的这个账号。
		//
		// 从没归属过账号的行不在此列：server 上没有它的副本，凭空推一条墓碑上去
		// 只会占掉那个同步标识，而 R6 说墓碑不会被复活——同一个标识此后再也建不回来。
		if ch.Op != OpDelete || ch.Meta.SyncAccountID == 0 {
			return
		}
		if err := s.enqueue(ctx, ch.Meta.SyncAccountID, ch, cascadeUpdates...); err != nil {
			logger.Ctx(ctx).Warn("sync_svc.NotifyLocalChange: enqueue tombstone for a non-current account failed",
				zap.String("kind", ch.Kind), zap.String("syncId", ch.Meta.SyncID), zap.Error(err))
		}
		return
	}

	// savedOnly 的增改不在这里入队：传不传、带哪几端由下面这一轮的 claimSaved 决定。它们从没
	// 上传过的行，账号里也没有副本要删。
	savedOnly := s.isSavedOnly(ch.Kind)
	if savedOnly && ch.Op == OpDelete && !ch.Meta.IsClaimed() {
		return
	}
	if !savedOnly || ch.Op == OpDelete {
		if err := s.enqueue(ctx, accountID, ch, cascadeUpdates...); err != nil {
			logger.Ctx(ctx).Warn("sync_svc.NotifyLocalChange: enqueue failed",
				zap.String("kind", ch.Kind), zap.String("op", ch.Op), zap.Error(err))
			return
		}
	}

	bgCtx := context.WithoutCancel(ctx)
	s.background(func() {
		if err := s.syncOnce(bgCtx, false); err != nil {
			logger.Ctx(bgCtx).Debug("sync_svc.NotifyLocalChange: push failed, staying queued",
				zap.String("kind", ch.Kind), zap.Error(err))
		}
	})
}

// cascadeLocalDelete 跑本机删除那一侧的连带清理（见 localCascader）。失败只记日志：
// 本地写入早已落库，同步层没有资格让它失败（R8 的同一口径）。
func (s *service) cascadeLocalDelete(ctx context.Context, ch LocalChange) []relatedRow {
	cascader, ok := s.adapters[ch.Kind].(localCascader)
	if !ok {
		return nil
	}
	updated, err := cascader.cascadeLocal(ctx, ch.Meta.SyncID)
	if err != nil {
		logger.Ctx(ctx).Warn("sync_svc.cascadeLocalDelete: local cascade failed",
			zap.String("kind", ch.Kind), zap.String("syncId", ch.Meta.SyncID), zap.Error(err))
		return nil
	}
	return updated
}

// claimAnonymousQueue attaches R13 runtime-claim mutations recorded while
// logged out to the account that has just authenticated. It reuses the normal
// outbound queue: account 0 is only a temporary local holding key and is never
// sent to the server.
//
// 一条集合 UPDATE（要求 15）：此前是先 ListByAccount(0) 整批读出来，再逐行
// Create + Delete，M 行就是 1 次读 + 2M 次写事务，且这一对不是原子的。改成
// ReassignAccount 后原行的 id / EntitySyncID / Op / QueuedAt 都不变，只有
// SyncAccountID 换了主人。
func (s *service) claimAnonymousQueue(ctx context.Context, accountID int64) error {
	return syncqueue_repo.OutboundQueue().ReassignAccount(ctx, 0, accountID)
}

// claimForCurrentAccount 把本机**不属于当前账号**的存活行归入它，并**带着各自那个
// 同步标识**正常上行。两类行都收：
//
//   - 登录前已有的行（R12a）。它们不是别人的数据，只是还没上过云。
//   - 属于**上一个**账号的行（规格 2026-09-04 决策 1，推翻 R13a）。这一类的版本号
//     由仓储一并清零：那是上一个账号那套序列里的坐标，拿它当基版本上行是撒谎。
//
// 每一轮同步都跑一次，不另记「认领过没有」的状态：判据是行上的归属，认领完成之后
// 就是空集，因此重跑是幂等的。软删行与墓碑一律不收（决策 3）——给一个账号推它从没
// 有过的墓碑会按 R6 永久占掉那个同步标识，而那条删除是欠着上一个账号的债，留在它
// 名下等它登回来（见 NotifyLocalChange 的删除分支）。
//
// **排在 ensureServerIdentity 之后**（见 SyncOnce）。换账号时那一步会先拉一份新账号
// 的全量快照，跨账号唯一会撞上的那个固定同步标识（agent_entity.DefaultAgentSyncID）
// 因此已经被新账号那份覆盖、归属也已改写；认领于是自然跳过它，不会把上一个账号的
// 那份推上去。次序反过来这条保证就没了。
//
// accountFirst 与 savedOnly 的类型不在这里认领，它们等下行之后（claimAccountFirst、
// claimSaved）。held 是还没裁定的
// 暂定引擎配置（provisional.go），这一次不收。
func (s *service) claimForCurrentAccount(ctx context.Context, accountID int64, held []string) error {
	for _, kind := range syncKinds {
		if _, ok := s.adapters[kind].(accountFirst); ok {
			continue
		}
		if s.isSavedOnly(kind) {
			continue
		}
		var except []string
		if kind == syncwire.KindEngineProfile {
			except = held
		}
		if _, err := s.claimKind(ctx, kind, accountID, except...); err != nil {
			return err
		}
	}
	return nil
}

// claimKind 认领一种对象并入队，返回收进来的行数。except 里的标识这一次不收。
func (s *service) claimKind(ctx context.Context, kind string, accountID int64, except ...string) (int, error) {
	rows, err := syncstate_repo.SyncState().ClaimForAccount(ctx, kind, accountID, except...)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	if isBoardKind(kind) {
		// 看板刚被并进这个账号：合并的后果要说在前面（一次性说明）。
		s.markBoardJoinNotice(ctx)
	}
	// 同一 kind 的这些行合成一次批量写入（要求 15）：先把每一行（连同各自的
	// 从属行）构建成队列行，凑齐整个 kind 再落库一次，而不是每行单独一次
	// BEGIN IMMEDIATE。
	var queueRows []*syncqueue_entity.OutboundQueueItem
	for _, row := range rows {
		ad := s.adapters[kind]
		if ad == nil {
			// 引擎没装配这一类的适配器（单机构建 / 只装了子集的测试）：这一行
			// 入不了队，归属也不改，与 buildQueueRows 对未知 kind 的处理一致。
			continue
		}
		// 基版本沿用仓储交回来的那一个：server 从没见过的行、以及刚从上一个
		// 账号收过来的行都是 0，按 R4a 当新建处理。
		built, err := s.buildQueueRows(ctx, accountID, LocalChange{
			Kind: kind, Op: OpCreate,
			Meta: syncmeta_entity.SyncMeta{
				SyncID: row.SyncID, SyncAccountID: accountID, SyncVersion: row.Version,
			},
		})
		if err != nil {
			return 0, err
		}
		queueRows = append(queueRows, built...)
		// 本行刚拿到身份：引用它的那些行此前上过行，但引用只能写成空串——
		// 它们在本机已经同步过，不会自己重发，这是唯一能把引用补正的机会
		// （见 adapter.dependentsOnClaim）。
		holders, err := ad.dependentsOnClaim(ctx, row.SyncID)
		if err != nil {
			return 0, err
		}
		queueRows = append(queueRows, s.queueRowsForRelated(accountID, OpUpdate, holders)...)
	}
	if err := syncqueue_repo.OutboundQueue().CreateMany(ctx, queueRows); err != nil {
		return 0, err
	}
	logger.Ctx(ctx).Info("sync_svc.claimKind: claimed rows that did not belong to this account",
		zap.String("kind", kind), zap.Int("count", len(rows)))
	return len(rows), nil
}

// reconcileLostTombstones 补上「本机已经软删、这条删除却从没送达过 server」的那些行
// （R6：删除必须到达各端）。
//
// 需要这条兜底，是因为一次没发生的入队此后没有任何取数会再看见那一行：
// ClaimForAccount 与 ListUnversioned 都只收存活的行。server 那份于是一直活着，控制台一直
// 列着一个用户明明删过的对象——这正是登出期间删除被丢掉后留下的存量。
//
// 每一轮都跑一次，不另记「补过没有」的状态：判据就是行上的 sync_deleted_at 为 0，而
// 一条墓碑上行成功之后 applyPushResult 当场把删除时刻写进这一列，第一轮之后它自然是
// 空集。入队而不是直接推，是为了走同一条出站队列——折叠（collapseQueue）会把它与可能
// 已经排在队列里的同一条删除合成一条，离线时它也和别的改动一样留在队列里等下一轮。
func (s *service) reconcileLostTombstones(ctx context.Context, accountID int64) error {
	for _, kind := range syncKinds {
		rows, err := syncstate_repo.SyncState().ListUnsyncedTombstones(ctx, kind, accountID)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		// 同一 kind 的这些墓碑合成一次批量写入（要求 15），道理同 claimForCurrentAccount。
		var queueRows []*syncqueue_entity.OutboundQueueItem
		for _, row := range rows {
			built, err := s.buildQueueRows(ctx, accountID, LocalChange{
				Kind: kind, Op: OpDelete,
				Meta: syncmeta_entity.SyncMeta{
					SyncID: row.SyncID, SyncAccountID: accountID, SyncVersion: row.Version,
				},
			})
			if err != nil {
				return err
			}
			queueRows = append(queueRows, built...)
			logger.Ctx(ctx).Info("sync_svc.reconcileLostTombstones: queued a delete that never reached the server",
				zap.String("kind", kind), zap.String("syncId", row.SyncID))
		}
		if err := syncqueue_repo.OutboundQueue().CreateMany(ctx, queueRows); err != nil {
			return err
		}
	}
	return nil
}

// enqueue 把一条本地改动（连同它的从属行 / 子行，以及本机级联改写过同步内容的
// 关联行）写进出站队列，一次批量写入（要求 15）。
func (s *service) enqueue(ctx context.Context, accountID int64, ch LocalChange, cascadeUpdates ...relatedRow) error {
	rows, err := s.buildQueueRows(ctx, accountID, ch)
	if err != nil {
		return err
	}
	if len(cascadeUpdates) > 0 {
		rows = append(rows, s.queueRowsForRelated(accountID, OpUpdate, cascadeUpdates)...)
	}
	return syncqueue_repo.OutboundQueue().CreateMany(ctx, rows)
}

// buildQueueRows 把一条本地改动（连同它的从属行 / 子行）构建成待写入出站队列的行，
// 不做任何 I/O 写入——只读它的从属行 / 子行。调用方决定何时、以什么粒度批量落库：
// 单条编辑（NotifyLocalChange）当场写一次；同一 kind 认领 / 补齐的多条改动
// （claimForCurrentAccount / reconcileLostTombstones）先把各行构建好的队列行拼在
// 一起，整个 kind 只落库一次。
//
//   - 增改：adapter.dependents 报出的从属行随本行一起入队——它们是独立的同步对象，
//     却只跟着本行的写入路径变化。
//   - 删除：子行一并落墓碑（R6）——删项目连它的路径记录与成员关系，删 Agent 连
//     它的成员关系。
func (s *service) buildQueueRows(ctx context.Context, accountID int64, ch LocalChange) ([]*syncqueue_entity.OutboundQueueItem, error) {
	ad := s.adapters[ch.Kind]
	if ad == nil {
		return nil, nil
	}

	var related []relatedRow
	var err error
	if ch.Op == OpDelete {
		related, err = ad.children(ctx, ch.Meta.SyncID)
	} else {
		related, err = ad.dependents(ctx, ch.Meta.SyncID)
	}
	if err != nil {
		return nil, err
	}

	now := s.now()
	rows := make([]*syncqueue_entity.OutboundQueueItem, 0, len(related)+1)
	rows = append(rows, &syncqueue_entity.OutboundQueueItem{
		SyncAccountID: accountID,
		EntityType:    ch.Kind,
		LocalID:       ch.LocalID,
		EntitySyncID:  ch.Meta.SyncID,
		Op:            ch.Op,
		BaseVersion:   ch.Meta.SyncVersion,
		QueuedAt:      now,
	})
	return append(rows, s.queueRowsForRelated(accountID, ch.Op, related)...), nil
}

// queueRowsForRelated 把一批从属行 / 子行翻成队列行。op 是 Delete 时它们是跟着落碑
// 的子行（R6），否则是一次重发（基版本取它们在本机那一版，server 才把它当更新）。
func (s *service) queueRowsForRelated(
	accountID int64, op string, related []relatedRow,
) []*syncqueue_entity.OutboundQueueItem {
	now := s.now()
	rows := make([]*syncqueue_entity.OutboundQueueItem, 0, len(related))
	for _, r := range related {
		if r.SyncID == "" {
			continue
		}
		rowOp := OpUpdate
		if op == OpDelete {
			rowOp = OpDelete
		}
		rows = append(rows, &syncqueue_entity.OutboundQueueItem{
			SyncAccountID: accountID,
			EntityType:    r.Kind,
			LocalID:       r.LocalID,
			EntitySyncID:  r.SyncID,
			Op:            rowOp,
			BaseVersion:   r.Version,
			QueuedAt:      now,
		})
	}
	return rows
}
