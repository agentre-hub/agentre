package sync_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 供应商的 API Key 在桌面端只存钥匙串(迁移 202611280104 起 SQLite 列恒为空)。「没能
// 同步的改动」落在 SQLite、并原样交给界面展示,所以 kind=llm_provider 的那一版记下时
// 去掉 api_key;恢复 / 按它新建时补上这个供应商现在的 key,而不是把钥匙串里的清掉。

const llmProviderAPIKeyField = "api_key"

// withoutProviderKey 去掉供应商载荷里的 api_key;别的 kind 原样返回。解不开的供应商载荷
// 整份丢掉 —— 它可能仍带着 key,留着它比丢掉一份展示用的正文更糟。
func withoutProviderKey(kind, payload string) string {
	if kind != syncwire.KindLLMProvider || payload == "" {
		return payload
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &fields); err != nil {
		return ""
	}
	if _, ok := fields[llmProviderAPIKeyField]; !ok {
		return payload
	}
	delete(fields, llmProviderAPIKeyField)
	out, err := json.Marshal(fields)
	if err != nil {
		return ""
	}
	return string(out)
}

// withCurrentProviderKey 给一份要落地的供应商载荷换上 providerKey 现在的 key(钥匙串里
// 的;那个供应商已不在时为空)。别的 kind 不动。
func withCurrentProviderKey(ctx context.Context, in *inbound, providerKey string) error {
	if in.Kind != syncwire.KindLLMProvider {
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
