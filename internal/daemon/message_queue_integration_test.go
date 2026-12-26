package daemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover/queuetest"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// message_queue_integration_test.go 从线上看 agentred 的排队消息(规格 2026-12-24-shared-message-queue):
// 打开这条会话的每个对端看到同一份,停止之后没送到的留在「未发送」。

// holdingEngine 收下的插话都扣到这一轮结束。它不会自己另开一轮(Codex、Pi、ACP 都是这样)。
type holdingEngine struct {
	profile agentruntime.DeliveryProfile

	mu     sync.Mutex
	turns  []*holdingTurn
	held   []agentruntime.ConsumedSteer
	cancel []string
	// readAtOnce:插话在交出回执之前就报告读走了。
	readAtOnce bool
}

type holdingTurn struct {
	events chan agentruntime.Event
	result *agentruntime.RunResult
	over   bool
}

func newHoldingEngine() *holdingEngine {
	return &holdingEngine{profile: agentruntime.DeliveryProfile{
		Modes:            []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
		NowKeepsCommands: true, ImagesMidTurn: true,
	}}
}

func (*holdingEngine) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapImageInput: true}}
}

func (e *holdingEngine) DeliveryProfile(int64) agentruntime.DeliveryProfile { return e.profile }

func (e *holdingEngine) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	turn := &holdingTurn{events: make(chan agentruntime.Event, 16), result: &agentruntime.RunResult{ProviderSessionID: "p-1"}}
	e.turns = append(e.turns, turn)
	return turn.events, turn.result, nil
}

func (e *holdingEngine) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.readAtOnce {
		queuetest.ReportRead(e.turns[len(e.turns)-1].events, req.Consumed())
	} else {
		e.held = append(e.held, req.Consumed())
	}
	mode := req.Mode
	if mode == "" {
		mode = agentruntime.DeliverInsert
	}
	return agentruntime.SteerReceipt{Mode: mode, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true}, nil
}

func (e *holdingEngine) ChangeSteerMode(_ context.Context, _ int64, _ string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	return agentruntime.SteerReceipt{Mode: mode, State: agentruntime.SteerAfterTurn, Cancellable: true}, nil
}

func (e *holdingEngine) CancelSteer(_ context.Context, _ int64, id string) (removed []string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cancel = append(e.cancel, id)
	e.held = slices.DeleteFunc(e.held, func(st agentruntime.ConsumedSteer) bool {
		if id != "" && st.QueuedID != id {
			return false
		}
		removed = append(removed, st.QueuedID)
		return true
	})
	if id != "" && len(removed) == 0 {
		return nil, agentruntime.ErrSteerNotFound
	}
	return removed, nil
}

func (e *holdingEngine) DrainPending(context.Context, int64) []agentruntime.ConsumedSteer {
	e.mu.Lock()
	defer e.mu.Unlock()
	held := e.held
	e.held = nil
	return held
}

// Abort 停下当前这一轮,连同扣着的一起丢掉,不说丢了哪几条。
func (e *holdingEngine) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	e.end(agentruntime.ErrAborted)
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
}

func (e *holdingEngine) end(stopErr error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	turn := e.turns[len(e.turns)-1]
	if turn.over {
		return
	}
	if stopErr != nil {
		e.held = nil
	}
	turn.over, turn.result.StopErr = true, stopErr
	close(turn.events)
}

// read 让 AI 读走 id 那一条,然后接着说。
func (e *holdingEngine) read(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := slices.IndexFunc(e.held, func(st agentruntime.ConsumedSteer) bool { return st.QueuedID == id })
	st := e.held[i]
	e.held = slices.Delete(e.held, i, i+1)
	turn := e.turns[len(e.turns)-1]
	turn.events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{st}}
	turn.events <- agentruntime.TextDelta{Text: "answer to " + id}
}

func (e *holdingEngine) withdrawals() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.cancel)
}

// queueView 按先后记下一条连接收到的队列与终态帧。
type queueView struct {
	mu     sync.Mutex
	frames []*agentrewire.RpcNotification
}

func watchQueue(conn *protorpc.Conn) *queueView {
	v := &queueView{}
	conn.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		if n.GetMessageQueue() != nil || n.GetRunResultDone() != nil {
			v.mu.Lock()
			v.frames = append(v.frames, n)
			v.mu.Unlock()
		}
		return nil
	})
	return v
}

