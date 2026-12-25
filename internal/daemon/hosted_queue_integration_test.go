package daemon

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover/queuetest"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// hosted_queue_integration_test.go:桌面端看一条在 agentred 上执行的会话,队列以 agentred 为准(规格
// 2026-12-24-shared-message-queue)。桌面端这一侧是它真正用的 remote.Runtime。

const hostedQueueSession = int64(940)

// Given 桌面端经 remote.Runtime 用一条 agentred 上的会话 Then 它看到、领到的与 agentred 自己的界面一致。
func TestIntegration_HostedQueue_Contract(t *testing.T) {
	queuetest.Run(t, newHostedQueueFixture)
}

type hostedQueueView struct {
	*pairedTestRig
	engine *holdingEngine
	ended  chan struct{}
	sent   int
}

func newHostedQueueFixture(t *testing.T, rec *queuetest.Recorder) queuetest.Fixture {
	t.Helper()
	f := &hostedQueueView{pairedTestRig: bootRemoteRig(t, nil), engine: newHoldingEngine(), ended: make(chan struct{}, 8)}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, f.engine))
	f.runner.ObserveMessageQueue(hostedQueueSession, turnhandover.Snapshot{}, rec.Observe)
	f.NextTurn(t)
	// 仓储是全局的:下一个用例换掉它们之前,在跑的那一轮要先收场。
	t.Cleanup(func() {
		if f.engine.running() {
			f.engine.end(agentruntime.ErrAborted)
			f.awaitEnd(t)
		}
	})
	return f
}

func (f *hostedQueueView) awaitEnd(t *testing.T) {
	t.Helper()
	select {
	case <-f.ended:
	case <-time.After(30 * time.Second):
		t.Fatal("这一轮没有收场")
	}
}

func (f *hostedQueueView) NextTurn(t *testing.T) {
	events, _ := f.startRun(t, hostedQueueSession)
	go func() {
		for range events { //nolint:revive // 只等它收场
		}
		f.ended <- struct{}{}
	}()
}

func (f *hostedQueueView) steer(t *testing.T, req agentruntime.SteerRequest) string {
	t.Helper()
	f.sent++
	req.QueuedID = "m-" + strconv.Itoa(f.sent)
	_, err := f.runner.Steer(t.Context(), hostedQueueSession, req)
	require.NoError(t, err)
	return req.QueuedID
}

func (f *hostedQueueView) Senders() []queuetest.Sender {
	sender := func(kind queuetest.Kind, want turnhandover.Source, req agentruntime.SteerRequest) queuetest.Sender {
		return queuetest.Sender{Kind: kind, Want: want, Send: func(t *testing.T, text string) string {
			req.Text = text
			return f.steer(t, req)
		}}
	}
	own := func(origin *agentruntime.TurnOrigin) turnhandover.Source {
		return turnhandover.Source{Device: rigDeviceFingerprint, Name: "test-mac", Origin: origin}
	}
	app := &agentruntime.TurnOrigin{Kind: "app", Name: "周报", Person: "小王"}
	plugin := &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"}
	agrctl := &agentruntime.TurnOrigin{Kind: turnhandover.OriginAgrctl}
	return []queuetest.Sender{
		sender(queuetest.KindLocal, own(nil), agentruntime.SteerRequest{}),
		sender(queuetest.KindDevice, turnhandover.Source{Device: "sha256:phone", Name: "手机"},
			agentruntime.SteerRequest{SourcePeer: "sha256:phone", SourceName: "手机"}),
		sender(queuetest.KindApp, own(app), agentruntime.SteerRequest{Origin: app}),
		sender(queuetest.KindPlugin, own(plugin), agentruntime.SteerRequest{Origin: plugin}),
		sender(queuetest.KindAgrctl, own(agrctl), agentruntime.SteerRequest{Origin: agrctl}),
	}
}

func (f *hostedQueueView) ChangeMode(t *testing.T, id string) {
	_, err := f.runner.ChangeSteerMode(t.Context(), hostedQueueSession, id, agentruntime.DeliverAfterTurn)
	require.NoError(t, err)
}

func (f *hostedQueueView) SendImage(t *testing.T, text string, png []byte) string {
	return f.steer(t, agentruntime.SteerRequest{Text: text, Blocks: []blocks.ContentBlock{
		blocks.TextBlock{Text: text}, blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: png}},
	}})
}

func (f *hostedQueueView) SendRead(t *testing.T, text string) (string, uint64) {
	defer f.engine.readNext()()
	_, revision, err := f.runner.SteerHosted(t.Context(), hostedQueueSession, agentruntime.SteerRequest{QueuedID: "read-at-once", Text: text})
	require.NoError(t, err)
	return "read-at-once", revision
}

func (f *hostedQueueView) Claim(req queuetest.ClaimRequest) ([]queuetest.Claimed, error) {
	got, err := f.runner.ClaimQueued(context.Background(), hostedQueueSession, remote.QueueClaim{
		ClaimID: req.ClaimID, Scope: req.Scope, IDs: req.IDs, Discard: req.Discard,
	})
	if err != nil {
		return nil, err
	}
	out := []queuetest.Claimed{}
	for _, m := range got.Messages {
		claimed := queuetest.Claimed{ID: m.ID, Text: m.Text}
		for _, b := range m.Blocks {
			if img, ok := b.(blocks.ImageBlock); ok {
				claimed.Images = append(claimed.Images, img.Source.Inline)
			}
		}
		out = append(out, claimed)
	}
	return out, nil
}

