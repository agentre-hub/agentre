package chat_svc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap/zapcore"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	transcripthandlers "github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
)

// remote_restore_test.go 钉住远端执行时桌面端靠**持久帧**还原出来的那份转录。
//
// 桌面端的转录是回放 agentred 的持久帧重建的(turnRun.applyDurable,空 TurnContext、
// 没有实时那一路的 overlay)。subagent_state 在 agentred 落库后以 SubagentDone 一帧到达,
// 而 SubagentDoneHandler 只改已有的 overlay —— 回放里没有 Started,所以此前卡片整张没有。

// replayDurable 把一条落库的 assistant 消息投影成持久帧、过 protobuf 线格式,再按到达
// 顺序喂给 applyDurable,返回桌面端回放出的转录块。
func replayDurable(t *testing.T, blocksJSON string) []cagoblocks.ContentBlock {
	t.Helper()
	frames, _, err := transcript.ProjectMessages("conv", []*transcript_entity.Message{{
		SessionID: 100, Role: "assistant", Seq: 1, BlocksJSON: blocksJSON,
	}})
	require.NoError(t, err)

	svc := NewChat(&captureEmitter{}).(*chatSvc)
	sess := &chat_entity.Session{ID: 100}
	tr := &turnRun{
		svc: svc, sess: sess,
		be: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		},
		acc:     turn.New(),
		turnCtx: svc.newTurnContext(&chat_entity.Message{ID: 9001, SessionID: 100}, sess, "chat:100:9001", "claudecode", 0),
		stream:  "chat:100:9001",
	}
	for i, frame := range frames {
		data, err := protowire.MarshalEventNotification(frame.ConversationID, int64(i+1), frame.Event, false)
		require.NoError(t, err)
		n, _, err := protowire.UnmarshalEventNotification(data)
		require.NoError(t, err)
		if _, isDone := n.Event.(agentruntime.Done); isDone {
			continue
		}
		tr.applyDurable(context.Background(), n.Event)
	}
	return tr.acc.Snapshot()
}

// Given agentred 落库的一条 assistant 消息:一条 shell 调用(含嵌套步骤)和绑上去的
// agrctl subagent_state 卡,
// When 桌面端回放它的持久帧,
// Then 卡片带着全部字段和嵌套步骤还原出来。
func TestApplyDurable_GivenRemoteAgrctlCard_ThenDesktopRestoresCardWithNestedSteps(t *testing.T) {
	state, err := json.Marshal(transcriptblocks.SubagentStateBlock{
		ParentToolCallID: "T", Kind: agentruntime.SubagentKindAgrctl, Description: "写测试", Status: "completed",
		Summary: "exit 0", Origin: agentruntime.SubagentOriginAgrctl, ChildSessionID: 77, Isolated: true,
		FinalText: "全部通过", ToolUses: 2, Model: "m-1",
	})
	require.NoError(t, err)
	got := replayDurable(t, `[`+
		`{"type":"tool_use","data":{"id":"T","name":"Bash","input":{"command":"agrctl send --wait"}}},`+
		`{"type":"nested_tool_use","data":{"id":"n1","name":"Read","input":{"path":"a.go"},"parent_tool_call_id":"T"}},`+
		`{"type":"nested_tool_result","data":{"tool_call_id":"n1","content":"ok","parent_tool_call_id":"T"}},`+
		`{"type":"tool_result","data":{"tool_use_id":"T","content":[{"type":"text","data":{"text":"全部通过"}}]}},`+
		`{"type":"subagent_state","data":`+string(state)+`}]`)

	types := make([]string, 0, len(got))
	var card transcriptblocks.SubagentStateBlock
	for _, b := range got {
		types = append(types, b.Type())
		switch v := b.(type) {
		case *transcriptblocks.SubagentStateBlock:
			card = *v
		case transcriptblocks.SubagentStateBlock:
			card = v
		}
	}
	assert.Contains(t, types, "nested_tool_use", "嵌套调用要还原")
	assert.Contains(t, types, "nested_tool_result", "嵌套结果要还原")
	require.Contains(t, types, "subagent_state", "卡片要还原")
	assert.Equal(t, transcriptblocks.SubagentStateBlock{
		ParentToolCallID: "T", Kind: agentruntime.SubagentKindAgrctl, Description: "写测试", Status: "completed",
		Summary: "exit 0", Origin: agentruntime.SubagentOriginAgrctl, ChildSessionID: 77, Isolated: true,
		FinalText: "全部通过", ToolUses: 2, Model: "m-1",
	}, card)
}

func replayedSubagentCards(blocks []cagoblocks.ContentBlock) []transcriptblocks.SubagentStateBlock {
	var cards []transcriptblocks.SubagentStateBlock
	for _, b := range blocks {
		if v, ok := b.(*transcriptblocks.SubagentStateBlock); ok {
			cards = append(cards, *v)
		}
	}
	return cards
}

// Given 一张远端原生子代理卡(running,带 Summary 与 Runs,没有 agrctl 字段),
// When 桌面端回放,Then 同样还原成一张卡,状态与 Summary 不丢。
func TestApplyDurable_GivenRemoteNativeSubagentCard_ThenDesktopRestoresIt(t *testing.T) {
	cards := replayedSubagentCards(replayDurable(t, `[`+
		`{"type":"tool_use","data":{"id":"A","name":"Agent","input":{"description":"查"}}},`+
		`{"type":"subagent_state","data":{"parent_tool_call_id":"A","kind":"local_agent","description":"查","status":"running","summary":"进行中","runs":[{"id":"r1","agent":"explorer","status":"running"}]}}]`))

	require.Len(t, cards, 1)
	assert.Equal(t, "A", cards[0].ParentToolCallID)
	assert.Equal(t, "running", cards[0].Status)
	assert.Equal(t, "进行中", cards[0].Summary)
	assert.Equal(t, "explorer", cards[0].Runs[0].Agent)
}

// Given 一帧原生(非 agrctl)subagent_state 对应的发起调用不在这条消息里,而桌面端库里也
// 找不到那张卡,When 桌面端回放,Then 不凭空在本轮长出一张孤儿卡 —— 它交回 dispatcher 走
// 原有路径。库里找得到时写回原消息,见下文「原生卡」一节。
func TestApplyDurable_GivenSubagentStateWithoutItsToolUse_ThenNoOrphanCard(t *testing.T) {
	store := registerCardMessages(t)

	cards := replayedSubagentCards(replayDurable(t, `[`+
		`{"type":"subagent_state","data":{"parent_tool_call_id":"EARLIER","kind":"local_bash","status":"completed"}}]`))

	assert.Empty(t, cards)
	assert.Equal(t, 1, store.finds, "去库里找过原消息")
}

