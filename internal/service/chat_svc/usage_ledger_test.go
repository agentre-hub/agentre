package chat_svc_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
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
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// bookedUsage 收下账本里写进去的每一行;fail 非 nil 时每次写入都失败。
type bookedUsage struct {
	mu   sync.Mutex
	rows []usage_entity.Record
	fail error
}

func (b *bookedUsage) expect(m *chatMocks) *bookedUsage {
	m.usage.EXPECT().Append(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, rows []*usage_entity.Record) error {
			b.mu.Lock()
			defer b.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return err
			}
			for _, r := range rows {
				b.rows = append(b.rows, *r)
			}
			return b.fail
		}).AnyTimes()
	return b
}

func (b *bookedUsage) ids() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.rows))
	for _, r := range b.rows {
		out = append(out, r.DedupeID)
	}
	return out
}

func call(id string, output int64) agentruntime.UsageReported {
	return agentruntime.UsageReported{Entries: []usage.Entry{{
		DedupeID: id, Model: "claude-opus-5-6", Tokens: usage.Tokens{Input: 2, Output: output, CacheRead: 100, CacheWrite1h: 7},
	}}}
}

// usageTurn 发一条消息跑完一轮,交回落库的 assistant 消息(最后一份快照)。
func usageTurn(t *testing.T, m *chatMocks, runner agentruntime.Runtime, during func(assistantID int64)) chat_entity.Message {
	t.Helper()
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeBuiltin, runner))
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
		ID: 100, ConversationID: "conv-100", AgentID: 7, AgentStatus: "idle", Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(&chat_entity.Session{ID: 100}, nil).AnyTimes()
	// 只给一次:一轮进行中 Agent 被删掉,已经在跑的这一轮照样要记对归属。
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, Name: "Eng", EngineProfileID: 12, Status: consts.ACTIVE, PromptJSON: `[]`,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-sync"},
	}, nil)
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(nil, nil).AnyTimes()
	m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeBuiltin), LLMProviderKey: "key-21", Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.provider.EXPECT().FindByKey(gomock.Any(), "key-21").Return(&llm_provider_entity.LLMProvider{
		ReachMode: llm_provider_entity.ReachAny, ProviderKey: "key-21", Enabled: llm_provider_entity.EnabledOn,
		DefaultModelKey: "mk-key-21", ID: 21, Type: string(llm_provider_entity.TypeAnthropic), Status: consts.ACTIVE,
	}, nil).AnyTimes()
	expectProviderResolvable(m, "key-21")
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(1, nil).AnyTimes()
	nextID := int64(1000) // 用户行 1000,assistant 1001;插话分段再往后排
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
		msg.ID = nextID
		nextID++
		return nil
	}).MinTimes(2)
	m.message.EXPECT().List(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	m.message.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
	m.message.EXPECT().UpdateUsage(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	var last chat_entity.Message
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
			last = *msg
			return nil
		}).AnyTimes()

	resp, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	if during != nil {
		during(resp.AssistantMessageID)
	}
	chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)
	return last
}

func streamKinds(m *chatMocks) map[chat_svc.ChatStreamEventKind]int {
	kinds := map[chat_svc.ChatStreamEventKind]int{}
	for _, ev := range m.events {
		if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok {
			kinds[p.Kind]++
		}
	}
	return kinds
}

func TestUsageLedger_GivenAUserTurn_ThenEveryCallIsBookedAndTheMessageNumbersStayAsTheyWere(t *testing.T) {
	m := setupChatTest(t)
	booked := (&bookedUsage{}).expect(m)
	started := time.Now().UnixMilli()

	msg := usageTurn(t, m, scriptedRunner{events: []agentruntime.Event{
		agentruntime.UsageUpdate{Usage: &provider.Usage{PromptTokens: 200, CompletionTokens: 50, CachedTokens: 10000}},
		call("m1", 50),
		agentruntime.UsageUpdate{Usage: &provider.Usage{PromptTokens: 50, CompletionTokens: 20, CachedTokens: 10300}},
		call("m2", 20),
		agentruntime.TextDelta{Text: "done"},
		agentruntime.Done{},
	}}, nil)

	require.Equal(t, []string{"m1", "m2"}, booked.ids())
	row := booked.rows[0]
	assert.GreaterOrEqual(t, row.Createtime, started)
	row.Createtime = 0
	assert.Equal(t, usage_entity.Record{
		ConversationID: "conv-100", DedupeID: "m1", AgentSyncID: "agent-sync", BackendType: "builtin",
		ProviderKey: "key-21", Model: "claude-opus-5-6",
		InputTokens: 2, OutputTokens: 50, CacheReadTokens: 100, CacheWrite1hTokens: 7,
	}, row)
	assert.Equal(t, 50, msg.PromptTokens, "输入仍是最后一次调用的,供上下文占用")
	assert.Equal(t, 10300, msg.CachedTokens)
	assert.Equal(t, 70, msg.CompletionTokens)
	assert.Equal(t, 2, streamKinds(m)[chat_svc.StreamUsage], "记账用的事件不推界面")
}

