package chat_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
)

// live_snapshot_test.go 钉住「中途打开正在跑的会话」补上的那份快照:它与同一条流上的增量
// 严格有序,所以从任意时刻开始看的界面,最后都与从头看的一字不差。

// streamLog 按到达次序记下每条流上的事件(并发安全)。before 在记下一条事件之前调用。
type streamLog struct {
	mu     sync.Mutex
	events []loggedEvent
	before func(payload any)
}

type loggedEvent struct {
	stream string
	ev     ChatStreamEvent
	raw    any
}

func (l *streamLog) Emit(_ context.Context, stream string, payload any) {
	l.mu.Lock()
	before := l.before
	l.mu.Unlock()
	if before != nil {
		before(payload)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ev, _ := payload.(ChatStreamEvent)
	l.events = append(l.events, loggedEvent{stream: stream, ev: ev, raw: payload})
}

func (l *streamLog) setBefore(fn func(payload any)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.before = fn
}

func (l *streamLog) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.events)
}

// since 交回 stream 上第 from 条之后的事件:一个在那一刻才订阅的界面收到的就是这些。
func (l *streamLog) since(stream string, from int) []ChatStreamEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []ChatStreamEvent
	for _, e := range l.events[from:] {
		if e.stream == stream && e.ev.Kind != "" {
			out = append(out, e.ev)
		}
	}
	return out
}

func (l *streamLog) snapshots(stream string) []ChatStreamEvent {
	var out []ChatStreamEvent
	for _, ev := range l.since(stream, 0) {
		if ev.Kind == StreamLiveSnapshot {
			out = append(out, ev)
		}
	}
	return out
}

func (l *streamLog) waitSnapshot(t *testing.T, stream string) ChatStreamEvent {
	t.Helper()
	require.Eventually(t, func() bool { return len(l.snapshots(stream)) > 0 }, 2*time.Second, time.Millisecond,
		"请求之后这条流上应当补发一份快照")
	return l.snapshots(stream)[0]
}

func (l *streamLog) waitKind(t *testing.T, stream string, kind ChatStreamEventKind, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		count := 0
		for _, ev := range l.since(stream, 0) {
			if ev.Kind == kind {
				count++
			}
		}
		return count >= n
	}, 2*time.Second, time.Millisecond, "没等到 %d 条 %s", n, kind)
}

func snapshotBlocks(t *testing.T, ev ChatStreamEvent) []ChatBlock {
	t.Helper()
	require.NotNil(t, ev.LiveSnapshot)
	var out []ChatBlock
	require.NoError(t, json.Unmarshal(ev.LiveSnapshot.Blocks, &out))
	return out
}

// viewed 按前端的规则(chat-streams-store)把一串事件攒成看到的内容:正文原样、工具写成
// [use:id] / [result:id]。没写完的正文一直排在最后,遇到新的调用才定下来;工具结果不打断它。
// 快照整体替换此前的一切。
func viewed(t *testing.T, events []ChatStreamEvent) string {
	t.Helper()
	settled, tail := "", ""
	for _, ev := range events {
		switch ev.Kind {
		case StreamLiveSnapshot:
			settled, tail = "", ev.LiveSnapshot.Text
			for _, b := range snapshotBlocks(t, ev) {
				switch b.Type {
				case ChatBlockTypeToolUse:
					settled += "[use:" + b.ToolCallID + "]"
				case ChatBlockTypeToolResult:
					settled += "[result:" + b.ToolCallID + "]"
				case ChatBlockTypeText:
					settled += b.Text
				}
			}
		case StreamChunk:
			tail += ev.Delta
		case StreamToolUse:
			settled, tail = settled+tail+"[use:"+ev.ToolCallID+"]", ""
		case StreamToolResult:
			settled += "[result:" + ev.ToolCallID + "]"
		}
	}
	return settled + tail
}

func requestSnapshot(t *testing.T, svc *chatSvc, sessionID int64, stream string) {
	t.Helper()
	_, err := svc.RequestLiveSnapshot(context.Background(), &RequestLiveSnapshotRequest{SessionID: sessionID, Stream: stream})
	require.NoError(t, err)
}

func snapshotBash(id string) agentruntime.ToolCall {
	return agentruntime.ToolCall{ID: id, Name: "Bash", Input: json.RawMessage(`{"command":"pnpm test"}`)}
}

const snapshotStream = "chat:event:41:9001"

// startSnapshotTurn 起一轮真的 runTurn(事件由用例逐条喂),流事件记进 streamLog。
func startSnapshotTurn(t *testing.T) (*approvalTurnRig, *streamLog) {
	t.Helper()
	log := &streamLog{}
	rig := startApprovalTurnWith(t, approvalTurnOpts{emitter: log})
	return rig, log
}

