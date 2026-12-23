package plugin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件把这台设备上还没进账号的界面插件并入登录的账号。账号里已经有的，由同步落地时合并
// （sync_svc 的 plugin_landing.go），这里只接着搬密钥与数据目录；账号里没有的，在账号的数据全部取回
// 之后请 server 从来源安装同一个版本。每一步的进度都记在插件行的 DeviceState 里，任何一步失败都不删
// 本机的东西，下一轮同步到头时从那里接着做。

const (
	joinRetryBase = 30 * time.Second
	joinRetryMax  = 30 * time.Minute
)

// joinAttempts 记着哪些插件最近没能装进账号、什么时候再试。只在内存里：重启后马上再试一次。
type joinAttempts struct {
	mu   sync.Mutex
	next map[string]joinAttempt
}

type joinAttempt struct {
	failures int
	due      time.Time
}

func joinAttemptKey(accountID int64, syncID string) string {
	return strconv.FormatInt(accountID, 10) + "|" + syncID
}

func (a *joinAttempts) due(key string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !now.Before(a.next[key].due)
}

func (a *joinAttempts) failed(key string, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.next == nil {
		a.next = map[string]joinAttempt{}
	}
	at := a.next[key]
	wait := min(joinRetryBase<<min(at.failures, 10), joinRetryMax)
	a.next[key] = joinAttempt{failures: at.failures + 1, due: now.Add(wait)}
}

func (a *joinAttempts) settled(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.next, key)
}

// OnAccountCaughtUp 在账号的数据全部取回本机之后，把这台设备上的界面插件并进去。安装最久要两分多钟，
// 调用方要放在后台。上一次还没做完时直接返回，由下一轮同步接着触发。
func (s *Service) OnAccountCaughtUp(_ context.Context, accountID int64) {
	if s.accountSync == nil || s.pluginsRepo == nil || !s.beginBG() {
		return
	}
	defer s.bgWG.Done()
	if !s.joinMu.TryLock() {
		return
	}
	defer s.joinMu.Unlock()
	ctx := s.bgCtx
	changed, err := s.joinAccount(ctx, accountID)
	if err != nil && ctx.Err() == nil {
		logger.Ctx(ctx).Warn("plugin_svc.OnAccountCaughtUp: not every plugin of this device joined the account, retrying later",
			zap.Int64("accountId", accountID), zap.Error(err))
	}
	if changed {
		s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
		_ = s.ApplyFromRepo(ctx)
		s.emitPluginsChanged()
	}
}

// joinAccount 是 OnAccountCaughtUp 的本体；调用方持有 joinMu。
func (s *Service) joinAccount(ctx context.Context, accountID int64) (changed bool, err error) {
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return false, err
	}
	var errs []error
	for _, row := range rows {
		if state, _ := row.GetDeviceState(); state.CarryFrom != "" {
			// 密钥或数据目录上次没有搬完，收敛时再搬一次。
			changed = true
		}
		if row.InAccount(accountID) || row.IsDirectory() || !row.HasUI() {
			continue
		}
		if row.SyncID == bundled.SyncID(row.Key) && row.AwaitsAccount(accountID) {
			// 预装的那一份由 server 给每个账号创建一次；账号里没有，就是在那边卸载了，或者马上会加上。
			withdrawn, werr := s.withdrawBundled(ctx, row.SyncID)
			changed = changed || withdrawn
			errs = append(errs, werr)
			continue
		}
		yielded, yerr := s.yieldToAccount(ctx, accountID, row.SyncID, rows)
		changed = changed || yielded
		if yerr != nil {
			errs = append(errs, yerr)
			continue
		}
		if !s.dueToJoin(row, accountID) {
			continue
		}
		joined, jerr := s.installInAccount(ctx, accountID, row.SyncID)
		changed = changed || joined
		errs = append(errs, jerr)
		if errors.Is(jerr, ErrAccountChanged) || errors.Is(jerr, ErrAccountVersionMismatch) || ctx.Err() != nil {
			break
		}
	}
	return changed, errors.Join(errs...)
}

