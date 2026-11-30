package sync_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 供应商的 API Key 在桌面端只存钥匙串:「没能同步的改动」落在 SQLite 里、还会原样展示
// 给界面,所以记下的那一版不带 api_key —— 无论它来自 server 的冲突应答、被拒的上行,
// 还是 30 天后丢弃的入站行。

func llmProviderHarness(t *testing.T) (*harness, *fakeAdapter) {
	t.Helper()
	h := newHarness(t, true)
	providers := newFakeAdapter(syncwire.KindLLMProvider)
	providers.rows["prov-1"] = "Mine"
	providers.loadFn = func(syncID string) (*outbound, error) {
		return &outbound{SyncID: syncID, UpdatedAt: 1, Payload: []byte(`{"name":"Mine","api_key":"sk-mine-secret","reach":{"mode":"any"}}`)}, nil
	}
	h.svc.adapters[syncwire.KindLLMProvider] = providers
	return h, providers
}

func TestLostChange_GivenOverwrittenProvider_ThenTheRecordedPayloadCarriesNoAPIKey(t *testing.T) {
	h, _ := llmProviderHarness(t)
	h.transport.results = func(items []syncwire.PushItem) ([]syncwire.PushResult, error) {
		return []syncwire.PushResult{{
			SyncID: items[0].SyncID, Kind: items[0].Kind, Version: 12,
			Status: syncwire.PushStatusConflict, OverwrittenVersion: 11,
			OverwrittenPayload: json.RawMessage(`{"name":"Theirs","api_key":"sk-theirs-secret"}`),
		}}, nil
	}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: syncwire.KindLLMProvider, Op: OpUpdate, Meta: syncmeta_entity.SyncMeta{SyncID: "prov-1", SyncVersion: 8},
	})

	require.Len(t, h.lost.rows, 1)
	assert.NotContains(t, h.lost.rows[0].PayloadJSON, "sk-theirs-secret")
	assert.NotContains(t, h.lost.rows[0].PayloadJSON, "api_key")
	assert.Contains(t, h.lost.rows[0].PayloadJSON, "Theirs", "其余内容照旧留着,供查看与恢复")
}

func TestLostChange_GivenRejectedProviderPush_ThenTheRecordedPayloadCarriesNoAPIKey(t *testing.T) {
	h, _ := llmProviderHarness(t)
	h.transport.results = func(items []syncwire.PushItem) ([]syncwire.PushResult, error) {
		return []syncwire.PushResult{{
			SyncID: items[0].SyncID, Kind: items[0].Kind, Status: syncwire.PushStatusRejected, Reason: "guard",
		}}, nil
	}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: syncwire.KindLLMProvider, Op: OpUpdate, Meta: syncmeta_entity.SyncMeta{SyncID: "prov-1"},
	})

	require.Len(t, h.lost.rows, 1)
	assert.NotContains(t, h.lost.rows[0].PayloadJSON, "sk-mine-secret")
	assert.Contains(t, h.lost.rows[0].PayloadJSON, "Mine")
}

// 留存的那一版不带 key:恢复它时用这个供应商现在的 key,而不是把钥匙串里的 key 清掉。
func TestRestoreLostChange_GivenProviderRecordWithoutKey_ThenItKeepsTheCurrentKey(t *testing.T) {
	h, providers := llmProviderHarness(t)
	repo := mock_llm_provider_repo.NewMockLLMProviderRepo(gomock.NewController(t))
	prev := llm_provider_repo.LLMProvider()
	llm_provider_repo.RegisterLLMProvider(repo)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })
	repo.EXPECT().FindByKey(gomock.Any(), "prov-1").
		Return(&llm_provider_entity.LLMProvider{ProviderKey: "prov-1", APIKey: "sk-current"}, nil).AnyTimes()
	var appliedPayload string
	providers.applyFn = func(in *inbound) error {
		appliedPayload = string(in.Payload)
		return nil
	}
	h.lost.rows = []*syncqueue_entity.LostChange{{
		ID: 1, SyncAccountID: 7, EntityType: syncwire.KindLLMProvider, EntitySyncID: "prov-1",
		Reason: syncqueue_entity.ReasonOverwritten, PayloadJSON: `{"name":"Theirs","reach":{"mode":"any"}}`,
	}}

	outcome, err := h.svc.RestoreLostChange(context.Background(), 1)
	require.NoError(t, err)
	assert.True(t, outcome.Restored)
	var p syncwire.LLMProviderPayload
	require.NoError(t, json.Unmarshal([]byte(appliedPayload), &p))
	assert.Equal(t, "Theirs", p.Name)
	assert.Equal(t, "sk-current", p.APIKey)
}

// 本次改动之前记下的行可能还带着明文 key:列表交给界面时也不带出去。
func TestListLostChanges_GivenLegacyProviderRecordWithKey_ThenTheViewCarriesNoAPIKey(t *testing.T) {
	h, _ := llmProviderHarness(t)
	h.lost.rows = []*syncqueue_entity.LostChange{{
		ID: 1, SyncAccountID: 7, EntityType: syncwire.KindLLMProvider, EntitySyncID: "prov-1",
		Reason: syncqueue_entity.ReasonOverwritten, PayloadJSON: `{"name":"Theirs","api_key":"sk-legacy"}`,
	}}

	views, err := h.svc.ListLostChanges(context.Background())
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.NotContains(t, views[0].PayloadJSON, "sk-legacy")
	assert.Contains(t, views[0].PayloadJSON, "Theirs")
}
