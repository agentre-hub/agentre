package chat_svc_test

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover/queuetest"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// 桌面端跑 queuetest 的公共约定。
func TestMessageQueue_Contract(t *testing.T) {
	queuetest.Run(t, newDesktopQueueFixture)
}

type desktopQueue struct {
	runner *queueRunner
	rig    *leftoverRig
	turns  []*chat_svc.SendResponse
}

func newDesktopQueueFixture(t *testing.T, rec *queuetest.Recorder) queuetest.Fixture {
	t.Helper()
	runner := newQueueRunner()
	f := &desktopQueue{runner: runner, rig: newLeftoverRig(t, "claudecode", runner)}
	f.rig.eventsMu.Lock()
	f.rig.onEvent = func(ev recorded) {
		if queue, ok := ev.Payload.(chat_svc.ChatMessageQueue); ok {
			rec.Observe(queue.Snapshot)
		}
	}
	f.rig.eventsMu.Unlock()
	f.rig.session.EXPECT().FindByConversationID(gomock.Any(), queueConversation).
		Return(&chat_entity.Session{ID: 100, ConversationID: queueConversation, AgentID: 7, Status: 1}, nil).AnyTimes()
	f.rig.message.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	f.rig.message.EXPECT().FillBlocks(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	f.NextTurn(t)
	t.Cleanup(func() {
		// 仓储是全局的:下一个用例换掉它们之前,这里的轮次要先收场。
		_, _ = f.rig.svc.Stop(f.rig.ctx, &chat_svc.StopRequest{SessionID: 100})
		f.wait()
	})
	return f
}

func (f *desktopQueue) wait() {
	for _, turn := range f.turns {
		chat_svc.WaitForStreamForTest(f.rig.svc, turn.AssistantMessageID)
	}
}

func (f *desktopQueue) Senders() []queuetest.Sender {
	app := &agentruntime.TurnOrigin{Kind: "app", Name: "周报", Person: "小王"}
	plugin := &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"}
	ctl := func(origin ...chat_svc.CtlSteerOrigin) func(*testing.T, string) string {
		return func(t *testing.T, text string) string {
			id, err := f.rig.svc.(chat_svc.CtlConversationGateway).SteerCtlConversation(f.rig.ctx, 100, text, origin...)
			require.NoError(t, err)
			return id
		}
	}
	return []queuetest.Sender{
		{Kind: queuetest.KindLocal, Send: func(t *testing.T, text string) string {
			got, err := f.rig.svc.Enqueue(f.rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: text})
			require.NoError(t, err)
			return got.QueuedID
		}},
		{Kind: queuetest.KindDevice, Want: turnhandover.Source{Device: "sha256:phone", Name: "iPhone"},
			Send: func(t *testing.T, text string) string {
				got, err := f.rig.svc.(peerInbox).EnqueuePeerSession(f.rig.ctx,
					wire.SteerParams{ConversationID: queueConversation, Text: text},
					chat_svc.PeerSessionSource{Device: "sha256:phone", Name: "iPhone"})
				require.NoError(t, err)
				return got.QueuedID
			}},
		{Kind: queuetest.KindApp, Want: turnhandover.Source{Origin: app}, Send: ctl(chat_svc.CtlSteerOrigin{Display: app})},
		{Kind: queuetest.KindPlugin, Want: turnhandover.Source{Origin: plugin}, Send: ctl(chat_svc.CtlSteerOrigin{Display: plugin})},
		{Kind: queuetest.KindAgrctl, Want: turnhandover.Source{Origin: &agentruntime.TurnOrigin{Kind: turnhandover.OriginAgrctl}}, Send: ctl()},
	}
}

func (f *desktopQueue) ChangeMode(t *testing.T, id string) {
	_, err := f.rig.svc.ChangeQueuedMode(f.rig.ctx, &chat_svc.ChangeQueuedModeRequest{SessionID: 100, QueuedID: id, Mode: afterMode})
	require.NoError(t, err)
}

func (f *desktopQueue) SendImage(t *testing.T, text string, png []byte) string {
	got, err := f.rig.svc.Enqueue(f.rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: text, Images: []chat_svc.SendImage{
		{DataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)},
	}})
	require.NoError(t, err)
	return got.QueuedID
}

