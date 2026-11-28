package chat_svc

import (
	"context"
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件回答「这一轮的后端视图落在哪台设备上、在哪个目录里」：后端视图（sessionengine.View）
// 的 DeviceFingerprint 是会话钉住的设备（空 = 本机）。

// backendTargetsRemote 报告一个后端视图是否要派到「别的机器」上跑。判据本身住在
// remote_device_svc.TargetsAnotherMachine（单一事实来源）；这里只补 nil 语义——nil be 与
// 空设备一样是「本机」。不要写 be.IsRemote()：本机指纹也是非空设备，IsRemote() 单独用会
// 把本机判成远端。
func backendTargetsRemote(be *agent_backend_entity.AgentBackend) bool {
	return be != nil && remote_device_svc.TargetsAnotherMachine(be.DeviceFingerprint)
}

// localPairedDeviceView 按指纹在本机配对表里找一台 LAN 配对的 agentred。查不到返回 nil
// （未配对是正常状态之一，不当异常）。
func localPairedDeviceView(ctx context.Context, fingerprint devicefp.Carrier) *remote_device_svc.DeviceView {
	if fingerprint == "" || remote_device_svc.Default() == nil {
		return nil
	}
	rows, err := remote_device_svc.Default().List(ctx)
	if err != nil {
		return nil
	}
	for _, row := range rows {
		if row != nil && row.DaemonFingerprint == fingerprint {
			return row
		}
	}
	return nil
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

// cwdUnavailableReasonFor 把 resolveSessionCwd 的错误分类成结构化字符串（R10），供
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

// CwdResolver session → 本机 cwd 解析器；bootstrap 注入 project_svc 的实现，未注入时回退到
// agentruntime.AgentCwd（Agent 级老行为）。引入回调而不是直接 import project_svc，是因为
// project_svc 已经依赖 chat_repo，反向再 import 会成环。
type CwdResolver func(ctx context.Context, session *chat_entity.Session) (string, error)

var resolveCwdFn CwdResolver

// RegisterCwdResolver 由 bootstrap 注入 project-aware 实现。
func RegisterCwdResolver(fn CwdResolver) { resolveCwdFn = fn }

// CurrentCwdResolver 是 RegisterCwdResolver 配对的读口（全仓 Register/accessor 约定）：单测
// 据此保存并还原这个进程级注入点，而不是一律还原成 nil。
func CurrentCwdResolver() CwdResolver { return resolveCwdFn }

// resolveSessionCwd 按后端视图落在的设备走本机 / 远端两条路径：
//   - 本机（be 为 nil / 空设备 / 本机指纹）：CwdResolver 回调（project.Path / AgentCwd）。
//   - 远端 + ProjectID > 0：查 project_locations(project_id, device_fingerprint) 拿远端
//     机器上的 path；找不到 → ProjectLocationMissing（前端引导用户去项目设置配置）。
//   - 远端 + ProjectID = 0（自由会话）：返回空 cwd，由远端 daemon 的 runtime 落到那台
//     机器的 <AppDataDir>/agents/<agent_id>/。
//
// 会话自己钉了工作目录（chat_sessions.cwd 非空，导入的会话）时**先认它**，本地与远端两条
// 路都是：claude 的 --resume 按 cwd 定位 project 目录，现算的目录里没有那条 provider session。
func resolveSessionCwd(ctx context.Context, sess *chat_entity.Session, be *agent_backend_entity.AgentBackend) (string, error) {
	if sess == nil {
		return "", nil
	}
	if sess.Cwd != "" {
		return sess.Cwd, nil
	}
	if !backendTargetsRemote(be) {
		if resolveCwdFn != nil {
			return resolveCwdFn(ctx, sess)
		}
		return agentruntime.AgentCwd(sess.AgentID)
	}
	if sess.ProjectID == 0 {
		return "", nil
	}
	repo := project_location_repo.ProjectLocation()
	if repo == nil {
		return "", errors.New("project_location_repo not registered")
	}
	loc, err := repo.FindByProjectAndFingerprint(ctx, sess.ProjectID, be.DeviceFingerprint)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", i18n.NewError(ctx, code.ProjectLocationMissing)
		}
		return "", err
	}
	return loc.Path, nil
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
		if remoteProviderKnownMissing(ctx, be) {
			return false, BlockReasonRemoteProviderMissing, i18n.T(ctx, code.ChatBackendHintRemoteProviderMissing)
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

// remoteProviderKnownMissing 只在 watcher 缓存里记着那台远端设备的供应商清单、且清单里
// 没有这个后端的供应商时为 true。nil 清单表示「还没有心跳数据」，交给运行时去试、报出
// daemon 的权威错误。
func remoteProviderKnownMissing(ctx context.Context, be *agent_backend_entity.AgentBackend) bool {
	if !backendTargetsRemote(be) || strings.TrimSpace(be.LLMProviderKey) == "" {
		return false
	}
	deviceID, ok := localPairedDeviceID(ctx, be.DeviceFingerprint)
	if !ok {
		return false
	}
	rds := remote_device_svc.Default()
	if rds == nil {
		return false
	}
	providers := rds.ListDeviceProviders(deviceID)
	if providers == nil {
		return false
	}
	for _, p := range providers {
		if p.Key == be.LLMProviderKey {
			return false
		}
	}
	return true
}
