package handlers_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// runtime_delivery_test.go 钉住运行中发消息的送达约定在 agentred 这一侧原样进出 runtime。

// deliveryRT 在 fullRT 之上记下交给引擎的整条请求，并能改送达方式。
type deliveryRT struct {
	*fullRT
	receipt  agentruntime.SteerReceipt
	err      error
	requests []agentruntime.SteerRequest
	changes  []modeChange
	profiles map[int64]agentruntime.DeliveryProfile
}

// phone 是另一台设备发来的插话的来源。
var phone = turnhandover.Source{Device: "sha256:phone", Name: "iPhone"}

// queueHolding 交回一份已经排着 msgs 的队列。
func queueHolding(cid string, msgs ...turnhandover.Message) *handlers.SessionQueue {
	q := handlers.NewSessionQueue(nil)
	for _, m := range msgs {
		q.AcceptForTest(cid, m)
	}
	return q
}

// lastQueue 交回最近推出去的那份队列，没推过为 nil。
func lastQueue(frames []notifyFrame) (last *wire.MessageQueueFrame) {
	for _, f := range frames {
		if q, ok := f.params.(*wire.MessageQueueFrame); ok {
			last = q
		}
	}
	return last
}

type modeChange struct {
	sid  int64
	id   string
	mode agentruntime.DeliveryMode
}

func (r *deliveryRT) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.requests = append(r.requests, req)
	return r.receipt, r.err
}

func (r *deliveryRT) ChangeSteerMode(_ context.Context, sid int64, id string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	r.changes = append(r.changes, modeChange{sid, id, mode})
	return r.receipt, r.err
}

func (r *deliveryRT) DeliveryProfile(sid int64) agentruntime.DeliveryProfile { return r.profiles[sid] }

func storedImage(t *testing.T, data []byte) *agentrewire.StoredBlock {
	t.Helper()
	stored, err := blocks.Encode(blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: data}})
	require.NoError(t, err)
	return &agentrewire.StoredBlock{Type: stored.Type, Data: stored.Data}
}

// deliveryHandlers 在 conversation cid 上开着一轮，其后的插话由 rt 收。
func deliveryHandlers(t *testing.T, rt *deliveryRT, queue *handlers.SessionQueue, cid string) (*handlers.RuntimeHandlers, *recordingOutbound, *scriptedTurns) {
	t.Helper()
	turns := newScriptedTurns(3)
	rt.runFn = turns.run
	notif, sess := newRecordingOutbound(), newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Queue: queue,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})
	_, err := h.Run(context.Background(), claudeRunRequest(t, cid))
	require.NoError(t, err)
	return h, notif, turns
}

// Given 对端发来的消息点名了送达方式、带着图片（控制台只放图片，桌面端连文字块一起放），
// When 它到 agentred，Then runtime 收到同一份请求，应答就是它的回执。
func TestRuntime_Steer_GivenModeAndImages_ThenTheEngineGetsThemAndItsReceiptComesBack(t *testing.T) {
	receipt := agentruntime.SteerReceipt{Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true}
	rt := &deliveryRT{fullRT: &fullRT{}, receipt: receipt}
	cid := convID(401)
	h, _, turns := deliveryHandlers(t, rt, nil, cid)
	defer close(turns.turns[0].events)
	image := blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1, 2}}}
	text := &agentrewire.StoredBlock{Type: "text", Data: []byte(`{"text":"看图"}`)}

	for name, tc := range map[string]struct {
		text   string
		stored []*agentrewire.StoredBlock
		want   []blocks.ContentBlock
	}{
		"console sends images only": {"看图", []*agentrewire.StoredBlock{storedImage(t, []byte{1, 2})}, []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, image}},
		"desktop sends every block": {"看图", []*agentrewire.StoredBlock{text, storedImage(t, []byte{1, 2})}, []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, image}},
		"image without text":        {"", []*agentrewire.StoredBlock{storedImage(t, []byte{1, 2})}, []blocks.ContentBlock{image}},
		"text only":                 {"看图", []*agentrewire.StoredBlock{text}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			rt.requests = nil
			res, err := h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{
				ConversationId: cid, QueuedId: name, Text: tc.text, Mode: "insert", UserBlocks: tc.stored,
			})
			require.NoError(t, err)
			require.Len(t, rt.requests, 1)
			assert.Equal(t, agentruntime.SteerRequest{QueuedID: name, Text: tc.text, Mode: agentruntime.DeliverInsert, Blocks: tc.want}, rt.requests[0])
			assert.Equal(t, []any{name, "after_turn", "after_turn", true, true},
				[]any{res.GetQueuedId(), res.GetMode(), res.GetState(), res.GetCancellable(), res.GetCanSendNow()})
		})
	}

	_, err := h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{
		ConversationId: cid, QueuedId: "big", UserBlocks: []*agentrewire.StoredBlock{storedImage(t, bytes.Repeat([]byte{1}, int(wirelimits.MaxAttachmentBytes)+1))},
	})
	require.Error(t, err, "超出附件预算的整条拒绝，不截断")
}

