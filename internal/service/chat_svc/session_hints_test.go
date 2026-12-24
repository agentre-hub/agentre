package chat_svc_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

type fakeHintsRuntime struct {
	hintsCh   chan agentruntime.SessionHint
	renameCh  chan agentruntime.RenameSessionRequest
	renameErr error
	genTitle  string
	genErr    error
	genReq    agentruntime.GenerateTitleRequest
	canGen    bool
}

func (f *fakeHintsRuntime) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("unused")
}
func (f *fakeHintsRuntime) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapPromptSuggestion: true,
		capability.CapRenameSession:    true,
		capability.CapGenerateTitle:    f.canGen,
	}}
}
func (f *fakeHintsRuntime) CloseSession(context.Context, int64) error { return nil }
func (f *fakeHintsRuntime) CloseAllSessions(context.Context) error    { return nil }
func (f *fakeHintsRuntime) SessionHints(int64) <-chan agentruntime.SessionHint {
	return f.hintsCh
}
func (f *fakeHintsRuntime) RenameSession(_ context.Context, req agentruntime.RenameSessionRequest) error {
	if f.renameCh != nil {
		f.renameCh <- req
	}
	return f.renameErr
}
func (f *fakeHintsRuntime) GenerateSessionTitle(_ context.Context, req agentruntime.GenerateTitleRequest) (string, error) {
	f.genReq = req
	return f.genTitle, f.genErr
}

func TestSessionHintsWatcher_EmitsPromptSuggestionAndSyncsExternalTitle(t *testing.T) {
	m := setupChatTest(t)
	rt := &fakeHintsRuntime{hintsCh: make(chan agentruntime.SessionHint, 4)}

	m.session.EXPECT().Find(gomock.Any(), int64(42)).
		Return(&chat_entity.Session{ID: 42, Title: "Old Title"}, nil)
	m.session.EXPECT().
		UpdateTitle(gomock.Any(), int64(42), "CLI Renamed Title", chat_entity.TitleSourceCustom, false).
		Return(true, nil)

	chat_svc.StartSessionHintsWatcherForTest(m.svc, 42, rt)
	chat_svc.StartSessionHintsWatcherForTest(m.svc, 42, rt)

	rt.hintsCh <- agentruntime.SessionHint{Kind: agentruntime.SessionHintPromptSuggestion, Text: "Run make test"}
	rt.hintsCh <- agentruntime.SessionHint{Kind: agentruntime.SessionHintTitleChanged, Text: "CLI Renamed Title"}
	close(rt.hintsCh)

	require.Eventually(t, func() bool {
		return !chat_svc.IsSessionHintsWatcherActiveForTest(m.svc, 42)
	}, 2*time.Second, 10*time.Millisecond)

	var sawSuggestion, sawTitle, sawSessionsChanged bool
	for _, ev := range m.events {
		if ev.Name == chat_svc.SessionsChangedEvent {
			sawSessionsChanged = true
			continue
		}
		p, ok := ev.Payload.(chat_svc.ChatStreamEvent)
		if !ok || ev.Name != chat_svc.AutonomousStreamName(42) {
			continue
		}
		switch p.Kind {
		case chat_svc.StreamPromptSuggestion:
			sawSuggestion = p.PromptSuggestion == "Run make test"
		case chat_svc.StreamSessionTitle:
			sawTitle = p.SessionTitle == "CLI Renamed Title"
		}
	}
	assert.True(t, sawSuggestion, "expected StreamPromptSuggestion on AutonomousStreamName")
	assert.True(t, sawTitle, "expected StreamSessionTitle on AutonomousStreamName")
	assert.True(t, sawSessionsChanged, "expected SessionsChangedEvent on external rename")
}

