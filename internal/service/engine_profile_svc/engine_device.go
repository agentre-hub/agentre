package engine_profile_svc

import (
	"context"
	"errors"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const (
	testProbeTimeout = 30 * time.Second
	fixedTestPrompt  = "Reply with the single word 'pong' and nothing else."
	testTokenTTL     = 60 * time.Second
)

var ErrOpenClawRemoteSecretUnavailable = errors.New("openclaw remote secret enrollment is unavailable")

// errOpenClawTokenSlotMissing guards a token write for a row that has no sync_id:
// the slot is keyed by sync_id, and a blank key would let unrelated backends
// share one token.
var errOpenClawTokenSlotMissing = errors.New("openclaw token slot requires a backend sync_id")

// EngineDeviceSvc 一份引擎配置在某台设备上能做的事：连通性测试、CLI 路径与模型、凭据。
type EngineDeviceSvc interface {
	// ListEngineProfileCLIModels 按引擎配置 × 设备查 CLI 模型目录。
	ListEngineProfileCLIModels(ctx context.Context, req *ListEngineProfileCLIModelsRequest) (*ListCLIModelsResponse, error)
	// CredentialStatus 查询一份草稿在某台设备上的凭据状态(存没存 / 登录成谁)。
	CredentialStatus(ctx context.Context, req *EngineProfileCredentialStatusRequest) (*EngineProfileCredentialStatusResponse, error)
	// Test 测试一份草稿(引擎配置编辑框里的设置,叠上要试的设备)。
	Test(ctx context.Context, req *TestEngineProfileRequest) (*TestEngineProfileResponse, error)
	CancelTest(ctx context.Context, req *CancelTestEngineProfileRequest) (*CancelTestEngineProfileResponse, error)
	ResolveCLIPath(ctx context.Context, req *ResolveCLIPathRequest) (*ResolveCLIPathResponse, error)
	// Hermes gated serve 认证（只存 refresh token）。
	ListHermesAuthProviders(ctx context.Context, req *ListHermesAuthProvidersRequest) (*ListHermesAuthProvidersResponse, error)
	LoginHermes(ctx context.Context, req *LoginHermesRequest) (*LoginHermesResponse, error)
	LogoutHermes(ctx context.Context, req *LogoutHermesRequest) (*LogoutHermesResponse, error)
}

type engineDeviceSvc struct {
	// CLI 目录只保存在内存，以设备和后端隔离；配置指纹变化时重新查询。
	cliModels             sync.Map
	cliModelQuerier       agentruntime.CLIModelQuerier
	remoteCLIModelQuerier agentruntime.CLIModelQuerier
	now                   func() int64
	prober                Prober
	gateway               httpgateway.TokenIssuer
	secrets               keychain.Keychain
	// hermes 是 gated serve 的凭据存储（login 写 keychain、runtime 取 bearer）。
	// nil → 统一回落到进程内单例 defaultHermesCredentials。
	hermes *backendcred.HermesCredentials

	openClawProbe openClawProbeFunc

	// testDevice 挑「测试连接」在哪台设备上跑(派发服务给出,见 RegisterTestDevicePicker);
	// nil = 本机。
	testDevice TestDevicePicker

	// remoteCLI 用于 device 非空场景拨远端 daemon 调 cli.* RPC。
	// nil → 走 realRemoteCLI 默认实现（dial → call → close）；单测注入 fake。
	remoteCLI remoteCLIPort

	// remoteCredentials 用于把凭据操作送到后端绑定的那台设备。
	// nil → 走 realRemoteCredentials（借连接池 → wirecall）；单测注入 fake。
	remoteCredentials remoteCredentialsPort

	// probes 维护「正在跑的测试」的 cancel 函数；key = 前端传入的 RequestID。
	// 用于实现 CancelTest：用户在 UI 上点取消时调 cancel，prober ctx 立刻 Done。
	probesMu sync.Mutex
	probes   map[string]context.CancelFunc
}

// 默认单例不预置 prober；Test() 在 s.prober == nil 时按 entity.Type 查
// proberRegistry。硬编码 builtinProber 会让其它 backend 错走 in-process 路径，
// s.prober 字段仅留给单测注入 mock 用。
var defaultEngineDevice EngineDeviceSvc = &engineDeviceSvc{
	now:    func() int64 { return time.Now().UnixMilli() },
	probes: map[string]context.CancelFunc{},
}

// RegisterGateway 由 bootstrap 注入 httpgateway 单例。
func RegisterGateway(g httpgateway.TokenIssuer) {
	if s, ok := defaultEngineDevice.(*engineDeviceSvc); ok {
		s.gateway = g
	}
}

// TestDevicePicker 给出一份引擎配置(可以是草稿)的「测试连接」在哪台设备上跑:空即本机。
type TestDevicePicker func(ctx context.Context, profile *engine_profile_entity.EngineProfile) (devicefp.Carrier, error)

// RegisterTestDevicePicker 由 bootstrap 接上派发服务(本包不 import dispatch_svc)。
func RegisterTestDevicePicker(p TestDevicePicker) {
	if s, ok := defaultEngineDevice.(*engineDeviceSvc); ok {
		s.testDevice = p
	}
}

// EngineDevice 取默认服务单例。
func EngineDevice() EngineDeviceSvc { return defaultEngineDevice }

func (s *engineDeviceSvc) Test(ctx context.Context, req *TestEngineProfileRequest) (*TestEngineProfileResponse, error) {
	return s.test(ctx, req, "", false)
}

func (s *engineDeviceSvc) test(ctx context.Context, req *TestEngineProfileRequest, transientToken string, requireOpenClaw bool) (*TestEngineProfileResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	entity, err := s.resolveBackendForTest(ctx, req)
	if err != nil {
		return nil, err
	}
	// 规格「引擎配置」:测试在一台能运行它的设备上执行 —— 本机优先,本机不能运行时用派发
	// 规则选出的第一台。草稿点名了设备就照办。分级路由要带上:它用到的供应商也要判。
	if strings.TrimSpace(req.DeviceID) == "" && s.testDevice != nil {
		fp, err := s.testDevice(ctx, &engine_profile_entity.EngineProfile{
			Type: entity.Type, Name: entity.Name, LLMProviderKey: entity.LLMProviderKey,
			LLMModelKey: entity.LLMModelKey, ModelRoutes: entity.ModelRoutes, Status: consts.ACTIVE,
		})
		if err != nil {
			return nil, err
		}
		entity.DeviceFingerprint = fp
	}
	return s.testResolved(ctx, req, entity, transientToken, requireOpenClaw)
}

// testResolved 测试一个已经拼好的执行视图（保存的后端 / 引擎配置，叠上草稿）。
func (s *engineDeviceSvc) testResolved(
	ctx context.Context, req *TestEngineProfileRequest, entity *engine_profile_entity.Backend,
	transientToken string, requireOpenClaw bool,
) (*TestEngineProfileResponse, error) {
	if requireOpenClaw && !entity.IsOpenClaw() {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
	}
	// OpenClaw 草稿的配置问题走结构化 Code(前端本地化),不要塌成中文「参数错误」。
	if entity.IsOpenClaw() {
		if issue := openClawDraftIssue(entity); issue != nil {
			return issue, nil
		}
	}
	if err := entity.Check(ctx); err != nil {
		return nil, err
	}
	// Hermes / OpenClaw 的凭据只在绑定设备上:绑到别的设备就请那台设备自己连一次,
	// 而不是在这里拿本机的凭据去连(本机根本没有它的凭据)。
	if entity.IsOpenClaw() || entity.IsHermes() {
		deviceID, remote, err := boundCredentialDevice(ctx, entity.DeviceFingerprint)
		switch {
		case err != nil:
			return &TestEngineProfileResponse{OK: false, Message: err.Error()}, nil
		case remote:
			return s.testOnBoundDevice(ctx, deviceID, entity, transientToken), nil
		}
	}
	if entity.IsOpenClaw() {
		return s.testOpenClaw(ctx, req, entity, transientToken)
	}
	// 远端 device → 不在本地装 deps / gateway / provider，由 daemon 自己装。
	// 主进程只负责拨号 + 转发参数 + 折叠结果。provider FK 校验也下放给 daemon，
	// 因为远端可能有自己的 provider 状态视图（如离线时本地 provider 表过期）。
	// ErrRemoteDeviceNotFound 只对具名指纹发生：本机指纹（R13 认领后的本机 backend）
	// 不是配对 agentred 行——它是本地档，回落到下面的本地测试路径；只有真正未配对
	// 的其他远端指纹才报「远端设备不存在」。
	if did, ok, err := localPairedDeviceID(ctx, entity.DeviceFingerprint); err != nil {
		if !errors.Is(err, ErrRemoteDeviceNotFound) {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		if remote_device_svc.TargetsAnotherMachine(entity.DeviceFingerprint) {
			return &TestEngineProfileResponse{OK: false, Message: i18n.NewError(ctx, code.RemoteDeviceNotFound).Error()}, nil
		}
	} else if ok {
		return s.probeRemote(ctx, entity, did)
	}

	// builtin 必须有 active provider；claudecode / codex 关联了 provider 则严格匹配类型，
	// 未关联时表示走 CLI 自身登录态，跳过 provider 校验。
	var matchedProvider *llm_provider_entity.LLMProvider
	if entity.IsBuiltin() {
		if _, err := s.requireActiveProvider(ctx, entity.LLMProviderKey); err != nil {
			return nil, err
		}
	} else if entity.LLMProviderKey != "" {
		p, err := s.requireMatchingProvider(ctx, entity)
		if err != nil {
			return nil, err
		}
		matchedProvider = p
	}

	// 哪台设备都跑不了时也会落到本机测,所以在发请求前再判一次。
	if msg, err := localProviderProblem(ctx, entity); err != nil {
		return nil, err
	} else if msg != "" {
		return &TestEngineProfileResponse{OK: false, Message: msg}, nil
	}

	// 单元测试用 s.prober 注入 fake 跳过 LLM；正常路径按 type 查询注册表。
	// 未注册的 backend type 返回 EngineProfileInvalidType。
	prober := s.prober
	if prober == nil {
		prober = proberFor(engine_profile_entity.BackendType(entity.Type))
	}
	if prober == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
	}

	deps := ProbeDeps{}
	// claudecode / codex 且关联了 provider → 经 gateway 走临时 token；
	// 未关联 provider → 不签 token，让 CLI 直接用 claude/codex login 状态。
	// piagent 绑定供应商同样只拿 gateway token（真实 key 不进 Pi，见 buildPiAgentProviderProbe）。
	// antigravity 只探 `agy --version`，同样不签 token。
	if !entity.IsBuiltin() && !entity.IsAntigravity() && entity.LLMProviderKey != "" {
		if s.gateway == nil {
			return &TestEngineProfileResponse{OK: false, Message: i18n.NewError(ctx, code.EngineProfileGatewayUnavailable).Error()}, nil
		}
		if st := s.gateway.Status(); st.State != "running" {
			return &TestEngineProfileResponse{OK: false, Message: i18n.NewError(ctx, code.EngineProfileGatewayUnavailable).Error()}, nil
		}
		tok, err := s.gateway.IssueToken(ctx, entity, testTokenTTL)
		if err != nil {
			return &TestEngineProfileResponse{OK: false, Message: err.Error()}, nil
		}
		defer s.gateway.RevokeToken(tok)
		deps.Token = tok
		deps.GatewayURL = s.gateway.URL()
		if matchedProvider != nil {
			deps.Model = providerDefaultModelID(ctx, matchedProvider)
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, testProbeTimeout)
	defer cancel()

	// 注册 cancel：前端 CancelTest 拿同一 RequestID 触发，prober ctx 立刻 Done。
	// RequestID 留空 → 不可中断（兼容自动化 / 旧前端）。
	if req.RequestID != "" {
		s.registerProbe(req.RequestID, cancel)
		defer s.unregisterProbe(req.RequestID)
	}

	start := time.Now()
	reply, err := prober.Run(probeCtx, entity, deps)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		// hermes gated serve 的失败要能分辨「去登录 / 登录过期」等出路，不能塌成
		// 一句笼统的连接失败：结构化 Code 交前端本地化，Message 只作兜底。
		if entity.IsHermes() {
			if bizCode, frontendCode, ok := hermesAuthCode(err); ok {
				return &TestEngineProfileResponse{
					OK: false, Code: frontendCode,
					Message: i18n.NewError(ctx, bizCode).Error(), LatencyMs: latency,
				}, nil
			}
		}
		msg := err.Error()
		switch {
		case errors.Is(err, context.Canceled):
			msg = "已取消"
		case errors.Is(err, context.DeadlineExceeded):
			msg = "测试超时（30s）"
		}
		return &TestEngineProfileResponse{OK: false, Message: msg, LatencyMs: latency}, nil
	}
	return &TestEngineProfileResponse{OK: true, Message: strings.TrimSpace(reply), LatencyMs: latency}, nil
}

type openClawProbeFunc func(
	ctx context.Context,
	config openclawgateway.Config,
	selection openclawgateway.ProbeSelection,
) (*openclawgateway.ProbeResult, error)

func (s *engineDeviceSvc) testOpenClaw(
	ctx context.Context,
	req *TestEngineProfileRequest,
	backend *engine_profile_entity.Backend,
	transientToken string,
) (*TestEngineProfileResponse, error) {
	store := s.secretStore()
	if store == nil {
		return &TestEngineProfileResponse{OK: false, Code: "OPENCLAW_SECRET_UNAVAILABLE"}, nil
	}
	token := transientToken
	if account := backendcred.OpenClawTokenAccount(backend.SyncID); token == "" && account != "" {
		stored, err := store.Get(account)
		switch {
		case err == nil:
			token = stored
		case errors.Is(err, backendcred.ErrNotFound):
		default:
			return &TestEngineProfileResponse{OK: false, Code: "OPENCLAW_SECRET_UNAVAILABLE", Message: err.Error()}, nil
		}
	}
	identity, err := backendcred.OpenClawIdentity(store)
	if err != nil {
		return &TestEngineProfileResponse{OK: false, Code: "OPENCLAW_SECRET_UNAVAILABLE", Message: err.Error()}, nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, testProbeTimeout)
	defer cancel()
	if req.RequestID != "" {
		s.registerProbe(req.RequestID, cancel)
		defer s.unregisterProbe(req.RequestID)
	}
	probe := s.openClawProbe
	if probe == nil {
		probe = openclawgateway.Probe
	}
	start := time.Now()
	result, err := probe(probeCtx, openclawgateway.Config{
		URL:           backend.OpenClawGatewayURL,
		Token:         token,
		Identity:      identity,
		ClientVersion: configs.Version,
		Platform:      runtime.GOOS,
	}, openclawgateway.ProbeSelection{
		AgentID: backend.OpenClawAgentID,
		Model:   backend.OpenClawDefaultModel,
	})
	latency := time.Since(start).Milliseconds()
	// 设备情况报「上次连接是否成功」(spec 2026-11-25「上报的内容」):真连出去了才记。
	devicefacts.DefaultConnections().Record(string(engine_profile_entity.TypeOpenClaw), backend.OpenClawGatewayURL, err == nil)
	if err != nil {
		// Gateway 客户端自己已经抹过一遍;这里再抹一次,让「凭据不出现在任何应答里」
		// 不依赖每一个产出方都自觉 —— 这条结果也会经设备操作发给控制台。
		return &TestEngineProfileResponse{
			OK: false, Code: openClawProbeErrorCode(err), Message: backendcred.RedactSecret(err.Error(), token), LatencyMs: latency,
		}, nil
	}
	response := &TestEngineProfileResponse{
		OK:             true,
		LatencyMs:      latency,
		GatewayVersion: result.GatewayVersion,
		Protocol:       result.Protocol,
		GrantedScopes:  append([]string(nil), result.GrantedScopes...),
		Methods:        append([]string(nil), result.Methods...),
		Events:         append([]string(nil), result.Events...),
		OpenClawAgents: make([]OpenClawAgentOption, 0, len(result.Agents)),
		OpenClawModels: make([]OpenClawModelOption, 0, len(result.Models)),
	}
	for _, agent := range result.Agents {
		response.OpenClawAgents = append(response.OpenClawAgents, OpenClawAgentOption{
			ID: agent.ID, Name: agent.Name, PrimaryModel: agent.PrimaryModel,
			Fallbacks: append([]string(nil), agent.Fallbacks...), Default: agent.Default,
		})
	}
	for _, model := range result.Models {
		response.OpenClawModels = append(response.OpenClawModels, OpenClawModelOption{
			ID: model.ID, Name: model.Name, Provider: model.Provider, Available: model.Available,
		})
	}
	return response, nil
}

// openClawDraftIssue 把 OpenClaw 草稿的配置错误翻成结构化 Code。entity.Check 对所有
// 这些情况一律返回 code.InvalidParameter,前端只能拿到后端 i18n 的中文「参数错误」:
// 既分不清是 URL 还是名称有问题,还把中文糊进英文 UI。返回 nil 表示草稿本身没问题。
func openClawDraftIssue(backend *engine_profile_entity.Backend) *TestEngineProfileResponse {
	if backend == nil {
		return nil
	}
	issue := func(code string) *TestEngineProfileResponse {
		return &TestEngineProfileResponse{OK: false, Code: code}
	}
	if strings.TrimSpace(backend.Name) == "" {
		return issue("OPENCLAW_NAME_REQUIRED")
	}
	if _, err := engine_profile_entity.NormalizeOpenClawGatewayURL(backend.OpenClawGatewayURL); err != nil {
		return issue(backendcred.OpenClawURLCode(err))
	}
	if strings.TrimSpace(backend.OpenClawSessionMode) != engine_profile_entity.OpenClawSessionPerAgentRESession {
		return issue("OPENCLAW_SESSION_MODE_INVALID")
	}
	return nil
}

// OpenClawGatewayURLError keeps NormalizeOpenClawGatewayURL's specific rejection
// reason (engine_profile_entity.ErrOpenClawGatewayURL*) instead of Create/Update
// collapsing it into code.InvalidParameter's generic "参数错误". The text stays the
// entity's reason only: this service also answers the GUI (Wails bindings), so naming
// the agrctl --config field is the ctl boundary's job (ctl_svc engineWriter), which
// recognizes the rejection by this type.
type OpenClawGatewayURLError struct{ Err error }

func (e *OpenClawGatewayURLError) Error() string { return e.Err.Error() }
func (e *OpenClawGatewayURLError) Unwrap() error { return e.Err }

func wrapOpenClawGatewayURLErr(err error) error {
	return &OpenClawGatewayURLError{Err: err}
}

// openClawProbeErrorCode 把一次 Gateway 探测的失败翻成前端本地化得了的结构化码。
// 判据住在 backendcred:agentred 被当作绑定设备问到时答的是同一组码,而它 import
// 不了本包。
func openClawProbeErrorCode(err error) string {
	return backendcred.OpenClawResultCode(err)
}

// CancelTest 中断一个还在跑的 Test。
// 未知 RequestID 返回 Canceled=false 而不是错误：前端竞态（Test 已经返回但 cancel 慢半拍）属常态。
func (s *engineDeviceSvc) CancelTest(_ context.Context, req *CancelTestEngineProfileRequest) (*CancelTestEngineProfileResponse, error) {
	if req == nil || req.RequestID == "" {
		return &CancelTestEngineProfileResponse{Canceled: false}, nil
	}
	s.probesMu.Lock()
	cancel, ok := s.probes[req.RequestID]
	s.probesMu.Unlock()
	if !ok {
		return &CancelTestEngineProfileResponse{Canceled: false}, nil
	}
	cancel()
	return &CancelTestEngineProfileResponse{Canceled: true}, nil
}

func (s *engineDeviceSvc) registerProbe(id string, cancel context.CancelFunc) {
	s.probesMu.Lock()
	defer s.probesMu.Unlock()
	if s.probes == nil {
		s.probes = map[string]context.CancelFunc{}
	}
	s.probes[id] = cancel
}

func (s *engineDeviceSvc) unregisterProbe(id string) {
	s.probesMu.Lock()
	defer s.probesMu.Unlock()
	delete(s.probes, id)
}

// resolveBackendForTest 从草稿拼一个临时的执行视图。
func (s *engineDeviceSvc) resolveBackendForTest(_ context.Context, req *TestEngineProfileRequest) (*engine_profile_entity.Backend, error) {
	return applyTestDraft(nil, req)
}

// applyTestDraft 把草稿叠在保存的设置上（saved 为 nil 即全新草稿），不改 saved 本身。
func applyTestDraft(saved *engine_profile_entity.Backend, req *TestEngineProfileRequest) (*engine_profile_entity.Backend, error) {
	out := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Status: consts.ACTIVE,
		},
	}
	if saved != nil {
		*out = *saved
	}
	if typ := strings.TrimSpace(req.Type); typ != "" {
		out.Type = typ
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		out.Name = name
	}
	if strings.TrimSpace(req.LLMProviderKey) != "" {
		out.LLMProviderKey = strings.TrimSpace(req.LLMProviderKey)
	}
	if strings.TrimSpace(req.LLMModelKey) != "" {
		out.LLMModelKey = strings.TrimSpace(req.LLMModelKey)
	}
	if req.ModelRoutes != nil {
		r, err := marshalRouteTargets(req.ModelRoutes)
		if err != nil {
			return nil, err
		}
		out.ModelRoutes = r
	}
	out.CLIPath = strings.TrimSpace(req.CLIPath)
	out.Sandbox = strings.TrimSpace(req.Sandbox)
	out.Approval = strings.TrimSpace(req.Approval)
	out.EnvJSON = strings.TrimSpace(req.EnvJSON)
	out.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
	out.DefaultPermissionMode = strings.TrimSpace(req.DefaultPermissionMode)
	out.DefaultModel = strings.TrimSpace(req.DefaultModel)
	out.OpenClawGatewayURL = strings.TrimSpace(req.OpenClawGatewayURL)
	out.OpenClawAgentID = strings.TrimSpace(req.OpenClawAgentID)
	out.OpenClawDefaultModel = strings.TrimSpace(req.OpenClawDefaultModel)
	out.OpenClawSessionMode = strings.TrimSpace(req.OpenClawSessionMode)
	out.HermesURL = strings.TrimSpace(req.HermesURL)
	out.HermesAuthProvider = strings.TrimSpace(req.HermesAuthProvider)
	out.HermesUserID = strings.TrimSpace(req.HermesUserID)
	// 草稿说清在哪台设备上试；留空表示沿用 saved 的设备(saved 为 nil 时即本机)。
	if device := strings.TrimSpace(req.DeviceID); device != "" {
		out.DeviceFingerprint = devicefp.Carrier(device)
	}
	if out.IsOpenClaw() {
		if out.OpenClawSessionMode == "" {
			out.OpenClawSessionMode = engine_profile_entity.OpenClawSessionPerAgentRESession
		}
		if normalized, err := engine_profile_entity.NormalizeOpenClawGatewayURL(out.OpenClawGatewayURL); err == nil {
			out.OpenClawGatewayURL = normalized
		}
	}
	if out.IsHermes() {
		if normalized, err := engine_profile_entity.NormalizeHermesURL(out.HermesURL); err == nil {
			out.HermesURL = normalized
		}
	}
	return out, nil
}

