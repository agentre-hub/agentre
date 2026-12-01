package chat_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// 钉住的会话开跑前，供应商可用性走共享规则（存在 / 启用 / 这台设备连得到），不可用时
// 用户看到的原因与派发、租约同一句，不是笼统的「不能对话」；这一轮不留下任何写入。
func TestSend_PinnedTurn_GivenProviderUnavailable_ThenSharedReasonAndNoWrites(t *testing.T) {
	cases := []struct {
		name       string
		provider   *llm_provider_entity.LLMProvider
		key        string
		wantReason string
	}{
		{
			name: "找不到供应商", provider: nil, key: "missing-key",
			wantReason: "找不到供应商 missing-key",
		},
		{
			name: "供应商已停用",
			provider: &llm_provider_entity.LLMProvider{ReachMode: llm_provider_entity.ReachAny,
				ProviderKey: "off-key", Name: "停用的供应商", Type: string(llm_provider_entity.TypeAnthropic),
				Enabled: llm_provider_entity.EnabledOff, Status: consts.ACTIVE,
			},
			key: "off-key", wantReason: "停用的供应商 已停用",
		},
		{
			name: "供应商连不到这台设备",
			provider: &llm_provider_entity.LLMProvider{
				ProviderKey: "far-key", Name: "远端供应商", Type: string(llm_provider_entity.TypeAnthropic),
				Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE,
				ReachMode: llm_provider_entity.ReachDevices, ReachDevicesJSON: `["sha256:another-box"]`,
			},
			key: "far-key", wantReason: "远端供应商 连不到这台设备",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := setupChatTest(t)
			m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
				ID: 100, AgentID: 7, EngineProfileID: 12, AgentStatus: "idle", Status: consts.ACTIVE,
			}, nil)
			m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
				ID: 7, EngineProfileID: 12, Status: consts.ACTIVE,
			}, nil)
			m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
				ID: 12, Type: string(engine_profile_entity.TypeBuiltin), LLMProviderKey: tc.key, Status: consts.ACTIVE,
			}, nil)
			m.provider.EXPECT().FindByKey(gomock.Any(), tc.key).Return(tc.provider, nil).AnyTimes()

			resp, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{SessionID: 100, Text: "hi"})
			require.Nil(t, resp)
			require.Error(t, err)
			var httpErr *httputils.Error
			require.True(t, errors.As(err, &httpErr))
			assert.Equal(t, code.ChatAgentNotChattable, httpErr.Code)
			assert.Contains(t, httpErr.Msg, tc.wantReason)
			assert.NoError(t, m.dbMock.ExpectationsWereMet(), "起不了一轮时不得留下任何写入")
		})
	}
}

// 模型分级路由用到的供应商也必须可用：主供应商通过、路由那家停用，这一轮同样起不来，
// 原因是共享规则对那家路由供应商的说法。
func TestSend_PinnedTurn_GivenModelRouteProviderUnavailable_ThenSharedReason(t *testing.T) {
	m := setupChatTest(t)
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
		ID: 100, AgentID: 7, EngineProfileID: 12, AgentStatus: "idle", Status: consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, EngineProfileID: 12, Status: consts.ACTIVE,
	}, nil)
	m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeBuiltin), LLMProviderKey: "main-key",
		ModelRoutes: `{"OPUS":{"providerKey":"route-key"}}`, Status: consts.ACTIVE,
	}, nil)
	m.provider.EXPECT().FindByKey(gomock.Any(), "main-key").Return(&llm_provider_entity.LLMProvider{
		ReachMode: llm_provider_entity.ReachAny, ProviderKey: "main-key", Name: "主供应商",
		Type: string(llm_provider_entity.TypeAnthropic), Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.provider.EXPECT().FindByKey(gomock.Any(), "route-key").Return(&llm_provider_entity.LLMProvider{
		ReachMode: llm_provider_entity.ReachAny, ProviderKey: "route-key", Name: "路由供应商",
		Type: string(llm_provider_entity.TypeAnthropic), Enabled: llm_provider_entity.EnabledOff, Status: consts.ACTIVE,
	}, nil).AnyTimes()

	resp, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{SessionID: 100, Text: "hi"})
	require.Nil(t, resp)
	require.Error(t, err)
	var httpErr *httputils.Error
	require.True(t, errors.As(err, &httpErr))
	assert.Contains(t, httpErr.Msg, "路由供应商 已停用")
	assert.NoError(t, m.dbMock.ExpectationsWereMet())
}

