package handlers_test

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	transcripthandlers "github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 规格 2026-12-01「什么时候处理」→ agentred 的 agent 退出时:agent 进程退出(正常关闭、崩溃、
// 被强杀都一样)、它已经发来的用户轮与自主续轮都处理完之后,agentred 把这个进程仍拥有的、没有
// 结果的卡按「任务的最终状态」收尾(子代理已停止,命令与认不出的任务结果未知),取新的持久序号
// 并推给对端 —— 发起它的那条连接不在了也一样。新进程接手的卡与它的流不动;不知道归谁的卡留给
// 下次启动;agentred 正在停止时不收尾。

const exitConv = 42

// exitProc 是一个假的本机 agent 进程:它的身份、终局记录,以及它交出的自主续轮流。
type exitProc struct {
	exit *agentruntime.ProcessExitSource
	auto chan agentruntime.AutonomousTurn

	mu         sync.Mutex
	autoClosed bool
	streamOpen bool
}

func newExitProc() *exitProc {
	return &exitProc{
		exit: agentruntime.NewProcessExitSource(agentruntime.NewProcessID()),
		auto: make(chan agentruntime.AutonomousTurn, 4),
	}
}

// turn 交出这个进程跑的一轮:事件全部交出、流已关闭(runtime 关流时 Open 交回的函数被调)。
func (p *exitProc) turn(events ...agentruntime.Event) (<-chan agentruntime.Event, *agentruntime.RunResult) {
	closeTurn := p.exit.Open(agentruntime.ProcessStreamTurns)
	ch := make(chan agentruntime.Event, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	closeTurn()
	return ch, &agentruntime.RunResult{ProcessID: p.exit.ProcessID(), ProcessExit: p.exit}
}

// autonomous 交出这个进程的自主续轮流(与 claudecode runtime 一样,交出前 Open)。
func (p *exitProc) autonomous() <-chan agentruntime.AutonomousTurn {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(chan agentruntime.AutonomousTurn)
	if p.streamOpen {
		// 同一个进程只交出一条:再订阅一次就是重复的转发。
		close(out)
		return out
	}
	p.streamOpen = true
	closeStream := p.exit.Open(agentruntime.ProcessStreamAutonomousTurns)
	go func() {
		defer closeStream()
		defer close(out)
		for at := range p.auto {
			out <- at
		}
	}()
	return out
}

// deliver 让这个进程起一轮自主续轮。
func (p *exitProc) deliver(completed *agentruntime.CompletedBackgroundTask, events ...agentruntime.Event) {
	ch := make(chan agentruntime.Event, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	p.auto <- agentruntime.AutonomousTurn{
		Events: ch, Result: &agentruntime.RunResult{}, Trigger: "background_task",
		CompletedTask: completed, ProcessID: p.exit.ProcessID(),
	}
}

// closeAutonomous 关掉自主续轮流(进程退出时 CLI 的读循环随之收场)。
func (p *exitProc) closeAutonomous() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.autoClosed {
		p.autoClosed = true
		close(p.auto)
	}
}

// exitNow:进程被回收,它的自主续轮流随之关闭。
func (p *exitProc) exitNow() {
	p.exit.MarkExited()
	p.closeAutonomous()
}

// openCards 是 SubagentOpenCardPort 的内存实现:扫 cardTranscript 落库的卡,交回没有结果的
// 原生卡(agrctl 卡不在其中),带着块自己的身份(所在消息与下标);按这个身份读回消息、收尾那一块。
type openCards struct {
	store     *cardTranscript
	err       error
	settleErr error
	settles   int // 收尾被调用的次数,受 store.mu 保护
}

func (o *openCards) settleCalls() int {
	o.store.mu.Lock()
	defer o.store.mu.Unlock()
	return o.settles
}

func (o *openCards) FindUnfinishedCardMessage(_ context.Context, _ string, card handlers.UnfinishedSubagentCard) (*transcript_entity.Message, error) {
	o.store.mu.Lock()
	defer o.store.mu.Unlock()
	body, ok := o.store.bodies[card.MessageID]
	if !ok {
		return nil, nil
	}
	return &transcript_entity.Message{ID: card.MessageID, SessionID: 5, Role: "assistant", Seq: int(card.MessageID), BlocksJSON: body}, nil
}

// SettleUnfinishedSubagentCard 按共用规则只收尾清单给出的那一块(消息 + 下标,tool_call_id 也要对上)。
func (o *openCards) SettleUnfinishedSubagentCard(_ context.Context, _ string, card handlers.UnfinishedSubagentCard) (bool, error) {
	o.store.mu.Lock()
	defer o.store.mu.Unlock()
	o.settles++
	if o.settleErr != nil {
		return false, o.settleErr
	}
	body, ok := o.store.bodies[card.MessageID]
	if !ok {
		return false, nil
	}
	msg := &transcript_entity.Message{BlocksJSON: body}
	bs, err := msg.GetBlocks()
	if err != nil || card.BlockIdx < 0 || card.BlockIdx >= len(bs) {
		return false, err
	}
	var sb *transcriptblocks.SubagentStateBlock
	switch v := bs[card.BlockIdx].(type) {
	case *transcriptblocks.SubagentStateBlock:
		sb = v
	case transcriptblocks.SubagentStateBlock:
		sb = &v
	}
	if sb == nil || sb.ParentToolCallID != card.ToolCallID || !transcripthandlers.SettleUnfinishedSubagent(sb) {
		return false, nil
	}
	bs[card.BlockIdx] = sb
	if err := msg.SetBlocks(bs); err != nil {
		return false, err
	}
	o.store.bodies[card.MessageID] = msg.BlocksJSON
	return true, nil
}

func (o *openCards) ListUnfinishedSubagentCards(context.Context, string) ([]handlers.UnfinishedSubagentCard, error) {
	if o.err != nil {
		return nil, o.err
	}
	o.store.mu.Lock()
	defer o.store.mu.Unlock()
	var out []handlers.UnfinishedSubagentCard
	for id, body := range o.store.bodies {
		bs, err := (&transcript_entity.Message{BlocksJSON: body}).GetBlocks()
		if err != nil {
			return nil, err
		}
		for idx, b := range bs {
			var card *transcriptblocks.SubagentStateBlock
			switch v := b.(type) {
			case *transcriptblocks.SubagentStateBlock:
				card = v
			case transcriptblocks.SubagentStateBlock:
				card = &v
			default:
				continue
			}
			switch card.Status {
			case "running", "waiting", "stopped":
				if card.Origin != agentruntime.SubagentOriginAgrctl {
					out = append(out, handlers.UnfinishedSubagentCard{
						MessageID: id, BlockIdx: idx, ToolCallID: card.ParentToolCallID, TaskID: card.TaskID,
					})
				}
			}
		}
	}
	return out, nil
}

type exitRig struct {
	h       *handlers.RuntimeHandlers
	procs   *handlers.AgentProcesses
	deps    handlers.RuntimeDeps
	rt      *fullRT
	store   *cardTranscript
	settler *cardSettler
	open    *openCards
	notif   *recordingOutbound

	mu      sync.Mutex
	current *exitProc
	next    []agentruntime.Event
	spawned []*exitProc
}

func newExitRig(t *testing.T) *exitRig {
	t.Helper()
	store := newCardTranscript()
	rig := &exitRig{
		procs:   &handlers.AgentProcesses{},
		rt:      &fullRT{},
		store:   store,
		settler: &cardSettler{store: store},
		open:    &openCards{store: store},
		notif:   newRecordingOutbound(),
	}
	rig.rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		rig.mu.Lock()
		p, events := rig.current, rig.next
		rig.mu.Unlock()
		ch, result := p.turn(events...)
		return ch, result, nil
	}
	rig.rt.autoFn = func(int64) <-chan agentruntime.AutonomousTurn {
		rig.mu.Lock()
		p := rig.current
		rig.mu.Unlock()
		return p.autonomous()
	}
	sess := newRecordingSessions()
	rig.deps = handlers.RuntimeDeps{
		NotifyFor: rig.notif.notifierFor, Sessions: sess, SessionQuery: sess,
		Transcript: store, SubagentCards: store, CardSettle: rig.settler, OpenCards: rig.open,
		TaskCards:  &taskCards{ids: map[string]string{}},
		Processes:  rig.procs,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rig.rt },
	}
	rig.h = handlers.NewRuntimeHandlers(rig.deps)
	t.Cleanup(func() {
		// 让每个假进程退出,并等它们的收尾协程收场:那些协程写日志,别的用例会换掉全局 logger。
		rig.mu.Lock()
		spawned := rig.spawned
		rig.mu.Unlock()
		for _, p := range spawned {
			p.exitNow()
		}
		handlers.WaitProcessExitWatchers(rig.procs)
	})
	return rig
}