func TestUsageLedger_GivenTheTurnFails_ThenCallsReportedAfterTheErrorAreStillBooked(t *testing.T) {
	m := setupChatTest(t)
	booked := (&bookedUsage{}).expect(m)
	msg := usageTurn(t, m, scriptedRunner{events: []agentruntime.Event{
		call("m1", 50), agentruntime.ErrorEvent{Err: errors.New("boom")}, call("m2", 20),
	}}, nil)
	assert.Equal(t, []string{"m1", "m2"}, booked.ids())
	assert.Equal(t, "boom", msg.ErrorText, "记账不得把错误清掉")
}

// stoppableRunner 报一次用量后一直跑到被停止,停止之后再报一次。
type stoppableRunner struct {
	scriptedRunner
	running chan struct{}
}

func (r stoppableRunner) Run(ctx context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event)
	go func() {
		defer close(ch)
		ch <- call("m1", 50)
		close(r.running)
		<-ctx.Done()
		ch <- call("m2", 3)
	}()
	return ch, &agentruntime.RunResult{}, nil
}

func TestUsageLedger_GivenTheUserStops_ThenWhatWasSpentIsKept(t *testing.T) {
	m := setupChatTest(t)
	booked := (&bookedUsage{}).expect(m)
	runner := stoppableRunner{running: make(chan struct{})}
	usageTurn(t, m, runner, func(int64) {
		<-runner.running
		_, err := m.svc.Stop(m.ctx, &chat_svc.StopRequest{SessionID: 100})
		require.NoError(t, err)
	})
	assert.Equal(t, []string{"m1", "m2"}, booked.ids())
}

func TestUsageLedger_GivenTheLedgerCannotBeWritten_ThenTheTurnFinishesNormally(t *testing.T) {
	m := setupChatTest(t)
	(&bookedUsage{fail: errors.New("disk full")}).expect(m)
	msg := usageTurn(t, m, scriptedRunner{events: []agentruntime.Event{
		agentruntime.TextDelta{Text: "answer"}, call("m1", 50), agentruntime.Done{},
	}}, nil)
	assert.Empty(t, msg.ErrorText)
	assert.Contains(t, msg.BlocksJSON, "answer")
	kinds := streamKinds(m)
	assert.Equal(t, 1, kinds[chat_svc.StreamDone])
	assert.Zero(t, kinds[chat_svc.StreamError])
}

// 插话在工具在途时先不分段,等到 tool_result 才分。记账事件夹在两者之间时不得让分段提前
// 发生,否则工具卡永远停在运行中。
func TestUsageLedger_GivenAReportWhileASteerWaitsForAToolResult_ThenTheSegmentIsNotCutEarly(t *testing.T) {
	m := setupChatTest(t)
	booked := (&bookedUsage{}).expect(m)
	// 分段那一发自己开一个事务。
	m.dbMock.MatchExpectationsInOrder(false)
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectCommit()
	saved := map[int64]string{}
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
			saved[msg.ID] = msg.BlocksJSON
			return nil
		}).AnyTimes()
	usageTurn(t, m, scriptedRunner{events: []agentruntime.Event{
		agentruntime.ToolCall{ID: "tu1", Name: "Bash"},
		agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: "q", Text: "插话"}}},
		call("m1", 50),
		agentruntime.ToolResult{ToolCallID: "tu1", Content: "tool-output"},
		agentruntime.TextDelta{Text: "after-steer"},
	}}, nil)
	assert.Equal(t, []string{"m1"}, booked.ids())
	assert.Contains(t, saved[1001], "tool-output", "tool_result 必须留在发起它的那条消息里")
	assert.Contains(t, saved[1003], "after-steer", "插话之后的内容在新的一段里")
}