// Given 手机发来的一条还排着，When 另一台设备把它改成「立即」，或改的时候被引擎拒绝，
// Then 引擎收到的是改方式，这条消息送达时来源仍是手机。
func TestRuntime_Steer_GivenAModeChange_ThenTheSubmitterStays(t *testing.T) {
	receipt := agentruntime.SteerReceipt{Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep}
	rt := &deliveryRT{fullRT: &fullRT{}, receipt: receipt}
	cid := convID(402)
	src := queueHolding(cid, turnhandover.Message{ID: "q", Source: phone})
	h, notif, turns := deliveryHandlers(t, rt, src, cid)
	change := &agentrewire.RuntimeSteerRequest{ConversationId: cid, QueuedId: "q", Mode: "now", ChangeMode: true}

	res, err := h.Steer(context.Background(), change)
	require.NoError(t, err)
	assert.Equal(t, []any{"q", "now", "waiting_step", false}, []any{res.GetQueuedId(), res.GetMode(), res.GetState(), res.GetCancellable()})
	assert.Equal(t, []modeChange{{handlers.RuntimeSessionKey(cid), "q", agentruntime.DeliverNow}}, rt.changes)
	assert.Empty(t, rt.requests, "改方式不是一条新消息")

	for _, refusal := range []error{agentruntime.ErrUnsupported, agentruntime.ErrSteerNotFound} {
		rt.err = refusal
		_, err = h.Steer(context.Background(), change)
		require.ErrorIs(t, err, refusal)
	}

	rt.changes = nil
	for _, incomplete := range []*agentrewire.RuntimeSteerRequest{
		{ConversationId: cid, Mode: "now", ChangeMode: true},
		{ConversationId: cid, QueuedId: "q", ChangeMode: true},
	} {
		_, err = h.Steer(context.Background(), incomplete)
		require.ErrorIs(t, err, rpcerror.ErrInvalidParams)
	}
	assert.Empty(t, rt.changes)

	turns.turns[0].events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: "q", Text: "x"}}}
	close(turns.turns[0].events)
	waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")
	consumed := consumedIn(notif.snapshot(), wire.NotifyEvent)
	require.Len(t, consumed, 1)
	assert.Equal(t, devicefp.Initiator("sha256:phone"), consumed[0].SourcePeer)
	assert.Equal(t, "iPhone", consumed[0].SourceName)

	// 这一轮已经收场：改方式与撤回一样仍问得到那个引擎，由它说这一条已经读走。
	_, err = h.Steer(context.Background(), change)
	assert.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
	_, err = h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{ConversationId: convID(499), QueuedId: "q", Mode: "now", ChangeMode: true})
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// Given 引擎不会改送达方式，When 对端来改，Then 答不支持。
func TestRuntime_Steer_GivenAnEngineWithoutModeChange_ThenItIsUnsupported(t *testing.T) {
	ctx, _, h, live := runtimeWithLiveSession(t, &fullRT{}, 403)
	defer close(live)
	_, err := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(403), QueuedId: "q", Mode: "now", ChangeMode: true})
	assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
}