// ── tool_use 在更早消息里的 agrctl 卡(V16)───────────────────────────────────────────
//
// 父轮结束后 agentred 改写原消息里那张卡,把变化的块以新 seq 的持久帧发来。帧不带消息归属:
// 桌面端此刻没有进行中的轮时它们进补齐轮(autonomousTurnRun),有时进当前那一轮(turnRun)。
// 两条路都必须把它们写回卡所在的那条原消息,而不是在本轮长出块。

const (
	earlierSessionID = int64(100)
	earlierMessageID = int64(6300)
)

// earlierCardMessage 是库里那条更早的消息(卡所在处)的替身:定位、读-改-写卡片、追加子块
// 都在它上面跑,与仓储的会话锁语义一致。
type earlierCardMessage struct {
	mu      sync.Mutex
	blocks  []storedBlock
	finds   int
	appends []string // 追加的子块:"<type>:<id>"
	findErr error
}

func (m *earlierCardMessage) card(t *testing.T) transcriptblocks.SubagentStateBlock {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range m.blocks {
		if b.Type == "subagent_state" {
			var sb transcriptblocks.SubagentStateBlock
			require.NoError(t, json.Unmarshal(b.Data, &sb))
			return sb
		}
	}
	t.Fatal("原消息里没有卡片")
	return transcriptblocks.SubagentStateBlock{}
}

func (m *earlierCardMessage) appended() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.appends...)
}

// registerEarlierCardMessage 把一条含 agrctl 卡 T 的更早消息注册成仓储:T 是一条后台 shell
// 调用,卡片 running,已有嵌套步骤 n1(调用 + 结果)。
func registerEarlierCardMessage(t *testing.T, card transcriptblocks.SubagentStateBlock) *earlierCardMessage {
	t.Helper()
	cardJSON, err := json.Marshal(card)
	require.NoError(t, err)
	store := &earlierCardMessage{}
	require.NoError(t, json.Unmarshal([]byte(`[`+
		`{"type":"tool_use","data":{"id":"T","name":"Bash","input":{"command":"agrctl send --wait","run_in_background":true}}},`+
		`{"type":"tool_result","data":{"tool_use_id":"T","content":[{"type":"text","data":{"text":"running in background"}}]}},`+
		`{"type":"subagent_state","data":`+string(cardJSON)+`},`+
		`{"type":"nested_tool_use","data":{"id":"n1","name":"Read","input":{"path":"a.go"},"parent_tool_call_id":"T"}},`+
		`{"type":"nested_tool_result","data":{"tool_call_id":"n1","content":"ok","parent_tool_call_id":"T"}}]`), &store.blocks))

	ctrl := gomock.NewController(t)
	repo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	repo.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), earlierSessionID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, toolCallID string) (*transcript_entity.Message, error) {
			store.mu.Lock()
			defer store.mu.Unlock()
			store.finds++
			if store.findErr != nil {
				return nil, store.findErr
			}
			if toolCallID != "T" {
				return nil, nil
			}
			body, err := json.Marshal(store.blocks)
			if err != nil {
				return nil, err
			}
			return &transcript_entity.Message{ID: earlierMessageID, SessionID: earlierSessionID, Role: "assistant", BlocksJSON: string(body)}, nil
		}).AnyTimes()
	repo.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), earlierSessionID, gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, sessionID int64, toolCallID, _ string) (*transcript_entity.Message, error) {
			return repo.FindAssistantBySubagentToolCallID(ctx, sessionID, toolCallID)
		}).AnyTimes()
	repo.EXPECT().PatchSubagentState(gomock.Any(), earlierSessionID, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, toolCallID string, mutate func(*transcriptblocks.SubagentStateBlock) bool) (bool, error) {
			store.mu.Lock()
			defer store.mu.Unlock()
			for i, b := range store.blocks {
				var sb transcriptblocks.SubagentStateBlock
				if b.Type != "subagent_state" || json.Unmarshal(b.Data, &sb) != nil || sb.ParentToolCallID != toolCallID {
					continue
				}
				if mutate(&sb) {
					data, err := json.Marshal(sb)
					if err != nil {
						return true, err
					}
					store.blocks[i].Data = data
				}
				return true, nil
			}
			return false, nil
		}).AnyTimes()
	repo.EXPECT().AppendSubagentChildren(gomock.Any(), earlierSessionID, "T", gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, _ string, childJSON string, ids []string) error {
			var children []storedBlock
			if err := json.Unmarshal([]byte(childJSON), &children); err != nil {
				return err
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			for _, c := range children {
				var id struct {
					ID         string `json:"id"`
					ToolCallID string `json:"tool_call_id"`
				}
				_ = json.Unmarshal(c.Data, &id)
				store.appends = append(store.appends, c.Type+":"+id.ID+id.ToolCallID)
			}
			store.blocks = append(store.blocks, children...)
			for i, b := range store.blocks {
				var sb transcriptblocks.SubagentStateBlock
				if b.Type != "subagent_state" || json.Unmarshal(b.Data, &sb) != nil {
					continue
				}
				for _, id := range ids {
					if !slices.Contains(sb.NestedToolCallIDs, id) {
						sb.NestedToolCallIDs = append(sb.NestedToolCallIDs, id)
					}
				}
				data, err := json.Marshal(sb)
				if err != nil {
					return err
				}
				store.blocks[i].Data = data
			}
			return nil
		}).AnyTimes()
	prev := transcript_repo.Message()
	transcript_repo.RegisterMessage(repo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })
	return store
}

// streamRecorder 记下每个实时事件连同它的流名。
type streamRecorder struct {
	mu     sync.Mutex
	events []recordedStreamEvent
}

type recordedStreamEvent struct {
	stream string
	ev     ChatStreamEvent
}

func (r *streamRecorder) Emit(_ context.Context, stream string, payload any) {
	if ev, ok := payload.(ChatStreamEvent); ok {
		r.mu.Lock()
		r.events = append(r.events, recordedStreamEvent{stream: stream, ev: ev})
		r.mu.Unlock()
	}
}

