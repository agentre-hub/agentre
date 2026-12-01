package engine_profile_svc

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/hermes"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// defaultHermesCredentials is the singleton the registered runtime reaches
// through hermes.DefaultCredentialSource. It resolves the keychain lazily so
// bootstrap's isolated-keychain swap is honored.
var defaultHermesCredentials = backendcred.NewHermesCredentials(func() backendcred.Store {
	if kc := keychain.Default(); kc != nil {
		return kc
	}
	return nil
})

func init() {
	hermes.SetDefaultCredentialSource(defaultHermesCredentials)
}

func (s *engineDeviceSvc) credentialStore() *backendcred.HermesCredentials {
	if s != nil && s.hermes != nil {
		return s.hermes
	}
	return defaultHermesCredentials
}

// Hermes 测试连接的结果码。串本身住在 backendcred(无副作用叶子),两种执行端
// 共用同一份 —— agentred 不能 import 本包(会把桌面端服务连同它的 init 拖进
// daemon),但两边都 import 得了那个叶子。这里只把它们取个本包的名字。
const (
	HermesCodeLoginRequired       = backendcred.HermesCodeLoginRequired
	HermesCodeLoginExpired        = backendcred.HermesCodeLoginExpired
	HermesCodeInvalidCredentials  = backendcred.HermesCodeInvalidCredentials
	HermesCodeRateLimited         = backendcred.HermesCodeRateLimited
	HermesCodeProviderUnsupported = backendcred.HermesCodeProviderUnsupported
	HermesCodeProviderUnavailable = backendcred.HermesCodeProviderUnavailable
	// HermesCodeProviderNotFound 没有对应的哨兵,因此不在共用那一份里:它是前端
	// 按业务码 12036 直接认的串(engine-profile-editor/draft.ts)。
	HermesCodeProviderNotFound = "HERMES_PROVIDER_NOT_FOUND"
	HermesCodeUnreachable      = backendcred.HermesCodeUnreachable
)

// hermesResultBizCode 是桌面端**独有**的那一半:结果码 → 本地化的业务码。
//
// 「哪一个失败落在哪一个结果码上」由 backendcred.HermesResultCode 说了算,两种
// 执行端共用;桌面端在它之上多一步 —— 本机路径要回一句中文,收到绑定设备的结果码
// 时也要翻回同一句。于是这张表只按结果码索引,不再重述一遍哨兵,某个原因也就不可能
// 在两条路径上说成两句话。
var hermesResultBizCode = map[string]int{
	HermesCodeLoginRequired:       code.HermesLoginRequired,
	HermesCodeLoginExpired:        code.HermesLoginExpired,
	HermesCodeInvalidCredentials:  code.HermesLoginRejected,
	HermesCodeRateLimited:         code.HermesRateLimited,
	HermesCodeProviderUnsupported: code.HermesProviderUnsupported,
	HermesCodeProviderUnavailable: code.HermesProviderUnavailable,
	HermesCodeUnreachable:         code.HermesUnreachable,
}

// hermesAuthCode maps the auth-layer sentinels to (business code, frontend code).
func hermesAuthCode(err error) (int, string, bool) {
	resultCode := backendcred.HermesResultCode(err)
	bizCode, ok := hermesBizCode(resultCode)
	if !ok {
		return 0, "", false
	}
	return bizCode, resultCode, true
}

// hermesBizCode 是反向:绑定设备回的结构化结果码 → 本地化的业务码。
func hermesBizCode(resultCode string) (int, bool) {
	bizCode, ok := hermesResultBizCode[resultCode]
	return bizCode, ok
}

// hermesAuthError turns an auth failure into the localized business error the
// Wails layer can prefix with its business code. It deliberately drops the raw
// error: only the mapped reason is user-facing, never the server's text.
func hermesAuthError(ctx context.Context, err error) error {
	if bizCode, _, ok := hermesAuthCode(err); ok {
		return i18n.NewError(ctx, bizCode)
	}
	return err
}