// Given 同一个引擎对某条会话答得与通常不同，When 点名那条会话问能力，Then 答的是那条会话的。
func TestRuntime_Capabilities_AnswersDeliveryPerSession(t *testing.T) {
	cid := convID(404)
	usual := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverNow}, NowKeepsCommands: true, Receipts: true}
	oldCLI := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{agentruntime.DeliverAfterTurn}}
	rt := &deliveryRT{fullRT: &fullRT{}, profiles: map[int64]agentruntime.DeliveryProfile{0: usual, handlers.RuntimeSessionKey(cid): oldCLI}}
	h, _, turns := deliveryHandlers(t, rt, nil, cid)
	defer close(turns.turns[0].events)

	res, err := h.Capabilities(context.Background(), &agentrewire.RuntimeCapabilitiesRequest{BackendType: "claudecode"})
	require.NoError(t, err)
	assert.Equal(t, []string{"insert", "now"}, res.GetDelivery().GetModes())
	assert.True(t, res.GetDelivery().GetNowKeepsCommands())
	assert.True(t, res.GetDelivery().GetReceipts())

	res, err = h.Capabilities(context.Background(), &agentrewire.RuntimeCapabilitiesRequest{BackendType: "claudecode", ConversationId: cid})
	require.NoError(t, err)
	assert.Equal(t, []string{"after_turn"}, res.GetDelivery().GetModes())
}

// Given 一轮收尾时留下一条图文、一条只有图片的，When agentred 续跑下一轮，
// Then 引擎收到合并后的文字与全部图片，开轮帧说得出这一轮回应哪几条（文字、几张图、来源、注记
// 都在）；图片字节不在预览里再各带一份。
func TestRuntime_Fanout_GivenLeftoverImages_ThenTheReplayCarriesThem(t *testing.T) {
	first := blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1}}}
	second := blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{2}}}
	steers := []agentruntime.ConsumedSteer{
		{QueuedID: "q1", Text: "看图", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, first}},
		{QueuedID: "q2", Blocks: []blocks.ContentBlock{second}, Note: agentruntime.SteerNoteUnconfirmed},
		{QueuedID: "empty"},
	}
	rt := &deliveryRT{fullRT: &fullRT{drainFn: drainOnce(steers...)}}
	src := queueHolding(convID(405), turnhandover.Message{ID: "q2", Source: phone})
	_, notif, turns := deliveryHandlers(t, rt, src, convID(405))
	turns.turns[0].result.Preempted = true
	close(turns.turns[0].events)
	waitDone(t, notif, wire.NotifyAutonomousTurnStarted, 1, "the replay turn to be announced")
	defer close(turns.turns[1].events)

	runs := rt.runRequests()
	require.Len(t, runs, 2)
	assert.Equal(t, "看图", runs[1].UserText)
	assert.Equal(t, []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, first, second}, runs[1].UserBlocks)

	frames := notif.snapshot()
	placeholder := blocks.ImageBlock{MediaType: "image/png"}
	want := []agentruntime.ConsumedSteer{steers[0], steers[1]}
	want[0].Blocks = []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, placeholder}
	want[1].Blocks = []blocks.ContentBlock{placeholder}
	want[1].SourcePeer, want[1].SourceName = "sha256:phone", "iPhone"
	assert.Equal(t, want, consumedIn(frames, wire.NotifyEvent))
	started := frames[frameIndex(frames, isMethod(wire.NotifyAutonomousTurnStarted))].params.(*wire.AutonomousTurnStartedFrame)
	assert.Equal(t, want, started.Queued)
	done := frames[frameIndex(frames, isMethod(wire.NotifyRunResultDone))].params.(*wire.RunResultDoneFrame)
	assert.True(t, done.Preempted, "为了马上发出排着的消息而截断的一轮，对端要知道")
}

