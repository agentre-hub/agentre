package engine_profile_svc

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// 引擎配置保存前的校验（供应商 / 固定模型 / 模型分级 / 类型专属地址）与运行时用的是同一组
// 校验器（resolveProviderForSave、validateRouteProviders、normalizeTypeSettings）。

// expectProfileCreated 放行一次通过校验后的落库，并把写下的行交给 inspect。
func (m engineProfileMocks) expectProfileCreated(id int64, inspect func(p *engine_profile_entity.EngineProfile)) {
	m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(activeProfile(1, "codex", true), nil)
	m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
		if inspect != nil {
			inspect(p)
		}
		p.ID = id
		return nil
	})
}

func fixedModel(key, modelID string, enabled int) *llm_provider_model_entity.LLMProviderModel {
	return &llm_provider_model_entity.LLMProviderModel{ModelKey: key, ModelID: modelID, Enabled: enabled, Status: consts.ACTIVE}
}

func TestEngineProfileSvc_CreateValidatesModelSource(t *testing.T) {
	convey.Convey("新建引擎配置时校验模型来源", t, func() {
		ctx, m, svc := setupEngineProfileTest(t)

		convey.Convey("builtin 绑定启用的供应商 → 创建，展示供应商名与默认模型", func() {
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil).AnyTimes()
			m.providers.EXPECT().FindModelByKey(gomock.Any(), "model-key-key-1").Return(activeDefaultModel("key-1"), nil).AnyTimes()
			m.expectProfileCreated(42, nil)

			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: "builtin", Name: "默认助手", LLMProviderKey: "key-1"})
			require.NoError(t, err)
			assert.Equal(t, int64(42), resp.Item.ID)
			assert.Equal(t, "Production", resp.Item.LLMProviderName)
			assert.Equal(t, "claude-sonnet-4-6", resp.Item.LLMProviderModel)
			assert.True(t, resp.Item.LLMProviderActive)
		})

		convey.Convey("供应商已停用 → 拒绝", func() {
			p := activeProvider("key-1")
			p.Status = consts.DELETE
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(p, nil)
			_, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: "builtin", Name: "x", LLMProviderKey: "key-1"})
			requireSvcCode(t, err, code.EngineProfileLLMProviderInactive)
		})

		convey.Convey("codex 绑定 anthropic 供应商 → 类型不匹配", func() {
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)
			_, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: string(engine_profile_entity.TypeCodex), Name: "codex", LLMProviderKey: "key-1"})
			requireSvcCode(t, err, code.EngineProfileProviderTypeMismatch)
		})

		convey.Convey("claudecode 不绑供应商（CLI 自身登录）→ 创建，default_model 落库", func() {
			m.expectProfileCreated(46, func(p *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "", p.LLMProviderKey)
				assert.Equal(t, "claude-fable-5", p.DefaultModel)
			})
			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type: string(engine_profile_entity.TypeClaudeCode), Name: "cc", DefaultModel: "claude-fable-5",
			})
			require.NoError(t, err)
			assert.Equal(t, "", resp.Item.LLMProviderName)
			assert.False(t, resp.Item.LLMProviderActive)
		})

		convey.Convey("acp 的启动字段按 TrimSpace 落库", func() {
			m.expectProfileCreated(48, func(p *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "gemini", p.ACPCommand)
				assert.Equal(t, []string{"--acp"}, p.ACPArgs)
			})
			_, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type: string(engine_profile_entity.TypeACP), Name: "acp-1", ACPCommand: " gemini ", ACPArgs: []string{"--acp"},
			})
			require.NoError(t, err)
		})

		convey.Convey("pi-agent 绑定三类供应商都可创建", func() {
			for _, typ := range []llm_provider_entity.ProviderType{
				llm_provider_entity.TypeAnthropic, llm_provider_entity.TypeOpenAIChat, llm_provider_entity.TypeOpenAIResponse,
			} {
				m.providers.EXPECT().FindByKey(gomock.Any(), "key-4").Return(activeProviderWithType("key-4", typ), nil).Times(2)
				m.providers.EXPECT().FindModelByKey(gomock.Any(), "model-key-key-4").Return(activeDefaultModel("key-4"), nil).Times(2)
				m.expectProfileCreated(48, nil)
				_, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: string(engine_profile_entity.TypePiAgent), Name: "pi", LLMProviderKey: "key-4"})
				require.NoError(t, err, typ)
			}
		})

		convey.Convey("pi-agent 绑定的供应商没有默认模型 → EngineProfileProviderModelRequired", func() {
			p := activeProviderWithType("key-4", llm_provider_entity.TypeOpenAIResponse)
			p.DefaultModelKey = ""
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-4").Return(p, nil)
			_, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: string(engine_profile_entity.TypePiAgent), Name: "pi", LLMProviderKey: "key-4"})
			requireSvcCode(t, err, code.EngineProfileProviderModelRequired)
		})

		convey.Convey("pi-agent 绑定的供应商默认模型已停用 → EngineProfileProviderModelRequired", func() {
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-4").Return(activeProviderWithType("key-4", llm_provider_entity.TypeOpenAIResponse), nil)
			m.providers.EXPECT().FindModelByKey(gomock.Any(), "model-key-key-4").
				Return(defaultModelWithState("key-4", "claude-sonnet-4-6", llm_provider_model_entity.EnabledOff), nil)
			_, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: string(engine_profile_entity.TypePiAgent), Name: "pi", LLMProviderKey: "key-4"})
			requireSvcCode(t, err, code.EngineProfileProviderModelRequired)
		})

		convey.Convey("claudecode 绑定没有默认模型的供应商仍可创建，展示模型为空", func() {
			p := activeProvider("key-1")
			p.DefaultModelKey = ""
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(p, nil).AnyTimes()
			m.expectProfileCreated(49, nil)
			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: string(engine_profile_entity.TypeClaudeCode), Name: "cc", LLMProviderKey: "key-1"})
			require.NoError(t, err)
			assert.Equal(t, "", resp.Item.LLMProviderModel)
		})

		convey.Convey("固定模型 → 创建，展示解析到指定模型而不是默认模型", func() {
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil).AnyTimes()
			opus := fixedModel("mk-fixed-1", "claude-opus-4-8", llm_provider_model_entity.EnabledOn)
			opus.Name = "Opus 4.8"
			m.providers.EXPECT().FindModelByKey(gomock.Any(), "mk-fixed-1").Return(opus, nil).AnyTimes()
			m.expectProfileCreated(51, func(p *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "mk-fixed-1", p.LLMModelKey)
			})
			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type: string(engine_profile_entity.TypeClaudeCode), Name: "cc-fixed", LLMProviderKey: "key-1", LLMModelKey: "mk-fixed-1",
			})
			require.NoError(t, err)
			assert.Equal(t, "Opus 4.8", resp.Item.LLMProviderModel)
		})

		convey.Convey("固定模型不存在 / 不属于该供应商 / 已停用 → 各自的错误码", func() {
			foreign := fixedModel("mk-foreign", "m", llm_provider_model_entity.EnabledOn)
			foreign.ProviderID = 9999
			for _, c := range []struct {
				key   string
				model *llm_provider_model_entity.LLMProviderModel
				want  int
			}{
				{"mk-gone", nil, code.LLMProviderModelNotFound},
				{"mk-foreign", foreign, code.LLMProviderModelNotOwned},
				{"mk-off", fixedModel("mk-off", "m", llm_provider_model_entity.EnabledOff), code.LLMProviderModelDisabled},
			} {
				m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)
				m.providers.EXPECT().FindModelByKey(gomock.Any(), c.key).Return(c.model, nil)
				_, err := svc.Create(ctx, &CreateEngineProfileRequest{
					Type: string(engine_profile_entity.TypeClaudeCode), Name: "cc", LLMProviderKey: "key-1", LLMModelKey: c.key,
				})
				requireSvcCode(t, err, c.want)
			}
		})

		convey.Convey("pi-agent 钉了固定模型时不要求供应商有默认模型", func() {
			p := activeProviderWithType("key-4", llm_provider_entity.TypeOpenAIResponse)
			p.DefaultModelKey = ""
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-4").Return(p, nil).AnyTimes()
			m.providers.EXPECT().FindModelByKey(gomock.Any(), "mk-fixed-pi").
				Return(fixedModel("mk-fixed-pi", "gpt-fixed", llm_provider_model_entity.EnabledOn), nil).AnyTimes()
			m.expectProfileCreated(52, nil)
			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type: string(engine_profile_entity.TypePiAgent), Name: "pi-fixed", LLMProviderKey: "key-4", LLMModelKey: "mk-fixed-pi",
			})
			require.NoError(t, err)
			assert.Equal(t, "gpt-fixed", resp.Item.LLMProviderModel)
		})

		convey.Convey("类型化的模型分级（含固定模型）→ 创建，DTO 带回类型化的目标", func() {
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil).AnyTimes()
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-2").Return(activeProvider("key-2"), nil).AnyTimes()
			m.providers.EXPECT().FindModelByKey(gomock.Any(), "model-key-key-1").Return(activeDefaultModel("key-1"), nil).AnyTimes()
			m.providers.EXPECT().FindModelByKey(gomock.Any(), "mk-sonnet").
				Return(fixedModel("mk-sonnet", "claude-sonnet-fixed", llm_provider_model_entity.EnabledOn), nil)
			m.expectProfileCreated(53, func(p *engine_profile_entity.EngineProfile) {
				assert.Contains(t, p.ModelRoutes, `"modelKey":"mk-sonnet"`)
			})
			resp, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type: string(engine_profile_entity.TypeClaudeCode), Name: "cc-routes", LLMProviderKey: "key-1",
				ModelRoutes: map[string]RouteTarget{
					"OPUS":   {ProviderKey: "key-1"},
					"SONNET": {ProviderKey: "key-2", ModelKey: "mk-sonnet"},
				},
			})
			require.NoError(t, err)
			assert.Equal(t, "key-1", resp.Item.ModelRoutes["OPUS"].ProviderKey)
			assert.Empty(t, resp.Item.ModelRoutes["OPUS"].ModelKey)
			assert.Equal(t, "mk-sonnet", resp.Item.ModelRoutes["SONNET"].ModelKey)
		})

		convey.Convey("模型分级引用的固定模型不存在 → 拒绝", func() {
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil).AnyTimes()
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-2").Return(activeProvider("key-2"), nil).AnyTimes()
			m.providers.EXPECT().FindModelByKey(gomock.Any(), "mk-gone").Return(nil, nil)
			_, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type: string(engine_profile_entity.TypeClaudeCode), Name: "cc-badroute", LLMProviderKey: "key-1",
				ModelRoutes: map[string]RouteTarget{"HAIKU": {ProviderKey: "key-2", ModelKey: "mk-gone"}},
			})
			requireSvcCode(t, err, code.LLMProviderModelNotFound)
		})
	})
}