// normalizeTypeSettings 规范化类型专属的地址（OpenClaw Gateway / Hermes serve）并补齐
// OpenClaw 会话模式默认值。引擎配置的新建 / 更新只改设置本身，因此收的是配置。
func normalizeTypeSettings(ctx context.Context, p *engine_profile_entity.EngineProfile) error {
	if p.IsOpenClaw() {
		normalized, err := engine_profile_entity.NormalizeOpenClawGatewayURL(p.OpenClawGatewayURL)
		if err != nil {
			return wrapOpenClawGatewayURLErr(err)
		}
		p.OpenClawGatewayURL = normalized
		if p.OpenClawSessionMode == "" {
			p.OpenClawSessionMode = engine_profile_entity.OpenClawSessionPerAgentRESession
		}
	}
	if p.IsHermes() {
		normalized, err := engine_profile_entity.NormalizeHermesURL(p.HermesURL)
		if err != nil {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		p.HermesURL = normalized
	}
	return nil
}

// resolveProviderForSave 在 Create / Update 路径上统一处理 provider 关联：
//   - builtin 必须有 provider（entity.Check 已强制 LLMProviderKey 非空）。
//   - claudecode / codex 在 LLMProviderKey == "" 时表示走 CLI 自身登录，跳过 FindByKey。
//   - LLMProviderKey != "" 时要求严格匹配 BackendKind 的 provider 类型集合。
func (s *engineDeviceSvc) resolveProviderForSave(ctx context.Context, b *engine_profile_entity.Backend) (*llm_provider_entity.LLMProvider, error) {
	if b.LLMProviderKey == "" {
		return nil, nil
	}
	return s.requireMatchingProvider(ctx, b)
}

// requireActiveProvider 把「provider 必须存在且 active」的两次错误码合并到一处。
func (s *engineDeviceSvc) requireActiveProvider(ctx context.Context, key string) (*llm_provider_entity.LLMProvider, error) {
	p, err := llm_provider_repo.LLMProvider().FindByKey(ctx, key)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileLLMProviderNotFound)
	}
	if !p.IsActive() {
		return nil, i18n.NewError(ctx, code.EngineProfileLLMProviderInactive)
	}
	return p, nil
}

