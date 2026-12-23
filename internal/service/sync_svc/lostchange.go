package sync_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// OriginDeviceServer 是「这一版是被**服务端**覆盖掉的」这个来源标识。
//
// server 的组织管理面让浏览器直接建 / 改 / 删组织架构，那些行在 server 上记的
// origin_fingerprint 是空串（server 侧决策 21：不是任何一台机器推上来的）。冲突应答
// 因此会带回空串，而 R5 要向用户交代覆盖方是谁 —— 留空会落到「不知道被谁」那一支。
// 这个哨兵值让呈现层能把它译成「服务端（浏览器）」（sync.lostChanges.originServer）。
//
// 它不会与真的机器撞：指纹是内容哈希，不会等于这四个字母。
const OriginDeviceServer = "server"

// originDeviceOf 把冲突应答里的来源机器指纹翻成留存记录里的那一格。
func originDeviceOf(originFingerprint devicefp.LastWriter) string {
	if originFingerprint == "" {
		return OriginDeviceServer
	}
	return string(originFingerprint)
}

// Status 同步区要展示的状态。未登录时 Enabled 为 false —— 界面据此让整个同步项
// 不存在（R12）。读不出登录状态是错误，不当成未登录：启动时的自动添加据 Enabled 判断
// 「本机的数据就是全部」。
func (s *service) Status(ctx context.Context) (*Status, error) {
	who, err := s.readAccount(ctx)
	if err != nil {
		return nil, err
	}
	accountID := who.accountID
	if accountID == 0 {
		return &Status{}, nil
	}
	st, err := s.loadCursor(ctx, accountID)
	if err != nil {
		return nil, err
	}
	outbound, err := syncqueue_repo.OutboundQueue().ListByAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	deferred, err := syncqueue_repo.InboundQueue().ListByAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	lost, err := syncqueue_repo.LostChange().ListByAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	boardNotice, err := s.BoardJoinNoticePending(ctx)
	if err != nil {
		return nil, err
	}
	return &Status{
		Enabled:         true,
		AccountID:       accountID,
		Cursor:          st.Cursor,
		LastSuccessAt:   st.LastSuccessAt,
		CaughtUp:        s.hasCaughtUp(accountID),
		PendingCount:    len(outbound) + len(deferred),
		DeferredCount:   len(deferred),
		LostChangeCount: len(lost),
		LastError:       s.getLastErr(),

		BoardJoinNoticePending: boardNotice,
		VersionMismatch:        s.versionMismatchView(),
	}, nil
}

// versionMismatchView 把网络出入口上的版本状态映射成界面用的那一份；入口没有这个
// 能力（单机 / 测试替身）或没暂停时是 nil。这是唯一一处映射，界面不解析 LastError。
func (s *service) versionMismatchView() *SyncVersionMismatchView {
	gate, ok := s.getTransport().(SyncVersionGate)
	if !ok {
		return nil
	}
	mismatch := gate.SyncVersionMismatch()
	if mismatch == nil {
		return nil
	}
	return &SyncVersionMismatchView{
		ServerVersion: mismatch.ServerVersion,
		ClientVersion: mismatch.ClientVersion,
	}
}

// ListLostChanges 「没能同步的改动」列表（R5）：三种原因共用一份，只列当前账号的
// ——上一个账号的记录留在本地，但不在新账号下展示（R13a）。
func (s *service) ListLostChanges(ctx context.Context) ([]*LostChangeView, error) {
	accountID, _, _, _, ok := s.account(ctx)
	if !ok {
		return []*LostChangeView{}, nil
	}
	rows, err := syncqueue_repo.LostChange().ListByAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]*LostChangeView, 0, len(rows))
	for _, row := range rows {
		out = append(out, &LostChangeView{
			ID:           row.ID,
			EntityType:   row.EntityType,
			EntitySyncID: row.EntitySyncID,
			Reason:       row.Reason,
			PayloadJSON:  withoutProviderKey(row.EntityType, row.PayloadJSON),
			OriginDevice: row.OriginDevice,
			BaseVersion:  row.BaseVersion,
			OccurredAt:   row.OccurredAt,
		})
	}
	return out, nil
}