func (v *queueView) all() []*agentrewire.RpcNotification {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.frames)
}

// settled 等到一轮收场,交回这时的全部帧和终态帧的位置。测试结束前要等:仓储是全局的,下一个用例会换掉它们。
func (v *queueView) settled(t *testing.T) (frames []*agentrewire.RpcNotification, done int) {
	t.Helper()
	require.Eventually(t, func() bool {
		frames = v.all()
		done = slices.IndexFunc(frames, func(n *agentrewire.RpcNotification) bool { return n.GetRunResultDone() != nil })
		return done >= 0
	}, 5*time.Second, 5*time.Millisecond)
	return frames, done
}

func queuedIDs(ms []*agentrewire.QueuedMessage) []string {
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.GetQueuedId())
	}
	return ids
}

// last 等到最近一份队列恰好是 queued 与 undelivered,交回它。
func (v *queueView) last(t *testing.T, queued, undelivered []string) *agentrewire.MessageQueueNotification {
	t.Helper()
	var last *agentrewire.MessageQueueNotification
	require.Eventually(t, func() bool {
		for _, n := range v.all() {
			if q := n.GetMessageQueue(); q != nil {
				last = q
			}
		}
		return last != nil && slices.Equal(queuedIDs(last.GetQueued()), queued) && slices.Equal(queuedIDs(last.GetUndelivered()), undelivered)
	}, 5*time.Second, 5*time.Millisecond, "want queued %v undelivered %v", queued, undelivered)
	return last
}

// queueRig 是一台登录了账号的 agentred、发起会话的桌面端,和同账号的浏览器。
type queueRig struct {
	*pairedTestRig
	engine  *holdingEngine
	browser *client.ProtobufClient
	mint    mintAccountCredential
	cid     string
	ctx     context.Context
}

func newQueueRig(t *testing.T, bt engine_profile_entity.BackendType, n int64) *queueRig {
	t.Helper()
	rig := &queueRig{pairedTestRig: bootRemoteRig(t, nil), engine: newHoldingEngine(), cid: convID(n)}
	t.Cleanup(agentruntime.SwapRuntimeForTest(bt, rig.engine))
	rig.mint = loginDaemonForIntegration(t, rig.d, "account-queue")
	rig.browser = accountClientForIntegration(t, rig.d, "sha256:browser", rig.mint)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	rig.ctx = ctx
	rig.run(t, bt)
	return rig
}

func (r *queueRig) run(t *testing.T, bt engine_profile_entity.BackendType) {
	t.Helper()
	_, err := wirecall.RuntimeRun(r.ctx, r.browser, &agentrewire.RuntimeRunRequest{
		ConversationId: r.cid, Cwd: r.dir, UserText: "hi",
		EngineProfile: &agentrewire.EngineProfile{Type: string(bt), Name: string(bt)},
	})
	require.NoError(t, err)
}

func (r *queueRig) steer(t *testing.T, req *agentrewire.RuntimeSteerRequest) *agentrewire.RuntimeSteerResponse {
	t.Helper()
	req.ConversationId = r.cid
	if req.Text == "" {
		req.Text = "text of " + req.QueuedId
	}
	res, err := wirecall.RuntimeSteer(r.ctx, r.browser, req)
	require.NoError(t, err)
	return res
}

func (r *queueRig) summary(t *testing.T) *agentrewire.SessionSummary {
	t.Helper()
	list, err := wirecall.SessionList(r.ctx, r.browser, &agentrewire.SessionListRequest{ConversationIds: []string{r.cid}})
	require.NoError(t, err)
	require.Len(t, list.GetSessions(), 1)
	return list.GetSessions()[0]
}