// dueToJoin 报告现在要不要请 server 安装它。已经被拒绝的只在原因可能自己消失时再试，其余等用户重试
// 或换到另一个账号。
func (s *Service) dueToJoin(row *plugin_entity.Plugin, accountID int64) bool {
	if !row.AwaitsAccount(accountID) {
		return false
	}
	state, _ := row.GetDeviceState()
	if state.RefusedBy == accountID && !refusalMayPass(state.RefusedReason) {
		return false
	}
	return s.joins.due(joinAttemptKey(accountID, row.SyncID), s.now())
}

// refusalMayPass 报告一个拒绝的原因会不会自己消失：server 排队超时、来源一时连不上与需要凭据，给出的
// 都是「取不到来源」。
func refusalMayPass(reason string) bool {
	return reason == ReasonServerSourceUnavailable || reason == ReasonPluginStorageFull || reason == ReasonAccountRefused
}

// editOutsideAccount 改一个不在账号里的插件的启停、去留与本机状态。edit 返回 false 表示不必改；它已经
// 不在、或已经落成账号的那一份时返回 nil。
func (s *Service) editOutsideAccount(
	ctx context.Context, syncID string, edit func(row *plugin_entity.Plugin, state *plugin_entity.DeviceState) bool,
) (*plugin_entity.Plugin, bool, error) {
	s.rowMu.Lock()
	defer s.rowMu.Unlock()
	row, err := s.pluginsRepo.FindBySyncID(ctx, syncID)
	if err != nil || row == nil || row.SyncVersion != 0 {
		return nil, false, err
	}
	state, err := row.GetDeviceState()
	if err != nil {
		return nil, false, err
	}
	if !edit(row, &state) {
		return row, false, nil
	}
	if err := row.SetDeviceState(state); err != nil {
		return nil, false, err
	}
	saved, err := s.pluginsRepo.UpdateOutsideAccount(ctx, row)
	if err != nil || !saved {
		return nil, false, err
	}
	return row, true, nil
}

func (s *Service) withdrawBundled(ctx context.Context, syncID string) (bool, error) {
	row, saved, err := s.editOutsideAccount(ctx, syncID, func(row *plugin_entity.Plugin, state *plugin_entity.DeviceState) bool {
		row.Status, state.Withdrawn = consts.DELETE, true
		return true
	})
	if saved {
		s.notifyPluginReadyOrChanged(syncID, false)
		logger.Ctx(ctx).Info("plugin_svc.withdrawBundled: the account does not have the bundled plugin, removed here",
			zap.String("pluginKey", row.Key))
	}
	return saved, err
}

// yieldToAccount 让一个不在账号里的插件给账号里启用着、接管同样内容的插件让位。
func (s *Service) yieldToAccount(ctx context.Context, accountID int64, syncID string, rows []*plugin_entity.Plugin) (bool, error) {
	inAccount := slices.DeleteFunc(slices.Clone(rows), func(row *plugin_entity.Plugin) bool { return !row.InAccount(accountID) })
	return s.standDown(ctx, syncID, func(row *plugin_entity.Plugin) []string {
		manifest, _ := row.GetManifest()
		conflicts, _ := findClaimConflictsInRows(inAccount, row.SyncID, row.Key, manifest.UI)
		names := make([]string, 0, len(conflicts))
		for _, c := range conflicts {
			names = append(names, c.Name)
		}
		return names
	})
}

// standDown 停用 syncID 并记下占用者的名字；holders 答空表示没有撞上。
func (s *Service) standDown(ctx context.Context, syncID string, holders func(*plugin_entity.Plugin) []string) (bool, error) {
	row, saved, err := s.editOutsideAccount(ctx, syncID, func(row *plugin_entity.Plugin, state *plugin_entity.DeviceState) bool {
		if !row.Enabled {
			return false
		}
		if state.HeldBy = holders(row); len(state.HeldBy) == 0 {
			return false
		}
		row.Enabled = false
		return true
	})
	if saved {
		s.notifyPluginReadyOrChanged(syncID, false)
		logger.Ctx(ctx).Info("plugin_svc.standDown: disabled here because an account plugin holds the same content",
			zap.String("pluginSyncId", syncID), zap.String("pluginKey", row.Key))
	}
	return saved, err
}