// RestoreLostChange 把某一版恢复成当前值：这是一次普通的本地修改，按 R3 正常上行。
//
// 目标已经在别处被删除时明确失败（R5a）——本机已经收到那份墓碑，或者上行时被
// server 按基版本判定拒绝。两种情况都返回 TargetDeleted，界面据此说明「恢复不会
// 让它回来」并给出「按这份内容新建」。
func (s *service) RestoreLostChange(ctx context.Context, id int64) (*RestoreOutcome, error) {
	accountID, _, _, _, ok := s.account(ctx)
	if !ok {
		return nil, ErrNotLoggedIn
	}
	row, err := s.findLostChange(ctx, accountID, id)
	if err != nil {
		return nil, err
	}
	ad := s.adapters[row.EntityType]
	if ad == nil {
		return nil, ErrLostChangeNotFound
	}

	_, deleted, found, err := syncstate_repo.SyncState().FindVersion(ctx, row.EntityType, row.EntitySyncID)
	if err != nil {
		return nil, err
	}
	if found && deleted {
		return &RestoreOutcome{TargetDeleted: true}, nil
	}

	in := inboundOfLostChange(row, row.EntitySyncID)
	if err := s.applyLostChange(ctx, accountID, ad, in, row.EntitySyncID); err != nil {
		return nil, err
	}

	// 恢复后的这一行按本端当前见到的版本上行；server 若判它已是墓碑，上行结果会
	// 把本机也置成墓碑（acceptRemoteTombstone），下面再查一次即可分辨。
	version, _, _, err := syncstate_repo.SyncState().FindVersion(ctx, row.EntityType, row.EntitySyncID)
	if err != nil {
		return nil, err
	}
	s.NotifyLocalChange(ctx, LocalChange{
		Kind: row.EntityType, Op: OpUpdate,
		Meta: syncmeta_entity.SyncMeta{
			SyncID: row.EntitySyncID, SyncAccountID: accountID, SyncVersion: version,
		},
	})
	if err := s.SyncOnce(ctx); err != nil {
		// 服务端此刻不可达：改动已经落在本地并留在队列里，联网后补齐（R7）。
		return &RestoreOutcome{Restored: true}, syncqueue_repo.LostChange().Delete(ctx, row.ID)
	}
	_, deleted, found, err = syncstate_repo.SyncState().FindVersion(ctx, row.EntityType, row.EntitySyncID)
	if err != nil {
		return nil, err
	}
	if found && deleted {
		return &RestoreOutcome{TargetDeleted: true}, nil
	}
	return &RestoreOutcome{Restored: true}, syncqueue_repo.LostChange().Delete(ctx, row.ID)
}

// RecreateFromLostChange 按这份内容新建一个对象（R5a）：分配新的同步标识，作为一个
// 新对象正常上行——它不是复活，原来那个仍然是墓碑（R6 不被破坏）。
func (s *service) RecreateFromLostChange(ctx context.Context, id int64) error {
	accountID, _, _, _, ok := s.account(ctx)
	if !ok {
		return ErrNotLoggedIn
	}
	row, err := s.findLostChange(ctx, accountID, id)
	if err != nil {
		return err
	}
	ad := s.adapters[row.EntityType]
	if ad == nil {
		return ErrLostChangeNotFound
	}
	in := inboundOfLostChange(row, syncmeta_entity.NewSyncID())
	if err := s.applyLostChange(ctx, accountID, ad, in, row.EntitySyncID); err != nil {
		return err
	}
	s.NotifyLocalChange(ctx, LocalChange{
		Kind: row.EntityType, Op: OpCreate,
		Meta: syncmeta_entity.SyncMeta{SyncID: in.SyncID, SyncAccountID: accountID},
	})
	return syncqueue_repo.LostChange().Delete(ctx, row.ID)
}