func (s *engineDeviceSvc) requireMatchingProvider(ctx context.Context, b *engine_profile_entity.Backend) (*llm_provider_entity.LLMProvider, error) {
	p, err := s.requireActiveProvider(ctx, b.LLMProviderKey)
	if err != nil {
		return nil, err
	}
	kind := b.Kind()
	if kind == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
	}
	if !kind.ProviderTypeMatch(llm_provider_entity.ProviderType(p.Type)) {
		return nil, i18n.NewError(ctx, code.EngineProfileProviderTypeMismatch)
	}
	// fixed-model（ModelKey 非空）：只接受该 Provider 名下启用且类型兼容的模型。
	if strings.TrimSpace(b.LLMModelKey) != "" {
		if _, err := s.requireOwnedEnabledModel(ctx, p, b.LLMModelKey); err != nil {
			return nil, err
		}
	}
	// piagent 绑定时必须能通过 --model agentre-<key>/<model> 命中该供应商下的模型：
	// provider-default 要求当前能解析出非空的启用默认模型；fixed-model 已在上面校验。
	if kind.RequiresProviderModel() &&
		strings.TrimSpace(b.LLMModelKey) == "" &&
		providerDefaultModelID(ctx, p) == "" {
		return nil, i18n.NewError(ctx, code.EngineProfileProviderModelRequired)
	}
	return p, nil
}

