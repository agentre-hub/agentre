package chat_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件锁住「按派发规则开一个新会话并起一轮」这一件事（agrctl send 的新会话路径与自动化共用）：
// 派发方案 → 校验覆盖 → 建会话 → 钉住 → 写覆盖 → 订阅 → 起轮，每一步失败交回带类型的错误，
// 让每个宿主保留自己的状态码与文案。

// dispatchSteps 是假端口记下的调用顺序。
type dispatchSteps struct {
	steps []string
}

func (s *dispatchSteps) add(step string) { s.steps = append(s.steps, step) }

type fakeDispatchConversations struct {
	CtlConversationGateway // 本用例不用的方法走 nil 接口
	steps                  *dispatchSteps
	plan                   *CtlDispatch
	planErr                error
	checkErr               error
	pinErr                 error
	applyErr               error
	describeErr            error
	describeNil            bool
	// pin 记下钉住的设备与引擎配置。
	pinned    devicefp.Carrier
	pinnedEng int64
	applied   CtlOverrides
	// reread 是起轮之后重读会话交回的那份（默认原样返回）。
	reread *CtlConversation
}

func (f *fakeDispatchConversations) CtlDispatchPlan(context.Context, int64, int64, int64) (*CtlDispatch, error) {
	f.steps.add("plan")
	return f.plan, f.planErr
}

func (f *fakeDispatchConversations) CheckCtlOverrides(_ context.Context, _, _, _ int64, _ CtlOverrides) error {
	f.steps.add("check-overrides")
	return f.checkErr
}

func (f *fakeDispatchConversations) DescribeCtlConversation(context.Context, int64) (*CtlConversation, error) {
	f.steps.add("describe")
	if f.describeErr != nil {
		return nil, f.describeErr
	}
	if f.describeNil {
		return nil, nil
	}
	if f.reread != nil {
		return f.reread, nil
	}
	return &CtlConversation{SessionID: 77, ConversationID: "conv-77", Pinned: true, Device: "build-box"}, nil
}

func (f *fakeDispatchConversations) PinCtlDispatch(_ context.Context, _, engineProfileID int64, device devicefp.Carrier) error {
	f.steps.add("pin")
	if f.pinErr != nil {
		return f.pinErr
	}
	f.pinned, f.pinnedEng = device, engineProfileID
	return nil
}

func (f *fakeDispatchConversations) ApplyCtlOverrides(_ context.Context, _ int64, o CtlOverrides) error {
	f.steps.add("apply-overrides")
	if f.applyErr != nil {
		return f.applyErr
	}
	f.applied = o
	return nil
}

type fakeDispatchChat struct {
	HeadlessRunnerGateway // 本用例不用的方法走 nil 接口
	steps                 *dispatchSteps
	ensured               *EnsureSessionResponse
	ensureErr             error
	ensureReq             *EnsureSessionRequest
	sendErr               error
	sendReq               *SendRequest
	turn                  chan TurnResult
	observed              bool
	canceled              bool
}

func (f *fakeDispatchChat) EnsureSession(_ context.Context, req *EnsureSessionRequest) (*EnsureSessionResponse, error) {
	f.steps.add("ensure-session")
	f.ensureReq = req
	if f.ensureErr != nil {
		return nil, f.ensureErr
	}
	return f.ensured, nil
}

func (f *fakeDispatchChat) ObserveTurn(int64) (<-chan TurnResult, func()) {
	f.steps.add("observe")
	f.observed = true
	if f.turn == nil {
		f.turn = make(chan TurnResult, 1)
	}
	return f.turn, func() { f.canceled = true }
}

func (f *fakeDispatchChat) Send(_ context.Context, req *SendRequest) (*SendResponse, error) {
	f.steps.add("send")
	f.sendReq = req
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return &SendResponse{AssistantMessageID: 501, Stream: "chat:event/turn-1"}, nil
}

