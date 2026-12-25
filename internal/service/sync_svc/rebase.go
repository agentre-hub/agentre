package sync_svc

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/app_setting_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件只处置一种失效：**server 不认识本端的下行游标**（internal/pkg/syncwire.ErrCursorUnknown）。
//
// 它发生在账号的版本序列被从头开始的时候——服务端数据库被重建，或用户换了一套自建
// 服务端。这与 R6a 的「离线超窗口」是**相反**的两件事，因此走两条不同的路：
//
//   - R6a（上行被拒）：server 的历史是全的、本端的不全。以快照为准，队列里基版本
//     对不上的一律拦下并进 R5 列表（reevaluateAfterResync）——那正是防止一台陈旧的
//     机器把已被回收的删除推回来的那道闸。**不重推。**
//   - 本文件（下行被拒）：server 的历史没了、本端的才是全的。不重推的话，那些「以为
//     自己同步过了」的行会静默留在本机：出站队列是空的，界面上待同步是 0、没有任何
//     错误，两台机器从此互相看不见。
//
// 重推的边界只有一条，也是这条路径上唯一的真陷阱：**已被服务端正当删除的行不许被
// 推回去（R6）。** 靠的是次序——先忘掉旧版本号，再让全量快照（含窗口内的墓碑）落地，
// 最后才在**落地之后的**存活行里挑重推对象。墓碑落地时那一行已经不在了，挑不到它。

// rebase 重建整份历史：忘掉上一套 server 的版本号 → 拉一份全量快照 → 把快照没送来
// 的存活行重新入队上行。
//
// 三步的次序不能改。先忘版本号，快照才落得下去（applyInbound 的版本守卫是「本机
// 版本 >= 来的版本就不落」，而新序列的版本号普遍比旧序列小）；快照先落地，重推才
// 挑得对（server 认识的行已经拿到新版本号，被删的行已经不在了）。
//
// 分成两步：beginRebase 只动本机、不联网；finishRebase 从已保存的游标接着拉。第二步可能
// 被版本不一致或网络打断，之后的任何一轮都只接着做第二步（见 resumeRebase）。
//
// 返回值是「快照拉到头了没有」。
func (s *service) rebase(ctx context.Context, accountID int64) (bool, error) {
	if err := s.beginRebase(ctx, accountID); err != nil {
		return false, err
	}
	return s.finishRebase(ctx, accountID)
}

// beginRebase 摘掉本机的旧坐标，并记下「重建还没做完」。
//
// 待续标记写在忘掉版本号之后、清游标之前：只要标记在，版本号就一定已经清过，接着拉才
// 落得下去；而游标还没清时，接着拉会再次得到「不认识游标」，从头再来。
func (s *service) beginRebase(ctx context.Context, accountID int64) error {
	logger.Ctx(ctx).Warn("sync_svc.beginRebase: server does not recognize our cursor, rebuilding from a full snapshot",
		zap.Int64("accountId", accountID))
	if err := s.forgetServerVersions(ctx); err != nil {
		return err
	}
	if err := s.forgetHeldVersions(ctx, accountID); err != nil {
		return err
	}
	if err := s.forgetLocalPathReport(ctx, accountID); err != nil {
		return err
	}
	if err := s.saveRebasePending(ctx, accountID); err != nil {
		return err
	}
	return s.saveCursor(ctx, cursorState{AccountID: accountID})
}

// finishRebase 把快照拉完，再重推 server 不认识的本地行。标记最后才清：清了它就等于说
// 这次重建已经做完，没推出去的本地行不会再有人补。
func (s *service) finishRebase(ctx context.Context, accountID int64) (bool, error) {
	complete, err := s.pull(ctx, accountID)
	if errors.Is(err, localsync.ErrCursorUnknown) {
		// 打断期间 server 的历史又换了一次。
		if err = s.beginRebase(ctx, accountID); err == nil {
			complete, err = s.pull(ctx, accountID)
		}
	}
	if err != nil {
		return false, err
	}
	if err := s.requeueUnknownRows(ctx, accountID); err != nil {
		return false, err
	}
	return complete, s.clearRebasePending(ctx)
}

// resumeRebase 接上被打断的重建；没有待续的就什么都不做，返回 false。返回 true 且没有错误
// 时，本机已经重建到当前账号上。
//
// 打断可能持续很久（版本不一致要等用户换版本），期间的编辑都在出站队列里，所以先上行
// 再接着拉：反过来的话，快照会先把这些行盖成 server 的内容，随后上行的也成了那一份。
// 同理不能再忘一次版本号——已经落地的行会被快照重新盖一遍。
func (s *service) resumeRebase(ctx context.Context, accountID int64, origin devicefp.LastWriter) (bool, error) {
	pending, err := s.loadRebasePending(ctx)
	if err != nil || pending == 0 {
		return false, err
	}
	if pending != accountID {
		// 那是为别的账号做的：它清掉的版本号是全部账号共用的，这个账号的游标因此也作废。
		_, err := s.rebase(ctx, accountID)
		return true, err
	}
	if err := s.flush(ctx, accountID, origin); err != nil {
		return false, err
	}
	_, err = s.finishRebase(ctx, accountID)
	return true, err
}