// Given 任意一种引擎正在跑一轮,When 一个对端发来带图片的消息、改了它的送达方式,
// Then 打开着会话的对端看到它此刻的样子;AI 读走之后它离开队列、出现在对话里。
func TestIntegration_MessageQueue_ShowsWhatEveryEngineHolds(t *testing.T) {
	for i, bt := range []engine_profile_entity.BackendType{
		engine_profile_entity.TypeClaudeCode, engine_profile_entity.TypeCodex, engine_profile_entity.TypePiAgent, engine_profile_entity.TypeACP,
	} {
		t.Run(string(bt), func(t *testing.T) {
			rig := newQueueRig(t, bt, 860+int64(i))
			view := watchQueue(rig.browser.Conn())

			rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Text: "看图", Mode: "insert", UserBlocks: storedShotBlocks(t)})
			got := view.last(t, []string{"q1"}, []string{})
			q1 := got.GetQueued()[0]
			assert.Equal(t, []any{"看图", int32(1), "sha256:browser", "insert", "waiting_step", true, true, true, true},
				[]any{q1.GetText(), q1.GetImageCount(), q1.GetSourceDevice(), q1.GetMode(), q1.GetState(), q1.GetCancellable(), q1.GetCanSendNow(), q1.GetCanSwitchMode(), q1.GetNowKeepsCommands()})
			assert.NotEmpty(t, got.GetHostRunId())
			assert.Equal(t, int32(1), rig.summary(t).GetQueuedMessages())

			rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Mode: "after_turn", ChangeMode: true})
			require.Eventually(t, func() bool {
				q := view.last(t, []string{"q1"}, []string{}).GetQueued()[0]
				return q.GetMode() == "after_turn" && q.GetState() == "after_turn" && q.GetText() == "看图" && q.GetSourceDevice() == "sha256:browser"
			}, 5*time.Second, 5*time.Millisecond)

			rig.engine.read("q1")
			after := view.last(t, []string{}, []string{})
			assert.Greater(t, after.GetRevision(), got.GetRevision())
			assert.Zero(t, rig.summary(t).GetQueuedMessages())
			assert.True(t, slices.ContainsFunc(daemonMessages(t, rig.d, rig.cid), func(m *transcript_entity.Message) bool {
				return m.Role == "user" && strings.Contains(m.BlocksJSON, "看图")
			}), "移出队列时它已经写进对话")
			rig.engine.end(nil)
			view.settled(t)
		})
	}
}

// Given 别的设备、应用与 agrctl 各发来一条,When 队列广播、AI 读走它们,
// Then 队列里标明各自的来源;写进对话时设备与应用照样标,agrctl 不标。
func TestIntegration_MessageQueue_NamesWhoSubmittedEachMessage(t *testing.T) {
	rig := newQueueRig(t, engine_profile_entity.TypeCodex, 870)
	view := watchQueue(rig.browser.Conn())
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "app", SourceDevice: "sha256:desk", SourceDeviceName: "书房", Origin: &agentrewire.TurnOrigin{Kind: "app", Name: "周报", Person: "小王"}})
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "ctl", Origin: &agentrewire.TurnOrigin{Kind: "agrctl"}})
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "own", SourceDeviceName: "Chrome"})

	queued := view.last(t, []string{"app", "ctl", "own"}, []string{}).GetQueued()
	source := func(m *agentrewire.QueuedMessage) []string {
		return []string{m.GetSourceDevice(), m.GetSourceDeviceName(), m.GetOrigin().GetKind(), m.GetOrigin().GetName(), m.GetOrigin().GetPerson()}
	}
	assert.Equal(t, []string{"sha256:desk", "书房", "app", "周报", "小王"}, source(queued[0]))
	assert.Equal(t, []string{"sha256:browser", "", "agrctl", "", ""}, source(queued[1]))
	assert.Equal(t, []string{"sha256:browser", "Chrome", "", "", ""}, source(queued[2]))

	for _, id := range []string{"app", "ctl", "own"} {
		rig.engine.read(id)
	}
	view.last(t, []string{}, []string{})
	rig.engine.end(nil)
	view.settled(t)
	var written []string
	for _, row := range daemonMessages(t, rig.d, rig.cid)[1:] {
		if row.Role == "user" {
			written = append(written, row.BlocksJSON)
		}
	}
	require.Len(t, written, 3)
	assert.Contains(t, written[0], `"origin":{"kind":"app","name":"周报","person":"小王"}`)
	assert.Contains(t, written[0], `"sourceDevice":"sha256:desk","sourceDeviceName":"书房"`)
	assert.NotContains(t, written[1], "agrctl")
	assert.Contains(t, written[1], `"sourceDevice":"sha256:browser"`)
	assert.NotContains(t, written[2], `"origin"`)
}