func (f *desktopQueue) SendRead(t *testing.T, text string) (string, uint64) {
	return f.readAtOnce(func() *chat_svc.EnqueueResponse {
		got, err := f.rig.svc.Enqueue(f.rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: text})
		require.NoError(t, err)
		return got
	})
}

func (f *desktopQueue) readAtOnce(send func() *chat_svc.EnqueueResponse) (string, uint64) {
	set := func(on bool) {
		f.runner.mu.Lock()
		defer f.runner.mu.Unlock()
		f.runner.readAtOnce = on
	}
	set(true)
	defer set(false)
	got := send()
	return got.QueuedID, got.QueueRevision
}

func (f *desktopQueue) Claim(req queuetest.ClaimRequest) ([]queuetest.Claimed, error) {
	resp, err := f.rig.svc.ClaimQueuedMessages(f.rig.ctx, &chat_svc.ClaimQueuedMessagesRequest{
		SessionID: 100, ClaimID: req.ClaimID, Scope: chat_svc.ClaimScope(req.Scope), IDs: req.IDs, Discard: req.Discard,
	})
	if err != nil {
		return nil, err
	}
	out := []queuetest.Claimed{}
	for _, m := range resp.Messages {
		claimed := queuetest.Claimed{ID: m.ID, Text: m.Text}
		for _, img := range m.Images {
			_, encoded, _ := strings.Cut(img.DataURL, ";base64,")
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, err
			}
			claimed.Images = append(claimed.Images, data)
		}
		out = append(out, claimed)
	}
	return out, nil
}

func (f *desktopQueue) EngineTook(t *testing.T, id string) {
	_, err := f.runner.CancelSteer(f.rig.ctx, 100, id)
	require.NoError(t, err)
}

func (f *desktopQueue) AlreadyRead(err error) bool {
	var coded *httputils.Error
	return errors.As(err, &coded) && coded.Code == code.ChatCancelNotFound
}

func (f *desktopQueue) Withdraw(t *testing.T, id string) {
	_, err := f.rig.svc.CancelQueued(f.rig.ctx, &chat_svc.CancelQueuedRequest{SessionID: 100, QueuedID: id})
	require.NoError(t, err)
}

func (f *desktopQueue) Stop(t *testing.T) {
	_, err := f.rig.svc.Stop(f.rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	f.wait()
}

// StopCounted 按 agrctl stop 的次序停止,见 ctl_svc 的 serveStop。
func (f *desktopQueue) StopCounted(t *testing.T) int {
	undelivered, err := f.rig.svc.(chat_svc.CtlConversationGateway).DiscardCtlSteers(f.rig.ctx, 100)
	require.NoError(t, err)
	_, err = f.rig.svc.Stop(f.rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	n := undelivered(f.rig.ctx)
	f.wait()
	return n
}

func (f *desktopQueue) Fail(t *testing.T, read ...agentruntime.ConsumedSteer) {
	var events []agentruntime.Event
	if len(read) > 0 {
		for _, st := range read {
			_, err := f.runner.CancelSteer(f.rig.ctx, 100, st.QueuedID) // 引擎读走了,手里不再有
			require.NoError(t, err)
		}
		events = []agentruntime.Event{consumedOf(read...)}
	}
	f.runner.finish <- turnEnd{events: events, stopErr: errors.New("boom")}
	f.wait()
}

func (f *desktopQueue) NextTurn(t *testing.T) {
	resp, err := f.rig.svc.Send(f.rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	f.turns = append(f.turns, resp)
	f.runner.waitTurn(t)
}

func (f *desktopQueue) Delete(t *testing.T) {
	expectDeleteCleanup(f.rig.chatMocks, 100)
	_, err := f.rig.svc.Delete(f.rig.ctx, &chat_svc.DeleteRequest{SessionID: 100})
	require.NoError(t, err)
	f.wait()
}

func (f *desktopQueue) Load(t *testing.T) turnhandover.Snapshot {
	got, err := f.rig.svc.LoadSession(f.rig.ctx, &chat_svc.LoadSessionRequest{SessionID: 100})
	require.NoError(t, err)
	return got.MessageQueue
}
