package app_svc

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// desktopDeviceDialer 复用桌面端已有的配对连接池与账号中继拨号路径，满足 pluginrpc.Dialer。
type desktopDeviceDialer struct {
	svc *Service
}

func (d *desktopDeviceDialer) DialDevice(ctx context.Context, deviceFingerprint string) (pluginrpc.ConnLease, error) {
	fp := devicefp.Carrier(strings.TrimSpace(deviceFingerprint))
	if fp == "" {
		return pluginrpc.ConnLease{}, pluginrpc.ErrInvalidParams.WithMessage("device_fingerprint is required")
	}

	if rd := remote_device_svc.Default(); rd != nil {
		if devices, err := rd.List(ctx); err == nil {
			for _, dev := range devices {
				if dev == nil || dev.LeftAccount || dev.DaemonFingerprint != fp {
					continue
				}
				lease, berr := rd.Pool().Borrow(ctx, dev.ID)
				if berr != nil {
					return pluginrpc.ConnLease{}, berr
				}
				return pluginrpc.ConnLease{
					Caller:  lease.Client(),
					Release: lease.Release,
				}, nil
			}
		}
	}

	srv := server_svc.Server()
	if srv == nil {
		return pluginrpc.ConnLease{}, fmt.Errorf("device %s unreachable: server service unavailable", fp)
	}
	selfFP := devicefp.Initiator(d.svc.localFingerprint())
	if selfFP == "" {
		return pluginrpc.ConnLease{}, fmt.Errorf("device %s unreachable: local device fingerprint unavailable", fp)
	}

	kind := d.svc.DeviceKind(ctx, string(fp))
	dial := srv.DialDaemonRelay
	if kind == string(dispatch.KindDesktop) {
		dial = srv.DialDesktopRelay
	}
	conn, err := dial(ctx, fp, selfFP)
	if err != nil {
		return pluginrpc.ConnLease{}, err
	}
	return pluginrpc.ConnLease{
		Caller:  conn,
		Release: func() { _ = conn.Close() },
	}, nil
}

// DeviceKind 返回指定设备指纹的类型（desktop 或 agentred），供中继拨号与远端端口转发复用同一判定。
func (s *Service) DeviceKind(ctx context.Context, fp string) string {
	fp = strings.TrimSpace(fp)
	if fp == "" {
		return string(dispatch.KindDesktop)
	}
	if s.deviceFacts != nil {
		if views, err := s.deviceFacts.List(ctx); err == nil {
			for _, v := range views {
				if v != nil && string(v.Fingerprint) == fp && v.Kind != "" {
					return v.Kind
				}
			}
		}
	}
	for _, ad := range s.listAccountDevicesCached(ctx) {
		if string(ad.Fingerprint) == fp && ad.Kind != "" {
			return ad.Kind
		}
	}
	return string(dispatch.KindDesktop)
}

func (s *Service) isLocalDevice(fp string) bool {
	fp = strings.TrimSpace(fp)
	if fp == "" {
		return true
	}
	self := s.localFingerprint()
	return self != "" && fp == self
}

func (s *Service) resolveAppTargetDevice(ctx context.Context, id, deviceFingerprint string) (isWeb bool, targetFP string, err error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, "", ErrAppNotFound
	}
	fp := strings.TrimSpace(deviceFingerprint)
	if fp == "" && s.webAppsRepo != nil {
		if row, rerr := s.webAppsRepo.FindBySyncID(ctx, id); rerr == nil && row != nil {
			return true, "", nil
		}
	}
	if fp != "" {
		return false, fp, nil
	}
	if s.manager != nil {
		if _, gerr := s.manager.Get(id); gerr == nil {
			return false, s.localFingerprint(), nil
		}
	}
	// 未指定设备指纹时，与 ListApps / GetApp 共用同一份远端数据源定位匹配的应用。
	for _, dev := range s.listRemoteDeviceApps(ctx) {
		for _, a := range dev.apps {
			if a.ID == id {
				return false, dev.fp, nil
			}
		}
	}
	return false, s.localFingerprint(), nil
}

