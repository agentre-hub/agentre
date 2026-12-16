package chat_svc

import (
	"context"
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件是「按派发规则开一个新会话并起一轮」的唯一实现：agrctl send 的新会话路径与自动化
// 触发的会话都走它，谁也不再各写一遍「方案 → 覆盖 → 建会话 → 钉住 → 起轮」。会话本身是普通
// 对话会话（侧栏可见、可停止），落库与派发规则与用户在桌面端新建会话完全同一条路径。

// CtlDispatchStep 是「开新会话并起轮」里的哪一步。每个宿主按它保留自己的状态码与文案
// （控制 API 的 422 / 409 / 500 与自动化的派发失败原因），所以它是契约的一部分。
type CtlDispatchStep string

const (
	CtlDispatchStepPlan          CtlDispatchStep = "plan"
	CtlDispatchStepOverrides     CtlDispatchStep = "overrides"
	CtlDispatchStepCreateSession CtlDispatchStep = "create-session"
	CtlDispatchStepReadSession   CtlDispatchStep = "read-session"
	CtlDispatchStepPin           CtlDispatchStep = "pin"
	CtlDispatchStepStartTurn     CtlDispatchStep = "start-turn"
)

// CtlDispatchError 是派发在某一步失败：Step 指出哪一步，Err 是那一步的原始错误（覆盖值不被
// 支持时 Err 仍是 *CtlOverrideError，errors.As 照常认得）。
type CtlDispatchError struct {
	Step CtlDispatchStep
	Err  error
}

func (e *CtlDispatchError) Error() string { return e.Err.Error() }

// Unwrap 让宿主按原始错误类型分流。
func (e *CtlDispatchError) Unwrap() error { return e.Err }

// CtlNowhereToRunError 表示没有任何设备通过派发规则：Devices 带着逐台的原因，措辞与 agrctl
// 同一份（ctlaccount.NowhereToRunMessage）。
type CtlNowhereToRunError struct {
	AgentName string
	Devices   []CtlDevice
}

func (e *CtlNowhereToRunError) Error() string {
	return ctlaccount.NowhereToRunMessage(e.AgentName, ctlVerdicts(e.Devices))
}

// CtlDeviceNotEligibleError 是点名要跑的那台设备不通过派发规则：Device.Reason 是它第一条不满足
// 的检查。
type CtlDeviceNotEligibleError struct {
	AgentName string
	Device    CtlDevice
}

func (e *CtlDeviceNotEligibleError) Error() string {
	return ctlaccount.RequestedDeviceMessage(e.AgentName, ctlVerdict(e.Device))
}

// CtlDeviceUnknownError 是点名要跑的设备不是任何参与派发的设备（已移除、已离开账号）。
type CtlDeviceUnknownError struct {
	AgentName string
	Ref       string
	Options   []string
}

func (e *CtlDeviceUnknownError) Error() string {
	return ctlaccount.UnknownDeviceMessage(e.Ref, e.AgentName, e.Options)
}

// ctlVerdict 把一台设备的判定结果交给命令行那份措辞。
func ctlVerdict(d CtlDevice) ctlaccount.DeviceVerdict {
	v := ctlaccount.DeviceVerdict{Name: d.Name}
	if r := d.Reason; r != nil {
		v.Reason = ctlaccount.Reason{Code: r.Code, LastSeen: r.LastSeen, Runtime: r.Runtime, Labels: r.Labels,
			Project: r.Project, Provider: r.Provider, Engine: r.Engine}
	}
	return v
}

func ctlVerdicts(devices []CtlDevice) []ctlaccount.DeviceVerdict {
	out := make([]ctlaccount.DeviceVerdict, 0, len(devices))
	for _, d := range devices {
		out = append(out, ctlVerdict(d))
	}
	return out
}

// DispatchedSessionRequest 是「开一个新会话并起一轮」的全部输入。AgentName 只用于给用户看的
// 原因（派发规则拒绝、设备不可用），会话行上的名字仍以落库的 agent 为准。
type DispatchedSessionRequest struct {
	Purpose         SessionPurpose
	AgentID         int64
	AgentName       string
	ProjectID       int64
	EngineProfileID int64
	// Device 是点名要跑的设备（空 = 按派发规则选）：完整指纹、设备名或本机的保留写法，
	// 解析规则与 agrctl --device 同一份。
	Device      devicefp.Carrier
	Title       string
	Text        string
	Images      []SendImage
	Origin      *agentruntime.TurnOrigin
	EventOrigin *pluginevents.Origin
	Overrides   CtlOverrides
	// Isolated 是隔离子会话（agrctl --isolated）：无头运行，不推正常轮起始事件。
	Isolated bool
	// Follow 让本方法在起轮之前订阅这一轮的终态（自动化跟随、agrctl --wait）。
	Follow bool
	// AfterCreate 在会话建好、设备钉住、覆盖写好之后、起轮之前调用（如外部应用/插件登记
	// 会话归属并记录插件触发轮次）。返回的 undo 只在 Send 失败时调用。
	AfterCreate func(ctx context.Context, target *CtlConversation) (undo func(), err error)
	// BeforeSend 在会话建好、覆盖写好之后、起轮之前调用：派发关系与子代理卡都必须早于 Send
	// 登记。它交回要不要跟随这一轮，以及一个由调用方自己释放的收尾函数（起轮失败时本方法
	// 代为释放，因为那时调用方拿不到结果）。
	BeforeSend func(ctx context.Context, sessionID int64) (follow bool, release func())
}

// DispatchedSession 是一次成功派发的结果。Conversation 是起轮之后重读的那份（设备已钉住、
// 状态是这一轮的真实状态）。
type DispatchedSession struct {
	SessionID    int64
	Device       devicefp.Carrier
	DeviceName   string
	Conversation *CtlConversation
	Send         *SendResponse
	// Turn 是这一轮的终态通道（只在 Follow 或 BeforeSend 要求跟随时有值）。
	Turn <-chan TurnResult
	// CancelObserve 释放终态订阅，不订阅时是空操作。
	CancelObserve func()
	// Release 是 BeforeSend 交回的收尾函数（没有时为 nil）。
	Release func()
}

// StartDispatchedSession 开一个新会话并在它上面起一轮：派发方案 → 校验覆盖 → 建会话 → 钉住
// 设备与引擎配置 → 写覆盖 →（可选）订阅这一轮 → 起轮。返回的错误带类型：派发规则拒绝
// （*CtlNowhereToRunError / *CtlDeviceNotEligibleError / *CtlDeviceUnknownError）、覆盖值不被
// 支持（*CtlOverrideError），以及标着步骤的 *CtlDispatchError。
func StartDispatchedSession(
	ctx context.Context, conv CtlConversationGateway, chat HeadlessRunnerGateway, req *DispatchedSessionRequest,
) (*DispatchedSession, error) {
	if req == nil || conv == nil || chat == nil || req.AgentID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	plan, err := conv.CtlDispatchPlan(ctx, req.AgentID, req.ProjectID, req.EngineProfileID)
	if err != nil || plan == nil {
		if err == nil {
			err = errors.New("the dispatch rule returned no plan")
		}
		logger.Ctx(ctx).Error("chat_svc.StartDispatchedSession: plan failed",
			zap.Int64("agentId", req.AgentID), zap.Int64("projectId", req.ProjectID),
			zap.Int64("engineProfileId", req.EngineProfileID), zap.Error(err))
		return nil, &CtlDispatchError{Step: CtlDispatchStepPlan, Err: err}
	}
	device, deviceName, err := pickDispatchedDevice(plan, req.Device, req.AgentName)
	if err != nil {
		return nil, err
	}
	if err := conv.CheckCtlOverrides(ctx, req.AgentID, plan.EngineProfileID, 0, req.Overrides); err != nil {
		return nil, &CtlDispatchError{Step: CtlDispatchStepOverrides, Err: err}
	}
	ensured, err := chat.EnsureSession(ctx, &EnsureSessionRequest{
		Purpose: req.Purpose, AgentID: req.AgentID, ProjectID: req.ProjectID,
		Title: req.Title, EngineProfileID: plan.EngineProfileID,
	})
	if err != nil || ensured == nil || ensured.SessionID <= 0 {
		if err == nil {
			err = errors.New("no session was created")
		}
		return nil, &CtlDispatchError{Step: CtlDispatchStepCreateSession, Err: err}
	}
	sessionID := ensured.SessionID
	target, err := conv.DescribeCtlConversation(ctx, sessionID)
	if err != nil || target == nil {
		if err == nil {
			err = errors.New("the created session cannot be read")
		}
		return nil, &CtlDispatchError{Step: CtlDispatchStepReadSession, Err: err}
	}
	target.AgentName = req.AgentName
	// 钉在首轮之前：Send 此后直接用钉住的设备与引擎配置，不再重新派发（会话不能换设备）。
	if err := conv.PinCtlDispatch(ctx, sessionID, plan.EngineProfileID, device); err != nil {
		return nil, &CtlDispatchError{Step: CtlDispatchStepPin, Err: err}
	}
	if err := conv.ApplyCtlOverrides(ctx, sessionID, req.Overrides); err != nil {
		return nil, &CtlDispatchError{Step: CtlDispatchStepOverrides, Err: err}
	}
	var undoCreate func()
	if req.AfterCreate != nil {
		undo, err := req.AfterCreate(ctx, target)
		if err != nil {
			return nil, err
		}
		undoCreate = undo
	}

	out := &DispatchedSession{
		SessionID: sessionID, Device: device, DeviceName: deviceName,
		Conversation: target, CancelObserve: func() {},
	}
	follow := req.Follow
	if req.BeforeSend != nil {
		wantFollow, release := req.BeforeSend(ctx, sessionID)
		follow = follow || wantFollow
		out.Release = release
	}
	// 订阅必须在 Send 之前：快 turn 的回执会丢。
	if follow {
		out.Turn, out.CancelObserve = chat.ObserveTurn(sessionID)
	}
	sendResp, err := chat.Send(ctx, &SendRequest{
		SessionID: sessionID, AgentID: req.AgentID, Text: req.Text, Images: req.Images,
		Origin: req.Origin, EventOrigin: req.EventOrigin,
		EmitTurnStartedBypass: req.Isolated,
	})
	if err != nil {
		if undoCreate != nil {
			undoCreate()
		}
		out.CancelObserve()
		if out.Release != nil {
			out.Release()
		}
		return nil, &CtlDispatchError{Step: CtlDispatchStepStartTurn, Err: err}
	}
	out.Send = sendResp
	out.Conversation = rereadDispatchedConversation(ctx, conv, target)
	return out, nil
}

// pickDispatchedDevice 决定这次新会话跑在哪台设备上：点名的设备必须通过派发规则，没点名时取
// 规则选中的那台，一台都没有通过时交回逐台的原因。
func pickDispatchedDevice(plan *CtlDispatch, requested devicefp.Carrier, agentName string) (devicefp.Carrier, string, error) {
	if ref := strings.TrimSpace(string(requested)); ref != "" {
		options := make([]string, len(plan.Devices))
		candidates := make([]ctlaccount.DeviceRef, len(plan.Devices))
		for i, d := range plan.Devices {
			options[i] = d.Name
			candidates[i] = ctlaccount.DeviceRef{
				Fingerprint: string(d.Fingerprint), Label: d.Name, Names: d.Names, Reserved: d.Reserved,
			}
		}
		i, err := ctlaccount.ResolveDevice(candidates, ref)
		if err != nil {
			return "", "", err
		}
		if i < 0 {
			return "", "", &CtlDeviceUnknownError{AgentName: agentName, Ref: ref, Options: options}
		}
		chosen := plan.Devices[i]
		if !chosen.Eligible {
			return "", "", &CtlDeviceNotEligibleError{AgentName: agentName, Device: chosen}
		}
		return chosen.Fingerprint, chosen.Name, nil
	}
	if !plan.Found {
		return "", "", &CtlNowhereToRunError{AgentName: agentName, Devices: plan.Devices}
	}
	return plan.Chosen, dispatchedDeviceName(plan), nil
}

// dispatchedDeviceName 是方案选中那台设备的展示名（方案里一定有它）。
func dispatchedDeviceName(plan *CtlDispatch) string {
	for _, d := range plan.Devices {
		if d.Fingerprint == plan.Chosen {
			return d.Name
		}
	}
	return string(plan.Chosen)
}

// rereadDispatchedConversation 在起轮之后重读会话：派发前读到的那份还没钉住设备，起轮已经把它
// 钉住。重读失败不影响已经起来的这一轮，仍交回原来那份（最多写成「还没定」，不会写成本机）。
func rereadDispatchedConversation(ctx context.Context, conv CtlConversationGateway, target *CtlConversation) *CtlConversation {
	if target.Pinned {
		return target
	}
	fresh, err := conv.DescribeCtlConversation(ctx, target.SessionID)
	if err != nil || fresh == nil {
		logger.Ctx(ctx).Warn("chat_svc.StartDispatchedSession: reread after the first turn failed",
			zap.Int64("sessionId", target.SessionID), zap.Error(err))
		return target
	}
	fresh.AgentName = target.AgentName
	return fresh
}
