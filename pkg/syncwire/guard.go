package syncwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrPayloadLocalID 表示载荷里出现了本地自增 ID。
var ErrPayloadLocalID = errors.New("sync payload carries a local auto-increment id")

// ErrPayloadCredential 表示载荷里出现了凭据或 provider 行正文。
var ErrPayloadCredential = errors.New("sync payload carries a credential or a provider row")

// ErrPayloadNotObject 表示载荷不是一个 JSON 对象。
var ErrPayloadNotObject = errors.New("sync payload must be a json object")

// ErrPayloadAvatarContent 表示载荷里出现了头像正文而不是内容哈希（R16a）。
var ErrPayloadAvatarContent = errors.New("sync payload carries avatar content instead of a content hash")

// ErrPayloadMissingField 表示载荷少了该 kind 的必填字段。字段是否在场只看原始 JSON:
// 结构体零值证明不了「键在」,只有键在且非 null 才是显式的空值。
var ErrPayloadMissingField = errors.New("sync payload is missing a required field")

// ErrPayloadSecretValue 表示自动化载荷里有一个密钥类环境变量带着值。密钥的值只存在
// 执行设备上,既不进同步数据,也不上 server。
var ErrPayloadSecretValue = errors.New("sync payload carries a secret env value")

// ErrPayloadPluginUndeclaredConfig 表示 kind=plugin 载荷的 config 里出现了清单未声明的键。
var ErrPayloadPluginUndeclaredConfig = errors.New("sync payload plugin config carries an undeclared key")

// ErrPayloadWebAppHTMLTooLarge 表示 kind=web_app 载荷的 html 超过了 1 MiB 上限。
var ErrPayloadWebAppHTMLTooLarge = errors.New("sync payload web_app html exceeds 1 MiB limit")

// ErrPayloadUnknownField 表示只含标识的载荷里出现了别的键。
var ErrPayloadUnknownField = errors.New("sync payload carries a field its kind does not allow")

// ErrPayloadInvalidValue 表示某个字段的取值不在它允许的范围里。
var ErrPayloadInvalidValue = errors.New("sync payload carries a value its field does not allow")

// MissingPayloadFieldError 点名缺的是哪个 kind 的哪个字段。它不携带载荷内容——
// 错误文本会进日志,可能被上传或贴进对话。
type MissingPayloadFieldError struct {
	Kind  string
	Field string
}

func (e *MissingPayloadFieldError) Error() string {
	return fmt.Sprintf("sync payload kind %s is missing required field %s", e.Kind, e.Field)
}

// Unwrap 让调用方可以用 errors.Is(err, ErrPayloadMissingField) 统一判断。
func (e *MissingPayloadFieldError) Unwrap() error { return ErrPayloadMissingField }

// requiredPayloadFields 是每个 kind 必须在场的字段，点号表示嵌套；判断只看原始 JSON。
// 嵌套的模式键也在此列：缺了会解成零值，可能被读成放宽。正常业务里可以缺席的字段
// （父引用、没有归属、配置里没设的键等）不在此列。
var requiredPayloadFields = map[string][]string{
	KindProject:    {"default_device_fingerprint"},
	KindDepartment: {"default_engine_profile_sync_id"},
	KindAgent:      {"memory_enabled", "engine", "engine.exec_constraint.mode"},
	KindIssue:      {"device_fingerprint"},
	// 自动化：布尔开关与两个设备指纹的缺席会被解成零值，而空串 / false 在本类型里
	// 都是明确的取值（「用本机」「自动」「关」），两者不能混；时区也必须在场，
	// 免得一份旧载荷让下一次运行悄悄换一个时区。
	KindAutomation: {
		"enabled", "schedule_enabled", "schedule_timezone", "webhook_enabled", "source_enabled",
		"execution_device_fingerprint", "session_device_fingerprint",
	},
	// 自定义单价：空的 provider_key 是「未绑定供应商」，缺席不是；缺了输入或输出会被读成 0 元。
	KindModelPrice:     {"provider_key", "name", "input", "output"},
	KindLLMProvider:    {"reach", "reach.mode"},
	KindReview:         {"project_sync_id", "status"},
	KindReviewActivity: {"review_sync_id", "kind"},
	KindReviewThread:   {"review_sync_id", "anchor"},
	KindReviewComment:  {"review_sync_id"},
	KindReviewMark:     {"review_sync_id", "item_id"},

	KindSessionIssueLink: {"conversation_id", "issue_sync_id"},
	KindSessionDispatch: {
		"dispatcher_conversation_id", "dispatched_conversation_id",
		"method", "isolated", "status", "started_at", "finished_at",
	},
}