func newCtlDispatchRig() (*dispatchSteps, *fakeDispatchConversations, *fakeDispatchChat) {
	steps := &dispatchSteps{}
	conv := &fakeDispatchConversations{steps: steps, plan: &CtlDispatch{
		Found: true, EngineProfileID: 31, Chosen: "sha256:box",
		Devices: []CtlDevice{
			{Name: "this desktop", Reserved: []string{"local"}, Fingerprint: "sha256:self", Eligible: false},
			{Name: "build-box", Fingerprint: "sha256:box", Eligible: true, Chosen: true},
		},
	}}
	chat := &fakeDispatchChat{steps: steps, ensured: &EnsureSessionResponse{SessionID: 77, Created: true}}
	return steps, conv, chat
}

func dispatchRequest() *DispatchedSessionRequest {
	return &DispatchedSessionRequest{
		Purpose: SessionPurposeUserChat, AgentID: 401, AgentName: "planner", ProjectID: 3,
		Title: "审查待办 PR", Text: "看看有什么要审的",
	}
}

// Given 一份通过派发规则的方案 When 开新会话并起轮 Then 按「方案 → 校验覆盖 → 建会话 → 钉住 →
// 写覆盖 → 订阅 → 起轮」的顺序做完，交回会话、这一轮与它落到的设备。
func TestStartDispatchedSession_DispatchesInOrderAndReturnsTheStartedTurn(t *testing.T) {
	steps, conv, chat := newCtlDispatchRig()
	req := dispatchRequest()
	req.Follow = true

	got, err := StartDispatchedSession(t.Context(), conv, chat, req)
	require.NoError(t, err)
	assert.Equal(t, []string{"plan", "check-overrides", "ensure-session", "describe", "pin", "apply-overrides", "observe", "send"}, steps.steps)

	assert.Equal(t, int64(31), chat.ensureReq.EngineProfileID, "会话按方案选中的引擎配置落库")
	assert.Equal(t, SessionPurposeUserChat, chat.ensureReq.Purpose)
	assert.Equal(t, "审查待办 PR", chat.ensureReq.Title)
	assert.Equal(t, int64(77), chat.sendReq.SessionID)
	assert.Equal(t, int64(401), chat.sendReq.AgentID)
	assert.Equal(t, "看看有什么要审的", chat.sendReq.Text)

	assert.Equal(t, devicefp.Carrier("sha256:box"), conv.pinned, "钉住的是方案选中的设备")
	assert.Equal(t, int64(31), conv.pinnedEng)
	assert.Equal(t, int64(77), got.SessionID)
	assert.Equal(t, devicefp.Carrier("sha256:box"), got.Device)
	assert.Equal(t, "build-box", got.DeviceName)
	assert.Equal(t, int64(501), got.Send.AssistantMessageID)
	assert.Equal(t, "chat:event/turn-1", got.Send.Stream)
	require.NotNil(t, got.Conversation)
	assert.Equal(t, "planner", got.Conversation.AgentName, "会话带上 agent 名，响应里的 agent 字段取自它")
	require.NotNil(t, got.Turn)
	require.NotNil(t, got.CancelObserve)

	got.CancelObserve()
	assert.True(t, chat.canceled)
}

// Given 没要求跟随这一轮 When 开新会话 Then 不订阅终态（不白占一个订阅位），交回的取消函数是空操作。
func TestStartDispatchedSession_DoesNotObserveWhenTheCallerDoesNotFollow(t *testing.T) {
	_, conv, chat := newCtlDispatchRig()

	got, err := StartDispatchedSession(t.Context(), conv, chat, dispatchRequest())
	require.NoError(t, err)
	assert.False(t, chat.observed)
	assert.Nil(t, got.Turn)
	require.NotNil(t, got.CancelObserve)
	got.CancelObserve() // 不订阅也能安全调用
}

