package llm_provider_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 规格决策 14:供应商「谁能连到」——派发和供应商测试都遵守它。这台桌面端不在「只有这些
// 设备」里时,测试不从这里发出,直接报「<供应商> 连不到这台设备」;在范围内照常测。
func TestTestConnection_RespectsProviderReach(t *testing.T) {
	saved := func(t *testing.T, devices ...devicefp.Carrier) *llm_provider_entity.LLMProvider {
		p := &llm_provider_entity.LLMProvider{
			ID: 1, Name: "本地 Ollama", Type: "anthropic", APIKey: "k", DefaultModelKey: "mk1", Status: 1,
		}
		require.NoError(t, p.SetReach(context.Background(), llm_provider_entity.ReachDevices, devices))
		return p
	}

	t.Run("this desktop is outside the reach: no request leaves, the reason names the provider", func(t *testing.T) {
		ctx, mockRepo, doer, svc := setupSvcTest(t)
		svc.self = func() (devicefp.Carrier, error) { return "sha256:self", nil }
		mockRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(saved(t, "sha256:box"), nil)
		mockRepo.EXPECT().FindModelByKey(gomock.Any(), "mk1").Return(&llm_provider_model_entity.LLMProviderModel{
			ProviderID: 1, ModelKey: "mk1", ModelID: "m", Enabled: llm_provider_model_entity.EnabledOn, Status: 1,
		}, nil).AnyTimes()

		resp, err := svc.TestConnection(ctx, &TestConnectionRequest{ID: 1})
		require.NoError(t, err)
		assert.False(t, resp.OK)
		assert.Contains(t, resp.Message, "本地 Ollama")
		assert.Nil(t, doer.last, "the test must not reach out from a device the provider does not reach")
	})

	t.Run("this desktop is inside the reach: the test runs", func(t *testing.T) {
		ctx, mockRepo, doer, svc := setupSvcTest(t)
		svc.self = func() (devicefp.Carrier, error) { return "sha256:self", nil }
		mockRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(saved(t, "sha256:self"), nil)
		mockRepo.EXPECT().FindModelByKey(gomock.Any(), "mk1").Return(&llm_provider_model_entity.LLMProviderModel{
			ProviderID: 1, ModelKey: "mk1", ModelID: "m", Enabled: llm_provider_model_entity.EnabledOn, Status: 1,
		}, nil)
		doer.respond(200, `{"content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn"}`)

		resp, err := svc.TestConnection(ctx, &TestConnectionRequest{ID: 1})
		require.NoError(t, err)
		assert.True(t, resp.OK)
		assert.NotNil(t, doer.last)
	})
}

// 测试连接可以用停用的供应商；「谁能连到」坏了（空的或不认识的模式）或一台设备都没列时
// 照样不从这里发请求。
func TestTestConnection_ProviderAvailability(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*llm_provider_entity.LLMProvider)
		wantOK bool
	}{
		{"disabled", func(p *llm_provider_entity.LLMProvider) { p.Enabled = llm_provider_entity.EnabledOff }, true},
		{"empty reach mode", func(p *llm_provider_entity.LLMProvider) { p.ReachMode = "" }, false},
		{"unknown reach mode", func(p *llm_provider_entity.LLMProvider) { p.ReachMode = "nearby" }, false},
		{"lists no device", func(p *llm_provider_entity.LLMProvider) { p.ReachMode = llm_provider_entity.ReachDevices }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, mockRepo, doer, svc := setupSvcTest(t)
			svc.self = func() (devicefp.Carrier, error) { return "sha256:self", nil }
			p := &llm_provider_entity.LLMProvider{
				ID: 1, Name: "Relay", Type: "anthropic", APIKey: "k", DefaultModelKey: "mk1", Status: 1,
				Enabled: llm_provider_entity.EnabledOn, ReachMode: llm_provider_entity.ReachAny, ReachDevicesJSON: "[]",
			}
			tc.mutate(p)
			mockRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(p, nil)
			mockRepo.EXPECT().FindModelByKey(gomock.Any(), "mk1").Return(&llm_provider_model_entity.LLMProviderModel{
				ProviderID: 1, ModelKey: "mk1", ModelID: "m", Enabled: llm_provider_model_entity.EnabledOn, Status: 1,
			}, nil)
			doer.respond(200, `{"content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn"}`)

			resp, err := svc.TestConnection(ctx, &TestConnectionRequest{ID: 1})
			require.NoError(t, err)
			assert.Equal(t, tc.wantOK, resp.OK)
			if tc.wantOK {
				assert.NotNil(t, doer.last)
				return
			}
			assert.Contains(t, resp.Message, "Relay")
			assert.Nil(t, doer.last)
		})
	}
}

// 还没保存的草稿没有「谁能连到」，与新建的供应商一样任何设备都能测。
func TestTestConnection_DraftIsNotLimitedByReach(t *testing.T) {
	ctx, _, doer, svc := setupSvcTest(t)
	svc.self = func() (devicefp.Carrier, error) { return "sha256:self", nil }
	doer.respond(200, `{"content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn"}`)

	resp, err := svc.TestConnection(ctx, &TestConnectionRequest{UseDraft: true, Type: "anthropic", APIKey: "k", ModelID: "m"})
	require.NoError(t, err)
	assert.True(t, resp.OK)
	assert.NotNil(t, doer.last)
}
