package sync_svc

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
)

// 供应商的 API Key 在桌面端只存钥匙串(迁移 202611280104 起 SQLite 列恒为空)。「没能
// 同步的改动」落在 SQLite、并原样交给界面展示,所以 kind=llm_provider 的那一版记下时
// 去掉 api_key;恢复 / 按它新建时补上这个供应商现在的 key,而不是把钥匙串里的清掉。

const llmProviderAPIKeyField = "api_key"

// withoutProviderKey 去掉载荷每一层的 api_key,键名按 GuardPayload 同一套归一(apiKey /
// API-KEY 也算);不看 kind,没有这个键就原样返回。带密钥的 kind 解不开、或不是一个对象时
// 整份丢掉 —— 它可能仍带着 key,留着它比丢掉一份展示用的正文更糟。
func withoutProviderKey(kind, payload string) string {
	opaque := payload
	if carriesKey(kind) {
		opaque = ""
	}
	// Valid 管的是整段文本:Decoder 只读第一个值,后面再跟一段就看不见了。
	if !json.Valid([]byte(payload)) {
		return opaque
	}
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	var fields map[string]any
	if err := dec.Decode(&fields); err != nil {
		return opaque
	}
	if !dropAPIKeys(fields) {
		return payload
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return ""
	}
	return string(out)
}

// dropAPIKeys 就地删掉每一层的 api_key,报告删没删到。
func dropAPIKeys(node any) bool {
	dropped := false
	switch t := node.(type) {
	case map[string]any:
		for name, value := range t {
			if apiKeyName.Replace(strings.ToLower(name)) == "apikey" {
				delete(t, name)
				dropped = true
				continue
			}
			dropped = dropAPIKeys(value) || dropped
		}
	case []any:
		for _, value := range t {
			dropped = dropAPIKeys(value) || dropped
		}
	}
	return dropped
}

var apiKeyName = strings.NewReplacer("_", "", "-", "", " ", "")

// withCurrentProviderKey 给一份要落地的供应商载荷换上 providerKey 现在的 key(钥匙串里
// 的;那个供应商已不在时为空)。别的 kind 不动。
func withCurrentProviderKey(ctx context.Context, in *inbound, providerKey string) error {
	if !carriesKey(in.Kind) {
		return nil
	}
	fields := map[string]json.RawMessage{}
	if len(in.Payload) > 0 {
		if err := json.Unmarshal(in.Payload, &fields); err != nil {
			return err
		}
	}
	current, err := llm_provider_repo.LLMProvider().FindByKey(ctx, providerKey)
	if err != nil {
		return err
	}
	key := ""
	if current != nil {
		key = current.APIKey
	}
	raw, err := json.Marshal(key)
	if err != nil {
		return err
	}
	fields[llmProviderAPIKeyField] = raw
	payload, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	in.Payload = payload
	return nil
}