// Given 个人令牌自称是别的设备与应用,When 它插话,Then 队列里记的是令牌自己;agrctl 照实标。
func TestIntegration_MessageQueue_APersonalTokenKeepsItsOwnIdentity(t *testing.T) {
	engine := newHoldingEngine()
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeCodex, engine))
	rig := newScopeRig(t, nil).as(t, auth.KindPersonalToken, "chat")
	view := watchQueue(rig.client)
	_, err := wirecall.RuntimeRun(rig.ctx, &rigProtobufConnection{conn: rig.client}, &agentrewire.RuntimeRunRequest{
		ConversationId: convID(871), Cwd: t.TempDir(), UserText: "hi", EngineProfile: &agentrewire.EngineProfile{Type: "codex", Name: "codex"},
	})
	require.NoError(t, err)
	for id, kind := range map[string]string{"app": "app", "ctl": "agrctl"} {
		_, err = wirecall.RuntimeSteer(rig.ctx, &rigProtobufConnection{conn: rig.client}, &agentrewire.RuntimeSteerRequest{
			ConversationId: convID(871), QueuedId: id, Text: id, SourceDevice: "sha256:desk", SourceDeviceName: "书房",
			Origin: &agentrewire.TurnOrigin{Kind: kind, Name: "周报"},
		})
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		all := view.all()
		return len(all) > 0 && len(all[len(all)-1].GetMessageQueue().GetQueued()) == 2
	}, 5*time.Second, 5*time.Millisecond)
	all := view.all()
	for _, m := range all[len(all)-1].GetMessageQueue().GetQueued() {
		assert.Equal(t, patFingerprint, m.GetSourceDevice())
		assert.Empty(t, m.GetSourceDeviceName())
		if m.GetQueuedId() == "app" {
			assert.Nil(t, m.GetOrigin())
		} else {
			assert.Equal(t, "agrctl", m.GetOrigin().GetKind())
		}
	}
	engine.end(agentruntime.ErrAborted)
	view.settled(t)
}

// Given 两条消息还排着,When 这一轮被停止或出错,Then 「未发送」那份队列先于终态帧到;停止的应答说出
// 条数,会话清单里照样计着它们。
func TestIntegration_MessageQueue_WhatWasNotDeliveredPrecedesTheEndOfTheTurn(t *testing.T) {
	for name, stop := range map[string]func(t *testing.T, rig *queueRig){
		"停止": func(t *testing.T, rig *queueRig) {
			res, err := wirecall.RuntimeAbort(rig.ctx, rig.browser, &agentrewire.RuntimeAbortRequest{ConversationId: rig.cid})
			require.NoError(t, err)
			assert.Equal(t, int32(2), res.GetUndelivered())
			assert.Equal(t, string(agentruntime.TurnKindUser), res.GetTurnKind())
		},
		"出错": func(_ *testing.T, rig *queueRig) { rig.engine.end(errors.New("boom")) },
	} {
		t.Run(name, func(t *testing.T) {
			rig := newQueueRig(t, engine_profile_entity.TypeCodex, 880)
			view := watchQueue(rig.browser.Conn())
			rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1"})
			rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q2"})
			stop(t, rig)

			view.last(t, []string{}, []string{"q1", "q2"})
			frames, done := view.settled(t)
			before := frames[done-1].GetMessageQueue()
			assert.Equal(t, []string{"q1", "q2"}, queuedIDs(before.GetUndelivered()), "终态帧到时,没送到的已经在「未发送」里")
			assert.Equal(t, int32(2), rig.summary(t).GetQueuedMessages())
		})
	}
}

