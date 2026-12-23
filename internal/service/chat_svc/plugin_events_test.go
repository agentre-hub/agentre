package chat_svc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
)

type stubCapRuntime struct {
	caps capability.Capabilities
}

func (s stubCapRuntime) Capabilities() capability.Capabilities { return s.caps }
func (s stubCapRuntime) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, nil
}
func (s stubCapRuntime) CloseSession(context.Context, int64) error { return nil }
func (s stubCapRuntime) Close() error                              { return nil }

type recordingPluginEventSink struct {
	mu            sync.Mutex
	shouldPublish bool
	events        []pluginevents.Event
}

func (r *recordingPluginEventSink) ShouldPublishSessionEvents(_ context.Context, _ *chat_entity.Session) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.shouldPublish
}

func (r *recordingPluginEventSink) Publish(_ context.Context, _ *chat_entity.Session, ev pluginevents.Event) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

func (r *recordingPluginEventSink) snapshot() []pluginevents.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]pluginevents.Event(nil), r.events...)
}

// Given Agent.UIEnabled 分别为 true 与 false，
// When chatSvc.buildRunRequest 组装本轮运行请求，
// Then RunRequest.UIEnabled 与 Agent 配置一致。
func TestBuildRunRequest_PropagatesAgentUIEnabled(t *testing.T) {
	ctx := context.Background()
	svc := &chatSvc{}
	sess := &chat_entity.Session{
		ID:                  77,
		AgentID:             11,
		ConversationID:      "conv-ui-77",
		Title:               "画界面测试",
		MemorySnapshotTaken: true,
	}
	be := &engine_profile_entity.Backend{
		Type: string(engine_profile_entity.TypeCodex),
	}
	userMsg := &chat_entity.Message{SessionID: 77, Role: "user", BlocksJSON: `[{"type":"text","data":{"text":"hi"}}]`}
	assistantMsg := &chat_entity.Message{SessionID: 77, Role: "assistant", BlocksJSON: `[]`}

	for _, enabled := range []bool{true, false} {
		member := &agent_entity.Agent{
			ID:        11,
			Name:      "Designer",
			Status:    consts.ACTIVE,
			UIEnabled: enabled,
		}
		req, err := svc.buildRunRequest(ctx, sess, member, be, nil, userMsg, assistantMsg, "", false, stubCapRuntime{})
		require.NoError(t, err)
		assert.Equal(t, enabled, req.UIEnabled)
	}
}

// Given 应用或插件发起的用户消息带有 TurnOrigin，
// When 落入消息 BlocksJSON 并分别投影到桌面历史（ChatMessage/ChatBlock）与对端持久帧（UserMessageEvent），
// Then 两端都能读出完整 TurnOrigin；无来源的普通用户消息保持零变化。
func TestTurnOrigin_PersistedProjectedToHistoryAndWire(t *testing.T) {
	sess := &chat_entity.Session{ID: 12, ConversationID: "conv-origin-12"}
	textBlocks := []cagoblocks.ContentBlock{&cagoblocks.TextBlock{Text: "帮我检查线上告警"}}

	plain, err := newUserMessage(sess, textBlocks, peerMessageSource{}, nil, nil)
	require.NoError(t, err)
	plainCM, err := toChatMessage(plain)
	require.NoError(t, err)
	require.Len(t, plainCM.Blocks, 1)
	assert.Nil(t, plainCM.Blocks[0].Origin)

	want := &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}
	msg, err := newUserMessage(sess, textBlocks, peerMessageSource{}, nil, want)
	require.NoError(t, err)

	// 1. 桌面历史投影（agentre-ui 的 messageTurnOrigin 读取 block.origin）
	cm, err := toChatMessage(msg)
	require.NoError(t, err)
	require.Len(t, cm.Blocks, 1)
	assert.Equal(t, want, cm.Blocks[0].Origin)

	// 2. wire 持久帧投影（transcript.EventForStoredBlock）
	var stored []cagoblocks.StoredBlock
	require.NoError(t, json.Unmarshal([]byte(msg.BlocksJSON), &stored))
	require.Len(t, stored, 1)
	ev, ok, err := transcript.EventForStoredBlock(&transcript_entity.Message{Role: "user"}, stored[0])
	require.NoError(t, err)
	require.True(t, ok)
	um, ok := ev.(agentruntime.UserMessageEvent)
	require.True(t, ok)
	assert.Equal(t, want, um.Origin)
}

