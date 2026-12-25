package chat_svc_test

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover/queuetest"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

const (
	insertMode = agentruntime.DeliverInsert
	afterMode  = agentruntime.DeliverAfterTurn
	nowMode    = agentruntime.DeliverNow
)

// queueRunner 是一个带共用轮末队列的 runtime：每一轮跑到 finish 收到收场方式为止。
type queueRunner struct {
	noImages bool
	profile  agentruntime.DeliveryProfile

	mu      sync.Mutex
	held    *agentruntime.NextTurnSteers
	reqs    []agentruntime.RunRequest
	started chan struct{}
	finish  chan turnEnd
	events  chan agentruntime.Event
	// readAtOnce:插话在交出回执之前就报告读走了。
	readAtOnce bool
}

type turnEnd struct {
	events    []agentruntime.Event
	stopErr   error
	preempted bool
}

func newQueueRunner() *queueRunner {
	return &queueRunner{
		held:    agentruntime.NewNextTurnSteers(engine_profile_entity.TypeACP),
		profile: agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{insertMode, afterMode, nowMode}},
		started: make(chan struct{}, 8), finish: make(chan turnEnd, 8),
	}
}

func (r *queueRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapImageInput: !r.noImages}}
}

func (r *queueRunner) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	events := make(chan agentruntime.Event, 8)
	r.events = events
	r.mu.Unlock()
	result := &agentruntime.RunResult{ProviderSessionID: "sess-abc"}
	r.started <- struct{}{}
	go func() {
		defer close(events)
		select {
		case end := <-r.finish:
			for _, ev := range end.events {
				events <- ev
			}
			result.StopErr, result.Preempted = end.stopErr, end.preempted
		case <-ctx.Done():
			result.StopErr = ctx.Err()
		}
	}()
	return events, result, nil
}

func (r *queueRunner) DeliveryProfile(int64) agentruntime.DeliveryProfile { return r.profile }

func (r *queueRunner) Steer(_ context.Context, sid int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	mode, err := r.profile.Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	req.Mode = mode
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readAtOnce {
		queuetest.ReportRead(r.events, req.Consumed())
	} else {
		r.held.Hold(sid, req)
	}
	return agentruntime.SteerReceipt{Mode: mode, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true}, nil
}

func (r *queueRunner) ChangeSteerMode(_ context.Context, sid int64, id string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.held.Holds(sid, id) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	}
	if !r.profile.Supports(mode) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	return agentruntime.SteerReceipt{Mode: mode, State: agentruntime.SteerWaitingStep, Cancellable: true}, nil
}

func (r *queueRunner) CancelSteer(_ context.Context, sid int64, id string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	removed, ok := r.held.Withdraw(sid, id)
	if !ok {
		return nil, agentruntime.ErrSteerNotFound
	}
	return removed, nil
}

func (r *queueRunner) DrainPending(_ context.Context, sid int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held.Take(sid)
}

func (r *queueRunner) requests() []agentruntime.RunRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agentruntime.RunRequest(nil), r.reqs...)
}

func (r *queueRunner) waitTurn(t *testing.T) {
	t.Helper()
	select {
	case <-r.started:
	case <-time.After(5 * time.Second):
		t.Fatal("没有开起这一轮")
	}
}

func httpErrCode(t *testing.T, err error) int {
	t.Helper()
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	return httpErr.Code
}

var pngPixel = []byte{0x89, 'P', 'N', 'G'}

func pngImage() chat_svc.SendImage {
	return chat_svc.SendImage{DataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngPixel)}
}

func startQueueTurn(t *testing.T, runner *queueRunner) (*leftoverRig, *chat_svc.SendResponse) {
	t.Helper()
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	runner.waitTurn(t)
	return rig, resp
}