// 项目 5 在一轮进行中被并进项目 9(合并把会话改挂过去):此后的用量记在保留下来的项目名下,
// 合并之前那几笔由合并自己改挂,这里照当时的记。
func TestUsageLedger_GivenTheProjectIsMergedMidTurn_ThenLaterUsageGoesToTheKeptProject(t *testing.T) {
	merged := make(chan struct{})
	at := func() int64 {
		select {
		case <-merged:
			return 9
		default:
			return 5
		}
	}
	setup := func(t *testing.T) (*chatMocks, *bookedUsage) {
		m := setupChatTest(t)
		projects := mock_project_repo.NewMockProjectRepo(gomock.NewController(t))
		old := project_repo.Project()
		project_repo.RegisterProject(projects)
		t.Cleanup(func() { project_repo.RegisterProject(old) })
		for id, syncID := range map[int64]string{5: "dropped", 9: "kept"} {
			projects.EXPECT().Find(gomock.Any(), id).Return(&project_entity.Project{ID: id, SyncMeta: syncmeta_entity.SyncMeta{SyncID: syncID}}, nil).AnyTimes()
		}
		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
			ID: 100, ConversationID: "conv-100", AgentID: 7, ProjectID: 5, AgentStatus: "idle", Status: consts.ACTIVE,
		}, nil).AnyTimes()
		m.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).DoAndReturn(func(context.Context, int64) (*chat_entity.Session, error) {
			return &chat_entity.Session{ID: 100, ConversationID: "conv-100", AgentID: 7, ProjectID: at()}, nil
		}).AnyTimes()
		return m, (&bookedUsage{}).expect(m)
	}
	m, booked := setup(t)
	runner := heldRunner{events: []agentruntime.Event{call("m1", 50)}, then: []agentruntime.Event{call("m2", 20)}, release: make(chan struct{})}
	usageTurn(t, m, runner, func(int64) {
		require.Eventually(t, func() bool { return len(booked.ids()) == 1 }, 2*time.Second, 5*time.Millisecond)
		close(merged)
		close(runner.release)
	})
	require.Equal(t, []string{"m1", "m2"}, booked.ids())
	assert.Equal(t, int64(5), booked.rows[0].ProjectID)
	assert.Equal(t, "dropped", booked.rows[0].ProjectSyncID)
	assert.Equal(t, int64(9), booked.rows[1].ProjectID)
	assert.Equal(t, "kept", booked.rows[1].ProjectSyncID)
	assert.Equal(t, "agent-sync", booked.rows[1].AgentSyncID, "其余归属不变")

	t.Run("自主续轮拿着合并前读出的会话", func(t *testing.T) {
		m, booked := setup(t)
		autonomousTurn(t, m, nil, &agentruntime.RunResult{}, agentruntime.TextDelta{Text: "续轮"}, call("m3", 1))
		require.Len(t, booked.rows, 1)
		assert.Equal(t, int64(9), booked.rows[0].ProjectID)
		assert.Equal(t, "kept", booked.rows[0].ProjectSyncID)
	})
}

// autonomousTurn 跑一轮自主续轮,交回落库的 assistant 消息。createErr 非 nil 时落行失败。
func autonomousTurn(t *testing.T, m *chatMocks, createErr error, result *agentruntime.RunResult, events ...agentruntime.Event) chat_entity.Message {
	t.Helper()
	projects := mock_project_repo.NewMockProjectRepo(gomock.NewController(t))
	old := project_repo.Project()
	project_repo.RegisterProject(projects)
	t.Cleanup(func() { project_repo.RegisterProject(old) })
	for id, syncID := range map[int64]string{4: "project-sync", 5: "dropped", 9: "kept"} {
		projects.EXPECT().Find(gomock.Any(), id).Return(&project_entity.Project{ID: id, SyncMeta: syncmeta_entity.SyncMeta{SyncID: syncID}}, nil).AnyTimes()
	}
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-sync"},
	}, nil).AnyTimes()
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(&chat_entity.Session{
		ID: 100, ConversationID: "conv-100", AgentID: 7, ProjectID: 4, AgentStatus: "idle",
	}, nil).AnyTimes()
	m.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(&chat_entity.Session{ID: 100, ProjectID: 4}, nil).AnyTimes()
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.dbMock.ExpectBegin()
	if createErr == nil {
		m.dbMock.ExpectCommit()
	} else {
		m.dbMock.ExpectRollback()
	}
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil)
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
		msg.ID = 2001
		return createErr
	})
	m.message.EXPECT().UpdateUsage(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, int64, transcript_repo.MessageUsage) error { return nil }).AnyTimes()
	var last chat_entity.Message
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
			last = *msg
			return nil
		}).AnyTimes()

	ch := make(chan agentruntime.Event, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	chat_svc.DriveAutonomousTurnForTest(m.ctx, m.svc, 100,
		&engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"}},
		agentruntime.AutonomousTurn{Events: ch, Result: result, Trigger: "background_task"})
	return last
}