func (f *hostedQueueView) EngineTook(_ *testing.T, id string) { f.engine.took(id) }

func (f *hostedQueueView) AlreadyRead(err error) bool {
	return errors.Is(err, agentruntime.ErrSteerNotFound)
}

func (f *hostedQueueView) Withdraw(t *testing.T, id string) {
	_, err := f.runner.CancelSteer(t.Context(), hostedQueueSession, id)
	require.NoError(t, err)
}

func (f *hostedQueueView) Stop(t *testing.T) { f.StopCounted(t) }

func (f *hostedQueueView) StopCounted(t *testing.T) int {
	outcome, err := f.runner.Abort(t.Context(), hostedQueueSession, 0)
	require.NoError(t, err)
	f.awaitEnd(t)
	return outcome.Undelivered
}

func (f *hostedQueueView) Fail(t *testing.T, read ...agentruntime.ConsumedSteer) {
	f.engine.report(read...)
	f.engine.end(errors.New("boom"))
	f.awaitEnd(t)
}

func (f *hostedQueueView) Delete(t *testing.T) {
	_, err := wirecall.SessionDelete(t.Context(), f.cli, &agentrewire.SessionDeleteRequest{ConversationId: convID(hostedQueueSession)})
	require.NoError(t, err)
}

// Load 是重启过的桌面端:手上什么都没有,靠补齐拿到。同一台设备的新连接接走之后的帧,那一轮由它等收场。
func (f *hostedQueueView) Load(t *testing.T) turnhandover.Snapshot {
	conn := f.connectSameDevice(t)
	observeQueue(conn.Conn(), func(turnhandover.Snapshot) {}, f.ended)
	t.Cleanup(func() {
		f.engine.end(agentruntime.ErrAborted)
		f.awaitEnd(t)
	})
	rt := remote.New(conn, remote.WithConversationIDResolver(convID))
	got := make(chan turnhandover.Snapshot, 8)
	rt.ObserveMessageQueue(hostedQueueSession, turnhandover.Snapshot{}, func(snap turnhandover.Snapshot) { got <- snap })
	_, err := rt.CatchUpSessions(t.Context(), []int64{hostedQueueSession})
	require.NoError(t, err)
	for {
		select {
		case snap := <-got:
			if snap.Revision > 0 { // 0 是接上时按进程号给出的空队列
				return snap
			}
		case <-time.After(30 * time.Second):
			t.Fatal("打开会话没有收到队列")
		}
	}
}

// Given 两条还排着 When 停止 Then agentred 说出有几条没有送到,那几条留在它的「未发送」里。
func TestIntegration_HostedQueue_TheHostCountsWhatAStopLeftUndelivered(t *testing.T) {
	rec := queuetest.NewRecorder()
	f := newHostedQueueFixture(t, rec).(*hostedQueueView)
	ids := []string{f.steer(t, agentruntime.SteerRequest{Text: "a"}), f.steer(t, agentruntime.SteerRequest{Text: "b"})}
	rec.Await(t, ids, []string{})
	outcome, err := f.runner.Abort(t.Context(), hostedQueueSession, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, outcome.Undelivered)
	f.awaitEnd(t)
	rec.Await(t, []string{}, ids)
}

// Given 闲置会话还有两条未发送的,桌面端断了线 When 期间别处丢弃了一条,之后重连
// Then 断开时留着原来的两条,重连后与 agentred 一致;再丢弃剩下的,仍然收得到。
func TestIntegration_HostedQueue_AnIdleSessionIsConsistentAfterReconnecting(t *testing.T) {
	rig := bootRemoteRig(t, nil)
	engine := newHoldingEngine()
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, engine))
	gate := make(chan struct{})
	rt := rig.durableRunner(t, &notifyRecorder{}, gate, newConnStateLog(), newPreviewLog())
	rec := queuetest.NewRecorder()
	rt.ObserveMessageQueue(hostedQueueSession, turnhandover.Snapshot{}, rec.Observe)
	events, _ := rig.startRunOn(t, rt, hostedQueueSession)
	for _, id := range []string{"u1", "u2"} {
		_, err := rt.Steer(t.Context(), hostedQueueSession, agentruntime.SteerRequest{QueuedID: id, Text: id})
		require.NoError(t, err)
	}
	rec.Await(t, []string{"u1", "u2"}, []string{})
	engine.end(errors.New("boom"))
	drainRuntimeEvents(t, events, 10*time.Second)
	before := rec.Await(t, []string{}, []string{"u1", "u2"})

	elsewhere := rig.connectSameDeviceProtobuf(t)
	discard := func(conn client.ProtobufConnection, id string) {
		_, err := wirecall.RuntimeCancelSteer(t.Context(), conn, &agentrewire.RuntimeCancelSteerRequest{
			ConversationId: convID(hostedQueueSession), ClaimId: "d-" + id, Scope: turnhandover.ScopeUndelivered, QueuedIds: []string{id}, Discard: true,
		})
		require.NoError(t, err)
	}
	require.NoError(t, rig.proto.Close())
	discard(elsewhere, "u1")
	assert.Equal(t, before, rec.Await(t, []string{}, []string{"u1", "u2"}), "断开时保留最后看到的")

	close(gate)
	rec.Await(t, []string{}, []string{"u2"})
	_, err := rt.ClaimQueued(t.Context(), hostedQueueSession, remote.QueueClaim{ClaimID: "d-u2", Scope: turnhandover.ScopeUndelivered, Discard: true})
	require.NoError(t, err)
	rec.Await(t, []string{}, []string{})
}