func TestEnqueue_ReportsHowTheMessageWillActuallyBeDelivered(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)

	got, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "等你做完", Mode: afterMode})
	require.NoError(t, err)
	assert.Equal(t, afterMode, got.Mode)
	assert.Equal(t, agentruntime.SteerAfterTurn, got.State)
	assert.True(t, got.Cancellable)
	assert.True(t, got.CanSendNow)

	// 当前轮收不了图片：改成完成后发送，并照实说。
	got, err = rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{
		SessionID: 100, Text: "看这张", Mode: insertMode, Images: []chat_svc.SendImage{pngImage()},
	})
	require.NoError(t, err)
	assert.Equal(t, afterMode, got.Mode)

	_, err = rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "x", Mode: "soon"})
	assert.Equal(t, code.ChatSteerUnsupported, httpErrCode(t, err))

	runner.finish <- turnEnd{}
	runner.waitTurn(t)
	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	reqs := runner.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "等你做完\n\n看这张", reqs[1].UserText)
	assert.Equal(t, [][]byte{pngPixel}, inlineImages(reqs[1].UserBlocks), "图片跟着作为下一轮发出")
}

func inlineImages(bs []blocks.ContentBlock) [][]byte {
	var out [][]byte
	for _, b := range bs {
		switch img := b.(type) {
		case blocks.ImageBlock:
			out = append(out, img.Source.Inline)
		case *blocks.ImageBlock:
			out = append(out, img.Source.Inline)
		}
	}
	return out
}

func TestEnqueue_ImageOnlyMessageBecomesTheNextTurn(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Images: []chat_svc.SendImage{pngImage()}})
	require.NoError(t, err)
	runner.finish <- turnEnd{}
	runner.waitTurn(t)
	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Equal(t, [][]byte{pngPixel}, inlineImages(runner.requests()[1].UserBlocks))
}

func TestEnqueue_ValidatesImagesLikeSend(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	enqueue := func(images ...chat_svc.SendImage) error {
		_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "看", Images: images})
		return err
	}
	assert.Equal(t, code.InvalidParameter, httpErrCode(t, enqueue(chat_svc.SendImage{DataURL: "data:text/html;base64,PGI+"})))
	assert.Equal(t, code.InvalidParameter, httpErrCode(t, enqueue(pngImage(), pngImage(), pngImage(), pngImage(), pngImage())))

	// 引擎完全不支持图片：沿用发送时的那条提示。
	runner.noImages = true
	assert.Equal(t, code.EngineProfileTypeUnsupported, httpErrCode(t, enqueue(pngImage())))
	// 收图片，但运行中的消息只带得了文字、也等不到轮末：同样拒绝，不丢图。
	runner.noImages, runner.profile.Modes = false, []agentruntime.DeliveryMode{insertMode}
	assert.Equal(t, code.EngineProfileTypeUnsupported, httpErrCode(t, enqueue(pngImage())))

	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Len(t, runner.requests(), 1, "被拒的一条都没有排进去")
}

func TestChangeQueuedMode(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	queued, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "x", Mode: afterMode})
	require.NoError(t, err)

	got, err := rig.svc.ChangeQueuedMode(rig.ctx, &chat_svc.ChangeQueuedModeRequest{SessionID: 100, QueuedID: queued.QueuedID, Mode: nowMode})
	require.NoError(t, err)
	assert.Equal(t, &chat_svc.EnqueueResponse{
		SessionID: 100, Queued: true, QueuedID: queued.QueuedID,
		Mode: nowMode, State: agentruntime.SteerWaitingStep, Cancellable: true,
	}, got)

	for name, tc := range map[string]struct {
		req  chat_svc.ChangeQueuedModeRequest
		want int
	}{
		"已经被读走":    {chat_svc.ChangeQueuedModeRequest{SessionID: 100, QueuedID: "gone", Mode: nowMode}, code.ChatCancelNotFound},
		"引擎没有这种方式": {chat_svc.ChangeQueuedModeRequest{SessionID: 100, QueuedID: queued.QueuedID, Mode: "soon"}, code.ChatSteerUnsupported},
		"没说改成什么":   {chat_svc.ChangeQueuedModeRequest{SessionID: 100, QueuedID: queued.QueuedID}, code.InvalidParameter},
		"没说改哪一条":   {chat_svc.ChangeQueuedModeRequest{SessionID: 100, Mode: nowMode}, code.InvalidParameter},
	} {
		_, err := rig.svc.ChangeQueuedMode(rig.ctx, &tc.req)
		assert.Equal(t, tc.want, httpErrCode(t, err), name)
	}
	require.NoError(t, func() error {
		_, err := rig.svc.CancelQueued(rig.ctx, &chat_svc.CancelQueuedRequest{SessionID: 100})
		return err
	}())
	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
}