// requireOwnedEnabledModel 校验固定模型目标：存在、启用且属于该 Provider。
// ModelKey 为空返回 (nil, nil)。
func (s *engineDeviceSvc) requireOwnedEnabledModel(
	ctx context.Context,
	p *llm_provider_entity.LLMProvider,
	modelKey string,
) (*llm_provider_model_entity.LLMProviderModel, error) {
	if strings.TrimSpace(modelKey) == "" {
		return nil, nil
	}
	m, err := llm_provider_repo.LLMProvider().FindModelByKey(ctx, modelKey)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, i18n.NewError(ctx, code.LLMProviderModelNotFound)
	}
	if m.ProviderID != p.ID {
		return nil, i18n.NewError(ctx, code.LLMProviderModelNotOwned)
	}
	if !m.IsEnabled() {
		return nil, i18n.NewError(ctx, code.LLMProviderModelDisabled)
	}
	return m, nil
}

// providerDefaultModelID 按 provider-default 语义返回 Provider 当前可执行的默认模型 ID。
// 与 llm_provider_svc.ResolveTarget 的默认分支同一规则：Provider 未启用、未配置默认模型、
// 或默认模型缺失 / 停用时返回空串。只取 ModelID，不透出 BaseURL / APIKey 等凭证。
func providerDefaultModelID(ctx context.Context, p *llm_provider_entity.LLMProvider) string {
	if m := enabledDefaultModel(p, repoModelLookup(ctx)); m != nil {
		return m.ModelID
	}
	return ""
}