// DiscardLostChange 丢掉一条记录（用户看过了、不想要了）。
func (s *service) DiscardLostChange(ctx context.Context, id int64) error {
	accountID, _, _, _, ok := s.account(ctx)
	if !ok {
		return ErrNotLoggedIn
	}
	row, err := s.findLostChange(ctx, accountID, id)
	if err != nil {
		return err
	}
	return syncqueue_repo.LostChange().Delete(ctx, row.ID)
}

// inboundOfLostChange 把一条留存记录翻回落地用的下行项。**自然键必须一起带上**
// （R5a）：路径记录靠 (项目同步标识, agentred 指纹) 才解析得出归属，远端 backend
// 靠指纹才不会被当成本机的——这两项不在正文里，是上行项的顶层字段（决策 26）。
func inboundOfLostChange(row *syncqueue_entity.LostChange, syncID string) *inbound {
	return &inbound{
		Kind:                row.EntityType,
		SyncID:              syncID,
		ScopeSyncID:         row.ScopeSyncID,
		AgentredFingerprint: row.AgentredFingerprint,
		Payload:             json.RawMessage(row.PayloadJSON),
	}
}

// applyLostChange 把一份留存的正文落成 in.SyncID 那一行。
//
// 带密钥的对象补上 providerKey 现在的 key，写入同样会中途失败或停下，把本机那把 key 弄丢，
// 所以与下行同一条规矩（见 keyed.go）：占着同步锁、先留标记、成功才撤。没成时标记还在，
// 下一轮从账号重新落地当前版本，这条记录也还在，可以再恢复一次。本机没有的行（按记录新建）
// 账号也没见过，不留标记。账号那一版还没落地的行不恢复：手上的 key 不是账号现在那把，恢复的
// 内容也会随即被那一版盖掉。
func (s *service) applyLostChange(
	ctx context.Context, accountID int64, ad adapter, in *inbound, providerKey string,
) error {
	if !carriesKey(in.Kind) {
		return s.applyLocally(ctx, ad, in)
	}
	s.syncing.Lock()
	defer s.syncing.Unlock()
	held, err := s.heldSet(ctx, accountID)
	if err != nil {
		return err
	}
	if held[rowKey(in.Kind, in.SyncID)] {
		return ErrAccountVersionPending
	}
	if err := withCurrentProviderKey(ctx, in, providerKey); err != nil {
		return err
	}
	// 行在、版本号却是 0：重建清过它，账号里可能有，标记按 versionUnknown 留。
	version, _, found, err := syncstate_repo.SyncState().FindVersion(ctx, in.Kind, in.SyncID)
	if err != nil {
		return err
	}
	if !found {
		return s.applyLocally(ctx, ad, in)
	}
	if err := s.enqueueInbound(ctx, accountID, &inbound{
		Kind: in.Kind, SyncID: in.SyncID, Version: version,
	}); err != nil {
		return err
	}
	if err := s.applyLocally(ctx, ad, in); err != nil {
		return err
	}
	return s.release(ctx, accountID, in)
}

// applyLocally 把一份留存的正文落成本地行。引用目标缺失时明确失败——恢复是一次
// 用户主动的动作，不该悄悄变成一条暂缓落地的行。
func (s *service) applyLocally(ctx context.Context, ad adapter, in *inbound) error {
	if err := syncwire.RequirePayloadFields(in.Kind, in.Payload); err != nil {
		return err
	}
	resolved, _, err := resolveRefs(ctx, ad.refs(in))
	if err != nil {
		return err
	}
	return localsync.VersionMismatchUserError(ctx, ad.apply(ctx, in, resolved))
}

func (s *service) findLostChange(
	ctx context.Context, accountID, id int64,
) (*syncqueue_entity.LostChange, error) {
	rows, err := syncqueue_repo.LostChange().ListByAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ID == id {
			return row, nil
		}
	}
	return nil, ErrLostChangeNotFound
}
