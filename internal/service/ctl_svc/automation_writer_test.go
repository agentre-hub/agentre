package ctl_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/llm_provider_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// automationRes 是写网关输入的自动化文档（与 get 同形）。
func automationRes(a *agentrewire.CtlAutomation) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: a}}
}

func automationSaveDoc() *agentrewire.CtlAutomation {
	return &agentrewire.CtlAutomation{
		Id: 5, Name: "每日审查", Enabled: true,
		ExecutionDevice: "sha256:ab",
		ScheduleEnabled: true, Cron: "0 9 * * 1-5", Timezone: "Asia/Shanghai",
		SourceEnabled: true, Interpreter: "bash", InterpreterPath: "/opt/homebrew/bin/bash",
		Script: "echo hi\necho there",
		Env: []*agentrewire.CtlAutomationEnv{
			{Key: "BRANCH", Value: "main"},
			{Key: "TOKEN", Value: "plain-this-time", Secret: true},
		},
		ProjectId: 1, AgentId: 12, EngineId: 31, Device: "sha256:cd",
		ProviderId: 1, ModelId: 21, PermissionMode: "plan", Prompt: "审一遍",
	}
}

// 服务层的两个 id → key 查询：提供方 1 = pk-anthropic，模型 21 = mk-opus。
func expectRefKeys(m *mockPorts) {
	m.providers.EXPECT().List(gomock.Any(), gomock.Any()).
		Return(&llm_provider_svc.ListProvidersResponse{Items: []*llm_provider_svc.ProviderItem{
			{ID: 1, ProviderKey: "pk-anthropic"},
		}}, nil).AnyTimes()
	m.providers.EXPECT().ListModels(gomock.Any(), gomock.Any()).
		Return(&llm_provider_svc.ListModelsResponse{Items: []*llm_provider_svc.ModelItem{
			{ID: 21, ProviderKey: "pk-anthropic", ModelKey: "mk-opus", ModelID: "claude-opus-5"},
		}}, nil).AnyTimes()
}

func TestAutomationWriter(t *testing.T) {
	t.Run("create：文档整份翻译成保存请求，Webhook 恒为关", func(t *testing.T) {
		m := newMockPorts(t)
		expectRefKeys(m)
		var got *automation_svc.SaveAutomationRequest
		m.automations.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
				got = req
				return &automation_svc.AutomationItem{ID: 5}, nil
			})
		doc := automationSaveDoc()
		doc.WebhookEnabled = true // 请求里就算带了也写不进去：不在可写字段里
		id, err := automationWriter{m.ports}.Create(ctx, Write{Next: automationRes(doc)})
		require.NoError(t, err)
		assert.Equal(t, int64(5), id)
		require.NotNil(t, got)
		assert.Equal(t, "每日审查", got.Name)
		assert.True(t, got.Enabled)
		assert.Equal(t, "sha256:ab", string(got.ExecutionDeviceFingerprint))
		assert.Equal(t, automation_svc.AutomationSchedule{Enabled: true, Cron: "0 9 * * 1-5", Timezone: "Asia/Shanghai"}, got.Schedule)
		assert.False(t, got.WebhookEnabled, "Webhook 只在界面打开")
		assert.Equal(t, automation_svc.AutomationSource{
			Enabled: true, Interpreter: "bash", InterpreterPath: "/opt/homebrew/bin/bash",
			Script: "echo hi\necho there",
			Env: []automation_svc.EnvVar{
				{Key: "BRANCH", Value: "main"},
				{Key: "TOKEN", Value: "plain-this-time", Secret: true},
			},
		}, got.Source)
		assert.Equal(t, automation_svc.AutomationAction{
			ProjectID: 1, AgentID: 12, EngineProfileID: 31, DeviceFingerprint: "sha256:cd",
			LLMProviderKey: "pk-anthropic", LLMModelKey: "mk-opus",
			PermissionMode: "plan", Prompt: "审一遍",
		}, got.Action)
	})

	t.Run("update 只改提示词：provider / model 沿用服务里的 key，Webhook 开关原样带回", func(t *testing.T) {
		m := newMockPorts(t)
		m.automations.EXPECT().Get(gomock.Any(), int64(5)).Return(&automation_svc.AutomationItem{
			ID: 5, Name: "每日审查", WebhookEnabled: true,
			Action: automation_svc.AutomationAction{LLMProviderKey: "pk-kept", LLMModelKey: "mk-kept"},
		}, nil)
		var got *automation_svc.SaveAutomationRequest
		m.automations.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
				got = req
				return &automation_svc.AutomationItem{ID: 5}, nil
			})
		doc := automationSaveDoc()
		doc.Prompt = "审两遍"
		require.NoError(t, automationWriter{m.ports}.Update(ctx, Write{
			Cur: automationRes(doc), Next: automationRes(doc), Fields: fieldSet("prompt"),
		}))
		require.NotNil(t, got)
		assert.Equal(t, int64(5), got.ID)
		assert.Equal(t, "审两遍", got.Action.Prompt)
		assert.Equal(t, "pk-kept", got.Action.LLMProviderKey, "没写的引用不经过 id 往返")
		assert.Equal(t, "mk-kept", got.Action.LLMModelKey)
		assert.True(t, got.WebhookEnabled, "已经开着的 Webhook 不会因为改提示词被关掉")
	})

	t.Run("update 显式改模型：按 ctl 的数字 id 取回服务层的 key", func(t *testing.T) {
		m := newMockPorts(t)
		expectRefKeys(m)
		m.automations.EXPECT().Get(gomock.Any(), int64(5)).
			Return(&automation_svc.AutomationItem{ID: 5}, nil)
		var got *automation_svc.SaveAutomationRequest
		m.automations.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
				got = req
				return &automation_svc.AutomationItem{ID: 5}, nil
			})
		doc := automationSaveDoc()
		require.NoError(t, automationWriter{m.ports}.Update(ctx, Write{
			Cur: automationRes(doc), Next: automationRes(doc), Fields: fieldSet("modelId", "providerId"),
		}))
		require.NotNil(t, got)
		assert.Equal(t, "mk-opus", got.Action.LLMModelKey)
		assert.Equal(t, "pk-anthropic", got.Action.LLMProviderKey)
	})

	t.Run("服务层的拒绝原样上抛", func(t *testing.T) {
		m := newMockPorts(t)
		m.automations.EXPECT().Delete(gomock.Any(), int64(5)).Return(assert.AnError)
		err := automationWriter{m.ports}.Delete(ctx, Write{Cur: automationRes(&agentrewire.CtlAutomation{Id: 5})})
		assert.ErrorIs(t, err, assert.AnError)
	})
}