// Given 本机的一轮已经说了一段话、跑完一个命令,又说了半句、正在跑第二个命令;
// When  界面此刻才打开、订阅好这条流并请求快照(命令没跑完,不会再有别的事件);
// Then  快照立刻到,已说过的话与正在跑的命令都在,没写完的半句单独给出。
func TestLiveSnapshot_GivenALocalTurnRunningACommand_ThenItCarriesEverythingSoFar(t *testing.T) {
	rig, log := startSnapshotTurn(t)
	for _, ev := range []agentruntime.Event{
		agentruntime.TextDelta{Text: "先看测试。"},
		snapshotBash("tu-1"),
		agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"},
		agentruntime.TextDelta{Text: "再跑一遍。"},
		snapshotBash("tu-2"),
		agentruntime.TextDelta{Text: "等结果的"},
	} {
		rig.events <- ev
	}
	log.waitKind(t, snapshotStream, StreamChunk, 3)
	opened := log.len()

	requestSnapshot(t, rig.svc, approvalSessionID, snapshotStream)

	got := log.waitSnapshot(t, snapshotStream)
	require.NotNil(t, got.AssistantMessage, "快照要说明它属于哪一行")
	assert.Equal(t, int64(9001), got.AssistantMessage.ID)
	assert.Empty(t, got.AssistantMessage.Blocks, "正文只在 LiveSnapshot 里给一份")
	assert.Equal(t, "等结果的", got.LiveSnapshot.Text, "没写完的话单独给出,后面的增量才接得上")
	assert.Equal(t, "先看测试。[use:tu-1][result:tu-1]再跑一遍。[use:tu-2]等结果的",
		viewed(t, log.since(snapshotStream, opened)))
	rig.endTurn()
}

// Given 一轮正在不停地输出;
// When  好几个界面在不同时刻打开、各自请求快照,与此同时输出没有停;
// Then  每个界面最后看到的都与从头看的一字不差:不重、不漏、次序不乱。
func TestLiveSnapshot_GivenOutputKeepsComing_ThenEveryLateViewerEndsUpWithTheSameTranscript(t *testing.T) {
	rig, log := startSnapshotTurn(t)
	rig.events <- agentruntime.TextDelta{Text: "订阅前就有的内容;"}
	log.waitKind(t, snapshotStream, StreamChunk, 1)

	var feeding sync.WaitGroup
	feeding.Go(func() {
		for i := range 300 {
			switch i % 10 {
			case 3:
				rig.events <- snapshotBash(fmt.Sprintf("tu-%d", i))
			case 5:
				rig.events <- agentruntime.ToolResult{ToolCallID: fmt.Sprintf("tu-%d", i-2), Content: "ok"}
			default:
				rig.events <- agentruntime.TextDelta{Text: fmt.Sprintf("%d,", i)}
			}
		}
	})
	opened := make([]int, 0, 20)
	for range 20 {
		opened = append(opened, log.len())
		requestSnapshot(t, rig.svc, approvalSessionID, snapshotStream)
		time.Sleep(200 * time.Microsecond)
	}
	feeding.Wait()
	rig.endTurn()

	full := viewed(t, withoutSnapshots(log.since(snapshotStream, 0)))
	require.Contains(t, full, "订阅前就有的内容;")
	require.Contains(t, full, "299,")
	for i, from := range opened {
		assert.Equal(t, full, viewed(t, log.since(snapshotStream, from)), "第 %d 个中途打开的界面", i)
	}
}

func withoutSnapshots(events []ChatStreamEvent) []ChatStreamEvent {
	var out []ChatStreamEvent
	for _, ev := range events {
		if ev.Kind != StreamLiveSnapshot {
			out = append(out, ev)
		}
	}
	return out
}

// Given 快照里有一张还没答的审批卡;
// When  它随后被批准(同一个块就地改写);
// Then  已经交出去的那份快照不跟着变。
func TestLiveSnapshot_GivenABlockIsRewrittenLater_ThenTheSnapshotAlreadySentDoesNotChange(t *testing.T) {
	rig, log := startSnapshotTurn(t)
	ctx := context.Background()
	rig.events <- agentruntime.TextDelta{} // 收下它就说明这一轮已经在跑
	_, err := rig.svc.BeginToolApproval(ctx, approvalSessionID, &blocks.ToolApprovalBlock{
		ToolKey: "ctl", RequestID: "req-1", ToolName: "ctl", Status: "pending",
	})
	require.NoError(t, err)
	requestSnapshot(t, rig.svc, approvalSessionID, snapshotStream)
	got := log.waitSnapshot(t, snapshotStream)

	require.NoError(t, rig.svc.FinishToolApproval(ctx, approvalSessionID, "req-1", "approved", "", agenttool.Decision{Kind: agenttool.DecisionOnce}))

	bs := snapshotBlocks(t, got)
	require.Len(t, bs, 1)
	require.NotNil(t, bs[0].ToolApproval)
	assert.Equal(t, "pending", bs[0].ToolApproval.Status)
	rig.endTurn()
}

