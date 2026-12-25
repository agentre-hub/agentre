package app_svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	shareStatusOn  = "on"
	shareStatusOff = "off"

	deleteShareBestEffortTimeout = 5 * time.Second
)

func (s *Service) shareClient() server_svc.AppShareClient {
	if s.shares != nil {
		return s.shares
	}
	if srv := server_svc.Server(); srv != nil {
		if c, ok := srv.(server_svc.AppShareClient); ok {
			return c
		}
	}
	return nil
}

func shareExpiryToServer(expiry string) string {
	switch strings.TrimSpace(expiry) {
	case "1d", "7d", "30d":
		return strings.TrimSpace(expiry)
	case "", "never", "forever":
		return "forever"
	default:
		return strings.TrimSpace(expiry)
	}
}

func shareExpiryFromServer(expiresAt int64, nowMs int64) string {
	if expiresAt <= 0 {
		return "never"
	}
	remMs := expiresAt - nowMs
	const dayMs = 24 * 60 * 60 * 1000
	switch {
	case remMs <= 2*dayMs:
		return "1d"
	case remMs <= 14*dayMs:
		return "7d"
	default:
		return "30d"
	}
}

func hashHTML(html string) string {
	sum := sha256.Sum256([]byte(html))
	return hex.EncodeToString(sum[:])
}

// deleteProgramAppShareBestEffort 在删除程序应用后异步通知服务端删除对应分享：
// 限时、不阻塞、不导致删除失败、未登录或无分享时静默跳过。
func (s *Service) deleteProgramAppShareBestEffort(appID, deviceFingerprint string) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return
	}
	client := s.shareClient()
	if client == nil {
		return
	}
	fp := strings.TrimSpace(deviceFingerprint)
	if fp == "" {
		fp = s.localFingerprint()
	}
	s.launchBG(func(bgCtx context.Context) {
		reqCtx, cancel := context.WithTimeout(bgCtx, deleteShareBestEffortTimeout)
		defer cancel()
		sh, err := client.GetAppShareByRef(reqCtx, syncwire.AppKindProgram, appID, fp)
		if err != nil || sh == nil || sh.ID <= 0 {
			return
		}
		_ = client.DeleteAppShare(reqCtx, sh.ID)
	})
}

func (s *Service) shareToView(sh *server_svc.AppShare, webHTML string) AppShareView {
	if sh == nil {
		return AppShareView{
			Enabled: false,
			Expiry:  "never",
		}
	}
	enabled := sh.Status == shareStatusOn
	outdated := false
	if enabled && sh.Kind == syncwire.AppKindWeb && sh.ContentSHA256 != "" {
		outdated = !strings.EqualFold(sh.ContentSHA256, hashHTML(webHTML))
	}
	return AppShareView{
		Enabled:         enabled,
		URL:             sh.URL,
		HasPassword:     sh.HasPassword,
		Expiry:          shareExpiryFromServer(sh.ExpiresAt, s.now().UnixMilli()),
		ExpiresAt:       sh.ExpiresAt,
		OpenCount:       sh.OpenCount,
		ContentOutdated: outdated,
	}
}

func unavailableShareView(err error) (*AppShareView, bool) {
	switch {
	case errors.Is(err, server_svc.ErrNotLoggedIn):
		return &AppShareView{
			Enabled:           false,
			Expiry:            "never",
			UnavailableReason: ShareUnavailableNotLoggedIn,
		}, true
	case errors.Is(err, server_svc.ErrAppShareDomainNotConfigured):
		return &AppShareView{
			Enabled:           false,
			Expiry:            "never",
			UnavailableReason: ShareUnavailableDomainNotConfigured,
		}, true
	default:
		return nil, false
	}
}

// shareTarget 是一次分享操作针对的应用；网页应用不分设备，fp 为空。
type shareTarget struct {
	kind, ref, fp, title, html string
	visitorAware, usesAgents   bool
	shareable                  bool
}