func (r *streamRecorder) of(kind ChatStreamEventKind) []recordedStreamEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []recordedStreamEvent
	for _, e := range r.events {
		if e.ev.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// durableRun 是消费持久帧的一轮:当前那一轮(turnRun)或补齐 / 自主续轮(autonomousTurnRun)。
type durableRun struct {
	name  string
	apply func(agentruntime.Event)
	acc   *turn.Accumulator
}

// durableRuns 交回两条 applyDurable 路径各一只,共用 svc。assistant 行留空:本轮的 checkpoint
// 不落库,本轮长没长出块看累加器。
func durableRuns(svc *chatSvc) []durableRun {
	sess := &chat_entity.Session{ID: earlierSessionID, ExecDeviceID: 7}
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   12,
			Type: "claudecode",
		},
	}
	tr := &turnRun{svc: svc, sess: sess, be: be, acc: turn.New(), stream: "chat:100:6600"}
	at := &autonomousTurnRun{svc: svc, sessionID: earlierSessionID, sess: sess, be: be, acc: turn.New(), stream: "chat:100:6600"}
	ctx := context.Background()
	return []durableRun{
		{name: "turnRun", acc: tr.acc, apply: func(ev agentruntime.Event) { tr.locked(func() { tr.applyDurable(ctx, ev) }) }},
		{name: "autonomousTurnRun", acc: at.acc, apply: func(ev agentruntime.Event) { at.applyDurable(ctx, ev) }},
	}
}

func runningBackgroundAgrctlCard() transcriptblocks.SubagentStateBlock {
	return transcriptblocks.SubagentStateBlock{
		ParentToolCallID: "T", Kind: agentruntime.SubagentKindLocalBash, TaskID: "bg-1", Description: "agrctl send",
		Status: "running", Origin: agentruntime.SubagentOriginAgrctl, ChildSessionID: 77, ToolUses: 1,
		NestedToolCallIDs: []string{"n1"}, Mode: "single",
		Runs: []agentruntime.SubagentRun{{ID: "agrctl", Agent: "reviewer", Task: "审一下", Status: "running"}},
	}
}

// Given 一张 agrctl 后台卡在更早那条消息里(running,已有嵌套步骤 n1),
// When agentred 改写它后发来的持久帧到达(CLI 判的 failed 快照、模型、重复的 n1、新的 n2),
// Then 原消息里那张卡被改成 failed(单运行快照跟着翻)、n2 只追加一次、实时卡片事件发出,
// 本轮一块都不长。
func TestApplyDurable_GivenAgrctlCardInAnEarlierMessage_WhenRewriteFramesArrive_ThenTheOriginalCardIsPatched(t *testing.T) {
	for _, idx := range []int{0, 1} {
		rec := &streamRecorder{}
		svc := NewChat(rec).(*chatSvc)
		run := durableRuns(svc)[idx]
		t.Run(run.name, func(t *testing.T) {
			store := registerEarlierCardMessage(t, runningBackgroundAgrctlCard())
			snapshot := runningBackgroundAgrctlCard()
			snapshot.Status, snapshot.Summary, snapshot.FinalText, snapshot.ToolUses = "failed", "exit 1", "构建失败", 2
			snapshot.Runs = []agentruntime.SubagentRun{{ID: "agrctl", Agent: "reviewer", Task: "审一下", Status: "failed", ErrorMessage: "构建失败", ToolUses: 2}}

			for _, ev := range []agentruntime.Event{
				agentruntime.SubagentDone{ToolCallID: "T", Info: agentruntime.SubagentInfo{
					TaskID: snapshot.TaskID, Kind: snapshot.Kind, TaskDescription: snapshot.Description, Status: snapshot.Status,
					Summary: snapshot.Summary, Mode: snapshot.Mode, Runs: snapshot.Runs, ToolUses: snapshot.ToolUses,
					Origin: snapshot.Origin, ChildSessionID: snapshot.ChildSessionID, FinalText: snapshot.FinalText,
				}},
				agentruntime.SubagentModel{ToolCallID: "T", Model: "m-1"},
				agentruntime.ToolCall{ID: "n1", Name: "Read", Input: json.RawMessage(`{"path":"a.go"}`), ParentToolCallID: "T"},
				agentruntime.ToolResult{ToolCallID: "n1", Content: "ok", ParentToolCallID: "T"},
				agentruntime.ToolCall{ID: "n2", Name: "Bash", Input: json.RawMessage(`{"command":"make"}`), ParentToolCallID: "T"},
				agentruntime.ToolResult{ToolCallID: "n2", Content: "exit 1", IsError: true, ParentToolCallID: "T"},
				agentruntime.ToolResult{ToolCallID: "n2", Content: "exit 1", IsError: true, ParentToolCallID: "T"},
			} {
				run.apply(ev)
			}

			card := store.card(t)
			assert.Equal(t, "failed", card.Status, "CLI 判的终态落到原卡上")
			assert.Equal(t, "构建失败", card.FinalText)
			assert.Equal(t, "exit 1", card.Summary)
			assert.Equal(t, 2, card.ToolUses)
			assert.Equal(t, "m-1", card.Model)
			require.Len(t, card.Runs, 1)
			assert.Equal(t, "failed", card.Runs[0].Status, "单运行快照跟着翻")
			assert.Equal(t, "reviewer", card.Runs[0].Agent)
			assert.Equal(t, []string{"n1", "n2"}, card.NestedToolCallIDs, "既有的嵌套索引不被快照抹掉,n2 只记一次")
			assert.Equal(t, []string{"nested_tool_use:n2", "nested_tool_result:n2"}, store.appended(),
				"只追加新的嵌套步骤,重复投递的不再落块")
			assert.Empty(t, run.acc.Snapshot(), "本轮(追帧那一行)不长任何块")

			started := rec.of(StreamSubagentActivityStarted)
			require.NotEmpty(t, started, "告诉打开着的界面:原消息里的卡又有活动")
			assert.Equal(t, earlierMessageID, started[0].ev.LaunchMessageID)
			assert.Equal(t, "T", started[0].ev.ToolCallID)
			var failed bool
			for _, e := range rec.of(StreamSubagentDone) {
				if e.stream == AutonomousStreamName(earlierSessionID) && e.ev.ToolCallID == "T" &&
					e.ev.Subagent != nil && e.ev.Subagent.Status == "failed" {
					failed = true
				}
			}
			assert.True(t, failed, "实时卡片事件带着 failed 发到会话级流")
		})
	}
}