// Given 审批卡从工具那条 goroutine 登记进来,登记与宣布之间恰好有人请求快照;
// When  两者交错;
// Then  快照不会抢在宣布之前:抢在前面的话,快照里已有这张卡,随后的宣布会再添一张。
func TestLiveSnapshot_GivenAnApprovalCardIsBeingAnnounced_ThenTheSnapshotDoesNotOvertakeIt(t *testing.T) {
	rig, log := startSnapshotTurn(t)
	rig.events <- agentruntime.TextDelta{} // 收下它就说明这一轮已经在跑
	log.setBefore(func(payload any) {
		if m, ok := payload.(map[string]any); ok && m["kind"] == "tool_approval" {
			requestSnapshot(t, rig.svc, approvalSessionID, snapshotStream)
			time.Sleep(50 * time.Millisecond)
		}
	})
	_, err := rig.svc.BeginToolApproval(context.Background(), approvalSessionID, &blocks.ToolApprovalBlock{
		ToolKey: "ctl", RequestID: "req-1", ToolName: "ctl", Status: "pending",
	})
	require.NoError(t, err)
	log.waitSnapshot(t, snapshotStream)

	log.mu.Lock()
	announced, snapshot := -1, -1
	for i, e := range log.events {
		if m, ok := e.raw.(map[string]any); ok && m["kind"] == "tool_approval" {
			announced = i
		}
		if e.ev.Kind == StreamLiveSnapshot {
			snapshot = i
		}
	}
	log.mu.Unlock()
	assert.Less(t, announced, snapshot)
	rig.endTurn()
}

// Given 请求的那条流已经结束,或会话已经换成另一条流;
// When  请求快照;
// Then  什么都不发,也不算错 —— 终态自会让界面取回完整内容。
func TestLiveSnapshot_GivenTheStreamIsNotRunning_ThenNothingIsSent(t *testing.T) {
	rig, log := startSnapshotTurn(t)
	rig.events <- agentruntime.TextDelta{Text: "x"}
	log.waitKind(t, snapshotStream, StreamChunk, 1)

	requestSnapshot(t, rig.svc, approvalSessionID, "chat:event:41:8000") // 早先那一轮的流
	rig.events <- agentruntime.TextDelta{Text: "y"}
	log.waitKind(t, snapshotStream, StreamChunk, 2)
	rig.endTurn()
	requestSnapshot(t, rig.svc, approvalSessionID, snapshotStream)

	for _, e := range log.events {
		assert.NotEqual(t, StreamLiveSnapshot, e.ev.Kind, e.stream)
	}
	assert.Empty(t, rig.svc.liveStreams.streams, "这一轮结束后不留登记")
}

// newRemoteSnapshotTurn 搭一轮远端执行的 turnRun:持久帧与预览帧各走各的通道。
func newRemoteSnapshotTurn(t *testing.T) (tr *turnRun, log *streamLog, durable, previews chan agentruntime.Event) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	msgRepo.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	prev := transcript_repo.Message()
	transcript_repo.RegisterMessage(msgRepo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })

	log = &streamLog{}
	svc := NewChat(log).(*chatSvc)
	sess := &chat_entity.Session{ID: 41}
	msg := &chat_entity.Message{ID: 9001, SessionID: 41, Role: "assistant", BlocksJSON: "[]"}
	durable, previews = make(chan agentruntime.Event, 64), make(chan agentruntime.Event, 64)
	live, release := svc.openLiveStream(41, snapshotStream, 9001)
	t.Cleanup(release)
	tr = &turnRun{
		svc: svc, sess: sess, assistantMsg: msg, stream: snapshotStream,
		be:       &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"}},
		acc:      turn.New(),
		dispEmit: &dispatcherEmitter{svc: svc},
		turnCtx:  svc.newTurnContext(msg, sess, snapshotStream, "claudecode", 0),
		events:   durable, previews: previews, live: live,
	}
	return tr, log, durable, previews
}