// onlyPayloadFields 列出只许带这几个顶层键的 kind：会话的标题、目录与正文只由会话镜像
// 上传，关联载荷里多出来的键一律拒。
var onlyPayloadFields = map[string][]string{
	KindSessionIssueLink: {"conversation_id", "issue_sync_id"},
	KindSessionDispatch: {
		"dispatcher_conversation_id", "dispatched_conversation_id",
		"method", "isolated", "status", "started_at", "finished_at",
	},
}

// GuardPayload 是同步载荷的结构守卫。kind 让唯一可携带 API Key 的
// llm_provider 与所有其它对象明确分开；调用者不可省略它。它按**键名**挡住三类东西：
//
//   - 本地自增 ID（键名以 id 结尾、取值是数字）。跨机引用一律用同步标识、agentred
//     指纹或 provider_key 表达，它们全是字符串；这个形状只可能是某台机器的本地主键，
//     在别的机器上指向完全不同的对象。
//   - `api_key` 这个键，以及整行 provider 正文（`provider` / `providers` 取值是
//     对象或数组）。只有 kind=llm_provider 能携带 api_key；其它对象只传
//     provider_key 这个字符串。engine_profile 身份载荷也不得含 cli_path。
//   - `avatar_data_url`：头像正文按内容哈希单独传，不进同步载荷。
//
// 只含标识的 kind（onlyPayloadFields）另按允许清单收：清单之外的键一律拒。
//
// **它挡不住、也没打算挡的：载荷里以 JSON 字符串形式携带的正文。** 最要紧的一处是
// backend 的 `env_json`——它是用户自填的透传环境变量表，是 backend 配置的一部分，
// 按设计随 backend 上行，在账号下明文存放。里面不会有 App 自管的那 15 个保留键
// （ANTHROPIC_API_KEY / OPENAI_API_KEY 等，由桌面端的 engine_profile_entity.Check
// 拒绝入库），但用户自己往里放的任何别的密钥都会原样过机。
//
// 这条守卫不是凭据扫描器，别把它当成一个——要挡住 env_json 就得整个字段不上行，
// 那是规格决定，不是守卫能顺手做掉的事。
//
// **两个宿主跑的是这一份实现,不是两份对齐的抄本。** 桌面端在上行前调用它,让坏载荷
// 根本发不出去;服务端在落库前调用它,保护账号里的其它设备。守卫零外部依赖,这个
// module 正是为「服务端也能 import」而存在的。
//
// 规则一旦分叉,后果是单条被拒(server 回 rejected,本端出队并进 R5 列表),不会堵住
// 整条队列 —— 所以分叉不会自己暴露,只能靠同一份实现防住。
//
// 空载荷合法：墓碑不带正文。
func GuardPayload(kind string, payload []byte) error {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return fmt.Errorf("decode sync payload: %w", err)
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return ErrPayloadNotObject
	}
	// 先跑原有的键名黑名单:既带本地 ID / 凭据又缺必填字段的载荷仍然按原来的
	// 原因拒绝,黑名单的判定次序与错误类型都不变。
	if err := walkPayload(kind, obj, true, false); err != nil {
		return err
	}
	if err := checkKindSpecificPayload(kind, obj); err != nil {
		return err
	}
	if err := checkSecretEnvValues(kind, obj); err != nil {
		return err
	}
	return checkRequiredPayloadFields(kind, obj)
}

