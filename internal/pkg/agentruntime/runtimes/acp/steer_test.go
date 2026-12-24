package acp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
)

const peerWait = 5 * time.Second

// steerPeer 把 fakeAgent 适配成 steertest.Peer。
type steerPeer struct{ fa *fakeAgent }

func (p steerPeer) Prompt(t *testing.T) steertest.Message {
	t.Helper()
	req := p.fa.waitPrompt(peerWait)
	var msg steertest.Message
	var texts []string
	for _, b := range req.Prompt {
		switch {
		case b.Text != nil:
			texts = append(texts, b.Text.Text)
		case b.Image != nil:
			msg.Images++
		}
	}
	msg.Text = strings.Join(texts, "\n")
	return msg
}

func (p steerPeer) ReadInserted(t *testing.T) steertest.Message {
	t.Error("ACP 没有插入当前轮的通道")
	return steertest.Message{}
}

func (p steerPeer) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	p.Stopped(t)
	return p.Prompt(t)
}

func (p steerPeer) Finish(*testing.T) { p.fa.respondPrompt(acpsdk.StopReasonEndTurn, nil) }

func (p steerPeer) Fail(*testing.T) { p.fa.failPrompt("model unavailable") }

func (p steerPeer) Stopped(t *testing.T) {
	t.Helper()
	require.True(t, p.fa.waitCancel(peerWait), "agent must receive session/cancel")
	p.fa.respondPrompt(acpsdk.StopReasonCancelled, nil)
}

func (fa *fakeAgent) failPrompt(message string) {
	fa.mu.Lock()
	id := append(json.RawMessage(nil), fa.lastPromptID...)
	fa.mu.Unlock()
	fa.respondError(&id, -32000, message)
}

func TestSteerContract(t *testing.T) {
	t.Run("acp", func(t *testing.T) {
		steertest.Run(t, func(t *testing.T) steertest.Fixture {
			return steertest.Fixture{
				Runtime: New(),
				Peer:    steerPeer{installFakeAgent(t, fakeAgentOptions{promptImage: true})},
				Request: agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 21, Cwd: t.TempDir()},
			}
		})
	})
	t.Run("antigravity", func(t *testing.T) {
		steertest.Run(t, func(t *testing.T) steertest.Fixture {
			return steertest.Fixture{
				Runtime: newAntigravityTestRuntime(),
				Peer:    steerPeer{installFakeAgent(t, fakeAgentOptions{promptImage: true, authMethods: agyAuthMethods})},
				Request: antigravityRequest(t, 22),
			}
		})
	})
}

// 每次模型调用恰好记一笔,不论这一轮正常结束、停给重发、被用户停下还是出错。
func TestUsage_WhileMessagesAreDelivered(t *testing.T) {
	steertest.RunUsage(t, func(t *testing.T) steertest.Fixture {
		return steertest.Fixture{
			Runtime: New(),
			Peer:    newUsagePeer(installFakeAgent(t, fakeAgentOptions{promptImage: true})),
			Request: agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 21, Cwd: t.TempDir()},
		}
	}, map[string]string{"the turn failed": "错误应答里没有用量字段"})
}

// usagePeer 在 prompt 应答里带上这一轮的用量:ACP 只在那时报,一轮一份合计。收到取消就自己
// 把取消应答发出来,同真实的 agent 一样。
type usagePeer struct {
	steerPeer
	mu    sync.Mutex
	spent int
}

func newUsagePeer(fa *fakeAgent) *usagePeer {
	p := &usagePeer{steerPeer: steerPeer{fa}}
	fa.onCancel = func() { p.respond(acpsdk.StopReasonCancelled) }
	return p
}

func (p *usagePeer) Spend(_ *testing.T, input int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.spent += int(input)
}

// respond 应答还在跑的那一轮；已经应答过(没有待报的用量)时什么都不发。
func (p *usagePeer) respond(stop acpsdk.StopReason) {
	p.mu.Lock()
	spent := p.spent
	p.spent = 0
	p.mu.Unlock()
	if spent > 0 {
		p.fa.respondPrompt(stop, &acpsdk.Usage{InputTokens: spent, TotalTokens: spent})
	}
}

