package sync_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/app_setting_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 未登录时自动建的引擎配置是「暂定」的（规格 2026-12-18 决策 14）：新电脑第一次打开会按
// 本机 CLI 建一套，而将要登录的账号里可能早就有了。照常认领上推的话，账号里会多出一份
// 重复的，它带着的「账号默认」标记还会把所有设备的默认换掉。
//
// 因此登录后先不认领它们，等这个账号的数据拉到头再裁定：账号里已有同运行时、走 CLI 登录
// 的配置，而这一份没人改过也没人用着，就只在本机删掉；否则照常归入账号。

// provisionalSettingKey 存暂定配置的同步标识。它是这台电脑自己的待办，不参与同步。
const provisionalSettingKey = "sync.provisional_engine_profiles"

func (s *service) loadProvisional(ctx context.Context) ([]string, error) {
	row, err := app_setting_repo.AppSetting().Get(ctx, provisionalSettingKey)
	if err != nil {
		return nil, fmt.Errorf("read provisional engine profiles: %w", err)
	}
	if row == nil || row.Value == "" {
		return nil, nil
	}
	var syncIDs []string
	if err := json.Unmarshal([]byte(row.Value), &syncIDs); err != nil {
		// 存坏了就当没有：这些配置照常归入账号，至多多出一份，比让同步停摆好。
		return nil, nil //nolint:nilerr // 见上
	}
	return syncIDs, nil
}

// updateProvisional 读出、改动、写回，与并发的另一次改动互斥；没有变化就不写。
func (s *service) updateProvisional(ctx context.Context, change func([]string) []string) error {
	s.provisionalMu.Lock()
	defer s.provisionalMu.Unlock()
	before, err := s.loadProvisional(ctx)
	if err != nil {
		return err
	}
	after := change(slices.Clone(before))
	if slices.Equal(before, after) {
		return nil
	}
	body, err := json.Marshal(after)
	if err != nil {
		return err
	}
	return app_setting_repo.AppSetting().Set(ctx, &app_setting_entity.AppSetting{
		Key: provisionalSettingKey, Value: string(body), Updatetime: s.now(),
	})
}

func (s *service) forgetProvisional(ctx context.Context, syncIDs ...string) error {
	return s.updateProvisional(ctx, func(held []string) []string {
		return slices.DeleteFunc(held, func(id string) bool { return slices.Contains(syncIDs, id) })
	})
}

// trackProvisional 随本地改动维护这份待办：自动建的记进去，用户改过、设过默认或删掉的
// 拿出来。已登录时建的那些当场就入队上推、归了账号，裁定时自然跳过。失败只记日志——本地
// 写入已经成功了（与入队同一口径）。
func (s *service) trackProvisional(ctx context.Context, ch LocalChange) {
	if ch.Kind != syncwire.KindEngineProfile {
		return
	}
	var err error
	switch {
	case ch.Op != OpCreate:
		err = s.forgetProvisional(ctx, ch.Meta.SyncID)
	case ch.Provisional:
		err = s.updateProvisional(ctx, func(held []string) []string { return append(held, ch.Meta.SyncID) })
	}
	if err != nil {
		logger.Ctx(ctx).Warn("sync_svc.trackProvisional: update failed",
			zap.String("op", ch.Op), zap.String("syncId", ch.Meta.SyncID), zap.Error(err))
	}
}

// settleProvisional 裁定 held 里的配置，只在账号数据拉到头之后调用。留下的那些返回 true，
// 由调用方接着认领、上推。
func (s *service) settleProvisional(ctx context.Context, accountID int64, held []string) (kept bool, err error) {
	if len(held) == 0 {
		return false, nil
	}
	profiles, err := engine_profile_repo.EngineProfile().List(ctx)
	if err != nil {
		return false, err
	}
	dropped := 0
	for _, p := range profiles {
		if p.SyncAccountID != 0 || !slices.Contains(held, p.SyncID) {
			continue
		}
		redundant, err := redundantInAccount(ctx, p, profiles, accountID)
		if err != nil {
			return false, err
		}
		if !redundant {
			kept = true
			continue
		}
		// 只动本机：账号从没见过这一份，不欠它墓碑。
		if err := engine_profile_repo.EngineProfile().Delete(ctx, p.ID); err != nil {
			return false, err
		}
		dropped++
	}
	if err := s.forgetProvisional(ctx, held...); err != nil {
		return false, err
	}
	if dropped > 0 {
		logger.Ctx(ctx).Info("sync_svc.settleProvisional: dropped auto-added engine profiles the account already has",
			zap.Int64("accountId", accountID), zap.Int("count", dropped))
		NotifyConfigChanged(syncwire.KindEngineProfile)
	}
	return kept, nil
}

// pushKeptProvisional 裁定暂定的配置，留下的当场归入账号并上推，不等下一个轮询周期。
func (s *service) pushKeptProvisional(
	ctx context.Context, accountID int64, fingerprint devicefp.LastWriter, held []string,
) error {
	kept, err := s.settleProvisional(ctx, accountID, held)
	if err != nil || !kept {
		return err
	}
	if err := s.claimForCurrentAccount(ctx, accountID, nil); err != nil {
		return err
	}
	return s.flush(ctx, accountID, fingerprint)
}

// redundantInAccount 报告账号里是不是已有能顶替 p 的配置，且 p 没有人用着。仍是默认的不算
// 多余：账号自己的默认拉下来时会把标记挪走，还留着说明没有别的能顶上。
func redundantInAccount(
	ctx context.Context, p *engine_profile_entity.EngineProfile,
	profiles []*engine_profile_entity.EngineProfile, accountID int64,
) (bool, error) {
	if p.IsAccountDefault || !slices.ContainsFunc(profiles, func(other *engine_profile_entity.EngineProfile) bool {
		return other.SyncAccountID == accountID && other.Type == p.Type && other.LLMProviderKey == ""
	}) {
		return false, nil
	}
	used, err := engine_profile_repo.EngineProfile().IsUsed(ctx, p.ID)
	return !used, err
}