// Given 引擎自己为排着的消息开了一轮，轮里又读走一条，When agentred 转发这一轮，
// Then 两处都带着各自的来源。
func TestRuntime_AutonomousTurn_GivenQueuedMessages_ThenTheirSubmittersReachThePeers(t *testing.T) {
	rt := &deliveryRT{fullRT: &fullRT{}}
	source := autonomousSource(rt.fullRT)
	defer close(source)
	src := queueHolding(convID(406), turnhandover.Message{ID: "q1", Source: phone, HostOpens: true},
		turnhandover.Message{ID: "q2", Source: turnhandover.Source{Device: "sha256:web", Name: "Chrome"}, HostOpens: true})
	_, notif, turns := deliveryHandlers(t, rt, src, convID(406))
	close(turns.turns[0].events)
	waitDone(t, notif, wire.NotifyRunResultDone, 1, "the user's turn to end")

	events := make(chan agentruntime.Event, 1)
	events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "二"}}}
	close(events)
	source <- agentruntime.AutonomousTurn{
		Events: events, Result: &agentruntime.RunResult{}, Trigger: "queued_message",
		Queued: []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "一"}},
	}
	waitDone(t, notif, wire.NotifyAutonomousTurnDone, 1, "the queued turn to end")

	frames := notif.snapshot()
	started := frames[frameIndex(frames, isMethod(wire.NotifyAutonomousTurnStarted))].params.(*wire.AutonomousTurnStartedFrame)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "一", SourcePeer: "sha256:phone", SourceName: "iPhone"}}, started.Queued)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "二", SourcePeer: "sha256:web", SourceName: "Chrome"}}, consumedIn(frames, wire.NotifyAutonomousTurnEvent))
}

// consumedIn 收集某一族事件帧里报告取走的消息。
func consumedIn(frames []notifyFrame, method string) []agentruntime.ConsumedSteer {
	var out []agentruntime.ConsumedSteer
	for _, f := range frames {
		if frame, ok := f.params.(*wire.EventFrame); ok && f.method == method {
			if sc, ok := frame.Event.(agentruntime.SteerConsumed); ok {
				out = append(out, sc.Steers...)
			}
		}
	}
	return out
}

// startingRT 的一轮要等引擎里别的一轮（Hermes 断线前那一轮还在跑），等多久由那一轮说了算。
type startingRT struct {
	*fullRT
	starting, aborted chan struct{}
	queued            []string
}

func (r *startingRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	close(r.starting)
	<-r.aborted
	return nil, nil, agentruntime.ErrAborted
}

func (r *startingRT) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.queued = append(r.queued, req.QueuedID)
	return agentruntime.SteerReceipt{Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn}, nil
}

func (r *startingRT) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	close(r.aborted)
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
}

// Given 这条连接上的第一轮还没开起来，When 用户再发一条、然后点停止，Then 两件事都到得了引擎，
// 那一轮不再开。
func TestRuntime_GivenATurnStillStarting_ThenItTakesMessagesAndCanBeStopped(t *testing.T) {
	rt := &startingRT{fullRT: &fullRT{}, starting: make(chan struct{}), aborted: make(chan struct{})}
	notif, sess := newRecordingOutbound(), newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})
	cid := convID(403)
	ran := make(chan error, 1)
	go func() {
		_, err := h.Run(context.Background(), claudeRunRequest(t, cid))
		ran <- err
	}()
	<-rt.starting

	res, err := h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{ConversationId: cid, QueuedId: "q", Text: "m"})
	if assert.NoError(t, err) {
		assert.Equal(t, "after_turn", res.GetState())
		assert.Equal(t, []string{"q"}, rt.queued)
	}
	out, err := h.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: cid})
	if !assert.NoError(t, err) {
		close(rt.aborted)
		return
	}
	assert.Equal(t, string(agentruntime.TurnKindUser), out.GetTurnKind())
	assert.ErrorIs(t, <-ran, agentruntime.ErrAborted)
	_, err = h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{ConversationId: cid, QueuedId: "q", Text: "m"})
	var used *rpcerror.Error
	require.ErrorAs(t, err, &used, "编号还占着")
	assert.Eventually(t, func() bool {
		last := lastQueue(notif.snapshot())
		return last != nil && len(last.Queued) == 0 && len(last.Undelivered) == 1
	}, 2*time.Second, time.Millisecond, "没开起来的一轮收下的消息留给用户，不再等引擎回答")
}