func (p *usagePeer) Finish(*testing.T) { p.respond(acpsdk.StopReasonEndTurn) }

func (p *usagePeer) Fail(t *testing.T) {
	p.mu.Lock()
	p.spent = 0
	p.mu.Unlock()
	p.steerPeer.Fail(t)
}

func (p *usagePeer) Stopped(t *testing.T) {
	t.Helper()
	require.True(t, p.fa.waitCancel(peerWait), "agent must receive session/cancel")
}

func (p *usagePeer) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	p.Stopped(t)
	return p.Prompt(t)
}

func startSteerTurn(t *testing.T, opts fakeAgentOptions) (*Runtime, *fakeAgent, <-chan agentruntime.Event, *agentruntime.RunResult) {
	t.Helper()
	fa, r := installFakeAgent(t, opts), New()
	events, result, err := r.Run(context.Background(), agentruntime.RunRequest{
		Backend: acpTestBackend(), SessionID: 23, UserText: "work", Cwd: t.TempDir(),
	})
	require.NoError(t, err)
	fa.waitPrompt(peerWait)
	return r, fa, events, result
}

func now(id string) agentruntime.SteerRequest {
	return agentruntime.SteerRequest{QueuedID: id, Text: id, Mode: agentruntime.DeliverNow}
}

// 停下来重发的一轮：挂着的审批随之收起，事件流以 Done 收尾，结果不算出错。
func TestSteerNow_ClosesPendingApprovalAndEndsWithoutError(t *testing.T) {
	r, fa, events, result := startSteerTurn(t, fakeAgentOptions{})
	reply := fa.requestPermission([]acpsdk.PermissionOption{{OptionId: "ok", Kind: acpsdk.PermissionOptionKindAllowOnce}}, acpsdk.ToolCallUpdate{ToolCallId: "tc"})
	require.IsType(t, agentruntime.ToolPermissionRequest{}, <-events)

	_, err := r.Steer(context.Background(), 23, now("m"))
	require.NoError(t, err)
	assert.Nil(t, fa.waitPermissionReply(reply, peerWait).Outcome.Selected, "协议要求把挂着的审批答成取消")
	require.True(t, fa.waitCancel(peerWait))
	fa.failPrompt("canceled") // 有的 agent 用错误应答取消

	got := drainEvents(t, events)
	assert.Equal(t, agentruntime.Done{}, got[len(got)-1])
	assert.NoError(t, result.StopErr)
	assert.True(t, result.Preempted)
}

// agent 不理会取消：宽限期后收掉进程，消息照样在新进程上发出。
func TestSteerNow_AgentIgnoringCancelStillGetsTheMessage(t *testing.T) {
	r, fa, events, result := startSteerTurn(t, fakeAgentOptions{})
	defer r.SetAbortGraceForTest(50 * time.Millisecond)()
	_, err := r.Steer(context.Background(), 23, now("m"))
	require.NoError(t, err)
	drainEvents(t, events)
	assert.True(t, result.Preempted)
	assert.NoError(t, result.StopErr)

	batch := r.DrainPending(context.Background(), 23)
	require.Len(t, batch, 1)
	_, _, err = r.Run(context.Background(), agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 23, UserText: batch[0].Text, Cwd: t.TempDir()})
	require.NoError(t, err)
	assert.Equal(t, "m", fa.waitPrompt(peerWait).Prompt[0].Text.Text)
}

// 为一条消息让路的途中用户又点了停止：以用户为准，按中止收场，消息也不再发。
func TestSteerNow_UserStopWins(t *testing.T) {
	r, fa, events, result := startSteerTurn(t, fakeAgentOptions{})
	_, err := r.Steer(context.Background(), 23, now("m"))
	require.NoError(t, err)
	_, err = r.Abort(context.Background(), 23, 0)
	require.NoError(t, err)
	fa.respondPrompt(acpsdk.StopReasonCancelled, nil)
	drainEvents(t, events)
	assert.False(t, result.Preempted)
	assert.ErrorIs(t, result.StopErr, agentruntime.ErrAborted)
	assert.Empty(t, r.DrainPending(context.Background(), 23))
}