// Given 补齐轮把卡所在的整条消息重放上来(桌面端重启前没见过这些 seq),
// When 自主续轮那一路回放, Then 卡片在本轮原位还原,与当前那一轮的回放一致。
func TestApplyDurable_GivenCatchUpReplaysTheWholeCardMessage_ThenTheAutonomousRunRestoresTheCardInPlace(t *testing.T) {
	state, err := json.Marshal(transcriptblocks.SubagentStateBlock{
		ParentToolCallID: "T", Kind: agentruntime.SubagentKindLocalBash, Description: "agrctl send", Status: "failed",
		Origin: agentruntime.SubagentOriginAgrctl, ChildSessionID: 77, FinalText: "构建失败",
	})
	require.NoError(t, err)
	frames, _, err := transcript.ProjectMessages("conv", []*transcript_entity.Message{{
		SessionID: earlierSessionID, Role: "assistant", Seq: 1, BlocksJSON: `[` +
			`{"type":"tool_use","data":{"id":"T","name":"Bash","input":{"command":"agrctl send --wait"}}},` +
			`{"type":"subagent_state","data":` + string(state) + `}]`,
	}})
	require.NoError(t, err)

	run := durableRuns(NewChat(&captureEmitter{}).(*chatSvc))[1]
	for _, frame := range frames {
		if _, isDone := frame.Event.(agentruntime.Done); !isDone {
			run.apply(frame.Event)
		}
	}

	cards := replayedSubagentCards(run.acc.Snapshot())
	require.Len(t, cards, 1)
	assert.Equal(t, "failed", cards[0].Status)
	assert.Equal(t, "构建失败", cards[0].FinalText)
	assert.Equal(t, agentruntime.SubagentOriginAgrctl, cards[0].Origin)
}

// Given 定位原消息失败(仓储出错),When 这张 agrctl 卡的嵌套步骤到达,
// Then 它不落进本轮,并记一条 warn —— 缺一步好过在别的消息里长出一块无主步骤。
func TestApplyDurable_GivenEarlierCardLookupFails_ThenTheFrameStaysOutOfThisTurn(t *testing.T) {
	logs := observeChatLogs(t)
	store := registerEarlierCardMessage(t, runningBackgroundAgrctlCard())
	store.findErr = errors.New("database is locked")
	run := durableRuns(NewChat(&captureEmitter{}).(*chatSvc))[1]

	run.apply(agentruntime.ToolCall{ID: "n2", Name: "Bash", ParentToolCallID: "T"})

	assert.Empty(t, run.acc.Snapshot())
	assert.Empty(t, store.appended())
	assert.NotZero(t, logs.FilterLevelExact(zapcore.WarnLevel).Len())
}

// Given 卡所在的那条消息恰是进行中这一轮的前一个分段(插话把这一轮切成了两行,这一轮的流仍
// 以第一行命名),When 改写帧到达, Then 原卡照样改写,但不对这一轮自己的流发活动起止 ——
// 那会让前端把还在跑的这一轮当成结束。
func TestApplyDurable_GivenCardInAnEarlierSegmentOfThisTurn_ThenTheLiveStreamIsNotClosed(t *testing.T) {
	store := registerEarlierCardMessage(t, runningBackgroundAgrctlCard())
	rec := &streamRecorder{}
	svc := NewChat(rec).(*chatSvc)
	live := StreamName(earlierSessionID, earlierMessageID)
	tr := &turnRun{
		svc: svc, sess: &chat_entity.Session{ID: earlierSessionID, ExecDeviceID: 7},
		be: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: "claudecode",
			},
		}, acc: turn.New(), stream: live,
	}

	tr.locked(func() {
		tr.applyDurable(context.Background(), agentruntime.ToolCall{ID: "n2", Name: "Bash", ParentToolCallID: "T"})
	})

	assert.Equal(t, []string{"nested_tool_use:n2"}, store.appended())
	assert.Empty(t, tr.acc.Snapshot())
	assert.Empty(t, rec.of(StreamSubagentActivityStarted))
	assert.Empty(t, rec.of(StreamDone), "这一轮还在跑")
	assert.Empty(t, rec.of(StreamAutonomousFinished), "这一轮还在跑")
}

// Given 更早那条消息里是一张原生后台子代理卡(不是 agrctl 卡),
// When 它的嵌套步骤一帧帧到达, Then 它们照旧走原有路径(原卡不被改写),且这一轮只为它查一次库。
func TestApplyDurable_GivenNativeCardInAnEarlierMessage_ThenItsFramesKeepTheExistingPathAndAreLookedUpOnce(t *testing.T) {
	native := runningBackgroundAgrctlCard()
	native.Origin, native.Kind, native.Mode, native.Runs = "", agentruntime.SubagentKindLocalAgent, "", nil
	store := registerEarlierCardMessage(t, native)
	run := durableRuns(NewChat(&captureEmitter{}).(*chatSvc))[1]

	run.apply(agentruntime.ToolCall{ID: "n2", Name: "Bash", ParentToolCallID: "T"})
	run.apply(agentruntime.ToolCall{ID: "n3", Name: "Read", ParentToolCallID: "T"})

	assert.Empty(t, store.appended())
	assert.Equal(t, "running", store.card(t).Status)
	assert.Len(t, run.acc.Snapshot(), 2, "原生卡的帧行为不变")
	assert.Equal(t, 1, store.finds)
}

