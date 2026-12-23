package chat_svc

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

// cardRuntime 是报「轮外卡片更新」的 runtime(codex)。
type cardRuntime struct {
	approvalFakeRuntime
	updates chan agentruntime.SubagentCardUpdate
}

func (r cardRuntime) SubagentCardUpdates(int64) <-chan agentruntime.SubagentCardUpdate {
	return r.updates
}

// finishCards 关掉更新的来源并等写回收场:它用着这个用例注册的仓储。
func finishCards(svc *chatSvc, rt cardRuntime) {
	close(rt.updates)
	svc.cardFollowers.Wait()
}

func codexInfo(status, summary string) agentruntime.SubagentInfo {
	return agentruntime.SubagentInfo{
		TaskID: "t-1", Kind: agentruntime.SubagentKindLocalAgent, Status: status, Summary: summary, Mode: "single",
		ToolUses: 1, LastToolName: "command_execution",
		Runs: []agentruntime.SubagentRun{{ID: "t-1", Agent: "review", Status: status, Summary: summary}},
	}
}

func codexStep(id string) []agentruntime.Event {
	return []agentruntime.Event{
		agentruntime.ToolCall{ID: id, Name: "command_execution", Input: json.RawMessage(`{"command":"ls"}`), ParentToolCallID: "tu-1"},
		agentruntime.ToolResult{ToolCallID: id, Content: "ok", ParentToolCallID: "tu-1"},
	}
}

// storedCard 是库里 tu-1 那张卡的替身。patched 在每次改写之后收到一份副本。
type storedCard struct {
	card     blocks.SubagentStateBlock
	children []string
	patched  chan blocks.SubagentStateBlock
}

func expectStoredCard(deps *peerSessionTestDeps, card blocks.SubagentStateBlock) *storedCard {
	c := &storedCard{card: card, patched: make(chan blocks.SubagentStateBlock, 8)}
	deps.message.EXPECT().AppendSubagentChildren(gomock.Any(), int64(41), "tu-1", gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, _, _ string, ids []string) error {
			c.children = append(c.children, ids...)
			return nil
		}).AnyTimes()
	deps.message.EXPECT().PatchSubagentState(gomock.Any(), int64(41), "tu-1", gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, _ string, mutate func(*blocks.SubagentStateBlock) bool) (bool, error) {
			if mutate(&c.card) {
				c.patched <- c.card
			}
			return true, nil
		}).AnyTimes()
	return c
}

func (c *storedCard) next(t *testing.T) blocks.SubagentStateBlock {
	t.Helper()
	select {
	case card := <-c.patched:
		return card
	case <-time.After(5 * time.Second):
		t.Fatal("卡片没有写回")
		return blocks.SubagentStateBlock{}
	}
}

func runningCard() blocks.SubagentStateBlock {
	return blocks.SubagentStateBlock{ParentToolCallID: "tu-1", TaskID: "t-1", Kind: agentruntime.SubagentKindLocalAgent, Status: "running"}
}

// Given 派出子代理的那一轮早已结束,会话空闲
// When runtime 交出它后来的步骤与结果
// Then 步骤追加进原消息、卡片收尾,界面实时翻转,会话不再算有 AI 在干活
func TestSubagentCardUpdates_GivenTheLaunchingTurnEnded_ThenTheOriginalCardIsUpdated(t *testing.T) {
	deps := setupPeerSessionTest(t)
	emitter := &syncRecordEmitter{}
	deps.svc.emitter = emitter
	expectCardTranscript(deps, &cardTranscript{status: "running"})
	stored := expectStoredCard(deps, runningCard())
	deps.svc.addBgRunning(41, "tu-1")
	rt := cardRuntime{updates: make(chan agentruntime.SubagentCardUpdate)}
	deps.svc.followSubagentCards(41, rt)

	rt.updates <- agentruntime.SubagentCardUpdate{ToolCallID: "tu-1", Events: append(codexStep("c-1"),
		agentruntime.SubagentProgress{ToolCallID: "tu-1", Info: codexInfo("running", "")},
		agentruntime.SubagentDone{ToolCallID: "tu-1", Info: codexInfo("completed", "all good")},
	)}
	card := stored.next(t)
	assert.Equal(t, "completed", card.Status)
	assert.Equal(t, "all good", card.Summary)
	assert.Equal(t, 1, card.ToolUses)
	require.Len(t, card.Runs, 1)
	assert.Equal(t, "all good", card.Runs[0].Summary)
	assert.Equal(t, []string{"c-1"}, stored.children)
	require.Eventually(t, func() bool { return !deps.svc.bgRunningActive(41) }, 5*time.Second, time.Millisecond)

	// 跑完之后又被叫起:原卡回到运行中,上一段的结果留在恢复记录里。
	rt.updates <- agentruntime.SubagentCardUpdate{ToolCallID: "tu-1", Events: []agentruntime.Event{
		agentruntime.SubagentStarted{ToolCallID: "tu-1", Info: codexInfo("running", "")},
	}}
	card = stored.next(t)
	assert.Equal(t, "running", card.Status)
	require.Len(t, card.Resumes, 1)
	assert.Equal(t, "completed", card.Resumes[0].Status)
	require.Eventually(t, func() bool { return deps.svc.bgRunningActive(41) }, 5*time.Second, time.Millisecond)

	assert.True(t, emitter.sawKind(StreamSubagentDone))
	assert.True(t, emitter.sawKind(StreamSubagentStarted))
	finishCards(deps.svc, rt)
}