// Given 两条还排着,When 插话的编号是空白或过长、领取请求没带领取号或范围写错,Then 拒绝而不是当成撤回;
// 不带领取字段的撤回照旧,撤掉的不算未发送。
func TestIntegration_MessageQueue_WithdrawalRemovesAndMalformedRequestsAreRefused(t *testing.T) {
	rig := newQueueRig(t, engine_profile_entity.TypeCodex, 890)
	view := watchQueue(rig.browser.Conn())
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1"})
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q2"})

	invalid := func(name string, err error) {
		var refused *protorpc.Error
		require.ErrorAs(t, err, &refused, name)
		assert.Equal(t, int32(rpcerror.CodeInvalidParams), refused.Code, name)
	}
	for name, id := range map[string]string{"blank id": " ", "long id": strings.Repeat("q", 129)} {
		_, err := wirecall.RuntimeSteer(rig.ctx, rig.browser, &agentrewire.RuntimeSteerRequest{ConversationId: rig.cid, QueuedId: id, Text: "x"})
		invalid(name, err)
	}
	for name, claim := range map[string]*agentrewire.RuntimeCancelSteerRequest{
		"scope alone":   {Scope: "undelivered"},
		"ids alone":     {QueuedIds: []string{"q1"}},
		"discard":       {Discard: true},
		"no scope":      {ClaimId: "c1"},
		"unknown scope": {ClaimId: "c1", Scope: "all"},
		"blank claim":   {ClaimId: " ", Scope: "queued"},
		"long claim":    {ClaimId: strings.Repeat("c", 129), Scope: "queued"},
	} {
		claim.ConversationId = rig.cid
		_, err := wirecall.RuntimeCancelSteer(rig.ctx, rig.browser, claim)
		invalid(name, err)
	}
	assert.Empty(t, rig.engine.withdrawals(), "引擎没有收到任何撤回")
	view.last(t, []string{"q1", "q2"}, []string{})

	res, err := wirecall.RuntimeCancelSteer(rig.ctx, rig.browser, &agentrewire.RuntimeCancelSteerRequest{ConversationId: rig.cid, QueuedId: "q1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"q1"}, res.GetRemoved())
	view.last(t, []string{"q2"}, []string{})
	rig.engine.end(agentruntime.ErrAborted)
	view.settled(t)
}

// 每一种握手都交回正在跑的那个进程的号,与队列里的是同一个。
func TestIntegration_MessageQueue_EveryHandshakeNamesTheRunningProcess(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-run")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rig := bootDirectRigInDir(t, dir)
	mint := loginDaemonForIntegration(t, rig.d, "account-run-id")
	dial := func() *client.ProtobufClient {
		rig.d.mu.RLock()
		url := rig.d.lan.URL()
		rig.d.mu.RUnlock()
		cli, err := client.DialProtobuf(t.Context(), client.Options{URL: url})
		require.NoError(t, err)
		t.Cleanup(func() { _ = cli.Close() })
		return cli
	}
	account := accountDeliveryForIntegration(t, rig.d, mint("sha256:desk"))
	_, direct, err := directClientForIntegration(t, account.GetDirectUrls()[0], account.GetTlsCertPem(), account.GetDirectCredential())
	require.NoError(t, err)
	connected, err := dial().AuthConnect(t.Context(), &agentrewire.AuthConnectRequest{DeviceFingerprint: string(rigDeviceFingerprint), DeviceToken: rig.token})
	require.NoError(t, err)
	code, _ := readLocalPair(t, rig.d)["code"].(string)
	paired, err := dial().AuthPair(t.Context(), &agentrewire.AuthPairRequest{Code: code, DeviceName: "new", DeviceFingerprint: "sha256:new"})
	require.NoError(t, err)

	run := account.GetHostRunId()
	require.NotEmpty(t, run)
	assert.Equal(t, []string{run, run, run}, []string{direct.GetHostRunId(), connected.GetHostRunId(), paired.GetHostRunId()})
	assert.NotEqual(t, account.GetInstanceUuid(), run, "进程号每次启动都换,不是机器的身份")
}

func storedShotBlocks(t *testing.T) []*agentrewire.StoredBlock {
	t.Helper()
	stored, err := blocks.Encode(shotBlock())
	require.NoError(t, err)
	return []*agentrewire.StoredBlock{{Type: stored.Type, Data: stored.Data}}
}

// Given 两条各带一张接近一半帧上限的图,When 领取,Then 一次只交回装得下的那条并说还有,剩下的仍在原处;
// 同一个领取号重试拿到同一份,换号接着领;连接始终没断。
func TestIntegration_MessageQueue_ClaimsAreSplitAtTheFrameLimit(t *testing.T) {
	for i, scope := range []string{"queued", "undelivered"} {
		t.Run(scope, func(t *testing.T) {
			rig := newQueueRig(t, engine_profile_entity.TypeCodex, 910+int64(i))
			view := watchQueue(rig.browser.Conn())
			big := bytes.Repeat([]byte{7}, 4<<20)
			for _, id := range []string{"q1", "q2"} {
				rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: id, Text: id, UserBlocks: storedImage(t, big)})
			}
			left := func(ids []string) {
				if scope == "queued" {
					view.last(t, ids, []string{})
					return
				}
				view.last(t, []string{}, ids)
			}
			if scope == "undelivered" {
				rig.engine.end(errors.New("boom"))
				view.settled(t)
			}
			claim := func(claimID string) *agentrewire.RuntimeCancelSteerResponse {
				res, err := wirecall.RuntimeCancelSteer(rig.ctx, rig.browser, &agentrewire.RuntimeCancelSteerRequest{ConversationId: rig.cid, ClaimId: claimID, Scope: scope})
				require.NoError(t, err)
				assert.LessOrEqual(t, int64(proto.Size(res)), wirelimits.MaxPayloadBytes)
				return res
			}

			first := claim("c1")
			assert.Equal(t, []string{"q1"}, first.GetRemoved())
			require.Len(t, first.GetContents(), 1)
			images, err := claimedImages(first.GetContents()[0])
			require.NoError(t, err)
			assert.Equal(t, [][]byte{big}, images)
			assert.True(t, first.GetMore())
			left([]string{"q2"})

			assert.True(t, proto.Equal(first, claim("c1")), "重试拿到同一份,连同 more")

			second := claim("c2")
			assert.Equal(t, []string{"q2"}, second.GetRemoved())
			assert.False(t, second.GetMore())
			left([]string{})
			rig.engine.end(nil)
		})
	}
}