// Given 卡所在的那条消息正是一轮还没收尾的当前那一行(那一轮还在 activeTurns 里,收尾那一发
// 整条落库还没做),When agentred 的改写帧经补齐轮到达,
// Then 写回等那一轮整条落库之后才改卡 —— 否则收尾那一发会把改好的卡整条覆盖回去(R4)。
// 当前那一轮的行若不是卡所在的消息,写回不等。
func TestApplyDurable_GivenTheCardMessagesTurnIsStillFinalizing_ThenWriteBackWaitsForItsFinalSave(t *testing.T) {
	failed := agentruntime.SubagentDone{ToolCallID: "T", Info: agentruntime.SubagentInfo{
		TaskID: "bg-1", Kind: agentruntime.SubagentKindLocalBash, TaskDescription: "agrctl send", Status: "failed",
		Origin: agentruntime.SubagentOriginAgrctl, ChildSessionID: 77, Mode: "single",
		Runs: []agentruntime.SubagentRun{{ID: "agrctl", Agent: "reviewer", Task: "审一下", Status: "failed"}},
	}}
	finalizing := func(svc *chatSvc, rowID int64) *turnRun {
		parent := &turnRun{
			svc: svc, sess: &chat_entity.Session{ID: earlierSessionID, ExecDeviceID: 7},
			assistantMsg: &chat_entity.Message{ID: rowID, SessionID: earlierSessionID},
		}
		svc.activeTurns.Store(earlierSessionID, parent)
		return parent
	}
	applyAsync := func(run durableRun) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			run.apply(failed)
		}()
		return done
	}

	t.Run("卡在那一轮当前那一行里:等它整条落库", func(t *testing.T) {
		store := registerEarlierCardMessage(t, runningBackgroundAgrctlCard())
		svc := NewChat(&captureEmitter{}).(*chatSvc)
		parent := finalizing(svc, earlierMessageID)

		done := applyAsync(durableRuns(svc)[1])
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
		assert.Equal(t, "running", store.card(t).Status, "那一轮整条落库之前不改卡")

		parent.markPersisted()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("那一轮落库之后写回仍没完成")
		}
		assert.Equal(t, "failed", store.card(t).Status)
	})

	t.Run("那一轮当前那一行是别的消息:不等", func(t *testing.T) {
		store := registerEarlierCardMessage(t, runningBackgroundAgrctlCard())
		svc := NewChat(&captureEmitter{}).(*chatSvc)
		finalizing(svc, earlierMessageID+1)

		select {
		case <-applyAsync(durableRuns(svc)[1]):
		case <-time.After(5 * time.Second):
			t.Fatal("写回在等一轮与这张卡无关的收尾")
		}
		assert.Equal(t, "failed", store.card(t).Status)
	})
}

// ── tool_use 在更早消息里的原生卡 ─────────────────────────────────────────────────────
//
// agentred 在发起它的那一轮结束后改写一张原生卡(后台任务在别的轮完成、agent 退出 / 重启时
// 收尾),变化的卡以新 seq 的 SubagentDone 持久帧发来。桌面端在线时、重连补齐时、重启后
// 补齐时都经同一条 applyDurable 到达:写回原消息里那张卡,连同桌面端按 task_id 重新叫起过的
// 那张更早的卡,并让后台运行集合跟上;这一轮自己不长块。

// sessionCardMessage 是会话里一条 assistant 消息的块。
type sessionCardMessage struct {
	id     int64
	seq    int
	blocks []storedBlock
}

// sessionCards 是一条会话里几条消息的仓储替身:按 tool_call_id 定位卡所在的消息、读-改-写
// 卡片、取消息元数据与按类型补块,与仓储的会话锁语义一致。
type sessionCards struct {
	mu      sync.Mutex
	msgs    []*sessionCardMessage
	finds   int
	patches []string // 真的改写过的卡:tool_call_id
	// ledger 是这条会话的帧编号台账:改写过的卡在这里取新的持久序号。
	ledger *fakeFrameSeqLedger
}

// allocated 交回台账里给 messageID 那条消息第 blockIdx 块取过的号。
func (s *sessionCards) allocated(messageID int64, blockIdx int) []int64 {
	s.ledger.mu.Lock()
	defer s.ledger.mu.Unlock()
	var out []int64
	for _, row := range s.ledger.rows {
		if row.MessageID == messageID && row.BlockIdx == blockIdx {
			out = append(out, row.Seq)
		}
	}
	return out
}

func (s *sessionCards) card(t *testing.T, toolCallID string) transcriptblocks.SubagentStateBlock {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.msgs {
		for _, b := range m.blocks {
			var sb transcriptblocks.SubagentStateBlock
			if b.Type == "subagent_state" && json.Unmarshal(b.Data, &sb) == nil && sb.ParentToolCallID == toolCallID {
				return sb
			}
		}
	}
	t.Fatalf("库里没有卡 %s", toolCallID)
	return transcriptblocks.SubagentStateBlock{}
}

// cardOf 交回 messageID 那条消息里的卡 toolCallID(同一会话里几张卡可能共用一个 tool_call_id)。
func (s *sessionCards) cardOf(t *testing.T, messageID int64, toolCallID string) transcriptblocks.SubagentStateBlock {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.msgs {
		if m.id != messageID {
			continue
		}
		for _, b := range m.blocks {
			var sb transcriptblocks.SubagentStateBlock
			if b.Type == "subagent_state" && json.Unmarshal(b.Data, &sb) == nil && sb.ParentToolCallID == toolCallID {
				return sb
			}
		}
	}
	t.Fatalf("消息 %d 里没有卡 %s", messageID, toolCallID)
	return transcriptblocks.SubagentStateBlock{}
}

// newestFirst 交回新消息在前的消息,与仓储按 tool_call_id 定位时的顺序一致(调用方持锁)。
func (s *sessionCards) newestFirst() []*sessionCardMessage {
	out := slices.Clone(s.msgs)
	slices.SortFunc(out, func(a, b *sessionCardMessage) int { return cmp.Compare(b.id, a.id) })
	return out
}

// route 与仓储按 tool_call_id 定位同一规则(transcripthandlers.RouteSharedCard):交回状态为 update
// 的改写会落到的那张卡所在的消息;located 报告有没有这个 tool_call_id 的卡(调用方持锁)。
func (s *sessionCards) route(toolCallID, update string) (msg *sessionCardMessage, located bool) {
	var hosts []*sessionCardMessage
	var statuses []string
	for _, m := range s.newestFirst() {
		for _, b := range m.blocks {
			var sb transcriptblocks.SubagentStateBlock
			if b.Type == "subagent_state" && json.Unmarshal(b.Data, &sb) == nil && sb.ParentToolCallID == toolCallID {
				hosts = append(hosts, m)
				statuses = append(statuses, sb.Status)
			}
		}
	}
	if i := transcripthandlers.RouteSharedCard(statuses, update); i >= 0 {
		return hosts[i], true
	}
	return nil, len(hosts) > 0
}

// patchIn 在 m 里按 toolCallID 读-改-写那张卡,交回是否找到了它(调用方持锁)。
func (s *sessionCards) patchIn(m *sessionCardMessage, toolCallID string, mutate func(*transcriptblocks.SubagentStateBlock) bool) (bool, error) {
	for i, b := range m.blocks {
		var sb transcriptblocks.SubagentStateBlock
		if b.Type != "subagent_state" || json.Unmarshal(b.Data, &sb) != nil || sb.ParentToolCallID != toolCallID {
			continue
		}
		if mutate(&sb) {
			data, err := json.Marshal(sb)
			if err != nil {
				return true, err
			}
			m.blocks[i].Data = data
			s.patches = append(s.patches, toolCallID)
		}
		return true, nil
	}
	return false, nil
}