// agrctl 没有前端那层 openClawDraftIssue 预检，缺 --config 时直接落到服务层；错误要说清是
// 哪个字段，而不是塌成「参数错误」。服务层也答 GUI：agrctl 的 --config 字段名由 ctl 边界
// （ctl_svc engineWriter）凭 OpenClawGatewayURLError 这个类型补上，不进这里的文本。
func TestEngineProfileSvc_OpenClawGatewayURLRejectionKeepsTheReason(t *testing.T) {
	convey.Convey("OpenClaw 网关地址被拒时报出具体原因", t, func() {
		ctx, m, svc := setupEngineProfileTest(t)

		convey.Convey("新建时缺少地址", func() {
			_, err := svc.Create(ctx, &CreateEngineProfileRequest{Type: string(engine_profile_entity.TypeOpenClaw), Name: "claw-local"})
			require.Error(t, err)
			assert.ErrorIs(t, err, engine_profile_entity.ErrOpenClawGatewayURLRequired)
			var urlErr *OpenClawGatewayURLError
			assert.ErrorAs(t, err, &urlErr)
			assert.NotContains(t, err.Error(), "--config")
			assert.NotContains(t, err.Error(), "参数错误")
		})

		convey.Convey("新建时 scheme 不对", func() {
			_, err := svc.Create(ctx, &CreateEngineProfileRequest{
				Type: string(engine_profile_entity.TypeOpenClaw), Name: "claw-local", OpenClawGatewayURL: "http://127.0.0.1:18789",
			})
			require.Error(t, err)
			assert.ErrorIs(t, err, engine_profile_entity.ErrOpenClawGatewayURLScheme)
			assert.Contains(t, err.Error(), "must use ws or wss")
		})

		convey.Convey("更新时把地址清空", func() {
			existing := activeProfile(7, string(engine_profile_entity.TypeOpenClaw), false)
			existing.OpenClawGatewayURL = "ws://127.0.0.1:18789"
			existing.OpenClawSessionMode = engine_profile_entity.OpenClawSessionPerAgentRESession
			m.profiles.EXPECT().Find(gomock.Any(), int64(7)).Return(existing, nil)
			_, err := svc.Update(ctx, &UpdateEngineProfileRequest{ID: 7, Name: "claw"})
			require.Error(t, err)
			assert.ErrorIs(t, err, engine_profile_entity.ErrOpenClawGatewayURLRequired)
			var urlErr *OpenClawGatewayURLError
			assert.ErrorAs(t, err, &urlErr)
		})
	})
}

