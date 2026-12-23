package chat_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// 派到另一台机器的一轮仍只带两个 key(那台机器自己解析供应商),但上下文长度由桌面端定:
// 随请求带过去的数字与聊天头显示的是同一个。
func TestRemoteTurn_CarriesTheWindowTheDesktopResolved(t *testing.T) {
	was := llmcatalog.Default().Current()
	t.Cleanup(func() { llmcatalog.Default().Replace(was) })
	llmcatalog.Default().Replace(usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: "glm-5.4", ContextLength: 1_000_000}}})

	for name, tc := range map[string]struct {
		filled   int
		readErr  error
		want     int
		followed bool
	}{
		"用户填的":           {filled: 600_000, want: 600_000},
		"留空跟随桌面端的资料":     {want: 1_000_000, followed: true},
		"本机读不到供应商也照样派得出": {readErr: errors.New("db locked")},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, svc := setupEnginePinTest(t)
			registerSelfDeviceMocks(t)
			repo := mock_llm_provider_repo.NewMockLLMProviderRepo(gomock.NewController(t))
			prev := llm_provider_repo.LLMProvider()
			llm_provider_repo.RegisterLLMProvider(repo)
			t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })
			provider := &llm_provider_entity.LLMProvider{
				ID: 1, ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic), APIKey: "secret",
				Enabled: llm_provider_entity.EnabledOn, DefaultModelKey: "mk", Status: 1,
			}
			repo.EXPECT().FindByKey(gomock.Any(), "pk").Return(provider, tc.readErr).AnyTimes()
			repo.EXPECT().FindModelByKey(gomock.Any(), "mk").Return(&llm_provider_model_entity.LLMProviderModel{
				ProviderID: 1, ModelKey: "mk", ModelID: "glm-5.4", ContextWindow: tc.filled,
				Enabled: llm_provider_model_entity.EnabledOn, Status: 1,
			}, nil).AnyTimes()

			be := &engine_profile_entity.Backend{
				EngineProfile:     engine_profile_entity.EngineProfile{ID: 1, Type: string(engine_profile_entity.TypeClaudeCode), LLMProviderKey: "pk"},
				DeviceFingerprint: "sha256:other",
			}
			cfg, err := svc.effectiveLLMForNonRemoteTurn(context.Background(), &chat_entity.Session{ID: 1}, be, provider)
			require.NoError(t, err)
			assert.Equal(t, &agentruntime.EffectiveLLMConfig{
				Mode: agentruntime.EffectiveModeProviderDefault, ProviderKey: "pk",
				ContextWindow: tc.want, ContextWindowFollowsCatalog: tc.followed,
			}, cfg)
		})
	}
}
