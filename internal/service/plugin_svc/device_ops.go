package plugin_svc

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// SetSecrets 把用户填写的密钥直接发往勾选的一台或多台设备（本机写钥匙串，远端走 PLUGIN_SET_SECRETS RPC）。
// 明文值绝不写进同步数据、日志或返回体。
func (s *Service) SetSecrets(ctx context.Context, syncID string, req SetPluginSecretsInput) error {
	if _, err := s.requirePlugin(ctx, syncID); err != nil {
		return err
	}
	targets := req.DeviceFingerprints
	if len(targets) == 0 {
		targets = []string{""}
	}
	var errs []error
	for _, fp := range targets {
		if s.isLocalDevice(fp) {
			_, err := s.rpcHandlers.PluginSetSecrets(ctx, &agentrewire.PluginSetSecretsRequest{
				Subject: &agentrewire.SecretSubject{Kind: string(extidentity.KindPlugin), Id: syncID},
				Values:  req.Secrets,
				Remove:  req.Remove,
			})
			if err != nil {
				errs = append(errs, pluginrpc.FromRPCError(err))
			}
		} else {
			_, err := s.deviceClient.SetSecrets(ctx, fp, string(extidentity.KindPlugin), syncID, req.Secrets, req.Remove)
			if err != nil {
				errs = append(errs, err)
			}
		}
	}
	s.emitPluginsChanged()
	return errors.Join(errs...)
}

// RetryDevice 在指定设备上强制重连插件（清除崩溃计数并重新探测）。
func (s *Service) RetryDevice(ctx context.Context, syncID, deviceFingerprint string) error {
	if _, err := s.requirePlugin(ctx, syncID); err != nil {
		return err
	}
	if s.isLocalDevice(deviceFingerprint) {
		_, err := s.rpcHandlers.PluginRetry(ctx, &agentrewire.PluginRetryRequest{PluginSyncId: syncID})
		if err != nil {
			return pluginrpc.FromRPCError(err)
		}
		s.emitPluginsChanged()
		return nil
	}
	if _, err := s.deviceClient.Retry(ctx, deviceFingerprint, syncID); err != nil {
		return err
	}
	s.emitPluginsChanged()
	return nil
}

// GetDeviceLog 读取指定设备上该插件的最近诊断日志（已遮盖全部密钥，上限 1 MiB）。
func (s *Service) GetDeviceLog(ctx context.Context, syncID, deviceFingerprint string) (string, error) {
	if _, err := s.requirePlugin(ctx, syncID); err != nil {
		return "", err
	}
	if s.isLocalDevice(deviceFingerprint) {
		resp, err := s.rpcHandlers.PluginLog(ctx, &agentrewire.PluginLogRequest{PluginSyncId: syncID})
		if err != nil {
			return "", pluginrpc.FromRPCError(err)
		}
		return resp.GetText(), nil
	}
	return s.deviceClient.PluginLog(ctx, deviceFingerprint, syncID)
}

// LogoutOAuth 清除指定设备上该插件的 OAuth 令牌并重连（使其回到未登录态）。
func (s *Service) LogoutOAuth(ctx context.Context, syncID, deviceFingerprint string) error {
	if _, err := s.requirePlugin(ctx, syncID); err != nil {
		return err
	}
	if s.isLocalDevice(deviceFingerprint) {
		if err := s.secretStore.Delete(syncID, pluginhost.OAuthSecretKey); err != nil {
			return err
		}
		if s.host != nil {
			_ = s.host.Retry(ctx, syncID)
		}
		s.emitPluginsChanged()
		return nil
	}
	_, err := s.deviceClient.SetSecrets(ctx, deviceFingerprint, string(extidentity.KindPlugin), syncID, nil, []string{pluginhost.OAuthSecretKey})
	if err != nil {
		return err
	}
	s.emitPluginsChanged()
	return nil
}

// StartBind 在插件固定运行的设备上签发一枚 6 位一次性绑定码（5 分钟有效）。
func (s *Service) StartBind(ctx context.Context, syncID string) (*PluginBindStartResult, error) {
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		return nil, err
	}
	targetFP := s.fixedDeviceFingerprint(row)
	if s.isLocalDevice(targetFP) {
		resp, err := s.rpcHandlers.PluginBindStart(ctx, &agentrewire.PluginBindStartRequest{PluginSyncId: syncID})
		if err != nil {
			return nil, pluginrpc.FromRPCError(err)
		}
		return &PluginBindStartResult{
			Code:      resp.GetCode(),
			ExpiresAt: resp.GetExpiresAt(),
		}, nil
	}
	ch, err := s.deviceClient.BindStart(ctx, targetFP, syncID)
	if err != nil {
		return nil, err
	}
	return &PluginBindStartResult{
		Code:      ch.Code,
		ExpiresAt: ch.ExpiresAt,
	}, nil
}