func TestEngineProfileSvc_UpdateValidatesModelSource(t *testing.T) {
	convey.Convey("更新引擎配置时校验模型来源", t, func() {
		ctx, m, svc := setupEngineProfileTest(t)

		convey.Convey("codex 换成 anthropic 供应商 → 类型不匹配，不落库", func() {
			m.profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(activeProfile(5, string(engine_profile_entity.TypeCodex), false), nil)
			m.providers.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)
			_, err := svc.Update(ctx, &UpdateEngineProfileRequest{ID: 5, Name: "codex", LLMProviderKey: "key-1"})
			requireSvcCode(t, err, code.EngineProfileProviderTypeMismatch)
		})

		convey.Convey("claudecode 清除供应商关联", func() {
			existing := activeProfile(5, string(engine_profile_entity.TypeClaudeCode), false)
			existing.LLMProviderKey = "key-2"
			m.profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(existing, nil)
			m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
				assert.Equal(t, "", p.LLMProviderKey)
				return nil
			})
			resp, err := svc.Update(ctx, &UpdateEngineProfileRequest{ID: 5, Name: "cc"})
			require.NoError(t, err)
			assert.False(t, resp.Item.LLMProviderActive)
		})

		convey.Convey("acp 更新启动字段，空参数如实清空", func() {
			existing := activeProfile(6, string(engine_profile_entity.TypeACP), false)
			existing.ACPCommand, existing.ACPArgs = "gemini", []string{"--acp"}
			m.profiles.EXPECT().Find(gomock.Any(), int64(6)).Return(existing, nil)
			m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
				assert.Equal(t, "npx", p.ACPCommand)
				assert.Empty(t, p.ACPArgs)
				return nil
			})
			_, err := svc.Update(ctx, &UpdateEngineProfileRequest{ID: 6, Name: "acp-1", ACPCommand: "npx"})
			require.NoError(t, err)
		})
	})
}