func (s *sessionCards) patched() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.patches...)
}

func (s *sessionCards) entity(m *sessionCardMessage, withBlocks bool) (*transcript_entity.Message, error) {
	out := &transcript_entity.Message{ID: m.id, SessionID: earlierSessionID, Role: "assistant", Seq: m.seq}
	if withBlocks {
		body, err := json.Marshal(m.blocks)
		if err != nil {
			return nil, err
		}
		out.BlocksJSON = string(body)
	}
	return out, nil
}

// cardMessage 造一条消息:一次后台调用 toolCallID(name 是工具名)加它的卡。
func cardMessage(t *testing.T, id int64, seq int, name string, card transcriptblocks.SubagentStateBlock) *sessionCardMessage {
	t.Helper()
	cardJSON, err := json.Marshal(card)
	require.NoError(t, err)
	m := &sessionCardMessage{id: id, seq: seq}
	require.NoError(t, json.Unmarshal([]byte(`[`+
		`{"type":"tool_use","data":{"id":"`+card.ParentToolCallID+`","name":"`+name+`","input":{"run_in_background":true}}},`+
		`{"type":"subagent_state","data":`+string(cardJSON)+`}]`), &m.blocks))
	return m
}

// registerCardMessages 把 msgs 注册成会话 earlierSessionID 的消息仓储。每条消息都已发布过:
// 台账里有它开头那一帧(调用那一块)的号,轮外改写才会给变了的帧另取新号。
func registerCardMessages(t *testing.T, msgs ...*sessionCardMessage) *sessionCards {
	t.Helper()
	store := &sessionCards{msgs: msgs, ledger: &fakeFrameSeqLedger{}}
	for i, m := range msgs {
		store.ledger.rows = append(store.ledger.rows, transcript_repo.FrameSeqRow{
			SessionID: earlierSessionID, MessageID: m.id, Seq: int64(i + 1)})
	}
	ctrl := gomock.NewController(t)
	repo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	repo.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*transcript_entity.Message, error) {
			store.mu.Lock()
			defer store.mu.Unlock()
			for _, m := range store.msgs {
				if m.id == id {
					return store.entity(m, true)
				}
			}
			return nil, nil
		}).AnyTimes()
	repo.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), earlierSessionID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, toolCallID string) (*transcript_entity.Message, error) {
			store.mu.Lock()
			defer store.mu.Unlock()
			store.finds++
			if m, _ := store.route(toolCallID, ""); m != nil {
				return store.entity(m, true)
			}
			return nil, nil
		}).AnyTimes()
	repo.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), earlierSessionID, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, toolCallID, update string) (*transcript_entity.Message, error) {
			store.mu.Lock()
			defer store.mu.Unlock()
			if m, _ := store.route(toolCallID, update); m != nil {
				return store.entity(m, true)
			}
			return nil, nil
		}).AnyTimes()
	patchFor := func(toolCallID, update string, mutate func(*transcriptblocks.SubagentStateBlock) bool) (bool, error) {
		store.mu.Lock()
		defer store.mu.Unlock()
		m, located := store.route(toolCallID, update)
		if m == nil {
			return located, nil
		}
		return store.patchIn(m, toolCallID, mutate)
	}
	repo.EXPECT().PatchSubagentState(gomock.Any(), earlierSessionID, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, toolCallID string, mutate func(*transcriptblocks.SubagentStateBlock) bool) (bool, error) {
			return patchFor(toolCallID, "", mutate)
		}).AnyTimes()
	repo.EXPECT().PatchSubagentStateFor(gomock.Any(), earlierSessionID, gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, toolCallID, update string, mutate func(*transcriptblocks.SubagentStateBlock) bool) (bool, error) {
			return patchFor(toolCallID, update, mutate)
		}).AnyTimes()
	repo.EXPECT().ListMeta(gomock.Any(), earlierSessionID).DoAndReturn(
		func(_ context.Context, _ int64) ([]*transcript_entity.Message, error) {
			store.mu.Lock()
			defer store.mu.Unlock()
			out := make([]*transcript_entity.Message, 0, len(store.msgs))
			for _, m := range store.msgs {
				e, err := store.entity(m, false)
				if err != nil {
					return nil, err
				}
				out = append(out, e)
			}
			return out, nil
		}).AnyTimes()
	repo.EXPECT().FillBlocksByType(gomock.Any(), gomock.Any(), []string{"subagent_state"}).DoAndReturn(
		func(_ context.Context, msgs []*transcript_entity.Message, _ []string) error {
			store.mu.Lock()
			defer store.mu.Unlock()
			for _, want := range msgs {
				for _, m := range store.msgs {
					if m.id != want.ID {
						continue
					}
					var only []storedBlock
					for _, b := range m.blocks {
						if b.Type == "subagent_state" {
							only = append(only, b)
						}
					}
					body, err := json.Marshal(only)
					if err != nil {
						return err
					}
					want.BlocksJSON = string(body)
				}
			}
			return nil
		}).AnyTimes()
	prev, prevFrameSeq := transcript_repo.Message(), transcript_repo.FrameSeq()
	transcript_repo.RegisterMessage(repo)
	transcript_repo.RegisterFrameSeq(store.ledger)
	t.Cleanup(func() {
		transcript_repo.RegisterMessage(prev)
		transcript_repo.RegisterFrameSeq(prevFrameSeq)
	})
	return store
}

func nativeBackgroundCard(toolCallID, taskID, status string) transcriptblocks.SubagentStateBlock {
	return transcriptblocks.SubagentStateBlock{
		ParentToolCallID: toolCallID, Kind: agentruntime.SubagentKindLocalAgent, TaskID: taskID,
		Description: "查资料", Status: status, ToolUses: 3,
	}
}

// snapshotOf 是 agentred 改写那张卡之后发来的持久帧。
func snapshotOf(card transcriptblocks.SubagentStateBlock) agentruntime.SubagentDone {
	return agentruntime.SubagentDone{ToolCallID: card.ParentToolCallID, Info: agentruntime.SubagentInfo{
		TaskID: card.TaskID, Kind: card.Kind, TaskDescription: card.Description, Status: card.Status,
		Summary: card.Summary, ToolUses: card.ToolUses, Runs: card.Runs,
	}}
}