// Given 点名的设备不通过派发规则 When 开新会话 Then 交回带该设备原因的 CtlDeviceNotEligibleError，
// 且一个会话都不建（措辞与 agrctl 同一份）。
func TestStartDispatchedSession_RequestedDeviceNotEligible(t *testing.T) {
	steps, conv, chat := newCtlDispatchRig()
	req := dispatchRequest()
	req.Device = "local"

	_, err := StartDispatchedSession(t.Context(), conv, chat, req)
	var notEligible *CtlDeviceNotEligibleError
	require.ErrorAs(t, err, &notEligible)
	assert.Equal(t, "this desktop", notEligible.Device.Name)
	assert.Equal(t, ctlaccount.RequestedDeviceMessage("planner", ctlaccount.DeviceVerdict{Name: "this desktop"}),
		err.Error())
	assert.NotContains(t, steps.steps, "ensure-session")
	assert.NotContains(t, steps.steps, "send")
}

// Given 点名的设备不是参与派发的设备 When 开新会话 Then 交回 CtlDeviceUnknownError（列出可选的），
// 同样不建会话。
func TestStartDispatchedSession_RequestedDeviceIsNotADispatchTarget(t *testing.T) {
	steps, conv, chat := newCtlDispatchRig()
	req := dispatchRequest()
	req.Device = "sha256:gone"

	_, err := StartDispatchedSession(t.Context(), conv, chat, req)
	var unknown *CtlDeviceUnknownError
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t, "sha256:gone", unknown.Ref)
	assert.Equal(t, []string{"this desktop", "build-box"}, unknown.Options)
	assert.Equal(t, ctlaccount.UnknownDeviceMessage("sha256:gone", "planner", []string{"this desktop", "build-box"}), err.Error())
	assert.NotContains(t, steps.steps, "ensure-session")
}

// Given 点名的设备通过了派发规则 When 开新会话 Then 钉住的是点名的那台，不是方案自动选中的那台。
func TestStartDispatchedSession_RequestedDeviceOverridesTheRuleChoice(t *testing.T) {
	_, conv, chat := newCtlDispatchRig()
	conv.plan.Devices[1].Eligible = true
	conv.plan.Devices[0].Eligible = true
	req := dispatchRequest()
	req.Device = "local"

	got, err := StartDispatchedSession(t.Context(), conv, chat, req)
	require.NoError(t, err)
	assert.Equal(t, devicefp.Carrier("sha256:self"), conv.pinned)
	assert.Equal(t, devicefp.Carrier("sha256:self"), got.Device)
	assert.Equal(t, "this desktop", got.DeviceName)
}

// Given 没有任何设备通过派发规则 When 开新会话 Then 交回逐台原因的 CtlNowhereToRunError，不建会话。
func TestStartDispatchedSession_NoDeviceCanRun(t *testing.T) {
	steps, conv, chat := newCtlDispatchRig()
	conv.plan.Found = false
	conv.plan.Chosen = ""
	conv.plan.Devices[0].Reason = &dispatch_svc.ReasonView{Code: "runtime_missing", Runtime: "claudecode"}
	conv.plan.Devices[1].Reason = &dispatch_svc.ReasonView{Code: "offline"}

	_, err := StartDispatchedSession(t.Context(), conv, chat, dispatchRequest())
	var nowhere *CtlNowhereToRunError
	require.ErrorAs(t, err, &nowhere)
	require.Len(t, nowhere.Devices, 2)
	assert.Equal(t, "planner", nowhere.AgentName)
	assert.Contains(t, err.Error(), "this desktop: claudecode is not installed")
	assert.Contains(t, err.Error(), "build-box: offline")
	assert.NotContains(t, steps.steps, "ensure-session")
}