func TestUsageLedger_GivenAnAutonomousTurn_ThenEveryCallIsBookedAndTheMessageKeepsItsLastCallNumbers(t *testing.T) {
	m := setupChatTest(t)
	booked := (&bookedUsage{}).expect(m)
	msg := autonomousTurn(t, m, nil,
		&agentruntime.RunResult{Usage: &provider.Usage{PromptTokens: 5, CompletionTokens: 20, CachedTokens: 300}},
		// 头一帧就是记账事件:它不能被当成这一轮的第一帧内容。
		call("m1", 400),
		agentruntime.UsageUpdate{Usage: &provider.Usage{PromptTokens: 9, CompletionTokens: 400, CachedTokens: 200}},
		agentruntime.TextDelta{Text: "续轮"},
		agentruntime.UsageUpdate{Usage: &provider.Usage{PromptTokens: 5, CompletionTokens: 20, CachedTokens: 300}},
		call("m2", 20),
	)
	require.Equal(t, []string{"m1", "m2"}, booked.ids())
	row := booked.rows[0]
	row.Createtime = 0
	assert.Equal(t, usage_entity.Record{
		ConversationID: "conv-100", DedupeID: "m1", AgentSyncID: "agent-sync", ProjectSyncID: "project-sync", ProjectID: 4,
		BackendType: "claudecode", Model: "claude-opus-5-6",
		InputTokens: 2, OutputTokens: 400, CacheReadTokens: 100, CacheWrite1hTokens: 7,
	}, row)
	assert.Equal(t, 20, msg.CompletionTokens, "自动续轮消息上显示的输出仍是最后一次调用的(spec 硬不变量)")
	assert.Equal(t, 5, msg.PromptTokens)
	assert.Contains(t, msg.BlocksJSON, "续轮")
}

func TestUsageLedger_GivenTheAutonomousMessageCannotBeSaved_ThenItsUsageIsStillBooked(t *testing.T) {
	m := setupChatTest(t)
	booked := (&bookedUsage{}).expect(m)
	runner := &abortRecordingRunner{abortErr: agentruntime.ErrNoActiveTurn}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner))
	autonomousTurn(t, m, errors.New("database is locked"), &agentruntime.RunResult{},
		agentruntime.TextDelta{Text: "a"}, call("m1", 1), call("m2", 2))
	joinAbort(t, runner)
	assert.Equal(t, []string{"m1", "m2"}, booked.ids())
}

// 没有地方展示的事件流会整条丢弃:会话已被删除,或派出子代理的那条消息已被重新生成掉。
// 内容丢了,花掉的 token 照记。
func TestUsageLedger_GivenNothingIsLeftToShowTheEventsOn_ThenTheirUsageIsStillBooked(t *testing.T) {
	be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"}}
	stream := func() <-chan agentruntime.Event {
		ch := make(chan agentruntime.Event, 3)
		ch <- agentruntime.TextDelta{Text: "a"}
		ch <- call("m1", 1)
		ch <- call("m2", 2)
		close(ch)
		return ch
	}
	deleted := &chat_entity.Session{ID: 100, ConversationID: "conv-100", AgentID: 7, Status: consts.DELETE}
	for name, drive := range map[string]func(m *chatMocks){
		"会话已删除": func(m *chatMocks) {
			m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(nil, nil)
			chat_svc.DriveAutonomousTurnForTest(m.ctx, m.svc, 100, be, agentruntime.AutonomousTurn{Events: stream()})
		},
		"发起消息已不在": func(m *chatMocks) {
			m.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(100), "tu1").Return(nil, nil)
			chat_svc.DriveSubagentActivityForTest(m.ctx, m.svc, 100, be, agentruntime.SubagentActivity{ToolCallID: "tu1", Events: stream()})
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := setupChatTest(t)
			booked := (&bookedUsage{}).expect(m)
			m.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(deleted, nil).AnyTimes()
			m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(nil, nil).AnyTimes()
			drive(m)
			assert.Equal(t, []string{"m1", "m2"}, booked.ids())
			for _, row := range booked.rows {
				assert.Equal(t, "conv-100", row.ConversationID)
			}
		})
	}
}