// RequirePayloadFields 只检查有效条目（非墓碑）的必填字段，不看键名黑名单；没有正文
// 等于必填字段全缺。写入本地前用它；墓碑不带正文，不要传进来。
func RequirePayloadFields(kind string, payload []byte) error {
	fields := requiredPayloadFields[kind]
	if len(fields) == 0 {
		return nil
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return &MissingPayloadFieldError{Kind: kind, Field: fields[0]}
	}
	var root any
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return fmt.Errorf("decode sync payload: %w", err)
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return ErrPayloadNotObject
	}
	return checkRequiredPayloadFields(kind, obj)
}

// checkRequiredPayloadFields 按原始 JSON 的键判断必填字段。键不在、值为 null、上层不是
// 对象都算缺失。
func checkRequiredPayloadFields(kind string, obj map[string]any) error {
	for _, field := range requiredPayloadFields[kind] {
		if !payloadFieldPresent(obj, field) {
			return &MissingPayloadFieldError{Kind: kind, Field: field}
		}
	}
	return nil
}

func payloadFieldPresent(obj map[string]any, field string) bool {
	var node any = obj
	for _, key := range strings.Split(field, ".") {
		parent, ok := node.(map[string]any)
		if !ok {
			return false
		}
		node = parent[key]
	}
	return node != nil
}