// newProc 起一个假进程;用例结束时它随 rig 的收尾退出。
func (r *exitRig) newProc() *exitProc {
	p := newExitProc()
	r.mu.Lock()
	r.spawned = append(r.spawned, p)
	r.mu.Unlock()
	return p
}

// connect 是同一台 agentred 上的另一条连接:每条连接一个 handler,背后是同一份 Daemon 级依赖。
func (r *exitRig) connect() *handlers.RuntimeHandlers { return handlers.NewRuntimeHandlers(r.deps) }

// run 让进程 p 跑一轮并等它收口,交回这一轮的 assistant 消息 id。
func (r *exitRig) run(t *testing.T, p *exitProc, events ...agentruntime.Event) int64 {
	t.Helper()
	r.mu.Lock()
	r.current, r.next = p, events
	r.mu.Unlock()
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 1, Type: string(engine_profile_entity.TypeClaudeCode), Name: "x"}}
	_, err := r.h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), ConversationId: convID(exitConv), AgentId: 7, Cwd: "/tmp", UserText: "go",
	})
	require.NoError(t, err)
	id := r.store.awaitFinished(t)
	// 等这一轮的 fanout 把会话放掉,下一轮才开得起来。
	require.Eventually(t, func() bool { return r.runningSessions() == 0 }, 2*time.Second, 5*time.Millisecond)
	return id
}