// 收尾帧带来的累计读数:主线之外的那部分记成子代理,归属与这一轮相同;它同样不推界面。
func TestUsageLedger_GivenTheTurnEndsWithARunningTotal_ThenTheSubagentsShareIsBooked(t *testing.T) {
	reading := agentruntime.UsageReported{Entries: []usage.Entry{{DedupeID: "result-1", Reading: &usage.Reading{
		Process: "p", Seq: 1, FromZero: true, Subagents: true, Main: call("m1", 50).Entries,
		Models: []usage.ModelTotal{{Model: "claude-opus-5-6", Total: usage.Tokens{Input: 12, Output: 250, CacheRead: 400, CacheWrite1h: 7}}},
	}}}}
	expectSettlement := func(m *chatMocks) {
		m.usage.EXPECT().Atomically(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) })
		m.usage.EXPECT().MainTotals(gomock.Any(), "conv-100", gomock.Any()).Return(
			map[string]usage.Tokens{"claude-opus-5-6": call("m1", 50).Entries[0].Tokens}, nil)
		m.baseline.EXPECT().Load(gomock.Any(), gomock.Any()).Return(usage.Tokens{}, false, nil).AnyTimes()
		m.baseline.EXPECT().Save(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).MinTimes(1)
	}
	assertBooked := func(t *testing.T, booked *bookedUsage, backendType string) {
		t.Helper()
		last := booked.rows[len(booked.rows)-1]
		last.Createtime = 0
		assert.Equal(t, usage_entity.Record{
			ConversationID: "conv-100", DedupeID: "result-1/claude-opus-5-6", AgentSyncID: last.AgentSyncID,
			ProjectSyncID: last.ProjectSyncID, ProjectID: last.ProjectID, ProviderKey: last.ProviderKey,
			BackendType: backendType, Model: "claude-opus-5-6", Subagent: true,
			InputTokens: 10, OutputTokens: 200, CacheReadTokens: 300,
		}, last)
		assert.Equal(t, "agent-sync", last.AgentSyncID)
	}

	t.Run("用户轮", func(t *testing.T) {
		m := setupChatTest(t)
		booked := (&bookedUsage{}).expect(m)
		expectSettlement(m)
		usageTurn(t, m, scriptedRunner{events: []agentruntime.Event{
			call("m1", 50), agentruntime.TextDelta{Text: "done"}, reading, agentruntime.Done{},
		}}, nil)
		assertBooked(t, booked, "builtin")
		assert.Zero(t, streamKinds(m)[chat_svc.StreamUsage])
	})
	t.Run("自主续轮", func(t *testing.T) {
		m := setupChatTest(t)
		booked := (&bookedUsage{}).expect(m)
		expectSettlement(m)
		autonomousTurn(t, m, nil, &agentruntime.RunResult{}, call("m1", 50), agentruntime.TextDelta{Text: "续轮"}, reading)
		assertBooked(t, booked, "claudecode")
	})
	t.Run("被停止的那一轮留下的", func(t *testing.T) {
		m := setupChatTest(t)
		booked := (&bookedUsage{}).expect(m)
		expectSettlement(m)
		m.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(&chat_entity.Session{ID: 100, ConversationID: "conv-100", AgentID: 7}, nil).AnyTimes()
		m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{ID: 7, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-sync"}}, nil)
		events := make(chan agentruntime.Event, 1)
		events <- reading
		close(events)
		chat_svc.DriveSubagentActivityForTest(m.ctx, m.svc, 100,
			&engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"}},
			agentruntime.SubagentActivity{Events: events})
		assertBooked(t, booked, "claudecode")
		assert.Empty(t, m.events, "只带用量的一路不是后台工作,会话的状态不变")
	})
}

// lingeringSubagentRunner 的子代理比派出它的那一轮活得久;runner 不报进程(codex 就是这样)。
type lingeringSubagentRunner struct {
	scriptedRunner
	activity chan agentruntime.SubagentActivity
}