// Given 派出子代理的那一轮,事件流已关、宿主还在收尾(卡片还没落库)
// When runtime 交出它的结果
// Then 等那一轮收完尾再写回原消息,结果不丢,也不留下「还在跑」的记号
func TestSubagentCardUpdates_GivenTheLaunchingTurnIsStillWrappingUp_ThenTheUpdateWaitsForIt(t *testing.T) {
	entered, release := make(chan struct{}, 8), make(chan struct{})
	rt := cardRuntime{updates: make(chan agentruntime.SubagentCardUpdate, 1)}
	rig := startApprovalTurnWith(t, approvalTurnOpts{runner: rt, onSessionUpdate: func() {
		entered <- struct{}{}
		<-release
	}})
	// 开始帧先问库里有没有同一个任务更早的卡:没有。
	rig.deps.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(41), "t-1").Return(nil, nil).AnyTimes()
	rig.deps.message.EXPECT().ResumeSubagentByTaskID(gomock.Any(), int64(41), "t-1", "running").Return("", nil).AnyTimes()
	rig.events <- agentruntime.ToolCall{ID: "tu-1", Name: "Agent", Input: json.RawMessage(`{"subagent_type":"review"}`)}
	rig.events <- agentruntime.SubagentStarted{ToolCallID: "tu-1", Info: codexInfo("running", "")}
	launch := &chat_entity.Message{ID: 9001, SessionID: 41, Role: "assistant", Seq: 2, BlocksJSON: "[]"}
	rig.deps.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(41), "tu-1").Return(nil, nil)
	rig.deps.message.EXPECT().Find(gomock.Any(), int64(9001)).Return(launch, nil).AnyTimes()
	stored := expectStoredCard(rig.deps, runningCard())

	rig.ending.Store(true)
	close(rig.events)
	<-entered // 收尾停在写会话行那一步
	rt.updates <- agentruntime.SubagentCardUpdate{ToolCallID: "tu-1", Events: []agentruntime.Event{
		agentruntime.SubagentDone{ToolCallID: "tu-1", Info: codexInfo("completed", "late")},
	}}
	select {
	case <-stored.patched:
		t.Error("那一轮还没收完尾就写回了")
	case <-time.After(100 * time.Millisecond):
	}
	rig.deps.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(41), "tu-1").Return(launch, nil).AnyTimes()
	close(release)
	<-rig.done
	assert.Equal(t, "late", stored.next(t).Summary)
	require.Eventually(t, func() bool { return !rig.svc.bgRunningActive(41) }, 5*time.Second, time.Millisecond)
	finishCards(rig.svc, rt)
}

// 消息被删掉(重新生成)之后还来的更新没有卡可写:跳过它,不影响别的卡。
func TestSubagentCardUpdates_GivenTheCardIsGone_ThenOtherCardsStillUpdate(t *testing.T) {
	deps := setupPeerSessionTest(t)
	expectCardTranscript(deps, &cardTranscript{status: "running"})
	deps.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(41), "gone").Return(nil, nil).AnyTimes()
	stored := expectStoredCard(deps, runningCard())
	rt := cardRuntime{updates: make(chan agentruntime.SubagentCardUpdate, 2)}
	deps.svc.followSubagentCards(41, rt)
	for _, id := range []string{"gone", "tu-1"} {
		rt.updates <- agentruntime.SubagentCardUpdate{ToolCallID: id, Events: []agentruntime.Event{
			agentruntime.SubagentDone{ToolCallID: id, Info: codexInfo("completed", id)},
		}}
	}
	assert.Equal(t, "tu-1", stored.next(t).Summary)
	finishCards(deps.svc, rt)
}
