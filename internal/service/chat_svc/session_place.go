package chat_svc

import (
	"context"
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件是 chat_svc 到会话位置规则（dispatch_svc/session_place.go）的唯一入口，外加后端视图
// （sessionengine.View）的设备怎么寻址：它的 DeviceFingerprint 空 = 本机。

// backendTargetsRemote 报告一个后端视图是否要派到「别的机器」上跑。判据本身住在
// remote_device_svc.TargetsAnotherMachine（单一事实来源）；这里只补 nil 语义——nil be 与
// 空设备一样是「本机」。不要写 be.IsRemote()：本机指纹也是非空设备，IsRemote() 单独用会
// 把本机判成远端。
func backendTargetsRemote(be *agent_backend_entity.AgentBackend) bool {
	return be != nil && remote_device_svc.TargetsAnotherMachine(be.DeviceFingerprint)
}

// localPairedDeviceView 按指纹在本机配对表里找一台 LAN 配对的 agentred。查不到返回 nil
// （未配对是正常状态之一，不当异常）；读配对表失败也按查不到处理 —— 要把结果写进库的调用方
// 改用 lookupPairedDevice。
func localPairedDeviceView(ctx context.Context, fingerprint devicefp.Carrier) *remote_device_svc.DeviceView {
	view, err := lookupPairedDevice(ctx, fingerprint)
	if err != nil {
		return nil
	}
	return view
}

// sessionDeviceState 问设备服务这条会话所在设备此刻是什么状态：最后的名称、在线态，
// 以及它是否已被移除（spec 2026-11-30「会话所在设备已移除」）。判据只有一处
// （remote_device_svc.SessionDevice）；读不出来按「不知道」处理 —— 名字留空、不判移除，
// 与设备查询失败时的降级一致。
func sessionDeviceState(ctx context.Context, fingerprint devicefp.Carrier) *remote_device_svc.SessionDeviceState {
	svc := remote_device_svc.Default()
	if svc == nil {
		return nil
	}
	st, err := svc.SessionDevice(ctx, fingerprint)
	if err != nil {
		return nil
	}
	return st
}

// lookupPairedDevice 同上，但把「读配对表失败」与「没有配对行」（nil, nil）分开。
func lookupPairedDevice(ctx context.Context, fingerprint devicefp.Carrier) (*remote_device_svc.DeviceView, error) {
	if fingerprint == "" || remote_device_svc.Default() == nil {
		return nil, nil
	}
	rows, err := remote_device_svc.Default().List(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row != nil && row.DaemonFingerprint == fingerprint {
			return row, nil
		}
	}
	return nil, nil
}

// localPairedDeviceID 在本地派发边界把会话钉住的设备（规范指纹 sha256:…）解析成本机
// paired_agentreds 的行 ID。只有解析出的行 ID 才能交给 daemon 池 / 游标 / 路径缓存（那些
// 子系统全部按数值行 ID 建键）。
//
// 返回 (0,false) 的三种情形：指纹为空（本机）、不是规范指纹，或指纹在本机配对表里查不到
// （这台 daemon 没在本机配对，不可达）。调用方把它报告为「不可派发」而不是猜一个行号去拨号。
func localPairedDeviceID(ctx context.Context, deviceID devicefp.Carrier) (int64, bool) {
	if !strings.HasPrefix(string(deviceID), "sha256:") {
		return 0, false
	}
	view := localPairedDeviceView(ctx, deviceID)
	if view == nil {
		return 0, false
	}
	return view.ID, true
}

// cwdUnavailableReasonFor 把 sessionCwd 的错误分类成结构化字符串（R10），供
// LoadSession 填充 ChatSessionDetail.CwdUnavailableReason——Wails 边界只过 Error() 字符串，
// 这是唯一能让前端区分「本机未配置路径 / 远端未配置路径 / 压根没有 cwd」三种情形的通道。
// err 不携带这两个已知码时返回空串，前端按既有的笼统提示兜底。
func cwdUnavailableReasonFor(err error) string {
	var appErr *httputils.Error
	if !errors.As(err, &appErr) {
		return ""
	}
	switch appErr.Code {
	case code.ProjectLocalPathMissing:
		return "local-path-missing"
	case code.ProjectLocationMissing:
		return "location-missing"
	default:
		return ""
	}
}

// dispatcher 取派发服务；没装配时报错，不当成本机。
func dispatcher(ctx context.Context) (dispatch_svc.DispatchSvc, error) {
	if d := dispatch_svc.Dispatch(); d != nil {
		return d, nil
	}
	return nil, operationFailedWithCause(ctx, errors.New("dispatch service unavailable"))
}

// sessionPlace 会话在哪台设备上、钉没钉住（dispatch_svc 的唯一规则）。还没定设备的会话会现算
// 一次派发：列表与轮询里逐行要答的地方用 dispatch_svc.ReadRecordedPlace。
func sessionPlace(ctx context.Context, sess *chat_entity.Session) (*dispatch_svc.SessionPlace, error) {
	d, err := dispatcher(ctx)
	if err != nil {
		return nil, err
	}
	return d.SessionPlace(ctx, sess)
}

// sessionCwd 会话在 device 上的工作目录（同一份规则）。
func sessionCwd(ctx context.Context, sess *chat_entity.Session, device devicefp.Carrier) (string, error) {
	d, err := dispatcher(ctx)
	if err != nil {
		return "", err
	}
	return d.SessionCwd(ctx, sess, device)
}

// recordedRemoteDevice 已经记在会话行上的那台别的设备；在本机或还没定时为空。
func recordedRemoteDevice(sess *chat_entity.Session, self func() devicefp.Carrier) devicefp.Carrier {
	device, _ := dispatch_svc.ReadRecordedPlace(sess, self).Device()
	return device
}

// ownFingerprint 给反复被问到的地方（agrctl 的等待与 tail、待决策）：本机指纹读成功一次就留在进程
// 里，读失败的不留。它第一次生成之后不再改变，而每读一次都要进系统钥匙串。
func (s *chatSvc) ownFingerprint() devicefp.Carrier {
	if cached := s.selfFingerprint.Load(); cached != nil {
		return *cached
	}
	fp := dispatch_svc.SelfOnce()()
	if fp != "" {
		s.selfFingerprint.Store(&fp)
	}
	return fp
}

// sessionExecBackend 会话此刻的后端视图：它的引擎配置（sessionengine）落在它所在的设备上。审批与
// 提问都按它投递 —— 在等答复的这一轮已经钉住，派发结果之后变了也不影响投到哪台。没有引擎配置
// 时为 nil。
func sessionExecBackend(
	ctx context.Context, sess *chat_entity.Session, a *agent_entity.Agent,
) (*agent_backend_entity.AgentBackend, error) {
	place, err := sessionPlace(ctx, sess)
	if err != nil {
		return nil, err
	}
	profile, err := sessionengine.ForSession(ctx, sess, a)
	if err != nil || profile == nil {
		return nil, err
	}
	return sessionengine.View(profile, place.Device), nil
}

// runnerUnavailable 是审批与提问取不到 runner 时报的错：没读出来（例如配对表读取失败）照报读取
// 失败，其余（没配对、拨不通、类型不支持）沿用原来的「后端不支持」。
func runnerUnavailable(ctx context.Context, err error) error {
	var appErr *httputils.Error
	if errors.As(err, &appErr) && appErr.Code == code.OperationFailed {
		return err
	}
	return i18n.NewError(ctx, code.AgentBackendTypeUnsupported)
}

// remoteCopy 会话在别的设备上留下的那一份：设备指纹与寻址用的配对行号。只有钉在那台设备上的
// 会话才有；导入后还没跑过的会话记着设备，但那台设备上没有它的记录。批量清理逐条问它，self
// 由调用方给，整批共用一个 dispatch_svc.SelfOnce()。
func remoteCopy(sess *chat_entity.Session, self func() devicefp.Carrier) (carrier devicefp.Carrier, pairedID int64) {
	place := dispatch_svc.ReadRecordedPlace(sess, self)
	if carrier, _ = place.Device(); !place.Pinned() || carrier == "" {
		return "", 0
	}
	return carrier, sess.ExecDeviceID
}

// blockReasonForBackend 判定一份后端视图此刻能否对话（ListAgents 的 chattable /
// blockReason / chattableHint）。prov 是 be.LLMProviderKey 对应的供应商（找不到传 nil）；
// gatewayRunning 只影响本地 CLI 类后端。
//
// 空 LLMProviderKey（CLI 走自身 login 态）在 ClaudeCode/Codex/PiAgent 分支第一条就短路
// 判可用，不做任何可达性预探测。hint 是用户可见正文，走 internal/pkg/code 的语言包。
func blockReasonForBackend(
	ctx context.Context,
	be *agent_backend_entity.AgentBackend, prov *llm_provider_entity.LLMProvider, gatewayRunning bool,
) (chattable bool, reason BlockReason, hint string) {
	switch agent_backend_entity.BackendType(be.Type) {
	case agent_backend_entity.TypeBuiltin:
		switch {
		case prov != nil && prov.IsActive():
			return true, "", ""
		case prov == nil:
			return false, BlockReasonBackendRequiresProvider, i18n.T(ctx, code.ChatBackendHintActivateProvider)
		default:
			return false, BlockReasonProviderInactive, i18n.T(ctx, code.ChatBackendHintActivateProvider)
		}
	case agent_backend_entity.TypeClaudeCode, agent_backend_entity.TypeCodex, agent_backend_entity.TypePiAgent,
		agent_backend_entity.TypeAntigravity:
		// antigravity 与 claudecode/codex 同档（LLM 流量经网关），但没有 CLI 自身登录态
		// 可退：不绑供应商就落到下面的 prov == nil。
		if be.LLMProviderKey == "" && !be.IsAntigravity() {
			return true, "", ""
		}
		if prov == nil {
			return false, BlockReasonBackendRequiresProvider, i18n.T(ctx, code.ChatBackendHintActivateProvider)
		}
		if !prov.IsActive() {
			return false, BlockReasonProviderInactive, i18n.T(ctx, code.ChatBackendHintActivateProvider)
		}
		if kind := be.Kind(); kind == nil || !kind.ProviderTypeMatch(llm_provider_entity.ProviderType(prov.Type)) {
			// 激活但类型不匹配的 provider 仍不能启动该 CLI 后端，不能误报为 gateway 缺失。
			return false, BlockReasonBackendRequiresProvider, i18n.T(ctx, code.ChatBackendHintProviderTypeMismatch)
		}
		if backendTargetsRemote(be) {
			return true, "", ""
		}
		if !gatewayRunning {
			return false, BlockReasonGatewayNotRunning, i18n.T(ctx, code.ChatBackendHintGatewayNotRunning)
		}
		return true, "", ""
	case agent_backend_entity.TypeOpenClaw:
		if backendTargetsRemote(be) {
			return false, BlockReasonRemoteOpenClawUnavailable, i18n.T(ctx, code.ChatBackendHintRemoteOpenClaw)
		}
		return true, "", ""
	case agent_backend_entity.TypeHermes:
		// Hermes 只在运行 `hermes serve` 的那台桌面端本机工作，没有派发到 agentred 的执行
		// 通道，所以远端明确拒绝。
		if backendTargetsRemote(be) {
			return false, BlockReasonRemoteHermesUnavailable, i18n.T(ctx, code.ChatBackendHintRemoteHermes)
		}
		return true, "", ""
	case agent_backend_entity.TypeACP:
		// acp 跑的是本机 / 远端 agentred 上的 CLI 子进程，ACP Agent 自带凭证；可达性由子进程
		// 握手在轮次启动时如实报出，这里不预探测。
		return true, "", ""
	default:
		return false, BlockReasonUnknownBackend, i18n.T(ctx, code.ChatBackendHintUnknownType)
	}
}