// installInAccount 请 server 以本机标识安装 syncID 现在的版本，并把结果落到本机；调用方持有 joinMu。
// 只有一时的失败才返回错误，server 明确装不了的记在插件上。请求期间不持有别的锁。
func (s *Service) installInAccount(ctx context.Context, accountID int64, syncID string) (changed bool, err error) {
	key := joinAttemptKey(accountID, syncID)
	for {
		row, _, err := s.editOutsideAccount(ctx, syncID, func(_ *plugin_entity.Plugin, state *plugin_entity.DeviceState) bool {
			// 应答可能丢失，所以先记下再请求。
			again := state.RequestedFor != accountID
			state.RequestedFor = accountID
			return again
		})
		if err != nil || row == nil {
			return changed, err
		}
		res, err := s.requestInstall(ctx, row)
		if err != nil {
			refused, err := s.settleRefusal(ctx, accountID, row, accountError(err))
			if err != nil || refused {
				s.joins.failed(key, s.now())
			}
			return changed || refused, err
		}
		if len(res.Conflicts) == 0 {
			s.joins.settled(key)
			return true, s.landInstalled(ctx, accountID, row, res)
		}
		// 占用者是取回数据之后才出现的：在这台设备上也停用，再以停用状态装一次。
		stood, err := s.standDown(ctx, syncID, func(*plugin_entity.Plugin) []string {
			names := make([]string, 0, len(res.Conflicts))
			for _, c := range res.Conflicts {
				names = append(names, c.Name)
			}
			return names
		})
		if err != nil || !stood {
			return changed, err
		}
		changed = true
	}
}

func (s *Service) requestInstall(ctx context.Context, row *plugin_entity.Plugin) (*syncwire.PluginInstallResult, error) {
	source, err := row.GetSource()
	if err != nil {
		return nil, err
	}
	manifest, err := row.GetManifest()
	if err != nil {
		return nil, err
	}
	placement, err := row.GetPlacement()
	if err != nil {
		return nil, err
	}
	return s.accountPlugins.InstallPlugin(ctx, syncwire.PluginInstallRequest{
		SyncID: row.SyncID, Key: row.Key, Source: source, Files: manifest.UI.Files(),
		Placement: &placement, Disabled: !row.Enabled,
	})
}

// settleRefusal 处理一次没有成功的安装。refused 表示 server 明确装不了、已经记在插件上；一时的失败
// 原样返回，稍后再试。
func (s *Service) settleRefusal(
	ctx context.Context, accountID int64, row *plugin_entity.Plugin, cause error,
) (refused bool, err error) {
	var reason string
	var other *server_svc.PluginUIError
	switch code := ReasonCodeOf(cause); {
	case errors.Is(cause, ErrPluginNotFound):
		// 账号里有过它、已经卸载了：删除不因为这台设备登录而撤销。
		_, removed, err := s.editOutsideAccount(ctx, row.SyncID, func(row *plugin_entity.Plugin, _ *plugin_entity.DeviceState) bool {
			row.Status = consts.DELETE
			return true
		})
		if removed {
			s.notifyPluginReadyOrChanged(row.SyncID, false)
		}
		return removed, err
	case errors.As(cause, &other):
		reason = ReasonAccountRefused
	case slices.Contains(installRefusals, code):
		reason = code
	default:
		return false, cause
	}
	_, refused, err = s.editOutsideAccount(ctx, row.SyncID, func(row *plugin_entity.Plugin, state *plugin_entity.DeviceState) bool {
		row.LocalOnly = true
		state.RefusedReason, state.RefusedBy, state.RequestedFor = reason, accountID, 0
		return true
	})
	logger.Ctx(ctx).Info("plugin_svc.settleRefusal: the account server cannot install the plugin, it stays on this device",
		zap.String("pluginSyncId", row.SyncID), zap.String("pluginKey", row.Key), zap.String("reasonCode", reason))
	return refused, err
}