// ControlApp 对程序应用执行启停、重启或重试（本机走 apphost.Manager，远端走 pluginrpc）。
func (s *Service) ControlApp(ctx context.Context, id, deviceFingerprint, action string) (*AppView, error) {
	isWeb, targetFP, err := s.resolveAppTargetDevice(ctx, id, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if isWeb {
		return nil, apphost.ErrUnsupportedKind
	}
	act := apphost.Action(strings.TrimSpace(action))
	if s.isLocalDevice(targetFP) {
		updated, cerr := s.manager.Control(ctx, id, act)
		if cerr != nil {
			return nil, cerr
		}
		s.notifyChanged()
		v := s.localAppToView(updated)
		return &v, nil
	}
	if !s.isDeviceOnline(ctx, targetFP) {
		return nil, ErrDeviceOffline
	}
	updated, rerr := s.deviceClient.AppControl(ctx, targetFP, id, act)
	if rerr != nil {
		return nil, rerr
	}
	if act != apphost.ActionStart {
		s.closeAppForward(targetFP, id)
	}
	s.invalidateRemoteAppsCache(targetFP)
	s.notifyChanged()
	v := s.remoteAppToView(updated, targetFP, s.deviceDisplayName(ctx, targetFP), true, s.isUnauthenticatedAgentred(ctx, targetFP))
	return &v, nil
}

// DeleteApp 删除网页应用或程序应用（本机删除一并清理 app_sessions 记录，远端走 APP_CONTROL delete）。
func (s *Service) DeleteApp(ctx context.Context, id, deviceFingerprint string) error {
	isWeb, targetFP, err := s.resolveAppTargetDevice(ctx, id, deviceFingerprint)
	if err != nil {
		return err
	}
	if isWeb {
		return s.DeleteWebApp(ctx, id)
	}
	if s.isLocalDevice(targetFP) {
		if err := s.manager.Delete(ctx, id); err != nil {
			return err
		}
		if s.appSessionsRepo != nil {
			_ = s.appSessionsRepo.DeleteBySubject(ctx, app_entity.SubjectKindApp, id)
		}
		s.deleteProgramAppShareBestEffort(id, s.localFingerprint())
		s.notifyChanged()
		return nil
	}
	if !s.isDeviceOnline(ctx, targetFP) {
		return ErrDeviceOffline
	}
	if _, err := s.deviceClient.AppControl(ctx, targetFP, id, apphost.ActionDelete); err != nil {
		return err
	}
	s.closeAppForward(targetFP, id)
	s.invalidateRemoteAppsCache(targetFP)
	s.deleteProgramAppShareBestEffort(id, targetFP)
	s.notifyChanged()
	return nil
}

// UpdateApp 更新程序应用的自启、非密钥配置或 agent 授权设置。
func (s *Service) UpdateApp(ctx context.Context, id, deviceFingerprint string, input AppUpdateInput) (*AppView, error) {
	isWeb, targetFP, err := s.resolveAppTargetDevice(ctx, id, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if isWeb {
		return nil, apphost.ErrUnsupportedKind
	}

	req := apphost.UpdateRequest{
		Autostart: input.Autostart,
		Config:    input.Config,
	}
	if input.AgentAccess != nil {
		req.AgentAccess = &apphost.AgentAccess{
			Enabled:      input.AgentAccess.Enabled,
			AgentSyncIDs: slices.Clone(input.AgentAccess.AgentSyncIDs),
			Decided:      true,
		}
	}

	if s.isLocalDevice(targetFP) {
		updated, uerr := s.manager.Update(ctx, id, req)
		if uerr != nil {
			return nil, uerr
		}
		s.notifyChanged()
		v := s.localAppToView(updated)
		return &v, nil
	}
	if !s.isDeviceOnline(ctx, targetFP) {
		return nil, ErrDeviceOffline
	}
	updated, rerr := s.deviceClient.AppUpdate(ctx, targetFP, id, req)
	if rerr != nil {
		return nil, rerr
	}
	s.invalidateRemoteAppsCache(targetFP)
	s.notifyChanged()
	v := s.remoteAppToView(updated, targetFP, s.deviceDisplayName(ctx, targetFP), true, s.isUnauthenticatedAgentred(ctx, targetFP))
	return &v, nil
}

// SetAppSecrets 向指定设备的程序应用写入或清除密钥（明文绝不落库、不进日志）。
func (s *Service) SetAppSecrets(ctx context.Context, id, deviceFingerprint string, secrets map[string]string, remove []string) error {
	isWeb, targetFP, err := s.resolveAppTargetDevice(ctx, id, deviceFingerprint)
	if err != nil {
		return err
	}
	if isWeb {
		return apphost.ErrUnsupportedKind
	}
	if s.isLocalDevice(targetFP) {
		if _, serr := s.manager.SetSecrets(ctx, id, secrets, remove); serr != nil {
			return serr
		}
		s.notifyChanged()
		return nil
	}
	if !s.isDeviceOnline(ctx, targetFP) {
		return ErrDeviceOffline
	}
	if _, serr := s.deviceClient.SetSecrets(ctx, targetFP, string(extidentity.KindApp), id, secrets, remove); serr != nil {
		return serr
	}
	s.invalidateRemoteAppsCache(targetFP)
	s.notifyChanged()
	return nil
}

// GetAppLog 读取程序应用的最近 1 MiB 诊断输出。
func (s *Service) GetAppLog(ctx context.Context, id, deviceFingerprint string) (string, error) {
	isWeb, targetFP, err := s.resolveAppTargetDevice(ctx, id, deviceFingerprint)
	if err != nil {
		return "", err
	}
	if isWeb {
		return "", nil
	}
	if s.isLocalDevice(targetFP) {
		return s.manager.Log(id)
	}
	if !s.isDeviceOnline(ctx, targetFP) {
		return "", ErrDeviceOffline
	}
	return s.deviceClient.AppLog(ctx, targetFP, id)
}

// ListAppSessions 列出指定应用发起过的会话：本机应用查本地表，远端应用经 APP_SESSIONS RPC 查询目标设备。
func (s *Service) ListAppSessions(ctx context.Context, id, deviceFingerprint string) ([]AppStartedSessionView, error) {
	isWeb, targetFP, err := s.resolveAppTargetDevice(ctx, id, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if isWeb {
		return []AppStartedSessionView{}, nil
	}
	if s.isLocalDevice(targetFP) {
		return s.listLocalAppSessions(ctx, id)
	}
	if !s.isDeviceOnline(ctx, targetFP) {
		return nil, ErrDeviceOffline
	}
	remoteSessions, err := s.deviceClient.AppSessions(ctx, targetFP, id)
	if err != nil {
		return nil, err
	}
	out := make([]AppStartedSessionView, 0, len(remoteSessions))
	for _, rs := range remoteSessions {
		out = append(out, AppStartedSessionView{
			ConversationID: rs.ConversationID,
			Title:          rs.Title,
			AgentName:      rs.AgentName,
			AgentSyncID:    rs.AgentSyncID,
			State:          rs.State,
			UpdatedAt:      rs.CreatedAt,
		})
	}
	return out, nil
}

// AnswerAgentAccess 回答应用首次请求使用 agent 的授权弹窗并持久化允许列表或 24 小时冷却期。
func (s *Service) AnswerAgentAccess(ctx context.Context, id, deviceFingerprint string, allow bool, agentSyncIDs []string) (*AppView, error) {
	isWeb, targetFP, err := s.resolveAppTargetDevice(ctx, id, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if isWeb {
		return nil, apphost.ErrUnsupportedKind
	}
	if s.isLocalDevice(targetFP) {
		var deniedUntil int64
		ids := slices.Clone(agentSyncIDs)
		if !allow {
			ids = nil
			deniedUntil = s.now().Add(extidentity.AccessDenyCooldown).UnixMilli()
		}
		// 先落盘再唤醒等待者，确保等待者醒来复查 Policy 时立即看到最新授权。
		updated, uerr := s.manager.Update(ctx, id, apphost.UpdateRequest{
			AgentAccess: &apphost.AgentAccess{
				Enabled:      allow,
				AgentSyncIDs: ids,
				DeniedUntil:  deniedUntil,
				Decided:      true,
			},
		})
		if uerr != nil {
			return nil, uerr
		}
		if s.access != nil {
			_, _ = s.access.Answer(id, allow, ids)
		}
		s.removePendingPrompt(id)
		s.notifyChanged()
		v := s.localAppToView(updated)
		return &v, nil
	}
	if !s.isDeviceOnline(ctx, targetFP) {
		return nil, ErrDeviceOffline
	}
	updated, rerr := s.deviceClient.AppAgentAnswer(ctx, targetFP, id, allow, agentSyncIDs)
	if rerr != nil {
		return nil, rerr
	}
	s.invalidateRemoteAppsCache(targetFP)
	s.notifyChanged()
	v := s.remoteAppToView(updated, targetFP, s.deviceDisplayName(ctx, targetFP), true, s.isUnauthenticatedAgentred(ctx, targetFP))
	return &v, nil
}

func (s *Service) openAppMapping(ctx context.Context, appID, targetFP string) (apphost.OpenInfo, error) {
	if s.isLocalDevice(targetFP) {
		return s.manager.Open(ctx, appID)
	}
	if !s.isDeviceOnline(ctx, targetFP) {
		return apphost.OpenInfo{}, ErrDeviceOffline
	}
	return s.deviceClient.AppOpen(ctx, targetFP, appID)
}

// OpenApp 打开网页应用或程序应用。程序应用不论在哪台设备上，都返回这台电脑上的应用入口：地址里带
// 一次性票据，要再打开就再调用一次。
func (s *Service) OpenApp(ctx context.Context, id, deviceFingerprint, mode string) (*OpenAppResult, error) {
	isWeb, targetFP, err := s.resolveAppTargetDevice(ctx, id, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if isWeb {
		row, rerr := s.webAppsRepo.FindBySyncID(ctx, id)
		if rerr != nil {
			return nil, rerr
		}
		if row == nil {
			return nil, ErrAppNotFound
		}
		return &OpenAppResult{
			Kind: syncwire.AppKindWeb,
			HTML: row.HTML,
		}, nil
	}

	switch mode {
	case OpenModeEmbed, OpenModeBrowser, OpenModeBrowserLoopback:
	default:
		return nil, pluginrpc.ErrInvalidParams.WithMessage("unknown open mode")
	}
	info, err := s.openAppMapping(ctx, id, targetFP)
	if err != nil {
		return nil, err
	}
	forwarder := s.appForwarder()
	if forwarder == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("app forwarder not configured")
	}
	forward := AppForward{
		AppID: strings.TrimSpace(id), DeviceFingerprint: targetFP, Local: s.isLocalDevice(targetFP),
		MappingID: info.MappingID, Path: normalizeEntryPath(info.Path),
		Embedded: mode == OpenModeEmbed, Loopback: mode == OpenModeBrowserLoopback,
	}
	if forward.Local {
		opened, ok := s.RunningApp(forward.AppID)
		if !ok {
			return nil, ErrAppNotRunning
		}
		forward.SameProcess = func() bool {
			now, ok := s.RunningApp(forward.AppID)
			return ok && now == opened
		}
	} else {
		forward.RemoteDeviceID = s.pairedDeviceID(ctx, targetFP)
	}
	entry, err := forwarder.OpenApp(ctx, forward)
	if err != nil {
		return nil, err
	}
	return &OpenAppResult{
		Kind:      syncwire.AppKindProgram,
		OpenID:    entry.OpenID,
		URL:       entry.URL,
		MappingID: info.MappingID,
		Path:      forward.Path,
		IsRemote:  !forward.Local,
	}, nil
}

// pairedDeviceID 返回配对设备的编号，没有配对时返回 0。
func (s *Service) pairedDeviceID(ctx context.Context, fingerprint string) int64 {
	if s.remoteDevices == nil {
		return 0
	}
	devices, err := s.remoteDevices.List(ctx)
	if err != nil {
		return 0
	}
	for _, d := range devices {
		if d != nil && !d.LeftAccount && string(d.DaemonFingerprint) == fingerprint {
			return d.ID
		}
	}
	return 0
}

func normalizeEntryPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}