// rebasePendingSettingKey 记着哪个账号的重建还没做完；账号键按 server 地址区分，所以够用。
const rebasePendingSettingKey = "sync.rebase.pending"

type rebasePendingState struct {
	AccountID int64 `json:"account_id"`
}

func (s *service) saveRebasePending(ctx context.Context, accountID int64) error {
	body, err := json.Marshal(rebasePendingState{AccountID: accountID})
	if err != nil {
		return err
	}
	return app_setting_repo.AppSetting().Set(ctx, &app_setting_entity.AppSetting{
		Key:        rebasePendingSettingKey,
		Value:      string(body),
		Updatetime: s.now(),
	})
}

// loadRebasePending 交回没做完的那次重建是为哪个账号做的；0 = 没有。
func (s *service) loadRebasePending(ctx context.Context) (int64, error) {
	row, err := app_setting_repo.AppSetting().Get(ctx, rebasePendingSettingKey)
	if err != nil || row == nil || row.Value == "" {
		return 0, err
	}
	var pending rebasePendingState
	if err := json.Unmarshal([]byte(row.Value), &pending); err != nil {
		return 0, nil //nolint:nilerr // 存坏了当成「没有待续的重建」
	}
	return pending.AccountID, nil
}

func (s *service) clearRebasePending(ctx context.Context) error {
	_, err := app_setting_repo.AppSetting().Delete(ctx, rebasePendingSettingKey)
	return err
}

// forgetServerVersions 清掉本机**存活**行的同步版本号，不分账号。
//
// 它们是**上一套序列**里的值：既比不了大小（R4 的胜负判据要求同一个序列），也会把
// 新序列的全量快照整个挡在版本守卫外面。墓碑标记不清——清掉它等于让已经删掉的行
// 重新变成一条待上行的新建（R6）。
//
// **不按账号过滤**（规格 2026-09-04）。换账号时本机的行还盖着**上一个**账号的版本号，
// 按当前账号过滤等于一行都清不到；而跨账号唯一会撞上的那个固定同步标识
// （agent_entity.DefaultAgentSyncID）恰恰因此让新账号那份被守卫挡掉，随后被上一个
// 账号那份覆盖上去（守卫见 applyInbound，它读的 FindVersion 不带账号条件）。
//
// 软删行的版本号仓储那一侧刻意不清：那是「server 见过这一行」这条事实本身，
// ListUnsyncedTombstones 靠它找出没送达的删除（R6 的本机兜底）。
func (s *service) forgetServerVersions(ctx context.Context) error {
	for _, kind := range syncKinds {
		if err := syncstate_repo.SyncState().ResetVersions(ctx, kind); err != nil {
			return err
		}
	}
	return nil
}

// forgetLocalPathReport 清掉本机路径上报的进度（R16 的内容指纹）。
//
// 那份指纹同样是一份「相对上一套 server」的缓存：内容没变就不发，而新库那边一条
// 都没有。不清掉它，web 端会把每个项目永远显示成「本机未配置路径」——同一个根因
// 造成的第二处静默失联，且因为上报是纯投影，谁都不会报错。
func (s *service) forgetLocalPathReport(ctx context.Context, accountID int64) error {
	return s.saveLocalPathReportState(ctx, localPathReportState{AccountID: accountID})
}

// requeueUnknownRows 把全量快照没送来的存活行重新入队上行。
//
// 判据是「同步版本号仍为 0」——版本号只由 server 在受理上行时分配，快照刚刚给它认识
// 的每一行都盖上了新序列的版本号，剩下还是 0 的就是它不认识的那些。基版本一并为 0：
// 按 R4a 这是一次新建，新库确实从没见过这个标识。
//
// **墓碑不在其中。** 存活判据（ListUnversioned）排除了本机软删的行与墓碑，而快照里
// 那些窗口内的删除刚刚在上一步落了地——被删的行此刻要么已经不存在，要么已经带着
// 墓碑标记，两种都挑不到。这是 R6「删除不会被复活」在这条路径上的落点。
//
// savedOnly 的类型不直接重推：server 换过历史，会话还在不在账号里要重新问，所以退回未归属、
// 交给 claimSaved。
func (s *service) requeueUnknownRows(ctx context.Context, accountID int64) error {
	for _, kind := range syncKinds {
		if ad, ok := s.adapters[kind].(savedOnly); ok {
			if err := ad.releaseUnversioned(ctx, accountID); err != nil {
				return err
			}
			continue
		}
		syncIDs, err := syncstate_repo.SyncState().ListUnversioned(ctx, kind, accountID)
		if err != nil {
			return err
		}
		if len(syncIDs) == 0 {
			continue
		}
		for _, syncID := range syncIDs {
			if err := s.enqueue(ctx, accountID, LocalChange{
				Kind: kind, Op: OpCreate,
				Meta: syncmeta_entity.SyncMeta{SyncID: syncID, SyncAccountID: accountID},
			}); err != nil {
				return err
			}
		}
		logger.Ctx(ctx).Info("sync_svc.requeueUnknownRows: rows the server no longer knows are queued again",
			zap.String("kind", kind), zap.Int("count", len(syncIDs)))
	}
	return nil
}
