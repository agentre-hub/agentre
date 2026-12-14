package department_svc

import (
	"errors"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/service/department_svc/mock_deps"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// TestLoad_ModelOverride 锁住组织索引行尾的型号（spec 2026-12-10「组织索引」）：LoadOrg 给每名
// 成员带上它在生效引擎配置上**适用**的模型覆盖与型号人读名；不适用（来源对不上、运行时不支持
// 覆盖）或没设时不带。供应商型号在这里批量解析一次，没有适用的供应商覆盖时不查供应商。
func TestLoad_ModelOverride(t *testing.T) {
	convey.Convey("LoadOrg 的模型覆盖", t, func() {
		ctx, deptMock, agentMock, svc := setupLoadSvc(t)
		ctrl := gomock.NewController(t)
		profiles := mock_deps.NewMockEngineProfilePort(ctrl)
		llm := mock_deps.NewMockLLMProviderPort(ctrl)
		svc.engineProfiles = profiles
		svc.llmProviders = llm

		bound := profile(1, "标准", "claudecode")
		bound.LLMProviderKey = "anthropic"
		cli := profile(2, "Codex 登录", "codex")
		gateway := profile(3, "网关", "openclaw")
		deptMock.EXPECT().List(gomock.Any()).Return(nil, nil)
		profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{bound, cli, gateway}, nil)

		member := func(id, engineProfileID int64, o syncwire.MemberOverride) *agent_entity.Agent {
			a := &agent_entity.Agent{
				ID: id, Name: "a", Status: 1, EngineProfileID: engineProfileID,
				PromptJSON: "[]", ToolsJSON: "[]",
			}
			a.SetMemberOverride(o)
			return a
		}
		providerOverride := func(providerKey, modelKey string) syncwire.MemberOverride {
			return syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceProvider, ProviderKey: providerKey, ModelKey: modelKey,
			}}
		}
		cliOverride := func(runtime, model string) syncwire.MemberOverride {
			return syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceCLI, Runtime: runtime, CLIModel: model,
			}}
		}
		byID := func(resp *LoadOrgResponse) map[int64]*AgentModelOverrideView {
			out := map[int64]*AgentModelOverrideView{}
			for _, a := range resp.Agents {
				out[a.ID] = a.ModelOverride
			}
			return out
		}

		convey.Convey("Given applicable provider overrides (a usable fixed model and the provider default) and fixed models that are deleted, disabled or moved to another provider When Load Then the usable ones carry their source and the model name resolved once, and the unavailable ones carry nothing", func() {
			agentMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
				member(10, 1, providerOverride("anthropic", "sonnet")),
				member(11, 1, providerOverride("anthropic", "")),
				member(12, 1, providerOverride("anthropic", "gone")),
				member(13, 1, providerOverride("anthropic", "off")),
				member(14, 1, providerOverride("anthropic", "moved")),
			}, nil)
			llm.EXPECT().ListByKeysAnyStatus(gomock.Any(), []string{"anthropic"}).Return(
				map[string]*llm_provider_entity.LLMProvider{
					"anthropic": {ID: 7, ProviderKey: "anthropic", Name: "Anthropic", DefaultModelKey: "opus"},
				}, nil).Times(1)
			on := llm_provider_model_entity.EnabledOn
			llm.EXPECT().BatchFindModelsByKey(gomock.Any(), gomock.InAnyOrder([]string{"sonnet", "opus", "gone", "off", "moved"})).Return(
				map[string]*llm_provider_model_entity.LLMProviderModel{
					"sonnet": {ProviderID: 7, ModelKey: "sonnet", ModelID: "claude-sonnet-4-5", Name: "Sonnet 4.5", Enabled: on},
					"opus":   {ProviderID: 7, ModelKey: "opus", ModelID: "claude-opus-4-5", Enabled: on},
					"off":    {ProviderID: 7, ModelKey: "off", ModelID: "claude-off", Enabled: llm_provider_model_entity.EnabledOff},
					"moved":  {ProviderID: 9, ModelKey: "moved", ModelID: "claude-moved", Enabled: on},
				}, nil).Times(1)

			resp, err := svc.Load(ctx, &LoadOrgRequest{})
			require.NoError(t, err)
			got := byID(resp)
			assert.Equal(t, &AgentModelOverrideView{Source: "provider", Label: "Sonnet 4.5"}, got[10])
			assert.Equal(t, &AgentModelOverrideView{Source: "provider", Label: "claude-opus-4-5"}, got[11])
			for _, id := range []int64{12, 13, 14} {
				assert.Nil(t, got[id], "agent %d: the target is unavailable, the turn follows the profile", id)
			}
		})

		convey.Convey("Given applicable CLI overrides, inapplicable ones and none When Load Then CLI overrides carry the CLI model value, the rest carry nothing and no provider is read", func() {
			agentMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
				member(20, 2, cliOverride("codex", "gpt-5.5-mini")),
				member(21, 2, cliOverride("codex", "")),
				member(22, 2, providerOverride("anthropic", "sonnet")), // 配置走 CLI 登录：来源对不上
				member(23, 1, cliOverride("codex", "gpt-5.5")),         // 配置绑供应商：来源对不上
				member(24, 3, providerOverride("anthropic", "")),       // openclaw 不支持覆盖
				member(25, 1, syncwire.MemberOverride{}),               // 没设
			}, nil)

			resp, err := svc.Load(ctx, &LoadOrgRequest{})
			require.NoError(t, err)
			got := byID(resp)
			assert.Equal(t, &AgentModelOverrideView{Source: "cli", Label: "gpt-5.5-mini"}, got[20])
			assert.Equal(t, &AgentModelOverrideView{Source: "cli", Label: ""}, got[21])
			for _, id := range []int64{22, 23, 24, 25} {
				assert.Nil(t, got[id], "agent %d", id)
			}
		})

		convey.Convey("Given the provider lookup fails When Load Then the error surfaces like the other reads", func() {
			agentMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
				member(10, 1, providerOverride("anthropic", "sonnet")),
			}, nil)
			llm.EXPECT().ListByKeysAnyStatus(gomock.Any(), gomock.Any()).Return(nil, errors.New("db down"))

			_, err := svc.Load(ctx, &LoadOrgRequest{})
			require.Error(t, err)
		})
	})
}