func TestExternalTitleChanged_EchoOfOurOwnTitleIsIgnored(t *testing.T) {
	m := setupChatTest(t)
	// 宿主写回 CLI 的标题会原样回推；库里已是它，不能再写一次把来源改成用户自定义。
	m.session.EXPECT().Find(gomock.Any(), int64(42)).
		Return(&chat_entity.Session{ID: 42, Title: "Fresh Native Title", TitleSource: chat_entity.TitleSourceAuto}, nil)

	chat_svc.HandleExternalTitleChangedForTest(context.Background(), m.svc, 42, "Fresh Native Title")

	assert.Empty(t, m.events)
}

func TestRename_PersistsCustomSourceEmitsEventAndSyncsRuntime(t *testing.T) {
	m := setupChatTest(t)
	rt := &fakeHintsRuntime{renameCh: make(chan agentruntime.RenameSessionRequest, 1)}
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt)
	defer restore()

	ctx := context.Background()
	m.session.EXPECT().Find(ctx, int64(5)).Return(&chat_entity.Session{
		ID:          5,
		AgentID:     1,
		AgentStatus: "idle",
		Status:      consts.ACTIVE,
	}, nil)
	m.session.EXPECT().UpdateTitle(ctx, int64(5), "Locked User Title", chat_entity.TitleSourceCustom, false).Return(true, nil)

	_, err := m.svc.Rename(ctx, &chat_svc.RenameRequest{SessionID: 5, Title: "  Locked User Title  "})
	require.NoError(t, err)

	select {
	case req := <-rt.renameCh:
		assert.Equal(t, int64(5), req.SessionID)
		assert.Equal(t, "Locked User Title", req.Title)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async RenameSession sync")
	}

	var sawTitle bool
	for _, ev := range m.events {
		if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok &&
			ev.Name == chat_svc.AutonomousStreamName(5) &&
			p.Kind == chat_svc.StreamSessionTitle &&
			p.SessionTitle == "Locked User Title" {
			sawTitle = true
		}
	}
	assert.True(t, sawTitle, "Rename should emit StreamSessionTitle")
}

// expectFirstExchange 让会话 12 的转录里有首轮的一问一答。
func expectFirstExchange(t *testing.T, m *chatMocks, question, answer string) {
	t.Helper()
	texts := map[int64]string{1: question, 2: answer}
	m.message.EXPECT().ListMeta(gomock.Any(), int64(12)).Return([]*chat_entity.Message{
		{ID: 1, SessionID: 12, Role: "user", Seq: 1},
		{ID: 2, SessionID: 12, Role: "assistant", Seq: 2},
	}, nil)
	m.message.EXPECT().FillBlocksByType(gomock.Any(), gomock.Any(), []string{"text"}).
		DoAndReturn(func(_ context.Context, picked []*chat_entity.Message, _ []string) error {
			for _, msg := range picked {
				require.NoError(t, msg.SetBlocks([]blocks.ContentBlock{blocks.TextBlock{Text: texts[msg.ID]}}))
			}
			return nil
		})
}

// Given 首条消息只有几个字(CLI 对这么短的描述直接回空标题) When 首轮跑完自动起标题
// Then 交给 CLI 的是首轮的一问一答,不是那几个字。
func TestAutoGenerateTitle_ShortFirstMessage_DescribesTheWholeFirstExchange(t *testing.T) {
	m := setupChatTest(t)
	rt := &fakeHintsRuntime{canGen: true, genTitle: "登录页白屏排查", renameCh: make(chan agentruntime.RenameSessionRequest, 1)}
	m.session.EXPECT().Find(gomock.Any(), int64(12)).
		Return(&chat_entity.Session{ID: 12, TitleSource: chat_entity.TitleSourceInitial}, nil)
	expectFirstExchange(t, m, "看看", "登录页白屏是因为脚本加载失败")
	m.session.EXPECT().
		UpdateTitle(gomock.Any(), int64(12), "登录页白屏排查", chat_entity.TitleSourceAuto, true).
		Return(true, nil)

	chat_svc.RunAutoGenerateTitleForTest(context.Background(), m.svc,
		&chat_entity.Session{ID: 12, Title: "看看", TitleSource: chat_entity.TitleSourceInitial}, rt)

	assert.Equal(t, "User: 看看\nAssistant: 登录页白屏是因为脚本加载失败", rt.genReq.Description)
	select {
	case req := <-rt.renameCh:
		assert.Equal(t, agentruntime.RenameSessionRequest{SessionID: 12, Title: "登录页白屏排查"}, req)
	default:
		t.Fatal("新标题没有写回 CLI")
	}
}

