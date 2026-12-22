package chat_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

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

func TestAutoGenerateTitle_RespectsCustomLock(t *testing.T) {
	t.Run("updates and emits when not custom-locked", func(t *testing.T) {
		m := setupChatTest(t)
		rt := &fakeHintsRuntime{canGen: true, genTitle: "Refined AI Title"}

		m.session.EXPECT().Find(gomock.Any(), int64(12)).
			Return(&chat_entity.Session{ID: 12, TitleSource: chat_entity.TitleSourceInitial}, nil)
		m.session.EXPECT().
			UpdateTitle(gomock.Any(), int64(12), "Refined AI Title", chat_entity.TitleSourceAuto, true).
			Return(true, nil)

		chat_svc.RunAutoGenerateTitleForTest(context.Background(), m.svc, &chat_entity.Session{
			ID:          12,
			Title:       "very long first user message",
			TitleSource: chat_entity.TitleSourceInitial,
		}, rt, "very long first user message")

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
		assert.True(t, rt.genReq.Persist)
	})

	t.Run("does not ask the CLI for a title when the user renamed during the first turn", func(t *testing.T) {
		m := setupChatTest(t)
		rt := &fakeHintsRuntime{canGen: true, genTitle: "Should Not Be Asked"}

		m.session.EXPECT().Find(gomock.Any(), int64(12)).
			Return(&chat_entity.Session{ID: 12, Title: "用户改的名字", TitleSource: chat_entity.TitleSourceCustom}, nil)

		// 手里这份是开轮时读的旧值,还没有用户改名的痕迹。
		chat_svc.RunAutoGenerateTitleForTest(context.Background(), m.svc, &chat_entity.Session{
			ID: 12, Title: "initial", TitleSource: chat_entity.TitleSourceInitial,
		}, rt, "first message")

		assert.Zero(t, rt.genReq.SessionID, "生成会让 CLI 改掉它自己的标题,已经改过名就不该去问")
	})

	t.Run("does not overwrite or emit when DB row is custom-locked", func(t *testing.T) {
		m := setupChatTest(t)
		rt := &fakeHintsRuntime{canGen: true, genTitle: "Should Not Win"}

		m.session.EXPECT().Find(gomock.Any(), int64(12)).
			Return(&chat_entity.Session{ID: 12, TitleSource: chat_entity.TitleSourceInitial}, nil)
		m.session.EXPECT().
			UpdateTitle(gomock.Any(), int64(12), "Should Not Win", chat_entity.TitleSourceAuto, true).
			Return(false, nil)

		chat_svc.RunAutoGenerateTitleForTest(context.Background(), m.svc, &chat_entity.Session{
			ID:          12,
			Title:       "initial",
			TitleSource: chat_entity.TitleSourceInitial,
		}, rt, "first message")

		for _, ev := range m.events {
			if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == chat_svc.StreamSessionTitle {
				t.Fatalf("unexpected StreamSessionTitle when custom-locked: %+v", p)
			}
		}
	})
}

func TestGenerateTitle_ExplicitTriggerOverridesCustomAndReturnsTitle(t *testing.T) {
	m := setupChatTest(t)
	rt := &fakeHintsRuntime{canGen: true, genTitle: "Fresh Native Title"}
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
	m.session.EXPECT().UpdateTitle(ctx, int64(8), "Fresh Native Title", chat_entity.TitleSourceAuto, false).Return(true, nil)

	resp, err := m.svc.GenerateTitle(ctx, &chat_svc.GenerateTitleRequest{SessionID: 8})
	require.NoError(t, err)
	assert.Equal(t, "Fresh Native Title", resp.Title)
}
