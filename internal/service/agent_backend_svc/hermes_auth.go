package agent_backend_svc

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/hermes"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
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

func (s *agentBackendSvc) credentialStore() *backendcred.HermesCredentials {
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
	// 按业务码 12036 直接认的串(backend-editor/draft.ts)。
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
func (s *agentBackendSvc) ListHermesAuthProviders(ctx context.Context, req *ListHermesAuthProvidersRequest) (*ListHermesAuthProvidersResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	base, err := agent_backend_entity.NormalizeHermesURL(req.URL)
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
func (s *agentBackendSvc) LoginHermes(ctx context.Context, req *LoginHermesRequest) (*LoginHermesResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	base, err := agent_backend_entity.NormalizeHermesURL(req.URL)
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
// shares the logout.
func (s *agentBackendSvc) LogoutHermes(ctx context.Context, req *LogoutHermesRequest) (*LogoutHermesResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	rawURL := strings.TrimSpace(req.URL)
	device := devicefp.Carrier(strings.TrimSpace(req.DeviceID))
	if base, err := agent_backend_entity.NormalizeHermesURL(rawURL); err == nil && base != "" {
		deviceID, remote, err := boundCredentialDevice(ctx, device)
		if err != nil {
			return nil, err
		}
		if remote {
			if _, err := s.credentials().HermesLogout(ctx, deviceID,
				&agentrewire.HermesLogoutRequest{HermesUrl: base}); err != nil {
				return nil, remoteCredentialError(ctx, deviceID, err)
			}
			return &LogoutHermesResponse{}, nil
		}
		if err := s.credentialStore().Logout(base); err != nil {
			return nil, err
		}
	}
	return &LogoutHermesResponse{}, nil
}