// Given 一项覆盖不被目标后端支持 When 开新会话 Then 原样交回 CtlOverrideError（宿主据此报用法
// 错误），不建会话。
func TestStartDispatchedSession_OverrideNotSupported(t *testing.T) {
	steps, conv, chat := newCtlDispatchRig()
	conv.checkErr = &CtlOverrideError{Flag: "permission-mode", Value: "bypassPermissions", Options: []string{"default"}}
	req := dispatchRequest()
	req.Overrides = CtlOverrides{PermissionMode: "bypassPermissions"}

	_, err := StartDispatchedSession(t.Context(), conv, chat, req)
	var override *CtlOverrideError
	require.ErrorAs(t, err, &override)
	assert.Equal(t, "permission-mode", override.Flag)
	assert.NotContains(t, steps.steps, "ensure-session")
}

// Given 起轮失败 When 开新会话 Then 交回标着「起轮」这一步的 CtlDispatchError，宿主据此保留原来的
// 状态码与文案；已订阅的终态被释放。
func TestStartDispatchedSession_StartTurnFailureIsTagged(t *testing.T) {
	steps, conv, chat := newCtlDispatchRig()
	chat.sendErr = errors.New("session is running")
	req := dispatchRequest()
	req.Follow = true

	_, err := StartDispatchedSession(t.Context(), conv, chat, req)
	var step *CtlDispatchError
	require.ErrorAs(t, err, &step)
	assert.Equal(t, CtlDispatchStepStartTurn, step.Step)
	assert.Equal(t, "session is running", err.Error())
	assert.Contains(t, steps.steps, "send")
	assert.True(t, chat.canceled, "失败的这一轮不再留着订阅")
}

// Given 建会话失败 When 开新会话 Then 交回标着「建会话」这一步的错误，不钉住、不起轮。
func TestStartDispatchedSession_CreateSessionFailureIsTagged(t *testing.T) {
	steps, conv, chat := newCtlDispatchRig()
	chat.ensured = nil

	_, err := StartDispatchedSession(t.Context(), conv, chat, dispatchRequest())
	var step *CtlDispatchError
	require.ErrorAs(t, err, &step)
	assert.Equal(t, CtlDispatchStepCreateSession, step.Step)
	assert.NotContains(t, steps.steps, "pin")
	assert.NotContains(t, steps.steps, "send")
}

// Given 会话建好、覆盖写好之后 When 起轮之前 Then 宿主的 BeforeSend 已经跑完（派发关系与子代理卡
// 都必须早于 Send），它交回的释放函数由宿主自己持有；要求跟随这一轮时订阅也在它之后建立。
func TestStartDispatchedSession_BeforeSendRunsBeforeTheTurnAndCanAskToFollow(t *testing.T) {
	steps, conv, chat := newCtlDispatchRig()
	var released bool
	req := dispatchRequest()
	req.BeforeSend = func(_ context.Context, sessionID int64) (bool, func()) {
		assert.Equal(t, int64(77), sessionID)
		steps.add("before-send")
		return true, func() { released = true }
	}

	got, err := StartDispatchedSession(t.Context(), conv, chat, req)
	require.NoError(t, err)
	assert.Equal(t, []string{"plan", "check-overrides", "ensure-session", "describe", "pin", "apply-overrides",
		"before-send", "observe", "send"}, steps.steps)
	require.NotNil(t, got.Release)
	got.Release()
	assert.True(t, released)
}

// Given BeforeSend 已经跑过之后起轮失败 When 开新会话 Then 它交回的释放函数由本方法自己调用
// （宿主拿不到结果，不能让它漏掉）。
func TestStartDispatchedSession_ReleasesOnFailureAfterBeforeSend(t *testing.T) {
	_, conv, chat := newCtlDispatchRig()
	chat.sendErr = errors.New("boom")
	var released bool
	req := dispatchRequest()
	req.BeforeSend = func(context.Context, int64) (bool, func()) {
		return false, func() { released = true }
	}

	_, err := StartDispatchedSession(t.Context(), conv, chat, req)
	require.Error(t, err)
	assert.True(t, released)
}