// 出错或被停止之后，排着的消息已经在「未发送」横幅里交还给用户：引擎里不能再留一份，
// 否则用户的下一条消息跑完，它们又自己跑起来。
func TestTurnThatDidNotEndNormally_LeavesNothingQueued(t *testing.T) {
	for name, end := range map[string]func(*leftoverRig, *queueRunner){
		"出错": func(_ *leftoverRig, r *queueRunner) { r.finish <- turnEnd{stopErr: errors.New("boom")} },
		"用户停止": func(rig *leftoverRig, _ *queueRunner) {
			_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
			require.NoError(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			runner := newQueueRunner()
			rig, resp := startQueueTurn(t, runner)
			_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "排着的"})
			require.NoError(t, err)
			end(rig, runner)
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
			assert.Len(t, runner.requests(), 1)

			next, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "再来"})
			require.NoError(t, err)
			runner.waitTurn(t)
			runner.finish <- turnEnd{}
			runner.finish <- turnEnd{} // 多出来的一轮(不该有)也让它收得了场,好报出来
			chat_svc.WaitForStreamForTest(rig.svc, next.AssistantMessageID)
			assert.Len(t, runner.requests(), 2)
		})
	}
}

// 停下来重发的一轮不是出错：排着的作为下一轮发出，会话不落成 error。
func TestPreemptedTurn_ResendsTheQueue(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "立即看这个", Mode: nowMode})
	require.NoError(t, err)
	runner.finish <- turnEnd{preempted: true, events: []agentruntime.Event{
		agentruntime.ToolCall{ID: "t1", Name: "Agent", Input: []byte(`{"run_in_background":false}`)},
		agentruntime.SubagentStarted{ToolCallID: "t1", Info: agentruntime.SubagentInfo{Kind: agentruntime.SubagentKindLocalAgent, Status: "running"}},
	}}
	runner.waitTurn(t)
	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Equal(t, "立即看这个", runner.requests()[1].UserText)
	assert.Empty(t, rig.errorTexts())
	assert.Contains(t, rig.lastBlock("subagent_state"), `"canceled"`, "被停下的子代理不再显示运行中")
	assert.Equal(t, "idle", rig.sessionStatus())
}

// 停给重发的一轮、随后重发的那一轮,各自花掉的都记一次:前者没有出错,也没有正常跑完。
func TestPreemptedTurn_BothTurnsAreBooked(t *testing.T) {
	runner := newQueueRunner()
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	booked := (&bookedUsage{}).expect(rig.chatMocks)
	rig.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(&chat_entity.Session{ID: 100}, nil).AnyTimes()
	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	runner.waitTurn(t)
	_, err = rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "立即看这个", Mode: nowMode})
	require.NoError(t, err)
	runner.finish <- turnEnd{preempted: true, events: []agentruntime.Event{call("preempted", 3)}}
	runner.waitTurn(t)
	runner.finish <- turnEnd{events: []agentruntime.Event{call("resent", 5)}}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Equal(t, []string{"preempted", "resent"}, booked.ids())
	require.Len(t, booked.rows, 2)
	assert.Equal(t, booked.rows[0].BackendType, booked.rows[1].BackendType)
	assert.Equal(t, booked.rows[0].AgentSyncID, booked.rows[1].AgentSyncID)
}
