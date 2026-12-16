package pluginspec

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

const (
	ConfigTypeString  = "string"
	ConfigTypeNumber  = "number"
	ConfigTypeBoolean = "boolean"
	ConfigTypeSelect  = "select"
)

var (
	pluginKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	configKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidateKey 校验插件或应用的标识是否符合契约规范。
func ValidateKey(key string) error {
	if !pluginKeyPattern.MatchString(key) {
		return newSpecError(ErrInvalidField, "", "id", key, nil)
	}
	return nil
}

// ConfigHeader 描述 HTTP MCP 服务如何把配置项映射到请求头。
type ConfigHeader struct {
	Name   string `json:"name"`
	Prefix string `json:"prefix,omitempty"`
}

// ConfigField 描述插件或应用声明的单个配置项，按作者在 JSON 中的声明顺序保留。
type ConfigField struct {
	Key         string        `json:"key"`
	Title       string        `json:"title,omitempty"`
	Description string        `json:"description,omitempty"`
	Type        string        `json:"type,omitempty"`
	Options     []string      `json:"options,omitempty"`
	Secret      bool          `json:"secret,omitempty"`
	Required    bool          `json:"required,omitempty"`
	Default     string        `json:"default,omitempty"`
	Header      *ConfigHeader `json:"header,omitempty"`
}

var (
	reservedConfigKeys = map[string]struct{}{
		"PATH":            {},
		"HOME":            {},
		"USERPROFILE":     {},
		"TMPDIR":          {},
		"TEMP":            {},
		"TMP":             {},
		"SHELL":           {},
		"NODE_OPTIONS":    {},
		"PYTHONPATH":      {},
		"PYTHONSTARTUP":   {},
		"RUBYOPT":         {},
		"PERL5OPT":        {},
		"BASH_ENV":        {},
		"ENV":             {},
		"GIT_SSH_COMMAND": {},
		"HTTP_PROXY":      {},
		"HTTPS_PROXY":     {},
		"ALL_PROXY":       {},
		"NO_PROXY":        {},
	}

	forbiddenHeaderNames = map[string]struct{}{
		"host":              {},
		"content-length":    {},
		"transfer-encoding": {},
		"connection":        {},
		"cookie":            {},
	}
)

// isReservedConfigKey 拦截会覆盖系统、运行环境或宿主关键环境变量的配置键。
func isReservedConfigKey(key string) bool {
	upper := strings.ToUpper(key)
	if _, ok := reservedConfigKeys[upper]; ok {
		return true
	}
	for _, prefix := range []string{"LD_", "DYLD_", "PLUGIN_", "AGENTRE_"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// parseConfigList 逐 token 解析 JSON 对象，保留作者声明顺序、检测重复键并校验每个配置项的合法性。
func parseConfigList(raw json.RawMessage, filePath, fieldPrefix string) ([]ConfigField, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return nil, newSpecError(ErrInvalidJSON, filePath, fieldPrefix, "", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, newSpecError(ErrInvalidField, filePath, fieldPrefix, "expected object", nil)
	}

	seen := make(map[string]struct{})
	var result []ConfigField
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, newSpecError(ErrInvalidJSON, filePath, fieldPrefix, "", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, newSpecError(ErrInvalidJSON, filePath, fieldPrefix, "expected string key", nil)
		}
		fieldPath := fieldPrefix + "." + key
		if _, dup := seen[key]; dup {
			return nil, newSpecError(ErrDuplicateKey, filePath, fieldPath, key, nil)
		}
		var cf ConfigField
		if err := dec.Decode(&cf); err != nil {
			return nil, newSpecError(ErrInvalidField, filePath, fieldPath, "", err)
		}
		cf.Key = key
		if err := validateConfigField(key, &cf, filePath, fieldPath); err != nil {
			return nil, err
		}
		seen[key] = struct{}{}
		result = append(result, cf)
	}
	// 读取结尾 '}' 并确认无多余内容。
	if _, err := dec.Token(); err != nil {
		return nil, newSpecError(ErrInvalidJSON, filePath, fieldPrefix, "", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, newSpecError(ErrInvalidJSON, filePath, fieldPrefix, "trailing tokens", err)
	}
	return result, nil
}

func validateConfigField(key string, cf *ConfigField, filePath, fieldPath string) error {
	if !configKeyPattern.MatchString(key) {
		return newSpecError(ErrInvalidField, filePath, fieldPath, "invalid config key format", nil)
	}
	if isReservedConfigKey(key) {
		return newSpecError(ErrReservedKey, filePath, fieldPath, key, nil)
	}
	if cf.Type == "" {
		cf.Type = ConfigTypeString
	}
	switch cf.Type {
	case ConfigTypeString, ConfigTypeNumber, ConfigTypeBoolean, ConfigTypeSelect:
	default:
		return newSpecError(ErrInvalidField, filePath, fieldPath+".type", cf.Type, nil)
	}
	if cf.Type == ConfigTypeSelect && len(cf.Options) == 0 {
		return newSpecError(ErrInvalidField, filePath, fieldPath+".options", "select requires options", nil)
	}
	if cf.Secret && cf.Default != "" {
		return newSpecError(ErrInvalidField, filePath, fieldPath+".default", "secret cannot have default", nil)
	}
	if cf.Header != nil {
		if err := validateConfigHeader(cf.Header, filePath, fieldPath); err != nil {
			return err
		}
	}
	return nil
}

func validateConfigHeader(h *ConfigHeader, filePath, fieldPath string) error {
	if !isHTTPToken(h.Name) {
		return newSpecError(ErrInvalidField, filePath, fieldPath+".header.name", "invalid HTTP header name", nil)
	}
	if _, forbidden := forbiddenHeaderNames[strings.ToLower(h.Name)]; forbidden {
		return newSpecError(ErrInvalidField, filePath, fieldPath+".header.name", "forbidden header name: "+h.Name, nil)
	}
	if strings.ContainsAny(h.Prefix, "\r\n") {
		return newSpecError(ErrInvalidField, filePath, fieldPath+".header.prefix", "header prefix must not contain CR or LF", nil)
	}
	return nil
}

// isHTTPToken 判断字符串是否符合 RFC 9110 HTTP token（tchar）规范。
func isHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}
