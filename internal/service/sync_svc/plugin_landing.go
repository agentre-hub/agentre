package sync_svc

import (
	"context"
	"fmt"
	"slices"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件是账号里的一个插件落到本机。本机可能已经有同一个标识、却还没进账号的一份（没有登录时装的，
// 或 server 数据重建后账号不认识了的），它的可用设置与绑定的人要在这里并进账号那一份：写入之后本机
// 就读不到它了。规则见 plugin_entity.DeviceState 与 MergeAvailability；密钥与数据目录不在这张表里，
// 由 plugin_svc 按 CarryFrom 接着搬。

// landPlugin 落地账号里的一个插件，并记下它的版本。
func (s *service) landPlugin(ctx context.Context, accountID int64, in *inbound) error {
	p, err := decodePlugin(in)
	if err != nil {
		return err
	}
	row, retired, err := findPluginTarget(ctx, in.SyncID, p.Key)
	if err != nil {
		return err
	}
	if row == nil {
		row = &plugin_entity.Plugin{}
		if err := fillPlugin(row, in.SyncID, p); err != nil {
			return err
		}
		if err := plugin_repo.Plugin().Create(ctx, row); err != nil {
			return err
		}
		return s.saveInboundMeta(ctx, accountID, in)
	}
	merging, uninstalled, err := s.pluginAwaits(ctx, accountID, row)
	if err != nil {
		return err
	}
	local := *row
	if err := fillPlugin(row, in.SyncID, p); err != nil {
		return err
	}
	if !merging && !uninstalled {
		if err := keepAccountState(row, &local, accountID); err != nil {
			return err
		}
		return s.tx.RunInTx(ctx, func(ctx context.Context) error {
			if err := overwritePlugin(ctx, row, retired); err != nil {
				return err
			}
			return s.saveInboundMeta(ctx, accountID, in)
		})
	}

	var merged pluginMerge
	if uninstalled {
		// 本机这一行已经卸载，它的设置不再算数；只看要不要跟着停用。
		if err := row.SetDeviceState(plugin_entity.DeviceState{}); err != nil {
			return err
		}
		if row.KeepLocalChoice(&local) {
			merged = mergedChanged
		}
	} else if merged, err = s.mergePlugin(ctx, accountID, row, &local); err != nil {
		return err
	}
	if err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := overwritePlugin(ctx, row, retired); err != nil {
			return err
		}
		if err := s.saveInboundMeta(ctx, accountID, in); err != nil {
			return err
		}
		if merged == mergedDifferent && local.IsActive() {
			if err := s.recordReplacedPlugin(ctx, accountID, &local, in); err != nil {
				return err
			}
		}
		if merged != mergedChanged {
			return nil
		}
		return syncqueue_repo.OutboundQueue().CreateMany(ctx, s.queueRowsForRelated(accountID, OpUpdate, []relatedRow{{
			Kind: syncwire.KindPlugin, LocalID: row.ID, SyncID: row.SyncID, Version: in.Version,
		}}))
	}); err != nil {
		return err
	}
	s.flushAgain = s.flushAgain || merged == mergedChanged
	logger.Ctx(ctx).Info("sync_svc.landPlugin: a plugin of this device joined the account's copy",
		zap.String("pluginKey", row.Key), zap.String("syncId", row.SyncID), zap.String("localSyncId", local.SyncID),
		zap.Bool("sameOrigin", merged != mergedDifferent), zap.Bool("uploads", merged == mergedChanged))
	return nil
}

// overwritePlugin 写回 row。同步标识唯一：retired 是占着它、已经删掉的旧行，先让出来。
func overwritePlugin(ctx context.Context, row, retired *plugin_entity.Plugin) error {
	if retired != nil {
		retired.SyncID = ""
		if err := plugin_repo.Plugin().Update(ctx, retired); err != nil {
			return err
		}
	}
	return plugin_repo.Plugin().Update(ctx, row)
}

// findPluginTarget 找出要被账号这一份写入的本机行；都没有时 row 为 nil。
//
// 标识（key）在本机只能有一个：别的同步标识占着它时写进那一行。retired 是同步标识相同、但已经删掉
// 的旧行，写入之前要把同步标识让出来。
func findPluginTarget(ctx context.Context, syncID, key string) (row, retired *plugin_entity.Plugin, err error) {
	byID := &plugin_entity.Plugin{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindPlugin, syncID, byID)
	if err != nil {
		return nil, nil, err
	}
	if found && byID.IsActive() {
		return byID, nil, nil
	}
	held, err := plugin_repo.Plugin().FindByKey(ctx, key)
	switch {
	case err != nil:
		return nil, nil, err
	case held != nil && held.IsDirectory():
		return nil, nil, fmt.Errorf("plugin key %q: %w", key, errLocalOnlyPluginKeyConflict)
	case !found:
		return held, nil, nil
	case held != nil && held.HasUI():
		return held, byID, nil
	default:
		return byID, nil, nil
	}
}

// pluginAwaits 报告本机这一行是不是还没进账号、要并进去的界面插件；uninstalled 表示它在进账号之前就被
// 用户卸载了。正从别的账号换过来时，带着这个账号标识的行只是上次离开时的旧副本，以账号为准：拿它合并
// 会把离开期间取消的授权又加回去。
func (s *service) pluginAwaits(ctx context.Context, accountID int64, row *plugin_entity.Plugin) (merging, uninstalled bool, err error) {
	state, err := row.GetDeviceState()
	if err != nil || !row.AwaitsAccount(accountID) {
		return false, false, err
	}
	if row.SyncAccountID != 0 {
		if arriving, err := s.arrivingAt(ctx, accountID); err != nil || arriving {
			return false, false, err
		}
	}
	merging = row.IsActive() || state.Withdrawn
	return merging, !merging, nil
}