// agent 进程还在起（首轮可能要几秒）时排的消息也接得住；此刻没有可停的步骤，「立即」如实
// 说成等这一轮。
func TestSteer_WhileTheAgentIsStarting(t *testing.T) {
	fa, r := installFakeAgent(t, fakeAgentOptions{}), New()
	dial := dialAgentTransport
	entered, release := make(chan struct{}), make(chan struct{})
	dialAgentTransport = func(ctx context.Context, spec launchSpec) (agentTransport, error) {
		close(entered)
		<-release
		return dial(ctx, spec)
	}
	defer func() { dialAgentTransport = dial }()

	type started struct {
		events <-chan agentruntime.Event
		err    error
	}
	run := make(chan started, 1)
	go func() {
		events, _, err := r.Run(context.Background(), agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 23, UserText: "work", Cwd: t.TempDir()})
		run <- started{events, err}
	}()
	<-entered
	receipt, err := r.Steer(context.Background(), 23, now("m"))
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
	}, receipt)
	_, err = r.ChangeSteerMode(context.Background(), 23, "m", agentruntime.DeliverNow)
	require.ErrorIs(t, err, agentruntime.ErrUnsupported)
	close(release)
	got := <-run
	require.NoError(t, got.err)
	fa.waitPrompt(peerWait)
	fa.respondPrompt(acpsdk.StopReasonEndTurn, nil)
	drainEvents(t, got.events)
	assert.Len(t, r.DrainPending(context.Background(), 23), 1)
}

// 这一轮根本没起来：没有人会来取排着的消息，不能留给以后的某一轮。
func TestSteer_FailedStartDropsTheQueue(t *testing.T) {
	r := New()
	dial := dialAgentTransport
	dialAgentTransport = func(context.Context, launchSpec) (agentTransport, error) {
		_, err := r.Steer(context.Background(), 23, agentruntime.SteerRequest{QueuedID: "m", Text: "m"})
		assert.NoError(t, err)
		return nil, errors.New("spawn failed")
	}
	defer func() { dialAgentTransport = dial }()
	_, _, err := r.Run(context.Background(), agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 23, UserText: "work", Cwd: t.TempDir()})
	require.Error(t, err)
	assert.Empty(t, r.DrainPending(context.Background(), 23))
	_, err = r.Steer(context.Background(), 23, now("m"))
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// agent 没协商出图片输入：排进去只会让下一轮整轮失败，当场拒绝。
func TestSteer_ImageRefusedWhenTheAgentTakesNone(t *testing.T) {
	r, fa, events, _ := startSteerTurn(t, fakeAgentOptions{promptImage: false})
	_, err := r.Steer(context.Background(), 23, agentruntime.SteerRequest{QueuedID: "m", Blocks: []cagoblocks.ContentBlock{
		cagoblocks.ImageBlock{Source: cagoblocks.BlobSource{Inline: []byte{1}}},
	}})
	assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
	fa.respondPrompt(acpsdk.StopReasonEndTurn, nil)
	drainEvents(t, events)
	assert.Empty(t, r.DrainPending(context.Background(), 23))
}

// 停止只管被停的那一轮：之后的一轮真出错时不能还被说成用户停止。
func TestAbort_DoesNotStickToLaterTurns(t *testing.T) {
	r, fa, events, _ := startSteerTurn(t, fakeAgentOptions{})
	_, err := r.Abort(context.Background(), 23, 0)
	require.NoError(t, err)
	fa.respondPrompt(acpsdk.StopReasonCancelled, nil)
	drainEvents(t, events)

	events, result, err := r.Run(context.Background(), agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 23, UserText: "again", Cwd: t.TempDir()})
	require.NoError(t, err)
	fa.waitPrompt(peerWait)
	fa.failPrompt("model unavailable")
	drainEvents(t, events)
	require.Error(t, result.StopErr)
	assert.NotErrorIs(t, result.StopErr, agentruntime.ErrAborted)
}