// Given 派到远端跑的一轮:逐字输出走预览帧,已定稿的部分另作持久帧到达;
// When  中途请求快照,此刻还有没呈现的预览帧排着队,而持久帧已经处理过了;
// Then  快照含全部已呈现的内容(连同没定稿的半句),之后的增量接得上,不重不漏。
func TestLiveSnapshot_GivenARemoteTurn_ThenPreviewsAndDurableFramesDoNotDoubleUp(t *testing.T) {
	tr, log, durable, previews := newRemoteSnapshotTurn(t)
	ctx := context.Background()
	settled := []agentruntime.Event{
		agentruntime.TextDelta{Text: "先看测试。"},
		snapshotBash("tu-1"),
		agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"},
	}
	// 持久帧抢在预览帧之前被处理:两条通道之间本来就没有次序。
	for _, ev := range settled {
		tr.locked(func() { tr.applyDurable(ctx, ev) })
		previews <- ev
	}
	previews <- agentruntime.TextDelta{Text: "再跑"}
	requestSnapshot(t, tr.svc, 41, snapshotStream)

	done := make(chan struct{})
	go func() { defer close(done); tr.consumeEvents(ctx) }()
	log.waitSnapshot(t, snapshotStream)
	previews <- agentruntime.TextDelta{Text: "一遍。"}
	log.waitKind(t, snapshotStream, StreamChunk, 3)
	close(durable)
	<-done

	want := "先看测试。[use:tu-1][result:tu-1]再跑一遍。"
	assert.Equal(t, want, viewed(t, withoutSnapshots(log.since(snapshotStream, 0))))
	assert.Equal(t, want, viewed(t, log.since(snapshotStream, 0)), "快照之后重演同一段就会重复")
	assert.Equal(t, "再跑", log.snapshots(snapshotStream)[0].LiveSnapshot.Text)
}

// Given 与远端断过一次线:断线期间的预览帧没了,那一段靠补发的持久帧接上;
// When  请求快照;
// Then  断线那一段用已定稿的内容补上,重连之后还没定稿的部分照样在,两边都有的只出现一次。
func TestLiveSnapshot_GivenPreviewsWereLostWhileDisconnected_ThenSettledContentFillsTheGap(t *testing.T) {
	tr, log, durable, _ := newRemoteSnapshotTurn(t)
	ctx := context.Background()
	shared := []agentruntime.Event{
		agentruntime.TextDelta{Text: "一。"}, snapshotBash("tu-1"), agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"},
	}
	lost := []agentruntime.Event{
		agentruntime.TextDelta{Text: "二。"}, snapshotBash("tu-2"), agentruntime.ToolResult{ToolCallID: "tu-2", Content: "ok"},
	}
	for _, ev := range shared {
		tr.applyPreview(ctx, ev)
	}
	for _, ev := range append(append([]agentruntime.Event{}, shared...), lost...) {
		tr.applyDurable(ctx, ev)
	}
	tr.applyPreview(ctx, snapshotBash("tu-3"))
	tr.applyPreview(ctx, agentruntime.TextDelta{Text: "三"})
	opened := log.len()
	requestSnapshot(t, tr.svc, 41, snapshotStream)
	close(durable)
	// 通道已关,先答请求再收尾由 select 随机决定;直接答。
	tr.locked(func() { tr.emitLiveSnapshot(ctx) })

	assert.Equal(t, "一。[use:tu-1][result:tu-1]二。[use:tu-2][result:tu-2][use:tu-3]三",
		viewed(t, log.since(snapshotStream, opened)))
}

// Given 这一轮中途插过话,换了一行新的回复,而流名仍是开头那一条;
// When  此刻打开会话、请求快照;
// Then  打开会话拿到的流名是真正在发事件的那一条,快照只含新这一行的内容。
func TestLiveSnapshot_GivenTheTurnMovedOnToANewRow_ThenTheStreamNameAndTheSnapshotFollow(t *testing.T) {
	rig := newDurableSegmentationRig(t, true)
	stream := StreamName(100, 9001)
	rig.tr.stream = stream
	live, release := rig.tr.svc.openLiveStream(100, stream, 9001)
	defer release()
	rig.tr.live = live
	rig.tr.applyDurable(rig.ctx, agentruntime.TextDelta{Text: "旧的一段"})
	rig.tr.applyDurable(rig.ctx, agentruntime.UserMessageEvent{Text: "follow-up", SourceDevice: "sha256:peer"})
	rig.tr.applyDurable(rig.ctx, agentruntime.TextDelta{Text: "新的一段"})
	next := rig.tr.assistantMsg
	require.NotEqual(t, int64(9001), next.ID)

	msgs := []*chat_entity.Message{{ID: 9001, Role: "assistant"}, {ID: 9100, Role: "user"}, next}
	assert.Equal(t, stream, rig.tr.svc.activeStream(true, 100, msgs))
	assert.Equal(t, stream, rig.tr.svc.activeStream(true, 100, msgs[:1]), "读到的还是上一行时也不能认错流")
	assert.Empty(t, rig.tr.svc.activeStream(false, 100, msgs))

	rig.tr.emitLiveSnapshot(rig.ctx)
	got := rig.emitter.events[len(rig.emitter.events)-1]
	require.Equal(t, StreamLiveSnapshot, got.Kind)
	assert.Equal(t, next.ID, got.AssistantMessage.ID)
	assert.Equal(t, "新的一段", viewed(t, []ChatStreamEvent{got}))
}