// runningSessions 数开了还没收场的轮:开轮帧与终态帧之差。
func (r *exitRig) runningSessions() int {
	count := 0
	for _, f := range r.notif.snapshot() {
		switch f.method {
		case wire.NotifyTurnStarted:
			count++
		case wire.NotifyRunResultDone:
			count--
		}
	}
	return count
}

func (r *exitRig) status(t *testing.T, messageID int64, toolCallID string) string {
	t.Helper()
	card := r.store.card(t, messageID, toolCallID)
	require.NotNil(t, card, "card %s in message %d", toolCallID, messageID)
	return card.Status
}

// publishedStatuses 是推出去的、这张卡的持久帧依次带的状态。
func (r *exitRig) publishedStatuses(toolCallID string) []string {
	var out []string
	for _, f := range r.notif.snapshot() {
		frame, ok := f.params.(*wire.EventFrame)
		if f.method != wire.NotifyEvent || !ok || frame.Preview {
			continue
		}
		if done, ok := frame.Event.(agentruntime.SubagentDone); ok && done.ToolCallID == toolCallID {
			out = append(out, done.Info.Status)
		}
	}
	return out
}

func bgBash(toolCallID, taskID string) []agentruntime.Event {
	input, _ := json.Marshal(map[string]any{"command": "sleep 100", "run_in_background": true})
	return []agentruntime.Event{
		agentruntime.ToolCall{ID: toolCallID, Name: "Bash", Input: input},
		agentruntime.SubagentStarted{ToolCallID: toolCallID, Info: agentruntime.SubagentInfo{
			TaskID: taskID, Kind: agentruntime.SubagentKindLocalBash, TaskDescription: "sleep", Status: "running",
		}},
		agentruntime.ToolResult{ToolCallID: toolCallID, Content: "Command running in background"},
	}
}

func bgAgent(toolCallID, taskID string) []agentruntime.Event {
	return []agentruntime.Event{
		agentruntime.ToolCall{ID: toolCallID, Name: "Agent", Input: json.RawMessage(`{"description":"调研","prompt":"查"}`)},
		agentruntime.SubagentStarted{ToolCallID: toolCallID, Info: agentruntime.SubagentInfo{
			TaskID: taskID, Kind: "local_agent", TaskDescription: "调研", Status: "running",
		}},
		agentruntime.ToolResult{ToolCallID: toolCallID, Content: "Async agent launched successfully."},
	}
}

func turnOf(groups ...[]agentruntime.Event) []agentruntime.Event {
	var out []agentruntime.Event
	for _, g := range groups {
		out = append(out, g...)
	}
	return append(out, agentruntime.Done{})
}