// sessionDoneStatuses 收集会话级流上每张卡收到的 subagent_done 状态。
func sessionDoneStatuses(rec *streamRecorder) map[string][]string {
	out := map[string][]string{}
	for _, e := range rec.of(StreamSubagentDone) {
		if e.stream == AutonomousStreamName(earlierSessionID) && e.ev.Subagent != nil {
			out[e.ev.ToolCallID] = append(out[e.ev.ToolCallID], e.ev.Subagent.Status)
		}
	}
	return out
}

// Given 一张原生后台子代理卡在更早那条消息里(running,在后台运行集合里),
// When agentred 把它改成已停止后发来的持久帧到达(当前那一轮、补齐 / 自主续轮两条路),
// Then 原消息里那张卡被改写、打开着的界面收到它的状态、它离开后台运行集合,本轮一块都不长。
func TestApplyDurable_GivenNativeCardInAnEarlierMessage_WhenItsSnapshotArrives_ThenTheOriginalCardIsUpdated(t *testing.T) {
	for _, idx := range []int{0, 1} {
		rec := &streamRecorder{}
		svc := NewChat(rec).(*chatSvc)
		run := durableRuns(svc)[idx]
		t.Run(run.name, func(t *testing.T) {
			store := registerCardMessages(t, cardMessage(t, earlierMessageID, 4, "Agent", nativeBackgroundCard("A", "t-1", "running")))
			svc.addBgRunning(earlierSessionID, "A")
			canceled := nativeBackgroundCard("A", "t-1", "canceled")

			run.apply(snapshotOf(canceled))

			card := store.card(t, "A")
			assert.Equal(t, "canceled", card.Status, "agentred 的结果落到原卡上")
			assert.Equal(t, 3, card.ToolUses)
			assert.Empty(t, run.acc.Snapshot(), "本轮(追帧那一行)不长任何块:没有空白回复,也没有新卡")
			assert.Equal(t, []string{"canceled"}, sessionDoneStatuses(rec)["A"], "打开着的界面跟着变")
			assert.False(t, svc.bgRunningActive(earlierSessionID), "离开后台运行集合")
			assert.Len(t, store.allocated(earlierMessageID, 1), 1,
				"改写过的卡取了一个新的持久序号,网页与 server 的会话副本才看得到")
		})
	}
}

// Given 原卡已是 agentred 发来的那一份(重复投递),When 同一帧再到, Then 不再改写、不再通知界面。
func TestApplyDurable_GivenTheSameNativeSnapshotTwice_ThenTheSecondChangesNothing(t *testing.T) {
	rec := &streamRecorder{}
	svc := NewChat(rec).(*chatSvc)
	store := registerCardMessages(t, cardMessage(t, earlierMessageID, 4, "Agent", nativeBackgroundCard("A", "t-1", "running")))
	run := durableRuns(svc)[1]
	frame := snapshotOf(nativeBackgroundCard("A", "t-1", "canceled"))

	run.apply(frame)
	run.apply(frame)

	assert.Equal(t, []string{"A"}, store.patched())
	assert.Equal(t, []string{"canceled"}, sessionDoneStatuses(rec)["A"])
	assert.Len(t, store.allocated(earlierMessageID, 1), 1, "第二次内容没变,不再取号")
}

// Given 桌面端在后一轮按 task_id 把更早那张卡 A 重新叫起(running,带恢复记录),agentred 那边
// 恢复段是后一条消息里的卡 B(同一个 task_id),
// When agentred 把 B 改成已停止的持久帧到达,
// Then B 与 A 都改成已停止(A 的恢复记录不丢),界面两张都收到,A 离开后台运行集合。
func TestApplyDurable_GivenTheDesktopResumedAnEarlierCard_WhenTheResumedSegmentsCardChanges_ThenBothCardsFollow(t *testing.T) {
	rec := &streamRecorder{}
	svc := NewChat(rec).(*chatSvc)
	reopened := nativeBackgroundCard("A", "t-1", "running")
	reopened.Resumes = []transcriptblocks.SubagentInterruption{{Status: "completed", Summary: "第一段"}}
	store := registerCardMessages(t,
		cardMessage(t, earlierMessageID-1, 2, "Agent", reopened),
		cardMessage(t, earlierMessageID, 4, "SendMessage", nativeBackgroundCard("B", "t-1", "running")),
	)
	svc.addBgRunning(earlierSessionID, "A")
	run := durableRuns(svc)[1]

	run.apply(snapshotOf(nativeBackgroundCard("B", "t-1", "canceled")))

	assert.Equal(t, "canceled", store.card(t, "B").Status)
	a := store.card(t, "A")
	assert.Equal(t, "canceled", a.Status, "桌面端重新叫起的那张卡跟着收尾")
	assert.Equal(t, reopened.Resumes, a.Resumes, "恢复记录原样保留")
	statuses := sessionDoneStatuses(rec)
	assert.Equal(t, []string{"canceled"}, statuses["A"])
	assert.Equal(t, []string{"canceled"}, statuses["B"])
	assert.False(t, svc.bgRunningActive(earlierSessionID))
	assert.Empty(t, run.acc.Snapshot())
	assert.Len(t, store.allocated(earlierMessageID, 1), 1, "B 的卡取了新号")
	assert.Len(t, store.allocated(earlierMessageID-1, 1), 1, "跟着收尾的 A 的卡也取了新号")
}

// Given 同一个 task_id 还有别的卡,When 一张卡的持久帧到达,
// Then 已有结果的更早卡、后面消息里的卡、agrctl 卡都不动 —— 跟着走的只有更早消息里还没有
// 结果的那张。
func TestApplyDurable_GivenOtherCardsShareTheTaskID_ThenOnlyAnEarlierOpenNativeCardFollows(t *testing.T) {
	agrctl := nativeBackgroundCard("G", "t-1", "running")
	agrctl.Origin = agentruntime.SubagentOriginAgrctl
	store := registerCardMessages(t,
		cardMessage(t, earlierMessageID-2, 1, "Bash", agrctl),
		cardMessage(t, earlierMessageID-1, 2, "Agent", nativeBackgroundCard("A", "t-1", "completed")),
		cardMessage(t, earlierMessageID, 4, "SendMessage", nativeBackgroundCard("B", "t-1", "running")),
		cardMessage(t, earlierMessageID+1, 6, "SendMessage", nativeBackgroundCard("C", "t-1", "running")),
	)
	run := durableRuns(NewChat(&captureEmitter{}).(*chatSvc))[1]

	run.apply(snapshotOf(nativeBackgroundCard("B", "t-1", "canceled")))

	assert.Equal(t, "canceled", store.card(t, "B").Status)
	assert.Equal(t, "completed", store.card(t, "A").Status, "已有结果的不被改写")
	assert.Equal(t, "running", store.card(t, "C").Status, "后面消息里的那张可能属于新进程,不动")
	assert.Equal(t, "running", store.card(t, "G").Status, "agrctl 卡按它自己的规则")
	assert.Equal(t, []string{"B"}, store.patched())
}