func TestAutoGenerateTitle_RespectsCustomLock(t *testing.T) {
	t.Run("updates and emits when not custom-locked", func(t *testing.T) {
		m := setupChatTest(t)
		rt := &fakeHintsRuntime{canGen: true, genTitle: "Refined AI Title"}

		m.session.EXPECT().Find(gomock.Any(), int64(12)).
			Return(&chat_entity.Session{ID: 12, TitleSource: chat_entity.TitleSourceInitial}, nil)
		expectFirstExchange(t, m, "very long first user message", "answer")
		m.session.EXPECT().
			UpdateTitle(gomock.Any(), int64(12), "Refined AI Title", chat_entity.TitleSourceAuto, true).
			Return(true, nil)

		chat_svc.RunAutoGenerateTitleForTest(context.Background(), m.svc, &chat_entity.Session{
			ID:          12,
			Title:       "very long first user message",
			TitleSource: chat_entity.TitleSourceInitial,
		}, rt)

		var sawTitle bool
		for _, ev := range m.events {
			if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok &&
				ev.Name == chat_svc.AutonomousStreamName(12) &&
				p.Kind == chat_svc.StreamSessionTitle &&
				p.SessionTitle == "Refined AI Title" {
				sawTitle = true
			}
		}
		assert.True(t, sawTitle)
	})

	t.Run("does not ask the CLI for a title when the user renamed during the first turn", func(t *testing.T) {
		m := setupChatTest(t)
		rt := &fakeHintsRuntime{canGen: true, genTitle: "Should Not Be Asked"}

		m.session.EXPECT().Find(gomock.Any(), int64(12)).
			Return(&chat_entity.Session{ID: 12, Title: "用户改的名字", TitleSource: chat_entity.TitleSourceCustom}, nil)

		// 手里这份是开轮时读的旧值,还没有用户改名的痕迹。
		chat_svc.RunAutoGenerateTitleForTest(context.Background(), m.svc, &chat_entity.Session{
			ID: 12, Title: "initial", TitleSource: chat_entity.TitleSourceInitial,
		}, rt)

		assert.Zero(t, rt.genReq.SessionID, "生成会让 CLI 改掉它自己的标题,已经改过名就不该去问")
	})

	t.Run("does not overwrite or emit when DB row is custom-locked", func(t *testing.T) {
		m := setupChatTest(t)
		rt := &fakeHintsRuntime{canGen: true, genTitle: "Should Not Win", renameCh: make(chan agentruntime.RenameSessionRequest, 1)}

		m.session.EXPECT().Find(gomock.Any(), int64(12)).
			Return(&chat_entity.Session{ID: 12, TitleSource: chat_entity.TitleSourceInitial}, nil)
		expectFirstExchange(t, m, "first message", "answer")
		m.session.EXPECT().
			UpdateTitle(gomock.Any(), int64(12), "Should Not Win", chat_entity.TitleSourceAuto, true).
			Return(false, nil)

		chat_svc.RunAutoGenerateTitleForTest(context.Background(), m.svc, &chat_entity.Session{
			ID:          12,
			Title:       "initial",
			TitleSource: chat_entity.TitleSourceInitial,
		}, rt)

		for _, ev := range m.events {
			if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == chat_svc.StreamSessionTitle {
				t.Fatalf("unexpected StreamSessionTitle when custom-locked: %+v", p)
			}
		}
		assert.Empty(t, rt.renameCh, "没用上的标题不能写回 CLI,盖掉用户刚起的名字")
	})
}