// Given 一条附件用满上限的消息,When 领取,Then 单独交回,连接没断;丢弃不受帧上限分页。
func TestIntegration_MessageQueue_AMessageAtTheAttachmentLimitIsClaimable(t *testing.T) {
	rig := newQueueRig(t, engine_profile_entity.TypeCodex, 920)
	view := watchQueue(rig.browser.Conn())
	huge := bytes.Repeat([]byte{9}, int(wirelimits.MaxAttachmentBytes))
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "small", UserBlocks: storedImage(t, make([]byte, 1<<20))})
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "huge", Text: "看", UserBlocks: storedImage(t, huge)})

	first, err := wirecall.RuntimeCancelSteer(rig.ctx, rig.browser, &agentrewire.RuntimeCancelSteerRequest{ConversationId: rig.cid, ClaimId: "c1", Scope: "queued"})
	require.NoError(t, err)
	assert.Equal(t, []string{"small"}, first.GetRemoved())
	assert.True(t, first.GetMore())
	second, err := wirecall.RuntimeCancelSteer(rig.ctx, rig.browser, &agentrewire.RuntimeCancelSteerRequest{ConversationId: rig.cid, ClaimId: "c2", Scope: "queued"})
	require.NoError(t, err)
	require.Len(t, second.GetContents(), 1)
	images, err := claimedImages(second.GetContents()[0])
	require.NoError(t, err)
	assert.Equal(t, [][]byte{huge}, images)
	assert.False(t, second.GetMore())
	view.last(t, []string{}, []string{})

	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "d1", UserBlocks: storedImage(t, huge)})
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "d2", UserBlocks: storedImage(t, huge)})
	discarded, err := wirecall.RuntimeCancelSteer(rig.ctx, rig.browser, &agentrewire.RuntimeCancelSteerRequest{ConversationId: rig.cid, ClaimId: "d", Scope: "queued", Discard: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"d1", "d2"}, discarded.GetRemoved())
	assert.Empty(t, discarded.GetContents())
	assert.False(t, discarded.GetMore())
}

// Given 一条别人发起的会话,When 个人令牌去领它的消息,Then 拒绝;自己发起的可以领。
func TestIntegration_MessageQueue_APersonalTokenClaimsOnlyItsOwnSessions(t *testing.T) {
	rig := newScopeRig(t, nil).as(t, auth.KindPersonalToken, "chat")
	claim := func(cid, peer string) error {
		rig.daemon.queue.SendCurrent(devicefp.Initiator(peer), cid)
		_, err := wirecall.RuntimeCancelSteer(rig.ctx, &rigProtobufConnection{conn: rig.client},
			&agentrewire.RuntimeCancelSteerRequest{ConversationId: cid, ClaimId: "c1", Scope: "undelivered"})
		return err
	}

	var refused *protorpc.Error
	require.ErrorAs(t, claim(convID(872), "sha256:someone-else"), &refused)
	assert.NoError(t, claim(convID(873), patFingerprint))
}