// ── 同一会话里几张卡共用一个 tool_call_id ─────────────────────────────────────────────
//
// 持久帧不带块的归属,只带 tool_call_id。几张卡共用它时(常见的是一张已完成、一张仍在运行中),
// 帧落到能合法接住它的那张:优先最新的还没有结果的卡;收尾一类的结果(已停止、结果未知)不改写
// 已有结果的卡;明确的结果(已完成、失败)仍可替换「已停止」「结果未知」。只有一张卡时照旧。

// Given 更早那条消息里一张仍在运行中的卡 A,后一条消息里一张已完成、也叫 A 的卡,
// When agentred 把更早那张收尾成已停止的持久帧到达,
// Then 已完成的那张不被改写,还在运行中的那张收尾;只有它所在的消息取新号,界面只收到一次。
func TestApplyDurable_GivenCardsShareTheToolCallID_WhenASettleSnapshotArrives_ThenTheOpenCardTakesItAndTheCompletedOneIsKept(t *testing.T) {
	rec := &streamRecorder{}
	svc := NewChat(rec).(*chatSvc)
	older, newer := earlierMessageID-1, earlierMessageID
	store := registerCardMessages(t,
		cardMessage(t, older, 2, "Agent", nativeBackgroundCard("A", "t-1", "running")),
		cardMessage(t, newer, 4, "Agent", nativeBackgroundCard("A", "t-1", "completed")),
	)
	run := durableRuns(svc)[1]

	run.apply(snapshotOf(nativeBackgroundCard("A", "t-1", "canceled")))

	assert.Equal(t, "completed", store.cardOf(t, newer, "A").Status, "已有结果的卡不被改写")
	assert.Equal(t, "canceled", store.cardOf(t, older, "A").Status, "还在运行中的那张收尾")
	assert.Equal(t, []string{"canceled"}, sessionDoneStatuses(rec)["A"])
	assert.Len(t, store.allocated(older, 1), 1, "改过的那张卡取新号")
	assert.Empty(t, store.allocated(newer, 1), "没改的那张不取号")
	assert.Empty(t, run.acc.Snapshot())
}

// Given 共用 A 的两张卡都已有结果(新的已完成、旧的已停止),
// When 又到一帧收尾成已停止的持久帧, Then 哪张都不改写、不通知界面、不取号。
func TestApplyDurable_GivenCardsShareTheToolCallIDAndAllHaveResults_WhenASettleSnapshotArrives_ThenNothingIsRewritten(t *testing.T) {
	rec := &streamRecorder{}
	svc := NewChat(rec).(*chatSvc)
	older, newer := earlierMessageID-1, earlierMessageID
	store := registerCardMessages(t,
		cardMessage(t, older, 2, "Agent", nativeBackgroundCard("A", "t-1", "canceled")),
		cardMessage(t, newer, 4, "Agent", nativeBackgroundCard("A", "t-1", "completed")),
	)
	run := durableRuns(svc)[1]

	run.apply(snapshotOf(nativeBackgroundCard("A", "t-1", "canceled")))

	assert.Equal(t, "completed", store.cardOf(t, newer, "A").Status)
	assert.Equal(t, "canceled", store.cardOf(t, older, "A").Status)
	assert.Empty(t, store.patched())
	assert.Empty(t, sessionDoneStatuses(rec)["A"])
	assert.Empty(t, store.allocated(newer, 1))
	assert.Empty(t, run.acc.Snapshot(), "帧不落进本轮")
}

// Given 共用 A 的两张卡:新的已完成,旧的被收尾成结果未知,
// When 带着明确结果(已完成)的持久帧到达, Then 它替换「结果未知」的那张,已完成的那张不动。
func TestApplyDurable_GivenCardsShareTheToolCallID_WhenAnExplicitResultArrives_ThenItReplacesTheUnknownCard(t *testing.T) {
	rec := &streamRecorder{}
	svc := NewChat(rec).(*chatSvc)
	older, newer := earlierMessageID-1, earlierMessageID
	kept := nativeBackgroundCard("A", "t-1", "completed")
	kept.Summary = "第二次"
	store := registerCardMessages(t,
		cardMessage(t, older, 2, "Agent", nativeBackgroundCard("A", "t-1", "unknown")),
		cardMessage(t, newer, 4, "Agent", kept),
	)
	run := durableRuns(svc)[1]
	result := nativeBackgroundCard("A", "t-1", "completed")
	result.Summary = "第一次"

	run.apply(snapshotOf(result))

	assert.Equal(t, kept, store.cardOf(t, newer, "A"), "已完成的那张原样保留")
	got := store.cardOf(t, older, "A")
	assert.Equal(t, "completed", got.Status)
	assert.Equal(t, "第一次", got.Summary)
	assert.Equal(t, []string{"completed"}, sessionDoneStatuses(rec)["A"])
}

// Given 只有一张卡 A, When agentred 发来它的快照, Then 照旧整份写上去(与共用 tool_call_id 之前
// 一样):明确结果替换「已停止」「结果未知」,agentred 改过的已有结果也照写。
func TestApplyDurable_GivenASingleCard_WhenItsSnapshotArrives_ThenItIsWrittenAsBefore(t *testing.T) {
	cases := []struct{ name, from, to string }{
		{"结果未知 → 已完成", "unknown", "completed"},
		{"已停止 → 失败", "canceled", "failed"},
		{"已完成 → 已停止", "completed", "canceled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &streamRecorder{}
			svc := NewChat(rec).(*chatSvc)
			store := registerCardMessages(t, cardMessage(t, earlierMessageID, 4, "Agent", nativeBackgroundCard("A", "t-1", tc.from)))
			run := durableRuns(svc)[1]

			run.apply(snapshotOf(nativeBackgroundCard("A", "t-1", tc.to)))

			assert.Equal(t, tc.to, store.cardOf(t, earlierMessageID, "A").Status)
			assert.Equal(t, []string{tc.to}, sessionDoneStatuses(rec)["A"])
		})
	}
}