// 会话自己选的供应商就是这一轮的有效供应商：agent 绑定的那家没了，只要会话选的这家可用，
// 这一轮照跑，并用会话选的这家。
func TestSend_ExistingSession_GivenAgentBindingMissingAndSessionProviderUsable_ThenRunsWithSessionProvider(t *testing.T) {
	m := setupChatTest(t)
	runner := &recordingRunner{requests: make(chan agentruntime.RunRequest, 1)}
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeBuiltin, runner)
	t.Cleanup(restore)

	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
		ID: 100, AgentID: 7, EngineProfileID: 12, AgentStatus: "idle", ProviderKey: "session-key", Status: consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(newBuiltinAgent(7, 12), nil)
	m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeBuiltin), LLMProviderKey: "gone-key", Status: consts.ACTIVE,
	}, nil)
	m.provider.EXPECT().FindByKey(gomock.Any(), "gone-key").Return(nil, nil).AnyTimes()
	m.provider.EXPECT().FindByKey(gomock.Any(), "session-key").Return(newActiveProvider("session-key", string(llm_provider_entity.TypeAnthropic)), nil).AnyTimes()
	expectProviderResolvable(m, "session-key")
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()

	m.dbMock.ExpectBegin()
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(3, nil)
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
			if msg.Role == "user" {
				msg.ID = 1000
			} else {
				msg.ID = 1001
			}
			return nil
		}).Times(2)
	m.dbMock.ExpectCommit()
	m.message.EXPECT().List(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	m.message.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

	resp, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{SessionID: 100, Text: "hi"})
	require.NoError(t, err)
	chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)

	select {
	case req := <-runner.requests:
		require.NotNil(t, req.Provider)
		assert.Equal(t, "session-key", req.Provider.ProviderKey)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for runtime request")
	}
}

// fixed-model 的供应商连不到这台设备时严格阻止这一轮，不悄悄回退。
func TestSend_ExistingSession_GivenFixedModelProviderUnreachable_ThenStopsWithoutWrites(t *testing.T) {
	m := setupChatTest(t)
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
		ID: 100, AgentID: 7, EngineProfileID: 12, AgentStatus: "idle", ProviderKey: "far-key", ModelKey: "mk-fixed", Status: consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(newBuiltinAgent(7, 12), nil)
	m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeBuiltin), LLMProviderKey: "base-key", Status: consts.ACTIVE,
	}, nil)
	m.provider.EXPECT().FindByKey(gomock.Any(), "base-key").Return(newActiveProvider("base-key", string(llm_provider_entity.TypeAnthropic)), nil).AnyTimes()
	m.provider.EXPECT().FindByKey(gomock.Any(), "far-key").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "far-key", Name: "远端供应商", Type: string(llm_provider_entity.TypeAnthropic),
		Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE,
		ReachMode: llm_provider_entity.ReachDevices, ReachDevicesJSON: `["sha256:another-box"]`,
	}, nil).AnyTimes()

	resp, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{SessionID: 100, Text: "hi"})
	require.Nil(t, resp)
	require.Error(t, err)
	var httpErr *httputils.Error
	require.True(t, errors.As(err, &httpErr))
	assert.Contains(t, httpErr.Msg, "远端供应商 连不到这台设备")
	assert.NoError(t, m.dbMock.ExpectationsWereMet())
}

// 引擎自己没绑供应商时派发不看路由；新会话另选了供应商，请求就会经网关、用到这些路由，
// 所以路由的供应商也要在建会话之前检查。发消息与设置目标是同一条规则。
func TestNewSession_GivenItsProviderEnablesAnUnavailableRoute_ThenNoSessionIsCreated(t *testing.T) {
	for name, start := range map[string]func(*chatMocks) error{
		"send": func(m *chatMocks) error {
			_, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{AgentID: 7, Text: "hi", ProviderKey: "session-key"})
			return err
		},
		"goal": func(m *chatMocks) error {
			objective := "ship it"
			_, err := m.svc.StartGoal(m.ctx, &chat_svc.StartGoalRequest{AgentID: 7, Objective: &objective, ProviderKey: "session-key"})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := setupChatTest(t)
			m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(newBuiltinAgent(7, 12), nil).AnyTimes()
			m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
				ID: 12, Type: string(engine_profile_entity.TypeCodex),
				ModelRoutes: `{"OPUS":{"providerKey":"route-key"}}`, Status: consts.ACTIVE,
			}, nil).AnyTimes()
			m.provider.EXPECT().FindByKey(gomock.Any(), "session-key").
				Return(newActiveProvider("session-key", string(llm_provider_entity.TypeOpenAIResponse)), nil).AnyTimes()
			m.provider.EXPECT().FindByKey(gomock.Any(), "route-key").Return(nil, nil).AnyTimes()
			m.session.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)

			err := start(m)

			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, "找不到供应商 route-key", httpErr.Msg)
		})
	}
}