// PollBindStatus 查询、确认或取消绑定码；确认后持久化绑定人员、同步并向插件推送最新上下文。
func (s *Service) PollBindStatus(ctx context.Context, syncID, code string, confirm, cancel bool) (*PluginBindStatusResult, error) {
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		return nil, err
	}
	targetFP := s.fixedDeviceFingerprint(row)
	if s.isLocalDevice(targetFP) {
		resp, err := s.rpcHandlers.PluginBindStatus(ctx, &agentrewire.PluginBindStatusRequest{
			PluginSyncId: syncID,
			Code:         code,
			Confirm:      confirm,
			Cancel:       cancel,
		})
		if err != nil {
			return nil, pluginrpc.FromRPCError(err)
		}
		return &PluginBindStatusResult{
			State:      resp.GetState(),
			ExternalID: resp.GetExternalId(),
			Name:       resp.GetName(),
		}, nil
	}
	st, err := s.deviceClient.BindStatus(ctx, targetFP, syncID, code, confirm, cancel)
	if err != nil {
		return nil, err
	}
	// 若远端确认成功，同步把绑定人落进本机定义并通知同步/上下文更新。
	if confirm && st.State == extidentity.BindStateConfirmed && st.ExternalID != "" {
		_ = s.addBoundPerson(ctx, syncID, extidentity.Person{
			ExternalID: st.ExternalID,
			Name:       st.Name,
			BoundAt:    s.now().UnixMilli(),
		})
	}
	return &PluginBindStatusResult{
		State:      string(st.State),
		ExternalID: st.ExternalID,
		Name:       st.Name,
	}, nil
}

// UnbindPerson 解除已绑定的外部账号，立即生效并向插件推送最新上下文。
func (s *Service) UnbindPerson(ctx context.Context, syncID, externalID string) error {
	externalID = strings.TrimSpace(externalID)
	if externalID == "" {
		return pluginrpc.ErrInvalidParams.WithMessage("external_id is required")
	}
	s.rowMu.Lock()
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		s.rowMu.Unlock()
		return err
	}
	link, err := row.GetLink()
	if err != nil {
		s.rowMu.Unlock()
		return err
	}
	if link == nil {
		s.rowMu.Unlock()
		return nil
	}
	filtered := make([]plugin_entity.BoundPerson, 0, len(link.People))
	removed := false
	for _, p := range link.People {
		if p.ExternalID == externalID {
			removed = true
			continue
		}
		filtered = append(filtered, p)
	}
	if !removed {
		s.rowMu.Unlock()
		return nil
	}
	link.People = filtered
	if err := row.SetLink(link); err != nil {
		s.rowMu.Unlock()
		return err
	}
	if err := s.pluginsRepo.Update(ctx, row); err != nil {
		s.rowMu.Unlock()
		return err
	}
	s.rowMu.Unlock()
	if !row.LocalOnly {
		s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, row.ID, row.SyncMeta)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
	s.notifyPluginReadyOrChanged(row.SyncID, row.Enabled)
	s.emitPluginsChanged()
	return nil
}

func (s *Service) addBoundPerson(ctx context.Context, syncID string, person extidentity.Person) error {
	s.rowMu.Lock()
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		s.rowMu.Unlock()
		return err
	}
	link, err := row.GetLink()
	if err != nil {
		s.rowMu.Unlock()
		return err
	}
	if link == nil {
		link = &plugin_entity.Link{}
	}
	updated := false
	for i := range link.People {
		if link.People[i].ExternalID == person.ExternalID {
			link.People[i].Name = person.Name
			link.People[i].BoundAt = person.BoundAt
			updated = true
			break
		}
	}
	if !updated {
		link.People = append(link.People, plugin_entity.BoundPerson{
			ExternalID: person.ExternalID,
			Name:       person.Name,
			BoundAt:    person.BoundAt,
		})
	}
	link.People = slices.Clone(link.People)
	if err := row.SetLink(link); err != nil {
		s.rowMu.Unlock()
		return err
	}
	if err := s.pluginsRepo.Update(ctx, row); err != nil {
		s.rowMu.Unlock()
		return err
	}
	s.rowMu.Unlock()
	if !row.LocalOnly {
		s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, row.ID, row.SyncMeta)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
	s.notifyPluginReadyOrChanged(row.SyncID, row.Enabled)
	s.emitPluginsChanged()
	return nil
}

func (s *Service) fixedDeviceFingerprint(row *plugin_entity.Plugin) string {
	pl, err := row.GetPlacement()
	if err != nil {
		return ""
	}
	if pl.Mode == syncwire.PluginPlacementDevice {
		return strings.TrimSpace(pl.DeviceFingerprint)
	}
	return ""
}