// modelLookup 按 model_key 取模型（查不到 / 查询失败都回 nil —— 展示与默认模型解析
// 两处都把失败当「无可解析模型」）。
type modelLookup func(modelKey string) *llm_provider_model_entity.LLMProviderModel

// repoModelLookup 逐次查库的 modelLookup，供单行路径（Test / Create / Update）使用。
func repoModelLookup(ctx context.Context) modelLookup {
	return func(modelKey string) *llm_provider_model_entity.LLMProviderModel {
		m, err := llm_provider_repo.LLMProvider().FindModelByKey(ctx, modelKey)
		if err != nil {
			return nil
		}
		return m
	}
}

// enabledDefaultModel 按 provider-default 语义解析 Provider 当前可执行的默认模型：
// Provider 未启用、未配置默认模型、或默认模型缺失 / 停用时返回 nil。
func enabledDefaultModel(p *llm_provider_entity.LLMProvider, model modelLookup) *llm_provider_model_entity.LLMProviderModel {
	if p == nil || !p.IsEnabled() || !p.HasDefaultModel() {
		return nil
	}
	m := model(p.DefaultModelKey)
	if m == nil || !m.IsEnabled() {
		return nil
	}
	return m
}

func (s *engineDeviceSvc) validateRouteProviders(ctx context.Context, b *engine_profile_entity.Backend) error {
	routes, err := engine_profile_entity.ParseModelRoutes(b.ModelRoutes)
	if err != nil {
		return i18n.NewError(ctx, code.EngineProfileUnknownAlias)
	}
	if len(routes) == 0 {
		return nil
	}
	kind := b.Kind()
	if kind == nil {
		return i18n.NewError(ctx, code.EngineProfileInvalidType)
	}
	for _, route := range routes {
		if strings.TrimSpace(route.ProviderKey) == "" {
			return i18n.NewError(ctx, code.EngineProfileAliasProviderInvalid)
		}
		p, err := llm_provider_repo.LLMProvider().FindByKey(ctx, route.ProviderKey)
		if err != nil {
			return err
		}
		if p == nil || !p.IsActive() || !kind.ProviderTypeMatch(llm_provider_entity.ProviderType(p.Type)) {
			return i18n.NewError(ctx, code.EngineProfileAliasProviderInvalid)
		}
		if strings.TrimSpace(route.ModelKey) != "" {
			if _, err := s.requireOwnedEnabledModel(ctx, p, route.ModelKey); err != nil {
				return err
			}
		}
	}
	return nil
}

