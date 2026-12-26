package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover/queuetest"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// agentred 跑 queuetest 的公共约定,全程走线上协议。
func TestIntegration_MessageQueue_Contract(t *testing.T) {
	queuetest.Run(t, newDaemonQueueFixture)
}

type daemonQueue struct {
	*queueRig
	// ended 每收到一轮的终态帧就有一个。
	ended chan struct{}
	sent  int
}

func newDaemonQueueFixture(t *testing.T, rec *queuetest.Recorder) queuetest.Fixture {
	t.Helper()
	f := &daemonQueue{queueRig: newQueueRig(t, engine_profile_entity.TypeCodex, 895), ended: make(chan struct{}, 8)}
	observeQueue(f.browser.Conn(), rec.Observe, f.ended)
	// 仓储是全局的:下一个用例换掉它们之前,在跑的那一轮要先收场。
	t.Cleanup(func() {
		if f.engine.running() {
			f.engine.end(agentruntime.ErrAborted)
			f.awaitEnd(t)
		}
	})
	return f
}

// observeQueue 把一条连接收到的队列交给 observe,终态帧记进 ended。
func observeQueue(conn *protorpc.Conn, observe func(turnhandover.Snapshot), ended chan<- struct{}) {
	conn.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		if q := n.GetMessageQueue(); q != nil {
			observe(turnhandover.Snapshot{
				HostRunID: q.GetHostRunId(), Revision: q.GetRevision(),
				Queued: queueEntries(q.GetQueued()), Undelivered: queueEntries(q.GetUndelivered()),
			})
		}
		if n.GetRunResultDone() != nil && ended != nil {
			ended <- struct{}{}
		}
		return nil
	})
}

func queueEntries(ms []*agentrewire.QueuedMessage) []turnhandover.Entry {
	out := make([]turnhandover.Entry, 0, len(ms))
	for _, m := range ms {
		source := turnhandover.Source{Device: devicefp.Initiator(m.GetSourceDevice()), Name: m.GetSourceDeviceName()}
		if o := m.GetOrigin(); o != nil {
			source.Origin = &agentruntime.TurnOrigin{Kind: o.GetKind(), Name: o.GetName(), Person: o.GetPerson()}
		}
		out = append(out, turnhandover.Entry{
			ID: m.GetQueuedId(), Text: m.GetText(), Source: source,
			Delivery: turnhandover.Delivery{Mode: agentruntime.DeliveryMode(m.GetMode()), Cancellable: m.GetCancellable()},
		})
	}
	return out
}

func (f *daemonQueue) awaitEnd(t *testing.T) {
	t.Helper()
	select {
	case <-f.ended:
	case <-time.After(30 * time.Second):
		t.Fatal("这一轮没有收场")
	}
}

func (f *daemonQueue) Senders() []queuetest.Sender {
	sender := func(kind queuetest.Kind, want turnhandover.Source, req *agentrewire.RuntimeSteerRequest) queuetest.Sender {
		return queuetest.Sender{Kind: kind, Want: want, Send: func(t *testing.T, text string) string {
			f.sent++
			id := string(kind) + "-" + strconv.Itoa(f.sent)
			f.steer(t, &agentrewire.RuntimeSteerRequest{
				QueuedId: id, Text: text, Origin: req.Origin,
				SourceDevice: req.SourceDevice, SourceDeviceName: req.SourceDeviceName,
			})
			return id
		}}
	}
	origin := func(kind, name, person string) *agentrewire.TurnOrigin {
		return &agentrewire.TurnOrigin{Kind: kind, Name: name, Person: person}
	}
	return []queuetest.Sender{
		sender(queuetest.KindDevice, turnhandover.Source{Device: "sha256:desk", Name: "书房"},
			&agentrewire.RuntimeSteerRequest{SourceDevice: "sha256:desk", SourceDeviceName: "书房"}),
		sender(queuetest.KindApp, turnhandover.Source{Device: "sha256:browser", Origin: &agentruntime.TurnOrigin{Kind: "app", Name: "周报", Person: "小王"}},
			&agentrewire.RuntimeSteerRequest{Origin: origin("app", "周报", "小王")}),
		sender(queuetest.KindPlugin, turnhandover.Source{Device: "sha256:browser", Origin: &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"}},
			&agentrewire.RuntimeSteerRequest{Origin: origin("plugin", "Telegram", "Bob")}),
		sender(queuetest.KindAgrctl, turnhandover.Source{Device: "sha256:browser", Origin: &agentruntime.TurnOrigin{Kind: turnhandover.OriginAgrctl}},
			&agentrewire.RuntimeSteerRequest{Origin: origin(turnhandover.OriginAgrctl, "", "")}),
	}
}

func (f *daemonQueue) ChangeMode(t *testing.T, id string) {
	f.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: id, Mode: string(agentruntime.DeliverAfterTurn), ChangeMode: true})
}

func (f *daemonQueue) SendImage(t *testing.T, text string, png []byte) string {
	f.sent++
	id := "image-" + strconv.Itoa(f.sent)
	f.steer(t, &agentrewire.RuntimeSteerRequest{
		QueuedId: id, Text: text, UserBlocks: storedImage(t, png),
	})
	return id
}