func (r lingeringSubagentRunner) SubagentActivity(int64) <-chan agentruntime.SubagentActivity {
	return r.activity
}

// 主线收轮之后用户给会话换了供应商,而子代理还在原来那个进程里跑:它接着花的仍是原来的供应商。
func TestUsageLedger_GivenASubagentOutlivesItsTurn_ThenItsUsageStaysWithTheProviderItRunsOn(t *testing.T) {
	m := setupChatTest(t)
	booked := (&bookedUsage{}).expect(m)
	m.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(&chat_entity.Session{
		ID: 100, ConversationID: "conv-100", AgentID: 7, ProviderKey: "switched-to",
	}, nil).AnyTimes()
	runner := lingeringSubagentRunner{
		scriptedRunner: scriptedRunner{events: []agentruntime.Event{call("m1", 50), agentruntime.Done{}}},
		activity:       make(chan agentruntime.SubagentActivity, 1),
	}
	usageTurn(t, m, runner, nil)

	events := make(chan agentruntime.Event, 1)
	events <- call("child", 20)
	close(events)
	runner.activity <- agentruntime.SubagentActivity{Events: events}
	close(runner.activity)
	require.Eventually(t, func() bool { return len(booked.ids()) == 2 }, 2*time.Second, time.Millisecond)

	child := booked.rows[1]
	assert.Equal(t, "child", child.DedupeID)
	assert.Equal(t, "key-21", child.ProviderKey)
	assert.Equal(t, "agent-sync", child.AgentSyncID)
}

// goalSpendingRunner 设好目标后,让进程在轮次之外自己花掉一笔。
type goalSpendingRunner struct {
	*goalRecordingRunner
	activity chan agentruntime.SubagentActivity
}

func (r goalSpendingRunner) SetGoal(ctx context.Context, req agentruntime.GoalRequest) (*agentruntime.Goal, error) {
	g, err := r.goalRecordingRunner.SetGoal(ctx, req)
	if g != nil {
		g.ProcessID = 3
	}
	return g, err
}

func (r goalSpendingRunner) SubagentActivity(int64) <-chan agentruntime.SubagentActivity {
	return r.activity
}

// 目标让 Codex 自己开轮,没有对应的用户轮。这条会话在本进程里还没跑过一轮时,花掉的也要入账。
func TestUsageLedger_GivenAGoalStartsTurnsByItself_ThenTheirUsageIsBooked(t *testing.T) {
	m := setupChatTest(t)
	booked := (&bookedUsage{}).expect(m)
	runner := goalSpendingRunner{
		goalRecordingRunner: &goalRecordingRunner{recordingRunner: &recordingRunner{requests: make(chan agentruntime.RunRequest, 1)}},
		activity:            make(chan agentruntime.SubagentActivity, 1),
	}
	evs := make(chan agentruntime.Event, 1)
	evs <- call("goal-1", 9)
	close(evs)
	runner.activity <- agentruntime.SubagentActivity{Events: evs}
	close(runner.activity)
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeCodex, runner))
	sess := &chat_entity.Session{
		ID: 100, AgentID: 7, ConversationID: "conv-goal", AgentStatus: "idle", Status: consts.ACTIVE, ProviderSessionID: "th",
	}
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
	m.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, Name: "Codex", EngineProfileID: 12, Status: consts.ACTIVE, PromptJSON: `[]`, UIEnabled: true,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-s"},
	}, nil).AnyTimes()
	m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeCodex), Status: consts.ACTIVE,
	}, nil).AnyTimes()

	objective := "ship"
	_, err := m.svc.SetGoal(m.ctx, &chat_svc.SetGoalRequest{SessionID: 100, Objective: &objective})
	require.NoError(t, err)

	require.Eventually(t, func() bool { return len(booked.ids()) == 1 }, 5*time.Second, 5*time.Millisecond)
	booked.mu.Lock()
	defer booked.mu.Unlock()
	row := booked.rows[0]
	assert.Equal(t, "goal-1", row.DedupeID)
	assert.Equal(t, "conv-goal", row.ConversationID)
	assert.Equal(t, "agent-s", row.AgentSyncID)
	assert.Equal(t, "codex", row.BackendType)
	assert.True(t, runner.setReq.UIEnabled)
}