// engineSettingsItemLookup 是 buildItem 解析「模型 ID / 配对设备」的两个查询口。单行路径
// （Create / Update）逐次查；List 预先批量取好，逐行只读 map（要求 19）。
type engineSettingsItemLookup struct {
	model  modelLookup
	device func(fingerprint devicefp.Carrier) *remote_device_svc.DeviceView
}

// toItem 把单个 entity + 关联 provider（可能为 nil）打平成前端 DTO，模型与设备逐次查。
func (s *engineDeviceSvc) toItem(ctx context.Context, b *engine_profile_entity.Backend, p *llm_provider_entity.LLMProvider) *engineSettingsItem {
	return s.buildItem(b, p, engineSettingsItemLookup{
		model: repoModelLookup(ctx),
		device: func(fingerprint devicefp.Carrier) *remote_device_svc.DeviceView {
			dv, err := pairedDeviceView(ctx, fingerprint)
			if err != nil {
				return nil
			}
			return dv
		},
	})
}

// prefetchItemLookup 为一整页 backend 预取展示所需的模型与配对设备：模型按各行的
// effectiveModelKey 一次批量取（ACTIVE-only，与 FindModelByKey 同口径），配对表只列
// 一次并按指纹建索引。两者都是展示口径的尽力而为——与逐行解析一致，查询失败只让
// 模型 ID / 设备名留空，不让整张列表报错。
func prefetchItemLookup(
	ctx context.Context, rows []*engine_profile_entity.Backend, providers map[string]*llm_provider_entity.LLMProvider,
) engineSettingsItemLookup {
	modelKeySet := make(map[string]struct{}, len(rows))
	needDevices := false
	for _, row := range rows {
		if key := effectiveModelKey(row, providers[row.LLMProviderKey]); key != "" {
			modelKeySet[key] = struct{}{}
		}
		if remote_device_svc.ExternalDeviceID(row.DeviceFingerprint) != "" {
			needDevices = true
		}
	}
	models := map[string]*llm_provider_model_entity.LLMProviderModel{}
	if len(modelKeySet) > 0 {
		if got, err := llm_provider_repo.LLMProvider().BatchFindModelsByKey(ctx, slices.Collect(maps.Keys(modelKeySet))); err == nil {
			models = got
		}
	}
	devices := map[devicefp.Carrier]*remote_device_svc.DeviceView{}
	if rds := remote_device_svc.Default(); needDevices && rds != nil {
		if views, err := rds.List(ctx); err == nil {
			for _, view := range views {
				if view == nil {
					continue
				}
				// 同一指纹取第一条:与 pairedDeviceView 的取法一致。
				if _, seen := devices[view.DaemonFingerprint]; !seen {
					devices[view.DaemonFingerprint] = view
				}
			}
		}
	}
	return engineSettingsItemLookup{
		model:  func(modelKey string) *llm_provider_model_entity.LLMProviderModel { return models[modelKey] },
		device: func(fingerprint devicefp.Carrier) *remote_device_svc.DeviceView { return devices[fingerprint] },
	}
}