func (f *daemonQueue) SendRead(t *testing.T, text string) (string, uint64) {
	defer f.engine.readNext()()
	res, err := wirecall.RuntimeSteer(f.ctx, f.browser, &agentrewire.RuntimeSteerRequest{ConversationId: f.cid, QueuedId: "read-at-once", Text: text})
	require.NoError(t, err)
	return res.GetQueuedId(), res.GetQueueRevision()
}

func (f *daemonQueue) Claim(req queuetest.ClaimRequest) ([]queuetest.Claimed, error) {
	res, err := wirecall.RuntimeCancelSteer(f.ctx, f.browser, &agentrewire.RuntimeCancelSteerRequest{
		ConversationId: f.cid, ClaimId: req.ClaimID, Scope: req.Scope, QueuedIds: req.IDs, Discard: req.Discard,
	})
	if err != nil {
		return nil, err
	}
	out := []queuetest.Claimed{}
	for _, m := range res.GetContents() {
		images, err := claimedImages(m)
		if err != nil {
			return nil, err
		}
		out = append(out, queuetest.Claimed{ID: m.GetQueuedId(), Text: m.GetText(), Images: images})
	}
	return out, nil
}

func (f *daemonQueue) EngineTook(_ *testing.T, id string) { f.engine.took(id) }

func (f *daemonQueue) AlreadyRead(err error) bool {
	var refused *protorpc.Error
	return errors.As(err, &refused) && refused.Code == int32(wire.ErrCodeSteerNotFound)
}

func (f *daemonQueue) Withdraw(t *testing.T, id string) {
	_, err := wirecall.RuntimeCancelSteer(f.ctx, f.browser, &agentrewire.RuntimeCancelSteerRequest{ConversationId: f.cid, QueuedId: id})
	require.NoError(t, err)
}

func (f *daemonQueue) Stop(t *testing.T) { f.StopCounted(t) }

func (f *daemonQueue) StopCounted(t *testing.T) int {
	res, err := wirecall.RuntimeAbort(f.ctx, f.browser, &agentrewire.RuntimeAbortRequest{ConversationId: f.cid})
	require.NoError(t, err)
	f.awaitEnd(t)
	return int(res.GetUndelivered())
}

func (f *daemonQueue) Fail(t *testing.T, read ...agentruntime.ConsumedSteer) {
	f.engine.report(read...)
	f.engine.end(errors.New("boom"))
	f.awaitEnd(t)
}

func (f *daemonQueue) NextTurn(t *testing.T) { f.run(t, engine_profile_entity.TypeCodex) }

func (f *daemonQueue) Delete(t *testing.T) {
	_, err := wirecall.SessionDelete(f.ctx, f.browser, &agentrewire.SessionDeleteRequest{ConversationId: f.cid})
	require.NoError(t, err)
}

func (f *daemonQueue) Load(t *testing.T) turnhandover.Snapshot {
	conn := accountClientForIntegration(t, f.d, "sha256:phone", f.mint)
	got := make(chan turnhandover.Snapshot, 8)
	observeQueue(conn.Conn(), func(s turnhandover.Snapshot) { got <- s }, nil)
	_, err := wirecall.SessionAttach(f.ctx, conn, &agentrewire.SessionAttachRequest{ConversationId: f.cid, PeerFingerprint: "sha256:browser"})
	require.NoError(t, err)
	select {
	case snap := <-got:
		return snap
	case <-time.After(30 * time.Second):
		t.Fatal("打开会话没有收到队列")
		return turnhandover.Snapshot{}
	}
}

func storedImage(t *testing.T, png []byte) []*agentrewire.StoredBlock {
	t.Helper()
	stored, err := blocks.Encode(blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: png}})
	require.NoError(t, err)
	return []*agentrewire.StoredBlock{{Type: stored.Type, Data: stored.Data}}
}

// claimedImages 解出一条领到的消息里的图片字节。
func claimedImages(m *agentrewire.ClaimedMessage) (images [][]byte, err error) {
	decoded, err := blocks.DecodeAll(protowire.StoredBlocksFromProto(m.GetUserBlocks()))
	if err != nil {
		return nil, err
	}
	for _, b := range decoded {
		switch img := b.(type) {
		case blocks.ImageBlock:
			images = append(images, img.Source.Inline)
		case *blocks.ImageBlock:
			images = append(images, img.Source.Inline)
		default:
			return nil, fmt.Errorf("claimed message carries a %T block", b)
		}
	}
	return images, nil
}

// readNext 让引擎在交出回执之前就读走之后插的话,直到调用交回的函数。
func (e *holdingEngine) readNext() (stop func()) {
	set := func(on bool) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.readAtOnce = on
	}
	set(true)
	return func() { set(false) }
}

// took 让引擎读走一条而不报告。
func (e *holdingEngine) took(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.held = slices.DeleteFunc(e.held, func(st agentruntime.ConsumedSteer) bool { return st.QueuedID == id })
}

// report 让引擎报告这几条被读走了,它们不再扣在手里。
func (e *holdingEngine) report(steers ...agentruntime.ConsumedSteer) {
	if len(steers) == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.held = slices.DeleteFunc(e.held, func(held agentruntime.ConsumedSteer) bool {
		return slices.ContainsFunc(steers, func(st agentruntime.ConsumedSteer) bool { return st.QueuedID == held.QueuedID })
	})
	e.turns[len(e.turns)-1].events <- agentruntime.SteerConsumed{Steers: steers}
}

func (e *holdingEngine) running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.turns[len(e.turns)-1].over
}