// Given 一轮收尾时把没送达的插话接着跑成下一轮,两轮共用一条流;
// When  请求落在两轮之间(上一轮的事件循环已经退出);
// Then  请求留到下一轮来答,不会丢。
func TestLiveSnapshot_GivenARequestBetweenChainedTurns_ThenTheNextTurnAnswersIt(t *testing.T) {
	svc := NewChat(NoopEmitter{}).(*chatSvc)
	_, releaseFirst := svc.openLiveStream(41, snapshotStream, 9001)
	next, releaseNext := svc.openLiveStream(41, snapshotStream, 9002)
	releaseFirst()
	requestSnapshot(t, svc, 41, snapshotStream)

	select {
	case <-next.requests():
	default:
		t.Fatal("请求丢了")
	}
	releaseNext()
	assert.Empty(t, svc.liveStreams.streams)
}

// Given 后台任务完成后 CLI 自己跑起的一轮(本机,或派到远端的会话);
// When  中途打开会话并请求快照;
// Then  与用户发起的轮一样补得全,之后的增量接得上。
func TestLiveSnapshot_GivenAnAutonomousTurn_ThenItIsAnsweredToo(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remote bool
	}{{"本机", false}, {"远端", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)
			ctx, _, dbMock := testutils.Database(t)
			msgRepo, sessRepo := mock_transcript_repo.NewMockMessageRepo(ctrl), mock_chat_repo.NewMockSessionRepo(ctrl)
			prevMsg, prevSess := transcript_repo.Message(), chat_repo.Session()
			transcript_repo.RegisterMessage(msgRepo)
			chat_repo.RegisterSession(sessRepo)
			t.Cleanup(func() {
				transcript_repo.RegisterMessage(prevMsg)
				chat_repo.RegisterSession(prevSess)
			})
			sess := &chat_entity.Session{ID: 41, AgentID: 7, AgentStatus: "idle"}
			if tc.remote {
				sess.EngineProfileID, sess.ExecDeviceFingerprint = 12, "sha256:remote"
			}
			sessRepo.EXPECT().Find(gomock.Any(), int64(41)).Return(sess, nil).AnyTimes()
			sessRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			dbMock.ExpectBegin()
			dbMock.ExpectCommit()
			msgRepo.EXPECT().NextSeq(gomock.Any(), int64(41)).Return(5, nil)
			msgRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, m *chat_entity.Message) error {
				m.ID = 9001
				return nil
			})
			msgRepo.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

			log := &streamLog{}
			svc := NewChat(log).(*chatSvc)
			events := make(chan agentruntime.Event)
			done := make(chan struct{})
			go func() {
				defer close(done)
				svc.driveAutonomousTurn(ctx, 41, &engine_profile_entity.Backend{
					EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"},
				}, agentruntime.AutonomousTurn{Events: events, Result: &agentruntime.RunResult{}, Trigger: "background_task"})
			}()
			feed := func(ev agentruntime.Event) {
				if tc.remote {
					svc.onRemotePreviewEvent(41, ev)
				}
				events <- ev
			}
			// 第一条被收下就说明预览通道已登记;远端的第一条只作持久帧。
			events <- agentruntime.TextDelta{Text: ""}
			feed(agentruntime.TextDelta{Text: "测试跑完了。"})
			feed(snapshotBash("tu-1"))
			log.waitKind(t, snapshotStream, StreamToolUse, 1)
			opened := log.len()
			requestSnapshot(t, svc, 41, snapshotStream)
			log.waitSnapshot(t, snapshotStream)
			feed(agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"})
			feed(agentruntime.TextDelta{Text: "都过了。"})
			log.waitKind(t, snapshotStream, StreamChunk, 2)
			close(events)
			<-done

			assert.Equal(t, "测试跑完了。[use:tu-1][result:tu-1]都过了。", viewed(t, log.since(snapshotStream, opened)))
			assert.Empty(t, svc.liveStreams.streams, "这一轮结束后不留登记")
		})
	}
}