// Given 本机会话运行中遇到工具权限审批、用户提问与插件工具审批，
// When 这些等待打开、解决与轮次收口时，
// Then 发布带 2 KiB 字符安全摘要截断的 session.waiting 事件，且 PendingStillOpen 同步翻转。
func TestPluginEvents_WaitingApprovalQuestionAndPendingStillOpen(t *testing.T) {
	ctrl := gomock.NewController(t)
	ctx := context.Background()

	prevSessRepo := chat_repo.Session()
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() { chat_repo.RegisterSession(prevSessRepo) })

	prevMsgRepo := transcript_repo.Message()
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	transcript_repo.RegisterMessage(msgRepo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsgRepo) })

	sink := &recordingPluginEventSink{shouldPublish: true}
	RegisterPluginEventSink(sink)
	t.Cleanup(func() { RegisterPluginEventSink(nil) })

	svc := NewChat(NoopEmitter{}).(*chatSvc)
	sess := &chat_entity.Session{
		ID:             55,
		AgentID:        9,
		ConversationID: "conv-wait-55",
		Title:          "审批会话",
		AgentStatus:    "running",
	}
	member := &agent_entity.Agent{ID: 9, SyncID: "ag-sync-9", Name: "Ops"}
	assistantMsg := &chat_entity.Message{ID: 501, SessionID: 55, Role: "assistant", BlocksJSON: "[]"}

	sessRepo.EXPECT().Find(gomock.Any(), int64(55)).Return(sess, nil).AnyTimes()
	sessRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	msgRepo.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	tr := &turnRun{
		svc:          svc,
		sess:         sess,
		a:            member,
		be:           &engine_profile_entity.Backend{Type: string(engine_profile_entity.TypeClaudeCode)},
		assistantMsg: assistantMsg,
		stream:       StreamName(55, 501),
		acc:          turn.New(),
		extras: turnExtras{
			eventOrigin: &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:42"},
		},
	}
	tr.initSegment(time.Now())
	svc.activeTurns.Store(sess.ID, tr)
	t.Cleanup(func() { svc.activeTurns.Delete(sess.ID) })

	// 1. 原生工具权限请求：含超长中文 JSON，摘要应按 UTF-8 字符边界截断到 ≤ 2048 字节。
	longInput := json.RawMessage(`{"cmd":"` + strings.Repeat("中文命令", 400) + `"}`)
	tr.applyLive(ctx, agentruntime.ToolPermissionRequest{
		RequestID: "perm-1",
		ToolName:  "Bash",
		Input:     longInput,
	}, false)
	assert.True(t, svc.PendingStillOpen("conv-wait-55", "perm-1"))

	tr.applyLive(ctx, agentruntime.ToolPermissionResolved{RequestID: "perm-1", Allowed: true}, false)
	assert.False(t, svc.PendingStillOpen("conv-wait-55", "perm-1"))

	// 2. 原生提问请求：携带选项与摘要。
	tr.applyLive(ctx, agentruntime.UserAskRequest{
		RequestID: "ask-1",
		Questions: []agentruntime.AskQuestion{{
			Question: "要部署到哪个环境？",
			Options: []agentruntime.AskOption{
				{Label: "Staging"},
				{Label: "Prod"},
			},
		}},
	}, false)
	assert.True(t, svc.PendingStillOpen("conv-wait-55", "ask-1"))
	tr.applyLive(ctx, agentruntime.UserAskResolved{RequestID: "ask-1"}, false)
	assert.False(t, svc.PendingStillOpen("conv-wait-55", "ask-1"))

	// 3. 服务端审批卡（BeginToolApproval）：打开后 PendingStillOpen=true，收口后 false。
	_, err := svc.BeginToolApproval(ctx, 55, &transcriptblocks.ToolApprovalBlock{
		ToolKey:   "plugin",
		RequestID: "apr-1",
		ToolName:  "github.create_issue",
		ToolInput: map[string]any{"title": "修复告警"},
		Status:    "pending",
	})
	require.NoError(t, err)
	assert.True(t, svc.PendingStillOpen("conv-wait-55", "apr-1"))
	require.NoError(t, svc.FinishToolApproval(ctx, 55, "apr-1", "approved", "", agenttool.Decision{Kind: agenttool.DecisionOnce}))
	assert.False(t, svc.PendingStillOpen("conv-wait-55", "apr-1"))

	evs := sink.snapshot()
	require.Len(t, evs, 3)

	assert.Equal(t, pluginevents.KindSessionWaiting, evs[0].Kind)
	assert.Equal(t, "conv-wait-55", evs[0].ConversationID)
	assert.Equal(t, "审批会话", evs[0].Title)
	require.NotNil(t, evs[0].Agent)
	assert.Equal(t, "ag-sync-9", evs[0].Agent.SyncID)
	assert.Equal(t, "Ops", evs[0].Agent.Name)
	require.NotNil(t, evs[0].Pending)
	assert.Equal(t, "perm-1", evs[0].Pending.RequestID)
	assert.Equal(t, pluginevents.PendingTypeApproval, evs[0].Pending.Type)
	assert.Equal(t, "Bash", evs[0].Pending.Tool)
	assert.LessOrEqual(t, len(evs[0].Pending.Summary), 2048)
	assert.True(t, utf8.ValidString(evs[0].Pending.Summary))
	assert.Equal(t, &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:42"}, evs[0].TurnOrigin)

	assert.Equal(t, pluginevents.PendingTypeQuestion, evs[1].Pending.Type)
	assert.Equal(t, "ask-1", evs[1].Pending.RequestID)
	assert.Equal(t, "要部署到哪个环境？", evs[1].Pending.Summary)
	assert.Equal(t, []string{"Staging", "Prod"}, evs[1].Pending.Options)

	assert.Equal(t, pluginevents.PendingTypeApproval, evs[2].Pending.Type)
	assert.Equal(t, "apr-1", evs[2].Pending.RequestID)
	assert.Equal(t, "github.create_issue", evs[2].Pending.Tool)
	assert.Contains(t, evs[2].Pending.Summary, "修复告警")
}