// landInstalled 把 server 装好的结果落到本机，本机的设置随之上行。
func (s *Service) landInstalled(
	ctx context.Context, accountID int64, row *plugin_entity.Plugin, res *syncwire.PluginInstallResult,
) error {
	if res.SyncID != row.SyncID || res.Payload == nil {
		return errors.New("account server returned an incomplete install result")
	}
	payload, err := json.Marshal(res.Payload)
	if err != nil {
		return err
	}
	if err := s.accountSync.LandServerRow(ctx, sync_svc.ServerRow{
		AccountID: accountID, Kind: syncwire.KindPlugin, SyncID: res.SyncID, Version: res.Version, Payload: payload,
	}, &s.rowMu, func(context.Context, bool) error { return nil }); err != nil {
		return accountError(err)
	}
	logger.Ctx(ctx).Info("plugin_svc.landInstalled: a plugin of this device was installed in the account",
		zap.String("pluginSyncId", row.SyncID), zap.String("pluginKey", row.Key),
		zap.String("version", row.Version), zap.Bool("enabled", row.Enabled))
	return nil
}

// RetryAccountInstall 由用户重试一个只在这台设备上的插件，返回它现在的样子；server 仍然装不了时原因
// 在返回的视图里。
func (s *Service) RetryAccountInstall(ctx context.Context, syncID string) (*PluginView, error) {
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		return nil, err
	}
	src, _ := row.GetSource()
	accountID, err := s.uiAccount(ctx, src.Type, row.HasUI())
	if err != nil {
		return nil, err
	}
	if accountID == 0 {
		return nil, ErrAccountChanged
	}
	// 账号里可能已经有了同一个：先取回来，它就在这一步合并。
	if err := s.accountSync.SyncOnce(ctx); err != nil {
		return nil, accountError(err)
	}
	key := row.Key
	if err := s.retryInstall(ctx, accountID, syncID); err != nil {
		return nil, err
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
	_ = s.ApplyFromRepo(ctx)
	s.emitPluginsChanged()
	if row, err = s.pluginsRepo.FindByKey(ctx, key); err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrPluginNotFound
	}
	return s.buildPluginView(ctx, row), nil
}

func (s *Service) retryInstall(ctx context.Context, accountID int64, syncID string) error {
	s.joinMu.Lock()
	defer s.joinMu.Unlock()
	row, err := s.pluginsRepo.FindBySyncID(ctx, syncID)
	if err != nil || row == nil || !row.AwaitsAccount(accountID) {
		return err
	}
	_, err = s.installInAccount(ctx, accountID, syncID)
	return err
}

// ── 本机标识变了之后 ────────────────────────────────────────────────────────

// carryLocalData 把合并前的本机标识名下的密钥与数据目录搬到账号的标识名下，返回搬完了没有。没搬完时
// 旧标识名下的原样留着，下一次收敛再搬。
func (s *Service) carryLocalData(ctx context.Context, row *plugin_entity.Plugin) bool {
	state, err := row.GetDeviceState()
	if err != nil || state.CarryFrom == "" {
		return err == nil
	}
	from := state.CarryFrom
	manifest, _ := row.GetManifest()
	s.secretStore.ProbeDeclaredKeys(from, declaredSecretKeyList(manifest))
	if err = s.secretStore.Carry(from, row.SyncID); err == nil {
		err = s.carryDataDir(from, row.SyncID)
	}
	if err == nil {
		state.CarryFrom = ""
		if err = row.SetDeviceState(state); err == nil {
			err = s.pluginsRepo.UpdateDeviceState(ctx, row)
		}
	}
	if err != nil {
		logger.Ctx(ctx).Warn("plugin_svc.carryLocalData: secrets or data not moved to the account's copy yet",
			zap.String("pluginSyncId", row.SyncID), zap.String("pluginKey", row.Key), zap.Error(err))
	}
	return err == nil
}

func (s *Service) carryDataDir(from, to string) error {
	if s.dataDir == "" {
		return nil
	}
	root := filepath.Join(s.dataDir, "plugins", "data")
	if _, err := os.Stat(filepath.Join(root, from)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	own, err := os.ReadDir(filepath.Join(root, to))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(own) > 0 {
		// 账号那一份在这台设备上已经有自己的数据，以它为准。
		return nil
	}
	if err := os.Remove(filepath.Join(root, to)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(filepath.Join(root, from), filepath.Join(root, to))
}