// keepAccountState 是账号自己的插件换到新一版时留下的本机状态。
func keepAccountState(row, before *plugin_entity.Plugin, accountID int64) error {
	old, err := before.GetDeviceState()
	if err != nil {
		return err
	}
	var state plugin_entity.DeviceState
	if before.SyncAccountID == accountID {
		state.CarryFrom = old.CarryFrom
	}
	return row.SetDeviceState(state)
}

type pluginMerge int

const (
	// mergedAsIs 合并之后与账号里的一样，不必上行。
	mergedAsIs pluginMerge = iota
	// mergedChanged 本机的设置并了进去，要送回账号。
	mergedChanged
	// mergedDifferent 标识相同、来源不同：是另一个插件，以账号的为准，什么都不并。
	mergedDifferent
)

// mergePlugin 把 local 的设置并进刚写好账号定义的 row。
func (s *service) mergePlugin(ctx context.Context, accountID int64, row, local *plugin_entity.Plugin) (pluginMerge, error) {
	before, err := local.GetDeviceState()
	if err != nil {
		return mergedAsIs, err
	}
	if before.RequestedFor == accountID && local.SyncID == row.SyncID {
		return mergedChanged, keepLocalSettings(row, local, before)
	}
	localSource, err := local.GetSource()
	if err != nil {
		return mergedAsIs, err
	}
	source, err := row.GetSource()
	if err != nil {
		return mergedAsIs, err
	}
	if local.SyncID != row.SyncID && !plugin_entity.SameOrigin(localSource, source) {
		return mergedDifferent, row.SetDeviceState(plugin_entity.DeviceState{})
	}

	state := plugin_entity.DeviceState{CarryFrom: before.CarryFrom}
	if local.SyncID != row.SyncID {
		state.CarryFrom = local.SyncID
	}
	if err := row.SetDeviceState(state); err != nil {
		return mergedAsIs, err
	}
	live, brought, err := s.agentsHere(ctx)
	if err != nil {
		return mergedAsIs, err
	}
	granted, err := row.MergeAvailability(local, live, brought)
	if err != nil {
		return mergedAsIs, err
	}
	bound, err := adoptPeople(row, local)
	if err != nil {
		return mergedAsIs, err
	}
	if chosen := row.KeepLocalChoice(local); !granted && !bound && !chosen {
		return mergedAsIs, nil
	}
	return mergedChanged, row.Check()
}

// keepLocalSettings 用在刚由这台设备请 server 装上的那一份：账号里的设置都是默认值，以本机的为准。
func keepLocalSettings(row, local *plugin_entity.Plugin, before plugin_entity.DeviceState) error {
	row.Enabled = row.Enabled && local.Enabled
	row.ConfigJSON, row.PlacementJSON, row.ToolModesJSON = local.ConfigJSON, local.PlacementJSON, local.ToolModesJSON
	row.AgentSyncIDsJSON, row.ExcludedAgentSyncIDsJSON = local.AgentSyncIDsJSON, local.ExcludedAgentSyncIDsJSON
	row.AutoGrant, row.LinkJSON = local.AutoGrant, local.LinkJSON
	if err := row.KeepDeclaredConfig(); err != nil {
		return err
	}
	if err := row.SetDeviceState(plugin_entity.DeviceState{CarryFrom: before.CarryFrom}); err != nil {
		return err
	}
	return row.Check()
}

// adoptPeople 在账号那一份还没有绑定任何人时，沿用本机绑定的人。
func adoptPeople(row, local *plugin_entity.Plugin) (bool, error) {
	mine, err := local.GetLink()
	if err != nil || mine == nil || len(mine.People) == 0 {
		return false, err
	}
	link, err := row.GetLink()
	if err != nil || link != nil && len(link.People) > 0 {
		return false, err
	}
	if link == nil {
		link = &plugin_entity.Link{}
	}
	link.People = slices.Clone(mine.People)
	return true, row.SetLink(link)
}

// agentsHere 列出现有的 agent，与其中由这台设备带进账号的：还没上过云的，或最后由本机写进账号的。
func (s *service) agentsHere(ctx context.Context) (live, brought []string, err error) {
	agents, err := agent_repo.Agent().List(ctx)
	if err != nil {
		return nil, nil, err
	}
	who, err := s.readAccount(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, a := range agents {
		if a.SyncID == "" {
			continue
		}
		live = append(live, a.SyncID)
		if a.SyncVersion == 0 || a.SyncOriginFingerprint == devicefp.LastWriter(who.fingerprint) {
			brought = append(brought, a.SyncID)
		}
	}
	return live, brought, nil
}

// recordReplacedPlugin 把被账号里同标识的另一个插件换掉的那一份记进「没能同步的改动」。
func (s *service) recordReplacedPlugin(ctx context.Context, accountID int64, local *plugin_entity.Plugin, in *inbound) error {
	out, err := pluginOutbound(local)
	if err != nil {
		return err
	}
	return s.recordLostChange(ctx, accountID, &syncqueue_entity.LostChange{
		EntityType:   syncwire.KindPlugin,
		EntitySyncID: local.SyncID,
		Reason:       syncqueue_entity.ReasonOverwritten,
		PayloadJSON:  string(out.Payload),
		OriginDevice: originDeviceOf(in.OriginFingerprint),
		OccurredAt:   s.now(),
	})
}