// buildItem 把 entity + 关联 provider（可能为 nil）打平成前端 DTO；模型 ID 与设备
// 信息（DeviceName / Online）经 lookup 解析。
func (s *engineDeviceSvc) buildItem(b *engine_profile_entity.Backend, p *llm_provider_entity.LLMProvider, lookup engineSettingsItemLookup) *engineSettingsItem {
	item := &engineSettingsItem{
		ID:                    b.ID,
		SyncID:                b.SyncID,
		Type:                  b.Type,
		Name:                  b.Name,
		LLMProviderKey:        b.LLMProviderKey,
		LLMModelKey:           b.LLMModelKey,
		ModelRoutes:           routeTargetsFromEntity(b.ModelRoutes),
		Sandbox:               b.Sandbox,
		Approval:              b.Approval,
		EnvJSON:               b.EnvJSON,
		ReasoningEffort:       b.ReasoningEffort,
		DefaultPermissionMode: b.DefaultPermissionMode,
		DefaultModel:          b.DefaultModel,
		OpenClawGatewayURL:    b.OpenClawGatewayURL,
		OpenClawAgentID:       b.OpenClawAgentID,
		OpenClawDefaultModel:  b.OpenClawDefaultModel,
		OpenClawSessionMode:   b.OpenClawSessionMode,
		HermesURL:             b.HermesURL,
		HermesAuthProvider:    b.HermesAuthProvider,
		HermesUserID:          b.HermesUserID,
		ACPCommand:            b.ACPCommand,
		ACPArgs:               b.ACPArgs,
		Createtime:            b.Createtime,
		Updatetime:            b.Updatetime,
	}
	if account := backendcred.OpenClawTokenAccount(b.SyncID); b.IsOpenClaw() && account != "" {
		if store := s.secretStore(); store != nil {
			_, err := store.Get(account)
			item.HasToken = err == nil
		}
	}
	if p != nil {
		item.LLMProviderName = p.Name
		item.LLMProviderType = p.Type
		item.LLMProviderModel = effectiveModelName(b, p, lookup.model)
		item.LLMProviderActive = p.IsActive()
	}
	// 展示口径的设备标识：本机档（空 DeviceID / R13 认领后的本机指纹）一律空串，
	// 见 remote_device_svc.ExternalDeviceID —— 本机指纹不会出现在配对表里，照远端
	// 解析只会得到「没名字 + 离线」，组织架构页据此渲染成「这台电脑未配对它」。
	if deviceID := remote_device_svc.ExternalDeviceID(b.DeviceFingerprint); deviceID != "" {
		item.DeviceID = deviceID
		if dv := lookup.device(deviceID); dv != nil {
			item.DeviceName = dv.Name
			item.Online = dv.Online
		}
	}
	return item
}