// Given 桌面端与已登录 agentred 会话，
// When 轮次正常结束、失败或被拒跑时，
// Then 桌面端负责的会话发布 turn.ended / session.failed，而已登录 agentred 会话不重复发布。
func TestPluginEvents_TurnEndedFailedRefusedAndLoggedInAgentredSkipped(t *testing.T) {
	ctrl := gomock.NewController(t)
	ctx := context.Background()

	prevSessRepo := chat_repo.Session()
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() { chat_repo.RegisterSession(prevSessRepo) })

	prevMsgRepo := transcript_repo.Message()
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	transcript_repo.RegisterMessage(msgRepo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsgRepo) })

	sink := &recordingPluginEventSink{shouldPublish: true}
	RegisterPluginEventSink(sink)
	t.Cleanup(func() { RegisterPluginEventSink(nil) })

	svc := NewChat(NoopEmitter{}).(*chatSvc)
	sess := &chat_entity.Session{
		ID:             66,
		AgentID:        9,
		ConversationID: "conv-end-66",
		Title:          "收尾会话",
		AgentStatus:    "running",
	}
	member := &agent_entity.Agent{ID: 9, SyncID: "ag-sync-9", Name: "Ops"}
	sessRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	msgRepo.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	// 1. 正常收尾 → turn.ended 带正文、TurnID、Agent 与 TurnOrigin
	assistantMsg := &chat_entity.Message{ID: 601, SessionID: 66, Role: "assistant", BlocksJSON: "[]"}
	tr := &turnRun{
		svc:          svc,
		sess:         sess,
		a:            member,
		be:           &engine_profile_entity.Backend{Type: string(engine_profile_entity.TypeClaudeCode)},
		assistantMsg: assistantMsg,
		stream:       StreamName(66, 601),
		acc:          turn.New(),
		extras: turnExtras{
			eventOrigin: &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:42"},
		},
	}
	tr.initSegment(time.Now())
	tr.acc.AddBlock(&cagoblocks.TextBlock{Text: "全部检查通过"}, "")
	tr.finalize(ctx)

	// 2. failTurn → session.failed
	failMsg := &chat_entity.Message{ID: 602, SessionID: 66, Role: "assistant", BlocksJSON: "[]"}
	svc.failTurnWithOrigin(ctx, sess, member, nil, failMsg, StreamName(66, 602), errors.New("provider boom"), tr.extras.eventOrigin)

	// 3. announceTurnRefused → session.failed
	idleSess := &chat_entity.Session{ID: 67, AgentID: 9, ConversationID: "conv-refuse-67", Title: "拒跑会话", AgentStatus: "idle"}
	svc.announceTurnRefused(ctx, idleSess, []cagoblocks.ContentBlock{&cagoblocks.TextBlock{Text: "hi"}}, turnExtras{
		emitTurnStartedBypass: true,
		eventOrigin:           &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:77"},
	}, errors.New("no eligible device"))

	// 4. 已登录 agentred（ShouldPublishSessionEvents=false）不发布任何事件
	sink.mu.Lock()
	sink.shouldPublish = false
	sink.mu.Unlock()
	tr2 := &turnRun{
		svc:          svc,
		sess:         sess,
		a:            member,
		be:           &engine_profile_entity.Backend{Type: string(engine_profile_entity.TypeClaudeCode)},
		assistantMsg: &chat_entity.Message{ID: 603, SessionID: 66, Role: "assistant", BlocksJSON: "[]"},
		stream:       StreamName(66, 603),
		acc:          turn.New(),
	}
	tr2.initSegment(time.Now())
	tr2.acc.AddBlock(&cagoblocks.TextBlock{Text: "remote reply"}, "")
	tr2.finalize(ctx)

	evs := sink.snapshot()
	require.Len(t, evs, 3)

	assert.Equal(t, pluginevents.KindTurnEnded, evs[0].Kind)
	assert.Equal(t, "601", evs[0].TurnID)
	assert.Equal(t, "全部检查通过", evs[0].Body)
	assert.Equal(t, &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:42"}, evs[0].TurnOrigin)

	assert.Equal(t, pluginevents.KindSessionFailed, evs[1].Kind)
	assert.Equal(t, "provider boom", evs[1].Error)
	assert.Equal(t, "602", evs[1].TurnID)

	assert.Equal(t, pluginevents.KindSessionFailed, evs[2].Kind)
	assert.Equal(t, "conv-refuse-67", evs[2].ConversationID)
	assert.Equal(t, "no eligible device", evs[2].Error)
	assert.Equal(t, &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:77"}, evs[2].TurnOrigin)
}

// Given 桌面端开了一轮运行中的对话（无插件来源），
// When 聊天插件的绑定人在运行中途通过 steer 插话，
// Then 落库的插话用户消息带有插件 TurnOrigin，且该轮结束事件以该插件与外部用户作为 TurnOrigin。
func TestPluginEvents_SteeredPluginOriginSetsUserOriginAndTurnEndEventOrigin(t *testing.T) {
	ctrl := gomock.NewController(t)
	ctx, _, dbMock := testutils.Database(t)
	dbMock.ExpectBegin()
	dbMock.ExpectCommit()

	prevSessRepo := chat_repo.Session()
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() { chat_repo.RegisterSession(prevSessRepo) })

	prevMsgRepo := transcript_repo.Message()
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	transcript_repo.RegisterMessage(msgRepo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsgRepo) })

	sink := &recordingPluginEventSink{shouldPublish: true}
	RegisterPluginEventSink(sink)
	t.Cleanup(func() { RegisterPluginEventSink(nil) })

	svc := NewChat(NoopEmitter{}).(*chatSvc)
	sess := &chat_entity.Session{
		ID:             88,
		AgentID:        9,
		ConversationID: "conv-steer-88",
		Title:          "插话会话",
		AgentStatus:    "running",
	}
	member := &agent_entity.Agent{ID: 9, SyncID: "ag-sync-9", Name: "Ops"}
	assistantMsg := &chat_entity.Message{ID: 801, SessionID: 88, Role: "assistant", BlocksJSON: "[]"}

	var createdUsers []*chat_entity.Message
	msgRepo.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	msgRepo.EXPECT().NextSeq(gomock.Any(), int64(88)).Return(3, nil)
	msgRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, m *chat_entity.Message) error {
		if m.Role == "user" {
			m.ID = 802
			cp := *m
			createdUsers = append(createdUsers, &cp)
		} else {
			m.ID = 803
		}
		return nil
	}).Times(2)
	sessRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	// 模拟 SteerCtlConversation 入队时登记的插件来源。
	svc.steerOrigins.Store("q-tg-1", &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"})
	svc.steerEventOrigins.Store("q-tg-1", &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:99"})

	tr := &turnRun{
		svc:          svc,
		sess:         sess,
		a:            member,
		be:           &engine_profile_entity.Backend{Type: string(engine_profile_entity.TypeClaudeCode)},
		assistantMsg: assistantMsg,
		stream:       StreamName(88, 801),
		acc:          turn.New(),
	}
	tr.initSegment(time.Now())
	tr.applyLive(ctx, agentruntime.TextDelta{Text: "先看磁盘"}, false)
	tr.applyLive(ctx, agentruntime.SteerConsumed{
		Steers: []agentruntime.ConsumedSteer{{QueuedID: "q-tg-1", Text: "顺便看一下内存"}},
	}, false)
	tr.applyLive(ctx, agentruntime.TextDelta{Text: "内存占用 62%"}, false)
	tr.finalize(ctx)

	require.Len(t, createdUsers, 1)
	cm, err := toChatMessage(createdUsers[0])
	require.NoError(t, err)
	require.Len(t, cm.Blocks, 1)
	assert.Equal(t, &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"}, cm.Blocks[0].Origin)

	evs := sink.snapshot()
	require.Len(t, evs, 1)
	assert.Equal(t, pluginevents.KindTurnEnded, evs[0].Kind)
	assert.Equal(t, "内存占用 62%", evs[0].Body)
	assert.Equal(t, &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:99"}, evs[0].TurnOrigin)
}

func TestPersistAutoContinueTurn_DrainsAllSteerDisplayOrigins(t *testing.T) {
	ctrl := gomock.NewController(t)
	ctx, _, dbMock := testutils.Database(t)
	dbMock.ExpectBegin()
	dbMock.ExpectCommit()

	prevSessRepo := chat_repo.Session()
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() { chat_repo.RegisterSession(prevSessRepo) })

	prevMsgRepo := transcript_repo.Message()
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	transcript_repo.RegisterMessage(msgRepo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsgRepo) })

	svc := NewChat(NoopEmitter{}).(*chatSvc)
	sess := &chat_entity.Session{ID: 90, AgentID: 9, ConversationID: "conv-drain-90"}
	be := &engine_profile_entity.Backend{Type: string(engine_profile_entity.TypeClaudeCode)}
	prevAssistant := &chat_entity.Message{ID: 901, SessionID: 90, Role: "assistant", BlocksJSON: "[]"}

	msgRepo.EXPECT().NextSeq(gomock.Any(), int64(90)).Return(5, nil)
	msgRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	sessRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	svc.steerOrigins.Store("q-1", &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"})
	svc.steerOrigins.Store("q-2", &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"})

	userMsg, _, _, err := svc.persistAutoContinueTurn(ctx, sess, be, prevAssistant, "claude-test", StreamName(90, 901), []agentruntime.ConsumedSteer{
		{QueuedID: "q-1", Text: "first"},
		{QueuedID: "q-2", Text: "second"},
	}, false, func() {})
	require.NoError(t, err)
	assert.Equal(t, &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}, transcript.UserMessageSource(userMsg.BlocksJSON).Origin)

	_, q1Left := svc.steerOrigins.Load("q-1")
	_, q2Left := svc.steerOrigins.Load("q-2")
	assert.False(t, q1Left)
	assert.False(t, q2Left, "all consumed steer origins must be drained to avoid map leak")
}