func TestGenerateTitle_ExplicitTriggerOverridesCustomAndReturnsTitle(t *testing.T) {
	m := setupChatTest(t)
	rt := &fakeHintsRuntime{canGen: true, genTitle: "Fresh Native Title", renameCh: make(chan agentruntime.RenameSessionRequest, 1)}
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt)
	defer restore()

	ctx := context.Background()
	m.session.EXPECT().Find(ctx, int64(8)).Return(&chat_entity.Session{
		ID:          8,
		AgentID:     1,
		Title:       "Old Custom Title",
		TitleSource: chat_entity.TitleSourceCustom,
		Status:      consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(ctx, int64(1)).Return(&agent_entity.Agent{ID: 1, EngineProfileID: 10}, nil)
	m.engine.EXPECT().Find(ctx, int64(10)).Return(&engine_profile_entity.EngineProfile{
		ID:     10,
		Type:   string(engine_profile_entity.TypeClaudeCode),
		Status: consts.ACTIVE,
	}, nil)
	msgs := []*chat_entity.Message{
		{ID: 1, SessionID: 8, Role: "user", Seq: 1},
		{ID: 2, SessionID: 8, Role: "assistant", Seq: 2},
		{ID: 3, SessionID: 8, Role: "user", Seq: 3},
		{ID: 4, SessionID: 8, Role: "assistant", Seq: 4},
		{ID: 5, SessionID: 8, Role: "user", Seq: 5},
		{ID: 6, SessionID: 8, Role: "assistant", Seq: 6},
	}
	texts := map[int64]string{1: `问 <agent id="7">Scout</agent> 登录`, 5: "重试按钮", 6: "已加上"}
	m.message.EXPECT().ListMeta(ctx, int64(8)).Return(msgs, nil)
	m.message.EXPECT().FillBlocksByType(ctx, gomock.Any(), []string{"text"}).
		DoAndReturn(func(_ context.Context, picked []*chat_entity.Message, _ []string) error {
			require.Len(t, picked, 3)
			for _, msg := range picked {
				require.NoError(t, msg.SetBlocks([]blocks.ContentBlock{blocks.TextBlock{Text: texts[msg.ID]}}))
			}
			return nil
		})
	m.session.EXPECT().UpdateTitle(ctx, int64(8), "Fresh Native Title", chat_entity.TitleSourceAuto, false).Return(true, nil)

	resp, err := m.svc.GenerateTitle(ctx, &chat_svc.GenerateTitleRequest{SessionID: 8})
	require.NoError(t, err)
	assert.Equal(t, "Fresh Native Title", resp.Title)
	// 给 CLI 的是对话摘录（首条提问 + 最近一问一答），不是旧标题：太短的描述 CLI 直接回空标题。
	assert.Equal(t, "User: 问 @Scout 登录\nUser: 重试按钮\nAssistant: 已加上", rt.genReq.Description)
	// 起标题只交回结果，新标题要写回 CLI。
	select {
	case req := <-rt.renameCh:
		assert.Equal(t, agentruntime.RenameSessionRequest{SessionID: 8, Title: "Fresh Native Title"}, req)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the new title to reach the CLI")
	}
}

func TestGenerateTitle_ProcessNotRunningTellsUserToSendAMessage(t *testing.T) {
	m := setupChatTest(t)
	rt := &fakeHintsRuntime{canGen: true, genErr: fmt.Errorf("runtime: %w", agentruntime.ErrNoActiveTurn)}
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt)
	defer restore()

	ctx := context.Background()
	m.session.EXPECT().Find(ctx, int64(8)).Return(&chat_entity.Session{
		ID: 8, AgentID: 1, Title: "Kept", Status: consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(ctx, int64(1)).Return(&agent_entity.Agent{ID: 1, EngineProfileID: 10}, nil)
	m.engine.EXPECT().Find(ctx, int64(10)).Return(&engine_profile_entity.EngineProfile{
		ID: 10, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}, nil)
	m.message.EXPECT().ListMeta(ctx, int64(8)).Return(nil, nil)

	_, err := m.svc.GenerateTitle(ctx, &chat_svc.GenerateTitleRequest{SessionID: 8})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "先发一条消息")
}