// ListHermesAuthProviders reads the serve's provider directory so the editor
// never hard-codes "basic".
func (s *engineDeviceSvc) ListHermesAuthProviders(ctx context.Context, req *ListHermesAuthProvidersRequest) (*ListHermesAuthProvidersResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	base, err := engine_profile_entity.NormalizeHermesURL(req.URL)
	if err != nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	deviceID, remote, err := boundCredentialDevice(ctx, devicefp.Carrier(strings.TrimSpace(req.DeviceID)))
	if err != nil {
		return nil, err
	}
	if remote {
		// 目录由那台设备去读:能不能连上这个 serve 是**它**的网络说了算。
		response, err := s.credentials().HermesAuthProviders(ctx, deviceID,
			&agentrewire.HermesAuthProvidersRequest{HermesUrl: base})
		if err != nil {
			return nil, remoteCredentialError(ctx, deviceID, err)
		}
		if resultCode := response.GetCode(); resultCode != "" {
			return nil, hermesCodeError(ctx, resultCode)
		}
		items := make([]HermesAuthProviderItem, 0, len(response.GetProviders()))
		for _, p := range response.GetProviders() {
			items = append(items, HermesAuthProviderItem{
				Name:             p.GetName(),
				DisplayName:      p.GetDisplayName(),
				SupportsPassword: p.GetSupportsPassword(),
			})
		}
		return &ListHermesAuthProvidersResponse{Providers: items}, nil
	}
	providers, err := hermes.ListAuthProviders(ctx, base, nil)
	if err != nil {
		return nil, hermesAuthError(ctx, err)
	}
	items := make([]HermesAuthProviderItem, 0, len(providers))
	for _, p := range providers {
		items = append(items, HermesAuthProviderItem{
			Name:             p.Name,
			DisplayName:      p.DisplayName,
			SupportsPassword: p.SupportsPassword,
		})
	}
	return &ListHermesAuthProvidersResponse{Providers: items}, nil
}

// LoginHermes runs the native PKCE chain, persists only the refresh token and
// returns the non-sensitive identity for display. The password lives only for
// the duration of this call.
func (s *engineDeviceSvc) LoginHermes(ctx context.Context, req *LoginHermesRequest) (*LoginHermesResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	base, err := engine_profile_entity.NormalizeHermesURL(req.URL)
	if err != nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	deviceID, remote, err := boundCredentialDevice(ctx, devicefp.Carrier(strings.TrimSpace(req.DeviceID)))
	if err != nil {
		return nil, err
	}
	if remote {
		// 密码只以内存形态穿过中继,登录由那台设备完成,refresh token 落在它那里(决策 3)。
		response, err := s.credentials().HermesLogin(ctx, deviceID, &agentrewire.HermesLoginRequest{
			HermesUrl: base, Provider: req.Provider, Username: req.Username, Password: req.Password,
		})
		if err != nil {
			return nil, remoteCredentialError(ctx, deviceID, err)
		}
		if resultCode := response.GetCode(); resultCode != "" {
			return nil, hermesCodeError(ctx, resultCode)
		}
		return &LoginHermesResponse{Provider: response.GetProvider(), UserID: response.GetUserId()}, nil
	}
	identity, err := s.credentialStore().Login(ctx, backendcred.HermesLogin{
		BaseURL:  base,
		Provider: req.Provider,
		Username: req.Username,
		Password: req.Password,
	})
	if err != nil {
		return nil, hermesAuthError(ctx, err)
	}
	return &LoginHermesResponse{Provider: identity.Provider, UserID: identity.UserID}, nil
}