// seedRunningCard 往库里放一张没有进程认领过的卡(上一个 agentred 进程留下、或归属不明)。
func seedRunningCard(t *testing.T, store *cardTranscript, toolCallID, taskID string) int64 {
	t.Helper()
	msg := &transcript_entity.Message{}
	require.NoError(t, msg.SetBlocks([]blocks.ContentBlock{
		&transcriptblocks.SubagentStateBlock{ParentToolCallID: toolCallID, Status: "running", Kind: "local_bash", TaskID: taskID},
	}))
	store.mu.Lock()
	defer store.mu.Unlock()
	store.nextID++
	store.bodies[store.nextID] = msg.BlocksJSON
	return store.nextID
}

func TestRuntime_GivenAgentProcessExits_ThenCardsItStillOwnsAreSettled(t *testing.T) {
	t.Run("Given a background command and subagent, When the process exits, Then the command is unknown, the subagent canceled, both published", func(t *testing.T) {
		rig := newExitRig(t)
		orphan := seedRunningCard(t, rig.store, "tu-orphan", "t-orphan")
		p1 := rig.newProc()
		msg := rig.run(t, p1, turnOf(bgBash("tu-bash", "b1"), bgAgent("tu-agent", "a1"))...)
		require.Equal(t, "running", rig.status(t, msg, "tu-bash"), "前提:后台任务活过发起它的那一轮")

		p1.exitNow()

		require.Eventually(t, func() bool { return rig.status(t, msg, "tu-bash") == "unknown" },
			2*time.Second, 5*time.Millisecond, "后台命令在 agent 进程退出后结果未知,不是已停止")
		require.Eventually(t, func() bool { return rig.status(t, msg, "tu-agent") == "canceled" },
			2*time.Second, 5*time.Millisecond)
		require.Eventually(t, func() bool {
			b, a := rig.publishedStatuses("tu-bash"), rig.publishedStatuses("tu-agent")
			return len(b) > 0 && b[len(b)-1] == "unknown" && len(a) > 0 && a[len(a)-1] == "canceled"
		}, 2*time.Second, 5*time.Millisecond, "改动作为持久帧推给对端")
		assert.Equal(t, "running", rig.status(t, orphan, "tu-orphan"), "不知道归谁的卡留给下次启动")
	})

	t.Run("Given the connection that started the process is gone, When the process exits, Then its cards are still settled and numbered", func(t *testing.T) {
		rig := newExitRig(t)
		p1 := rig.newProc()
		msg := rig.run(t, p1, turnOf(bgBash("tu-bash", "b1"))...)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, rig.h.Close(ctx))
		rig.notif.setOffline(true)
		rig.store.mu.Lock()
		seqBefore := rig.store.seq
		rig.store.mu.Unlock()

		p1.exitNow()

		require.Eventually(t, func() bool { return rig.status(t, msg, "tu-bash") == "unknown" },
			2*time.Second, 5*time.Millisecond)
		// 取号紧跟在改卡之后(同一次收尾里),所以也等它。
		require.Eventually(t, func() bool {
			rig.store.mu.Lock()
			defer rig.store.mu.Unlock()
			return rig.store.seq > seqBefore
		}, 2*time.Second, 5*time.Millisecond, "没有对端在线也取新的持久序号,重连后补得到")
	})

	t.Run("Given an autonomous turn of the exited process is still to be handled, When it arrives after the exit, Then it is handled first and its result is not overwritten", func(t *testing.T) {
		rig := newExitRig(t)
		p1 := rig.newProc()
		msg := rig.run(t, p1, turnOf(bgBash("tu-bash", "b1"), bgAgent("tu-agent", "a1"))...)

		p1.exit.MarkExited()
		time.Sleep(50 * time.Millisecond)
		p1.deliver(&agentruntime.CompletedBackgroundTask{ToolCallID: "tu-agent", TaskID: "a1", Status: "completed", Summary: "报告"},
			agentruntime.TextDelta{Text: "子代理完成了"}, agentruntime.Done{})
		rig.store.awaitFinished(t)
		p1.closeAutonomous()

		require.Eventually(t, func() bool { return rig.status(t, msg, "tu-bash") == "unknown" },
			2*time.Second, 5*time.Millisecond)
		assert.Equal(t, "completed", rig.status(t, msg, "tu-agent"))
		assert.NotContains(t, rig.publishedStatuses("tu-agent"), "canceled", "先处理完进程发来的通知,再收尾剩下的")
	})

	t.Run("Given the exited process's turn stream closed while agentred is still handling that turn, Then cards are settled only after the turn", func(t *testing.T) {
		rig := newExitRig(t)
		p1 := rig.newProc()
		events := make(chan agentruntime.Event, 8)
		rig.rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
			// runtime 那一侧已经交完这一轮(流已登记关闭),agentred 还在一条条处理。
			p1.exit.Open(agentruntime.ProcessStreamTurns)()
			return events, &agentruntime.RunResult{ProcessID: p1.exit.ProcessID(), ProcessExit: p1.exit}, nil
		}
		rig.mu.Lock()
		rig.current = p1
		rig.mu.Unlock()
		be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 1, Type: string(engine_profile_entity.TypeClaudeCode), Name: "x"}}
		_, err := rig.h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
			EngineProfile: engineProfileProto(t, be), ConversationId: convID(exitConv), AgentId: 7, Cwd: "/tmp", UserText: "go",
		})
		require.NoError(t, err)
		for _, ev := range append(bgBash("tu-bash", "b1"), bgAgent("tu-agent", "a1")...) {
			events <- ev
		}

		p1.exitNow()
		time.Sleep(100 * time.Millisecond)
		events <- agentruntime.SubagentDone{ToolCallID: "tu-agent", Info: agentruntime.SubagentInfo{TaskID: "a1", Status: "completed"}}
		events <- agentruntime.Done{}
		close(events)
		msg := rig.store.awaitFinished(t)

		require.Eventually(t, func() bool { return rig.status(t, msg, "tu-bash") == "unknown" },
			2*time.Second, 5*time.Millisecond)
		assert.Equal(t, "completed", rig.status(t, msg, "tu-agent"))
		assert.NotContains(t, rig.publishedStatuses("tu-agent"), "canceled", "这一轮处理完之前不收尾")
	})

	t.Run("Given the exited process's streams closed while agentred is still handling its last autonomous turn, Then cards are settled only after that turn", func(t *testing.T) {
		rig := newExitRig(t)
		p1 := rig.newProc()
		msg := rig.run(t, p1, turnOf(bgBash("tu-bash", "b1"), bgAgent("tu-agent", "a1"))...)
		events := make(chan agentruntime.Event, 4)
		p1.auto <- agentruntime.AutonomousTurn{Events: events, Result: &agentruntime.RunResult{}, Trigger: "background_task", ProcessID: p1.exit.ProcessID()}
		events <- agentruntime.TextDelta{Text: "还在处理"}

		// 进程已退出、流都已关闭,agentred 却还在转发那一轮。
		p1.exitNow()
		time.Sleep(100 * time.Millisecond)
		events <- agentruntime.SubagentDone{ToolCallID: "tu-agent", Info: agentruntime.SubagentInfo{TaskID: "a1", Status: "completed"}}
		events <- agentruntime.Done{}
		close(events)
		rig.store.awaitFinished(t)

		require.Eventually(t, func() bool { return rig.status(t, msg, "tu-bash") == "unknown" },
			2*time.Second, 5*time.Millisecond)
		assert.Equal(t, "completed", rig.status(t, msg, "tu-agent"))
		assert.NotContains(t, rig.publishedStatuses("tu-agent"), "canceled", "这一轮处理完之前不收尾")
	})

	t.Run("Given the exited process's turn ends with leftover steers replayed as the next turn on it, Then cards are settled only after the replay turn", func(t *testing.T) {
		rig := newExitRig(t)
		p1 := rig.newProc()
		var runs atomic.Int32
		rig.rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
			events := turnOf(bgBash("tu-bash", "b1"), bgAgent("tu-agent", "a1"))
			if runs.Add(1) > 1 {
				// 续跑的那一轮里,子代理交回了结果。
				events = []agentruntime.Event{
					agentruntime.SubagentDone{ToolCallID: "tu-agent", Info: agentruntime.SubagentInfo{TaskID: "a1", Status: "completed"}},
					agentruntime.Done{},
				}
			}
			ch, result := p1.turn(events...)
			return ch, result, nil
		}
		rig.rt.drainFn = drainOnce(agentruntime.ConsumedSteer{QueuedID: "q1", Text: "later"})
		// 续跑那一轮起手之前留一段空档:上一轮已交回它那份登记,续跑那一轮还没登记的话,
		// 收尾就会在这段空档里抢先跑。
		rig.store.startHook = func(n int64) {
			if n != 2 {
				return
			}
			deadline := time.Now().Add(300 * time.Millisecond)
			for time.Now().Before(deadline) && rig.status(t, 1, "tu-agent") == "running" {
				time.Sleep(5 * time.Millisecond)
			}
		}
		p1.exitNow()

		first := rig.run(t, p1)
		rig.store.awaitFinished(t)

		require.Eventually(t, func() bool { return rig.status(t, first, "tu-bash") == "unknown" },
			2*time.Second, 5*time.Millisecond)
		assert.Equal(t, "completed", rig.status(t, first, "tu-agent"))
		assert.NotContains(t, rig.publishedStatuses("tu-agent"), "canceled", "续跑那一轮处理完之前不收尾")
	})

	t.Run("Given a newer process re-invoked a task, When the old process exits, Then that task and the newer process's stream are untouched", func(t *testing.T) {
		rig := newExitRig(t)
		p1 := rig.newProc()
		first := rig.run(t, p1, turnOf(bgBash("tu-bash", "b1"), bgAgent("tu-agent", "a1"))...)
		p2 := rig.newProc()
		second := rig.run(t, p2, turnOf([]agentruntime.Event{
			agentruntime.SubagentStarted{ToolCallID: "tu-agent-resume", Info: agentruntime.SubagentInfo{
				TaskID: "a1", Kind: "local_agent", TaskDescription: "调研", Status: "running",
			}},
		})...)
		// 旧进程的自主续轮流还开着,新进程的那一条照样有人消费。
		p2.deliver(nil, agentruntime.TextDelta{Text: "新进程的自主续轮"}, agentruntime.Done{})
		rig.store.awaitFinished(t)

		p1.exitNow()

		require.Eventually(t, func() bool { return rig.status(t, first, "tu-bash") == "unknown" },
			2*time.Second, 5*time.Millisecond)
		assert.Equal(t, "running", rig.status(t, first, "tu-agent"), "新进程重新叫起的任务归新进程")
		assert.Equal(t, "running", rig.status(t, second, "tu-agent-resume"))
	})

	t.Run("Given the conversation gets a newer process right after a turn's run returns, When the old process exits, Then the old process's cards are still settled", func(t *testing.T) {
		rig := newExitRig(t)
		p1, p2 := rig.newProc(), rig.newProc()
		// runtime 的自主续轮流按会话取:谁在订阅那一刻是这条会话的进程,拿到的就是谁的流。
		// 第一次订阅在闸门上停住,让「Run 已经交回、会话随即换了新进程」这一步能插在订阅之前。
		entered, gate := make(chan struct{}), make(chan struct{})
		var once sync.Once
		autoFn := rig.rt.autoFn
		rig.rt.mu.Lock()
		rig.rt.autoFn = func(sid int64) <-chan agentruntime.AutonomousTurn {
			once.Do(func() {
				close(entered)
				<-gate
			})
			return autoFn(sid)
		}
		rig.rt.mu.Unlock()
		rig.mu.Lock()
		rig.current, rig.next = p1, turnOf(bgBash("tu-bash", "b1"))
		rig.mu.Unlock()
		returned := make(chan error, 1)
		go func() {
			be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 1, Type: string(engine_profile_entity.TypeClaudeCode), Name: "x"}}
			_, err := rig.h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
				EngineProfile: engineProfileProto(t, be), ConversationId: convID(exitConv), AgentId: 7, Cwd: "/tmp", UserText: "go",
			})
			returned <- err
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("the turn's process autonomous stream was never subscribed")
		}
		select {
		case err := <-returned:
			// Run 交回时 p1 的流还没订上:会话此刻换成新进程 p2。
			require.NoError(t, err)
			rig.mu.Lock()
			rig.current = p2
			rig.mu.Unlock()
			close(gate)
		case <-time.After(100 * time.Millisecond):
			close(gate)
			require.NoError(t, <-returned)
		}
		first := rig.store.awaitFinished(t)
		require.Eventually(t, func() bool { return rig.runningSessions() == 0 }, 2*time.Second, 5*time.Millisecond)
		rig.run(t, p2, turnOf()...)

		p1.exitNow()

		require.Eventually(t, func() bool { return rig.status(t, first, "tu-bash") == "unknown" },
			2*time.Second, 5*time.Millisecond, "旧进程的收尾不被新进程的流拖住")
	})

	t.Run("Given agentred is stopping, When the process exits, Then nothing is settled", func(t *testing.T) {
		rig := newExitRig(t)
		p1 := rig.newProc()
		msg := rig.run(t, p1, turnOf(bgBash("tu-bash", "b1"))...)
		beginShutdownForTest(t)

		p1.exitNow()
		// 等这个进程的退出处理真正跑完,再断言它什么都没改。
		handlers.WaitProcessExitWatchers(rig.procs)

		assert.Equal(t, "running", rig.status(t, msg, "tu-bash"), "停止中不与收尾抢,卡留给下次启动")
		assert.Zero(t, rig.settler.calls)
		assert.Zero(t, rig.open.settleCalls())
	})
}