func (s *Service) resolveShareTarget(ctx context.Context, id, deviceFingerprint string) (shareTarget, error) {
	app, err := s.GetApp(ctx, id, deviceFingerprint)
	if err != nil {
		return shareTarget{}, err
	}
	if app == nil {
		return shareTarget{}, ErrAppNotFound
	}
	if app.Kind == syncwire.AppKindWeb {
		return shareTarget{kind: syncwire.AppKindWeb, ref: app.ID, title: app.Name, html: app.HTML, shareable: app.Shareable}, nil
	}
	targetFP := strings.TrimSpace(deviceFingerprint)
	if targetFP == "" {
		targetFP = app.DeviceFingerprint
	}
	if targetFP == "" {
		targetFP = s.localFingerprint()
	}
	return shareTarget{
		kind:         syncwire.AppKindProgram,
		ref:          app.ID,
		fp:           targetFP,
		title:        app.Name,
		visitorAware: app.VisitorAware,
		usesAgents:   app.UsesAgents || (app.AgentAccess != nil && app.AgentAccess.Enabled),
		shareable:    app.Shareable,
	}, nil
}

// GetAppShare 查询应用的当前分享状态；未登录或服务端未配置应用域名时返回带 unavailableReason 的视图。
// 不能分享的应用一律报告没有分享：server 上可能还留着它以前的链接，那条链接不再放行。
func (s *Service) GetAppShare(ctx context.Context, id, deviceFingerprint string) (*AppShareView, error) {
	target, err := s.resolveShareTarget(ctx, id, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if !target.shareable {
		return &AppShareView{Enabled: false, Expiry: "never"}, nil
	}
	client := s.shareClient()
	if client == nil {
		return &AppShareView{Enabled: false, Expiry: "never", UnavailableReason: ShareUnavailableNotLoggedIn}, nil
	}
	sh, err := client.GetAppShareByRef(ctx, target.kind, target.ref, target.fp)
	if err != nil {
		if view, ok := unavailableShareView(err); ok {
			return view, nil
		}
		if errors.Is(err, server_svc.ErrAppShareNotFound) {
			return &AppShareView{Enabled: false, Expiry: "never"}, nil
		}
		return nil, err
	}
	v := s.shareToView(sh, target.html)
	return &v, nil
}

// UpdateAppShare 开启、关闭或修改应用分享配置；不能分享的应用只许关闭。
// 程序应用开启分享前会自动确保设备端口转发映射已就绪；未区分访客且会使用 agent 时要求确认风险。
func (s *Service) UpdateAppShare(ctx context.Context, id, deviceFingerprint string, input AppShareUpdateInput) (*AppShareView, error) {
	target, err := s.resolveShareTarget(ctx, id, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if input.Enabled && !target.shareable {
		return nil, ErrShareNotAllowed
	}
	client := s.shareClient()
	if client == nil {
		return nil, ErrShareNotLoggedIn
	}

	if input.Enabled && target.kind == syncwire.AppKindProgram && !target.visitorAware && target.usesAgents && !input.VisitorRiskAcknowledged {
		return nil, ErrShareAgentAckRequired
	}

	var mappingID int64
	if input.Enabled && target.kind == syncwire.AppKindProgram {
		info, oerr := s.openAppMapping(ctx, target.ref, target.fp)
		if oerr != nil {
			return nil, oerr
		}
		mappingID = info.MappingID
	}

	existing, err := client.GetAppShareByRef(ctx, target.kind, target.ref, target.fp)
	if err != nil && !errors.Is(err, server_svc.ErrAppShareNotFound) {
		return nil, err
	}

	var res *server_svc.AppShare
	if existing == nil {
		if !input.Enabled {
			return &AppShareView{Enabled: false, Expiry: "never"}, nil
		}
		password := ""
		if input.Password != nil {
			password = *input.Password
		}
		res, err = client.OpenAppShare(ctx, server_svc.AppShareOpenRequest{
			Kind:              target.kind,
			Ref:               target.ref,
			DeviceFingerprint: target.fp,
			MappingID:         mappingID,
			Title:             target.title,
			Password:          password,
			Expiry:            shareExpiryToServer(input.Expiry),
			VisitorAware:      target.visitorAware,
			UsesAgents:        target.usesAgents,
			AgentAck:          input.VisitorRiskAcknowledged,
			HTML:              target.html,
		})
	} else {
		status := shareStatusOff
		if input.Enabled {
			status = shareStatusOn
		}
		req := server_svc.AppShareUpdateRequest{
			Status:       &status,
			Password:     input.Password,
			Title:        &target.title,
			VisitorAware: &target.visitorAware,
			UsesAgents:   &target.usesAgents,
		}
		if input.Expiry != "" {
			nowMs := s.now().UnixMilli()
			isOn := existing.Status == shareStatusOn
			isExpired := existing.ExpiresAt > 0 && existing.ExpiresAt <= nowMs
			derived := shareExpiryFromServer(existing.ExpiresAt, nowMs)
			// 活跃且未过期时，若前端回传的是本服务按剩余时间反推出来的选项（如仅改密码时原样带回），
			// 不发送 expiry，避免静默重置有效期；已过期的分享总是发送以续期。
			if !isOn || isExpired || strings.TrimSpace(input.Expiry) != derived {
				exp := shareExpiryToServer(input.Expiry)
				req.Expiry = &exp
			}
		}
		if input.Enabled && target.kind == syncwire.AppKindProgram {
			req.MappingID = &mappingID
			ack := input.VisitorRiskAcknowledged
			req.AgentAck = &ack
		}
		if input.Enabled && target.kind == syncwire.AppKindWeb {
			h := target.html
			req.HTML = &h
		}
		res, err = client.UpdateAppShare(ctx, existing.ID, req)
	}
	if err != nil {
		return nil, err
	}

	s.notifyChanged()
	v := s.shareToView(res, target.html)
	return &v, nil
}

// RotateAppShare 轮换分享链接的随机前缀，使旧链接永久失效。
func (s *Service) RotateAppShare(ctx context.Context, id, deviceFingerprint string) (*AppShareView, error) {
	target, err := s.resolveShareTarget(ctx, id, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if !target.shareable {
		return nil, ErrShareNotAllowed
	}
	client := s.shareClient()
	if client == nil {
		return nil, ErrShareNotLoggedIn
	}
	existing, err := client.GetAppShareByRef(ctx, target.kind, target.ref, target.fp)
	if err != nil {
		return nil, err
	}
	res, err := client.UpdateAppShare(ctx, existing.ID, server_svc.AppShareUpdateRequest{
		RotatePrefix: true,
	})
	if err != nil {
		return nil, err
	}
	s.notifyChanged()
	v := s.shareToView(res, target.html)
	return &v, nil
}

// RefreshWebAppShare 把当前最新的网页应用 HTML 推送到已开启的分享副本（地址不变）。
func (s *Service) RefreshWebAppShare(ctx context.Context, id string) (*AppShareView, error) {
	target, err := s.resolveShareTarget(ctx, id, "")
	if err != nil {
		return nil, err
	}
	if target.kind != syncwire.AppKindWeb {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("only web apps support content snapshot refresh")
	}
	if !target.shareable {
		return nil, ErrShareNotAllowed
	}
	client := s.shareClient()
	if client == nil {
		return nil, ErrShareNotLoggedIn
	}
	existing, err := client.GetAppShareByRef(ctx, target.kind, target.ref, target.fp)
	if err != nil {
		return nil, err
	}
	res, err := client.UpdateAppShareContent(ctx, existing.ID, target.html)
	if err != nil {
		return nil, err
	}
	s.notifyChanged()
	v := s.shareToView(res, target.html)
	return &v, nil
}