// LogoutHermes drops the stored credential for the serve on the given device.
// Credentials are keyed by URL, so every engine profile pointing at the same serve
// shares the logout. Logging out through a saved engine profile takes the serve
// from that profile and, once the login is gone, clears the provider and user the
// profile shows — otherwise it would keep showing a login that no longer exists.
func (s *engineDeviceSvc) LogoutHermes(ctx context.Context, req *LogoutHermesRequest) (*LogoutHermesResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	rawURL := strings.TrimSpace(req.URL)
	var profile *engine_profile_entity.EngineProfile
	if req.EngineProfileID > 0 {
		p, err := engine_profile_repo.EngineProfile().Find(ctx, req.EngineProfileID)
		if err != nil {
			return nil, err
		}
		if p == nil {
			return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
		}
		if strings.TrimSpace(p.HermesURL) != "" {
			rawURL = p.HermesURL
		}
		profile = p
	}
	device := devicefp.Carrier(strings.TrimSpace(req.DeviceID))
	if base, err := engine_profile_entity.NormalizeHermesURL(rawURL); err == nil && base != "" {
		deviceID, remote, err := boundCredentialDevice(ctx, device)
		if err != nil {
			return nil, err
		}
		if remote {
			if _, err := s.credentials().HermesLogout(ctx, deviceID,
				&agentrewire.HermesLogoutRequest{HermesUrl: base}); err != nil {
				return nil, remoteCredentialError(ctx, deviceID, err)
			}
		} else if err := s.credentialStore().Logout(base); err != nil {
			return nil, err
		}
	}
	if err := s.clearHermesIdentity(ctx, profile); err != nil {
		return nil, err
	}
	return &LogoutHermesResponse{}, nil
}

// clearHermesIdentity empties the provider and user a saved engine profile shows
// for its Hermes login and syncs the change; a profile showing none is left alone.
func (s *engineDeviceSvc) clearHermesIdentity(ctx context.Context, p *engine_profile_entity.EngineProfile) error {
	if p == nil || (strings.TrimSpace(p.HermesAuthProvider) == "" && strings.TrimSpace(p.HermesUserID) == "") {
		return nil
	}
	p.HermesAuthProvider = ""
	p.HermesUserID = ""
	p.Updatetime = s.now()
	if err := engine_profile_repo.EngineProfile().Update(ctx, p); err != nil {
		return err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindEngineProfile, p.ID, p.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindEngineProfile)
	return nil
}

// clearHermesLoginOnDelete is the delete-engine-profile hook. The login is keyed
// by serve URL and shared by every engine profile pointing at that serve, so it is
// cleared on this desktop only when no remaining active profile still uses the URL.
// It is best-effort: a failure is logged and never blocks the delete, and when the
// remaining profiles cannot be listed the login is kept rather than risk logging
// out another profile (a leftover credential is harmless).
func (s *engineDeviceSvc) clearHermesLoginOnDelete(ctx context.Context, deleted *engine_profile_entity.EngineProfile) {
	if deleted == nil || deleted.Type != string(engine_profile_entity.TypeHermes) || strings.TrimSpace(deleted.HermesURL) == "" {
		return
	}
	base, err := engine_profile_entity.NormalizeHermesURL(deleted.HermesURL)
	if err != nil {
		return
	}
	rows, err := engine_profile_repo.EngineProfile().List(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("engine_profile_svc.clearHermesLoginOnDelete: cannot list engine profiles; keeping the shared hermes login",
			zap.Int64("engineProfileId", deleted.ID), zap.Error(err))
		return
	}
	for _, row := range rows {
		if row == nil || row.ID == deleted.ID || row.Type != string(engine_profile_entity.TypeHermes) {
			continue
		}
		if other, err := engine_profile_entity.NormalizeHermesURL(row.HermesURL); err == nil && other == base {
			return
		}
	}
	if err := s.credentialStore().Logout(base); err != nil {
		logger.Ctx(ctx).Warn("engine_profile_svc.clearHermesLoginOnDelete: hermes keychain delete failed; the credential is keyed by URL, so a leak is harmless",
			zap.Int64("engineProfileId", deleted.ID), zap.Error(err))
	}
}