func walkPayload(kind string, node any, atRoot, inPluginConfig bool) error {
	switch t := node.(type) {
	case map[string]any:
		for key, value := range t {
			if err := checkPayloadKey(kind, key, value, inPluginConfig); err != nil {
				return err
			}
			// 仅对 kind=plugin 顶层 config 对象的直接键放行 api_key 键名黑名单，
			// 由 checkPluginConfig 按 manifest.config 的声明与 secret 标记裁决。
			nextInPluginConfig := atRoot && kind == KindPlugin && key == "config"
			if err := walkPayload(kind, value, false, nextInPluginConfig); err != nil {
				return err
			}
		}
	case []any:
		for _, value := range t {
			if err := walkPayload(kind, value, false, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkPayloadKey(kind, key string, value any, inPluginConfig bool) error {
	norm := normalizePayloadKey(key)
	if norm == "apikey" && kind != KindLLMProvider && !inPluginConfig {
		return ErrPayloadCredential
	}
	if norm == "clipath" && kind == KindEngineProfile {
		return ErrPayloadCredential
	}
	// 头像正文只按内容哈希单独传（R16a）；这个键名一旦出现在载荷里，不论值是
	// 什么，都说明有代码路径想把正文塞进同步载荷——直接挡住，不看值的内容。
	if norm == "avatardataurl" {
		return ErrPayloadAvatarContent
	}
	if norm == "provider" || norm == "providers" {
		// provider_key 归一化后是 providerkey，不落进这一条：字符串引用照常放行，
		// 被挡住的是整行 provider 正文。
		switch value.(type) {
		case map[string]any, []any:
			return ErrPayloadCredential
		}
	}
	if strings.HasSuffix(norm, "id") {
		if _, isNumber := value.(json.Number); isNumber {
			return ErrPayloadLocalID
		}
	}
	return nil
}

// checkSecretEnvValues 只对自动化生效：source_env 里 secret 为真的项不得带值。
// 字段名按归一化后的形状认，value / secret 的写法变体不会绕过这一条。
func checkSecretEnvValues(kind string, obj map[string]any) error {
	if kind != KindAutomation {
		return nil
	}
	for key, raw := range obj {
		if normalizePayloadKey(key) != "sourceenv" {
			continue
		}
		entries, ok := raw.([]any)
		if !ok {
			continue
		}
		for _, rawEntry := range entries {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			var (
				secret   bool
				value    any
				hasValue bool
			)
			for key, v := range entry {
				switch normalizePayloadKey(key) {
				case "secret":
					secret, _ = v.(bool)
				case "value":
					value, hasValue = v, true
				}
			}
			if !secret || !hasValue || value == nil {
				continue
			}
			if s, isString := value.(string); !isString || s != "" {
				return ErrPayloadSecretValue
			}
		}
	}
	return nil
}

func checkKindSpecificPayload(kind string, obj map[string]any) error {
	if allowed, ok := onlyPayloadFields[kind]; ok {
		for key := range obj {
			if !slices.Contains(allowed, key) {
				return fmt.Errorf("sync payload kind %s field %q: %w", kind, key, ErrPayloadUnknownField)
			}
		}
	}
	switch kind {
	case KindPlugin:
		return checkPluginConfig(obj)
	case KindWebApp:
		if err := checkWebAppHTMLSize(obj); err != nil {
			return err
		}
		return checkWebAppManifest(obj)
	case KindSessionDispatch:
		return checkSessionDispatch(obj)
	default:
		return nil
	}
}

// checkPluginConfig 校验 kind=plugin 载荷的 config：每个键必须在 manifest.config 中声明，
// 且不得标为 secret=true；错误文本只带键名，绝不带值。
func checkPluginConfig(obj map[string]any) error {
	rawConfig, present := obj["config"]
	if !present || rawConfig == nil {
		return nil
	}
	cfg, ok := rawConfig.(map[string]any)
	if !ok {
		return fmt.Errorf("plugin config must be a json object: %w", ErrPayloadNotObject)
	}
	if len(cfg) == 0 {
		return nil
	}
	declared := pluginDeclaredConfigKeys(obj)
	for key := range cfg {
		isSecret, ok := declared[key]
		if !ok {
			return fmt.Errorf("plugin config key %q: %w", key, ErrPayloadPluginUndeclaredConfig)
		}
		if isSecret {
			return fmt.Errorf("plugin config key %q is declared secret: %w", key, ErrPayloadCredential)
		}
	}
	return nil
}

func pluginDeclaredConfigKeys(obj map[string]any) map[string]bool {
	out := make(map[string]bool)
	manifest, ok := obj["manifest"].(map[string]any)
	if !ok {
		return out
	}
	items, ok := manifest["config"].([]any)
	if !ok {
		return out
	}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		key, ok := item["key"].(string)
		if !ok || key == "" {
			continue
		}
		secret, _ := item["secret"].(bool)
		out[key] = out[key] || secret
	}
	return out
}

func checkWebAppHTMLSize(obj map[string]any) error {
	rawHTML, ok := obj["html"].(string)
	if !ok {
		return nil
	}
	if len(rawHTML) > MaxWebAppHTMLBytes {
		return ErrPayloadWebAppHTMLTooLarge
	}
	return nil
}

// checkWebAppManifest 核对来自应用清单的 panel 与 shareable。两项都可以不写，不写等于清单没写
// （见 WebAppPayload.UnmarshalJSON）；写了 panel 就要写全位置与跟随。
func checkWebAppManifest(obj map[string]any) error {
	invalid := func(field string) error {
		return fmt.Errorf("sync payload kind %s field %q: %w", KindWebApp, field, ErrPayloadInvalidValue)
	}
	if shareable := obj["shareable"]; shareable != nil && !isBool(shareable) {
		return invalid("shareable")
	}
	if obj["panel"] == nil {
		return nil
	}
	panel, ok := obj["panel"].(map[string]any)
	if !ok {
		return invalid("panel")
	}
	for _, key := range []string{"default_slot", "follow"} {
		if panel[key] == nil {
			return &MissingPayloadFieldError{Kind: KindWebApp, Field: "panel." + key}
		}
	}
	if !oneOf(panel["default_slot"], appPanelSlots) {
		return invalid("panel.default_slot")
	}
	if !isBool(panel["follow"]) {
		return invalid("panel.follow")
	}
	if panel["permissions"] == nil {
		return nil
	}
	permissions, ok := panel["permissions"].([]any)
	if !ok || slices.ContainsFunc(permissions, func(p any) bool { return !oneOf(p, appPanelPermissions) }) {
		return invalid("panel.permissions")
	}
	return nil
}

func isBool(value any) bool {
	_, ok := value.(bool)
	return ok
}

func oneOf(value any, allowed []string) bool {
	text, ok := value.(string)
	return ok && slices.Contains(allowed, text)
}

// normalizePayloadKey 把 engine_profile_id / engineProfileId / engine-profile-id 归一成
// 同一个形状，免得换个命名风格就绕过守卫。
func normalizePayloadKey(key string) string {
	var b strings.Builder
	b.Grow(len(key))
	for _, r := range strings.ToLower(key) {
		if r == '_' || r == '-' || r == ' ' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
