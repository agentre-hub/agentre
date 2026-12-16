package plugingate

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
)

const (
	redactedMark       = "••••"
	minSubstringSecret = 4
)

// collectPluginSecrets 从本机 SecretStore 收集该插件配置过的全部密钥明文（含 OAuth 令牌字段），
// 仅用于遮盖审批卡片中的入参，绝不写入日志或返回给调用方。
func collectPluginSecrets(store pluginhost.SecretStore, syncID string) []string {
	if store == nil || syncID == "" {
		return nil
	}
	keys := store.Keys(syncID)
	if len(keys) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(keys))
	out := make([]string, 0, len(keys))
	add := func(v string) {
		if v == "" {
			return
		}
		if _, dup := seen[v]; dup {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	for _, k := range keys {
		val, ok, err := store.Get(syncID, k)
		if err != nil || !ok || val == "" {
			continue
		}
		if k == pluginhost.OAuthSecretKey {
			extractOAuthSecretStrings(val, add)
			continue
		}
		add(val)
	}
	// 按长度降序排序，避免短密钥先截断长密钥的前缀而漏出后半段。
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

func extractOAuthSecretStrings(raw string, add func(string)) {
	var rec struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ClientSecret string `json:"client_secret"`
		IDToken      string `json:"id_token"`
	}
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		add(raw)
		return
	}
	add(rec.AccessToken)
	add(rec.RefreshToken)
	add(rec.ClientSecret)
	add(rec.IDToken)
}

// maskApprovalInput 深拷贝并递归遮盖审批卡片入参里出现的所有密钥值。
func maskApprovalInput(rawArgs json.RawMessage, secrets []string) map[string]any {
	if len(rawArgs) == 0 {
		return nil
	}
	var input map[string]any
	if err := json.Unmarshal(rawArgs, &input); err != nil || input == nil {
		return nil
	}
	if len(secrets) == 0 {
		return input
	}
	masked, _ := maskValue(input, secrets).(map[string]any)
	return masked
}

func maskValue(v any, secrets []string) any {
	switch x := v.(type) {
	case string:
		return maskString(x, secrets)
	case map[string]any:
		cp := make(map[string]any, len(x))
		for k, val := range x {
			cp[k] = maskValue(val, secrets)
		}
		return cp
	case []any:
		cp := make([]any, len(x))
		for i, item := range x {
			cp[i] = maskValue(item, secrets)
		}
		return cp
	default:
		return v
	}
}

func maskString(s string, secrets []string) string {
	if s == "" || len(secrets) == 0 {
		return s
	}
	for _, sec := range secrets {
		if s == sec {
			return redactedMark
		}
	}
	out := s
	for _, sec := range secrets {
		if len(sec) >= minSubstringSecret {
			out = strings.ReplaceAll(out, sec, redactedMark)
		}
	}
	return out
}
