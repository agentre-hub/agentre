package data_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// Scope 是一个导入导出范围。
type Scope string

const (
	ScopeLLMProviders  Scope = "llm-providers"
	ScopeOrganization  Scope = "organization"
	ScopeRemoteDevices Scope = "remote-devices"
	// ScopeEngineProfiles 引擎配置（去设备的后端）；ScopeDevicePrefs 设备偏好（标签、
	// 账号设备顺序）与按（运行时类型, 设备）存的 CLI 路径覆盖。
	ScopeEngineProfiles Scope = "engine-profiles"
	ScopeDevicePrefs    Scope = "device-prefs"
)

// validScopes 当前支持的全部 scope。
var validScopes = map[Scope]struct{}{
	ScopeLLMProviders:   {},
	ScopeOrganization:   {},
	ScopeRemoteDevices:  {},
	ScopeEngineProfiles: {},
	ScopeDevicePrefs:    {},
}

// ValidateScopes 校验列表里的 scope 全部识别。
func ValidateScopes(ctx context.Context, scopes []string) error {
	for _, s := range scopes {
		if _, ok := validScopes[Scope(s)]; !ok {
			return i18n.NewError(ctx, code.DataBundleScopeUnknown)
		}
	}
	return nil
}

// retiredScopes 是旧版导出包里还会出现、本版已不再导入的范围（引擎配置取代了
// agent-backends）。导出不接受它们；导入包声明了它们照常解析，对应的旧键原样忽略。
var retiredScopes = map[Scope]struct{}{
	"agent-backends": {},
}

// validateBundleScopes 校验导入包声明的 scope：退场的范围放过，其余同 ValidateScopes。
func validateBundleScopes(ctx context.Context, scopes []string) error {
	current := make([]string, 0, len(scopes))
	for _, s := range scopes {
		if _, retired := retiredScopes[Scope(s)]; !retired {
			current = append(current, s)
		}
	}
	return ValidateScopes(ctx, current)
}

// scopeSet 把字符串 slice 转 set。
func scopeSet(scopes []string) map[Scope]struct{} {
	out := make(map[Scope]struct{}, len(scopes))
	for _, s := range scopes {
		out[Scope(s)] = struct{}{}
	}
	return out
}