// marshalRouteTargets 把服务层 DTO 的 RouteTarget map 序列化回 entity 的持久化字符串。
func marshalRouteTargets(routes map[string]RouteTarget) (string, error) {
	if len(routes) == 0 {
		return "{}", nil
	}
	entity := make(map[string]engine_profile_entity.ModelRouteTarget, len(routes))
	for k, v := range routes {
		entity[k] = engine_profile_entity.ModelRouteTarget{
			ProviderKey: v.ProviderKey,
			ModelKey:    v.ModelKey,
		}
	}
	return engine_profile_entity.MarshalModelRoutes(entity)
}

// routeTargetsFromEntity 把 entity 的持久化字符串解析回服务层类型化 RouteTarget。
// 解析失败返回空 map（展示侧容忍脏数据）。
func routeTargetsFromEntity(s string) map[string]RouteTarget {
	routes, err := engine_profile_entity.ParseModelRoutes(s)
	if err != nil {
		return map[string]RouteTarget{}
	}
	out := make(map[string]RouteTarget, len(routes))
	for k, v := range routes {
		out[k] = RouteTarget{ProviderKey: v.ProviderKey, ModelKey: v.ModelKey}
	}
	return out
}

// effectiveModelKey 返回展示口径要解析的 model_key：fixed-model 取指定模型，否则取
// Provider 当前默认模型；Provider 未启用或没有可解析的目标时为空串。
func effectiveModelKey(b *engine_profile_entity.Backend, p *llm_provider_entity.LLMProvider) string {
	if b == nil || p == nil || !p.IsEnabled() {
		return ""
	}
	if key := strings.TrimSpace(b.LLMModelKey); key != "" {
		return key
	}
	if p.HasDefaultModel() {
		return p.DefaultModelKey
	}
	return ""
}

// effectiveModelName 返回后端解析出的实际模型展示名（展示口径，没填展示名回落 ModelID）：
// fixed-model 取指定模型且要求属于该 Provider，否则取 Provider 当前默认模型。不透出凭证。
func effectiveModelName(b *engine_profile_entity.Backend, p *llm_provider_entity.LLMProvider, model modelLookup) string {
	if b == nil || p == nil || !p.IsEnabled() {
		return ""
	}
	key := strings.TrimSpace(b.LLMModelKey)
	if key == "" {
		return enabledDefaultModel(p, model).DisplayName()
	}
	m := model(key)
	if m == nil || !m.IsEnabled() || m.ProviderID != p.ID {
		return ""
	}
	return m.DisplayName()
}

// localProviderProblem 用派发的同一条规则判本机能不能用这份配置会用到的每一家供应商,用途是
// 测试(停用的照样能测);能用时返回空串。读不出本机指纹时不判,与供应商自己的测试连接相同。
func localProviderProblem(ctx context.Context, b *engine_profile_entity.Backend) (string, error) {
	keys := dispatch.EngineFrom(b.SyncID, syncwire.EngineProfilePayload{
		Type: b.Type, Name: b.Name, ProviderKey: b.LLMProviderKey, Config: b.Config(),
	}).ProviderKeys
	rds := remote_device_svc.Default()
	if len(keys) == 0 || rds == nil {
		return "", nil
	}
	self, err := rds.DeviceFingerprint()
	if err != nil || self == "" {
		return "", nil //nolint:nilerr // 没有本机指纹就判不了,测试照常进行
	}
	rows, err := llm_provider_repo.LLMProvider().ListByKeysAnyStatus(ctx, keys)
	if err != nil {
		return "", err
	}
	r := dispatch.CheckProviders(keys, llm_provider_entity.AllForDispatch(rows), string(self), syncwire.LeasePurposeTest)
	switch r.Code {
	case dispatch.ReasonNone:
		return "", nil
	case dispatch.ReasonProviderNotFound:
		return i18n.T(ctx, code.DispatchReasonProviderNotFound, r.Provider), nil
	case dispatch.ReasonProviderDisabled:
		return i18n.T(ctx, code.DispatchReasonProviderDisabled, r.Provider), nil
	default:
		return i18n.T(ctx, code.LLMProviderUnreachableHere, r.Provider), nil
	}
}

func (s *engineDeviceSvc) secretStore() keychain.Keychain {
	if s.secrets != nil {
		return s.secrets
	}
	return keychain.Default()
}

// pairedDeviceView resolves a canonical fingerprint to this installation's
// paired-device view. It is intentionally best-effort for presentation; an
// unpaired named target remains a valid persisted/synced target.
func pairedDeviceView(ctx context.Context, fingerprint devicefp.Carrier) (*remote_device_svc.DeviceView, error) {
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

// localPairedDeviceID translates a persisted fingerprint only at a local
// dispatch boundary, where the daemon client still requires the paired-row ID.
func localPairedDeviceID(ctx context.Context, fingerprint devicefp.Carrier) (int64, bool, error) {
	if fingerprint == "" {
		return 0, false, nil
	}
	if !strings.HasPrefix(string(fingerprint), "sha256:") {
		return 0, false, errors.New("invalid device fingerprint")
	}
	view, err := pairedDeviceView(ctx, fingerprint)
	if err != nil {
		return 0, false, err
	}
	if view == nil {
		return 0, false, ErrRemoteDeviceNotFound
	}
	return view.ID, view.ID > 0, nil
}
