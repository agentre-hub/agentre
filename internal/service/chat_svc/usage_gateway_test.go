package chat_svc_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// gatewayCallingRunner 在 Run 返回之前就经网关调一次模型 —— 首个请求可以来得这么早,观察口
// 必须在开跑之前挂好。
type gatewayCallingRunner struct {
	scriptedRunner
	t    *testing.T
	path string
}

func (r gatewayCallingRunner) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	call, err := http.NewRequest(http.MethodPost, req.GatewayURL+r.path, strings.NewReader(`{}`))
	require.NoError(r.t, err)
	call.Header.Set("x-goog-api-key", req.GatewayToken) // Gemini 路由认这个
	call.Header.Set("x-api-key", req.GatewayToken)      // Anthropic 路由认这个
	resp, err := http.DefaultClient.Do(call)
	require.NoError(r.t, err)
	assert.Equal(r.t, http.StatusOK, resp.StatusCode)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return r.scriptedRunner.Run(ctx, req)
}

// 绑了供应商的会话从网关记账;CLI 自己又报一遍同一次调用时不再记第二条。
func TestUsageLedger_GivenModelTrafficThroughTheGateway_ThenEachCallIsBookedOnceFromIt(t *testing.T) {
	for _, tc := range []struct {
		backend  engine_profile_entity.BackendType
		provider llm_provider_entity.ProviderType
		path     string
		input    int64
		cached   int64
	}{
		{engine_profile_entity.TypeAntigravity, llm_provider_entity.TypeGemini, "/v1beta/models/whatever:generateContent", 6, 4},
		{engine_profile_entity.TypeClaudeCode, llm_provider_entity.TypeAnthropic, "/v1/messages", 10, 0},
	} {
		t.Run(string(tc.backend), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"usage":{"input_tokens":10,"output_tokens":3},"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":4,"candidatesTokenCount":2,"thoughtsTokenCount":1}}`))
			}))
			t.Cleanup(upstream.Close)
			m := setupChatTest(t)
			booked := (&bookedUsage{}).expect(m)
			gw := httpgateway.New("127.0.0.1", 0, llm_provider_repo.LLMProvider())
			require.NoError(t, gw.Start(context.Background()))
			chat_svc.RegisterGateway(gw)
			t.Cleanup(func() { chat_svc.RegisterGateway(nil); _ = gw.Stop(context.Background()) })
			t.Cleanup(agentruntime.SwapRuntimeForTest(tc.backend, gatewayCallingRunner{
				t: t, path: tc.path, scriptedRunner: scriptedRunner{events: []agentruntime.Event{call("reported-by-cli", 3)}},
			}))

			m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
				ID: 100, ConversationID: "conv-100", AgentID: 7, AgentStatus: "idle", Status: consts.ACTIVE, ProviderKey: "gem",
			}, nil).AnyTimes()
			// 记账那一刻会话已在项目 9 里(开跑之后被合并过去):按此刻的算。
			m.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(&chat_entity.Session{ID: 100, ProjectID: 9}, nil).AnyTimes()
			projects := mock_project_repo.NewMockProjectRepo(gomock.NewController(t))
			oldProjects := project_repo.Project()
			project_repo.RegisterProject(projects)
			t.Cleanup(func() { project_repo.RegisterProject(oldProjects) })
			projects.EXPECT().Find(gomock.Any(), int64(9)).Return(&project_entity.Project{ID: 9, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "kept"}}, nil).AnyTimes()
			m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
				ID: 7, Name: "Eng", EngineProfileID: 12, Status: consts.ACTIVE, PromptJSON: `[]`, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-sync"},
			}, nil).AnyTimes()
			m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
				ID: 12, Type: string(tc.backend), LLMProviderKey: "gem", Status: consts.ACTIVE,
			}, nil).AnyTimes()
			m.provider.EXPECT().FindByKey(gomock.Any(), "gem").Return(&llm_provider_entity.LLMProvider{
				ReachMode: llm_provider_entity.ReachAny, ProviderKey: "gem", Enabled: llm_provider_entity.EnabledOn, BaseURL: upstream.URL,
				DefaultModelKey: "mk-gem", ID: 21, Type: string(tc.provider), Status: consts.ACTIVE,
			}, nil).AnyTimes()
			expectProviderResolvable(m, "gem")
			m.session.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
			m.dbMock.ExpectBegin()
			m.dbMock.ExpectCommit()
			m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(1, nil).AnyTimes()
			nextID := int64(1000)
			m.message.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = nextID
				nextID++
				return nil
			}).AnyTimes()
			m.message.EXPECT().List(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
			m.message.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
			m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

			resp, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
			require.NoError(t, err)
			chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)
			require.NoError(t, gw.Stop(context.Background()))

			require.Len(t, booked.rows, 1)
			row := booked.rows[0]
			assert.NotEmpty(t, row.DedupeID)
			assert.Equal(t, usage_entity.Record{
				ConversationID: "conv-100", DedupeID: row.DedupeID, Createtime: row.Createtime,
				AgentSyncID: "agent-sync", ProjectSyncID: "kept", ProjectID: 9,
				BackendType: string(tc.backend), ProviderKey: "gem", Model: "model-gem",
				InputTokens: tc.input, OutputTokens: 3, CacheReadTokens: tc.cached,
			}, row)
		})
	}
}