// Given 一个仍在的进程拥有一个任务, When 另一条连接停止这个任务而 runtime 报「没有活跃轮次」,
// Then 那张卡不被收尾 —— 它归那个仍在的进程。
func TestStopBackgroundTask_GivenALiveProcessOwnsTheTask_ThenItsCardIsNotSettled(t *testing.T) {
	rig := newExitRig(t)
	p1 := rig.newProc()
	msg := rig.run(t, p1, turnOf(bgBash("tu-bash", "b1"))...)
	rig.rt.stopBgErr = agentruntime.ErrNoActiveTurn
	rig.deps.TaskCards.(*taskCards).ids["b1"] = "tu-bash"
	other := rig.connect()
	other.Adopt(context.Background(), convID(exitConv), engine_profile_entity.TypeClaudeCode)

	_, err := other.StopBackgroundTask(context.Background(), &agentrewire.RuntimeStopBackgroundTaskRequest{
		ConversationId: convID(exitConv), TaskId: "b1",
	})

	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
	assert.Equal(t, "running", rig.status(t, msg, "tu-bash"), "仍被进程认领的任务不由停止收尾")
	assert.Zero(t, rig.settler.calls)
}

// Given Pi 一轮里派出的子代理还没有结果, When 这一轮收场、Pi 的进程随 generation 关闭而退出,
// Then 那张子代理卡改为已停止(Pi 也报进程身份,走同一条收尾)。
func TestRuntime_GivenPiProcessExitsWithAnUnfinishedSubagent_ThenItsCardIsCanceled(t *testing.T) {
	rig := newExitRig(t)
	p := rig.newProc()
	pi := newScriptedPreparedPiRT("pi-session-exit")
	run := pi.prepared[0]
	run.result.ProcessID, run.result.ProcessExit = p.exit.ProcessID(), p.exit
	closeTurn := p.exit.Open(agentruntime.ProcessStreamTurns)
	deps := rig.deps
	deps.RuntimeFor = func(engine_profile_entity.BackendType) agentruntime.Runtime { return pi }
	h := handlers.NewRuntimeHandlers(deps)
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypePiAgent)}}
	params := &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(exitConv), PermissionMode: "generation-exit"}
	ctx := context.Background()
	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params)
	require.NoError(t, err)

	run.events <- agentruntime.ToolCall{ID: "tu-pi", Name: "subagent", Input: json.RawMessage(`{"task":"查"}`)}
	run.events <- agentruntime.SubagentStarted{ToolCallID: "tu-pi", Info: agentruntime.SubagentInfo{
		Mode: "single", Status: "running", Runs: []agentruntime.SubagentRun{{ID: "run-1", Task: "查", Status: "running"}},
	}}
	run.events <- agentruntime.Done{}
	run.finish()
	closeTurn()
	msg := rig.store.awaitFinished(t)
	select {
	case <-run.closed: // generation 收尾关掉了 Pi 的进程
	case <-time.After(2 * time.Second):
		t.Fatal("Pi generation was not finalized")
	}
	p.exit.MarkExited()

	require.Eventually(t, func() bool { return rig.status(t, msg, "tu-pi") == "canceled" },
		2*time.Second, 5*time.Millisecond, "包含运行的 Pi 子代理在进程退出后是已停止")
	card := rig.store.card(t, msg, "tu-pi")
	require.Len(t, card.Runs, 1)
	assert.Equal(t, "canceled", card.Runs[0].Status, "没有结果的运行与卡同一个状态")
}
