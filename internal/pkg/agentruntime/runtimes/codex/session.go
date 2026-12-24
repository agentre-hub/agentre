package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/codex"
)

// cxStream 是 codex.Stream 的窄接口。
type cxStream interface {
	Next() bool
	Event() codex.Event
	SessionID() string
}

// cxSteerStream codex.Stream 实现的 turn/steer。
type cxSteerStream interface {
	Steer(ctx context.Context, clientMessageID string, input []codex.UserInput) error
}

// cxInterruptable codex.Stream 实现的 turn/interrupt。Abort 发 RPC 让 app
// server 终止当前 turn —— 不杀子进程。RequestInterrupt 不等应答。
type cxInterruptable interface {
	Interrupt(ctx context.Context) error
	RequestInterrupt() error
}

type cxUserInputStream interface {
	SubmitUserInput(ctx context.Context, requestID string, answers map[string][]string) error
}

type cxApprovalStream interface {
	SubmitApproval(ctx context.Context, requestID string, allow, alwaysAllowSession bool) error
}

type cxClientAdapter struct {
	client *codex.Client
	sid    string

	streamMu sync.Mutex
	stream   *codex.Stream
	sess     *codex.Session

	// work 是 sess 的后台工作清单口,与 sess 同进同退;pid 是那个 app-server 进程的身份。
	work backgroundWorker
	pid  agentruntime.ProcessID
}

func (a *cxClientAdapter) ID() string { return a.sid }
func (a *cxClientAdapter) Model() string {
	a.streamMu.Lock()
	sess := a.sess
	a.streamMu.Unlock()
	if sess == nil {
		return ""
	}
	return sess.Model()
}

// Exited 交出 app-server 进程的退出信号;进程还没起来(会话懒开)时为 nil。
func (a *cxClientAdapter) Exited() <-chan struct{} {
	a.streamMu.Lock()
	sess := a.sess
	a.streamMu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.Exited()
}

// ChildCallSignal / TakeChildCalls 是子线程用量的会话级出口(见 codex.Session);会话还没
// 打开时没有信号也没有数据。
func (a *cxClientAdapter) ChildCallSignal() <-chan struct{} {
	a.streamMu.Lock()
	sess := a.sess
	a.streamMu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.ChildCallSignal()
}

func (a *cxClientAdapter) TakeChildCalls() []codex.ModelCall {
	a.streamMu.Lock()
	sess := a.sess
	a.streamMu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.TakeChildCalls()
}

// AgentSignal / TakeAgentEvents / InterruptAgent 是子代理的会话级口子(见 codex.Session);会话
// 还没打开时没有信号、没有数据,也没有可停的子代理。
func (a *cxClientAdapter) AgentSignal() <-chan struct{} {
	if sess := a.session(); sess != nil {
		return sess.AgentSignal()
	}
	return nil
}

func (a *cxClientAdapter) TakeAgentEvents() []codex.Event {
	if sess := a.session(); sess != nil {
		return sess.TakeAgentEvents()
	}
	return nil
}

func (a *cxClientAdapter) InterruptAgent(ctx context.Context, threadID string) error {
	if sess := a.session(); sess != nil {
		return sess.InterruptAgent(ctx, threadID)
	}
	return codex.ErrNoActiveTurn
}

func (a *cxClientAdapter) session() *codex.Session {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	return a.sess
}

func (a *cxClientAdapter) SessionEvents() <-chan codex.Event {
	a.streamMu.Lock()
	sess := a.sess
	a.streamMu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.SessionEvents()
}

func (a *cxClientAdapter) LastTurnID() string {
	a.streamMu.Lock()
	sess := a.sess
	a.streamMu.Unlock()
	if sess == nil {
		return ""
	}
	return sess.LastTurnID()
}

func (a *cxClientAdapter) SetThreadName(ctx context.Context, name string) error {
	a.streamMu.Lock()
	sess := a.sess
	a.streamMu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.SetThreadName(ctx, name)
}

func (a *cxClientAdapter) RequestThreadPrediction(ctx context.Context, sourceTurnID string) error {
	a.streamMu.Lock()
	sess := a.sess
	a.streamMu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.RequestThreadPrediction(ctx, sourceTurnID)
}

func (a *cxClientAdapter) Close(ctx context.Context) error {
	a.streamMu.Lock()
	sess := a.sess
	a.stream = nil
	a.sess, a.work = nil, nil
	a.streamMu.Unlock()
	if sess != nil {
		return sess.Close(ctx)
	}
	return a.client.Close(ctx)
}

func (a *cxClientAdapter) ensureSession(ctx context.Context) (*codex.Session, error) {
	a.streamMu.Lock()
	if a.sess != nil {
		sess := a.sess
		a.streamMu.Unlock()
		return sess, nil
	}
	a.streamMu.Unlock()

	var opts []codex.RunOption
	if a.sid != "" {
		opts = append(opts, codex.Resume(a.sid))
	}
	sess, err := a.client.OpenSession(ctx, opts...)
	if err != nil {
		return nil, err
	}
	a.streamMu.Lock()
	if a.sess != nil {
		_ = sess.Close(context.Background())
		sess = a.sess
	} else {
		a.sess, a.work, a.pid = sess, sess, agentruntime.NewProcessID()
	}
	a.streamMu.Unlock()
	return sess, nil
}

func (a *cxClientAdapter) Stream(ctx context.Context, prompt string, collaborationMode string, model string) (cxStream, error) {
	return a.StreamInput(ctx, []codex.UserInput{codex.TextInput(prompt)}, collaborationMode, model)
}

func (a *cxClientAdapter) StreamInput(ctx context.Context, input []codex.UserInput, collaborationMode string, model string) (cxStream, error) {
	var opts []codex.RunOption
	a.streamMu.Lock()
	hasSession := a.sess != nil
	a.streamMu.Unlock()
	if a.sid != "" && !hasSession {
		opts = append(opts, codex.Resume(a.sid))
	}
	if strings.TrimSpace(collaborationMode) != "" {
		opts = append(opts, codex.RunCollaborationMode(codex.CollaborationMode(strings.TrimSpace(collaborationMode))))
	}
	if strings.TrimSpace(model) != "" {
		opts = append(opts, codex.RunModel(model))
	}
	sess, err := a.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	s, err := sess.StreamInput(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	a.streamMu.Lock()
	a.stream = s
	a.sid = sess.ID()
	a.streamMu.Unlock()
	return s, nil
}

func (a *cxClientAdapter) Compact(ctx context.Context) (cxStream, error) {
	if strings.TrimSpace(a.sid) == "" {
		return nil, fmt.Errorf("agentruntime/runtimes/codex: missing provider session id for compact")
	}
	sess, err := a.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	s, err := sess.Compact(ctx)
	if err != nil {
		return nil, err
	}
	a.streamMu.Lock()
	a.stream = s
	a.streamMu.Unlock()
	return s, nil
}

func (a *cxClientAdapter) GetGoal(ctx context.Context) (*codex.Goal, error) {
	if strings.TrimSpace(a.sid) == "" {
		return nil, fmt.Errorf("agentruntime/runtimes/codex: missing provider session id for goal")
	}
	sess, err := a.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	return sess.GetGoal(ctx)
}

func (a *cxClientAdapter) SetGoal(ctx context.Context, update codex.GoalUpdate) (*codex.Goal, error) {
	sess, err := a.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	goal, err := sess.SetGoal(ctx, update)
	if err != nil {
		return nil, err
	}
	a.streamMu.Lock()
	a.sid = sess.ID()
	a.streamMu.Unlock()
	return goal, nil
}

func (a *cxClientAdapter) ClearGoal(ctx context.Context) (bool, error) {
	if strings.TrimSpace(a.sid) == "" {
		return false, fmt.Errorf("agentruntime/runtimes/codex: missing provider session id for goal")
	}
	sess, err := a.ensureSession(ctx)
	if err != nil {
		return false, err
	}
	return sess.ClearGoal(ctx)
}

// RewindTo 先分页读取最近的 turn,再用 thread/revert 把 sid 推回
// numTurns 之前的状态。anchor 是十进制 numTurns(chat_svc 按 user msg count 算)。
func (a *cxClientAdapter) RewindTo(ctx context.Context, anchor string) (string, error) {
	if strings.TrimSpace(a.sid) == "" {
		return "", fmt.Errorf("agentruntime/runtimes/codex: missing provider session id for rollback")
	}
	numTurns, err := strconv.Atoi(strings.TrimSpace(anchor))
	if err != nil || numTurns <= 0 {
		return "", fmt.Errorf("agentruntime/runtimes/codex: invalid rollback anchor %q", anchor)
	}
	sess, err := a.ensureSession(ctx)
	if err != nil {
		return "", err
	}
	sid, err := sess.RewindTo(ctx, strconv.Itoa(numTurns))
	if err != nil {
		return "", err
	}
	a.sid = sid
	return a.sid, nil
}

// ForkThread 从当前 thread 派生出一条新 thread(thread/fork),原 thread 一行不动。
// turnsAfter 是分叉点之后的轮数(空 = 整段)。派生后会话指向新 thread,本轮的
// turn/start 落在新线程上。
func (a *cxClientAdapter) ForkThread(ctx context.Context, turnsAfter string) (string, error) {
	if strings.TrimSpace(a.sid) == "" {
		return "", fmt.Errorf("agentruntime/runtimes/codex: missing provider session id for fork")
	}
	sess, err := a.ensureSession(ctx)
	if err != nil {
		return "", err
	}
	sid, err := sess.ForkThread(ctx, turnsAfter)
	if err != nil {
		return "", err
	}
	a.streamMu.Lock()
	a.sid = sid
	a.streamMu.Unlock()
	return sid, nil
}

func (a *cxClientAdapter) ActiveStream() cxSteerStream {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	if a.stream == nil {
		return nil
	}
	return a.stream
}

func (a *cxClientAdapter) ActiveInterruptor() cxInterruptable {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	if a.stream == nil {
		return nil
	}
	return a.stream
}

func userInputsFromBlocks(bs []cagoblocks.ContentBlock) ([]codex.UserInput, func(), error) {
	if len(bs) == 0 {
		return nil, nil, nil
	}
	var (
		inputs []codex.UserInput
		tmpDir string
	)
	for i, b := range bs {
		switch v := b.(type) {
		case cagoblocks.TextBlock:
			inputs = append(inputs, codex.TextInput(v.Text))
		case *cagoblocks.TextBlock:
			if v != nil {
				inputs = append(inputs, codex.TextInput(v.Text))
			}
		case cagoblocks.ImageBlock:
			path, err := materializeImage(&tmpDir, i, v)
			if err != nil {
				if tmpDir != "" {
					_ = os.RemoveAll(tmpDir)
				}
				return nil, nil, err
			}
			inputs = append(inputs, codex.LocalImageInput(path, codex.ImageDetailHigh))
		case *cagoblocks.ImageBlock:
			if v == nil {
				continue
			}
			path, err := materializeImage(&tmpDir, i, *v)
			if err != nil {
				if tmpDir != "" {
					_ = os.RemoveAll(tmpDir)
				}
				return nil, nil, err
			}
			inputs = append(inputs, codex.LocalImageInput(path, codex.ImageDetailHigh))
		}
	}
	var cleanup func()
	if tmpDir != "" {
		cleanup = func() { _ = os.RemoveAll(tmpDir) }
	}
	return inputs, cleanup, nil
}

func materializeImage(tmpDir *string, idx int, img cagoblocks.ImageBlock) (string, error) {
	if strings.TrimSpace(img.Source.URL) != "" {
		return "", fmt.Errorf("agentruntime/runtimes/codex: image URL blocks are not supported yet")
	}
	if len(img.Source.Inline) == 0 {
		return "", fmt.Errorf("agentruntime/runtimes/codex: empty image block")
	}
	if *tmpDir == "" {
		dir, err := os.MkdirTemp("", "agentre-codex-images-*")
		if err != nil {
			return "", err
		}
		*tmpDir = dir
	}
	path := filepath.Join(*tmpDir, fmt.Sprintf("image-%d%s", idx, imageExt(img.MediaType)))
	if err := os.WriteFile(path, img.Source.Inline, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func imageExt(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

type cxSessionHandle interface {
	Close(context.Context) error
	ID() string
	Model() string
	// Stream/StreamInput/Compact 的 model 参数是这一轮 turn/start 携带的模型(空串不下发)。
	// codex 只能在 turn/start 换模型，所以会话选择就是从这条路到 CLI 的。
	Stream(ctx context.Context, prompt string, collaborationMode string, model string) (cxStream, error)
	StreamInput(ctx context.Context, input []codex.UserInput, collaborationMode string, model string) (cxStream, error)
	Compact(ctx context.Context) (cxStream, error)
	GetGoal(ctx context.Context) (*codex.Goal, error)
	SetGoal(ctx context.Context, update codex.GoalUpdate) (*codex.Goal, error)
	ClearGoal(ctx context.Context) (bool, error)
	RewindTo(ctx context.Context, anchor string) (string, error)
	// ForkThread 从当前线程派生一条新线程(thread/fork),返回新线程 id,原线程不变。
	// turnsAfter 是分叉点之后的轮数(空 = 整段)。
	ForkThread(ctx context.Context, turnsAfter string) (string, error)
	ActiveStream() cxSteerStream
	ActiveInterruptor() cxInterruptable
}

type codexLaunchSpec struct {
	binary            string
	cwd               string
	env               map[string]string
	model             string
	systemPrompt      string
	sandbox           codex.SandboxMode
	approval          codex.ApprovalPolicy
	config            []string
	sessionID         int64  // chat_sessions.ID —— 仅给 raw-frame debug 日志定位用
	providerSessionID string // codex thread/provider session —— 同上
}

// gatewayDeps 装配 codex 网关门控(spec 2026-08-10 决策 6):是否给子进程带
// gateway token/URL 看本轮有没有 effective provider(req.EffectiveProviderKey()，
// 会话 provider_key 覆盖 agent 绑定后的那家)，不再单看 backend 是否绑定——CLI 登录态
// 后端(req.Backend.LLMProviderKey=="")上会话选了 agentre 供应商时(req.Provider 非空)
// 也要装配，否则 chat_svc 签的 token 永远传不到 BuildCodexConfig，登录态无法被接管。
// 会话级 agrctl 凭证（Ctl）与网关门控无关，两种情况都带。
func gatewayDeps(req agentruntime.RunRequest) agentruntime.CLIDeps {
	deps := agentruntime.CLIDeps{Ctl: req.CtlCredentials(), Session: req.ConversationID, UIEnabled: req.UIEnabled}
	if req.Backend == nil || req.EffectiveProviderKey() == "" {
		return deps
	}
	deps.Token, deps.GatewayURL = req.GatewayToken, req.GatewayURL
	return deps
}

// codexEffectiveModel 统一模型解析规则(codex 版):#26 会话级模型覆盖已移除。
// 解析出的 ModelID 优先;没给出 ModelID 时,只有 CLI 登录态(没有 effective
// provider)才回退 backend.DefaultModel —— codex 的默认模型就是 thread/start|resume
// 携带的 model (spec 2026-10-26 决策 7:绑了供应商该值被忽略)。两者皆无则不下发,
// 帧与今天逐字相同。它是 buildLaunchSpec 与 acquireSession 判「模型变化 → evict」的
// 同一取值源。
func codexEffectiveModel(req agentruntime.RunRequest) string {
	if req.Effective != nil {
		if model := strings.TrimSpace(req.Effective.ModelID); model != "" {
			return model
		}
	}
	if req.EffectiveProviderKey() != "" {
		return ""
	}
	if req.Backend == nil {
		return ""
	}
	return strings.TrimSpace(req.Backend.DefaultModel)
}

func codexEffectiveModelKey(req agentruntime.RunRequest) string {
	if req.Effective == nil {
		return ""
	}
	return strings.TrimSpace(req.Effective.ModelKey)
}

func buildLaunchSpec(req agentruntime.RunRequest, env map[string]string, cwd string) codexLaunchSpec {
	binary := strings.TrimSpace(req.Backend.CLIPath)
	if binary == "" {
		binary = defaultBinary
	}
	spec := codexLaunchSpec{
		binary:            binary,
		cwd:               cwd,
		env:               env,
		systemPrompt:      req.SystemPrompt,
		config:            agentruntime.BuildCodexConfig(gatewayDeps(req)),
		sessionID:         req.SessionID,
		providerSessionID: req.ProviderSessionID,
	}
	spec.config = append(spec.config, buildMCPServerConfig(req.MCPServers)...)
	spec.config = append(spec.config, codex.PluginEnabledConfig(req.EnabledPlugins)...)
	if eff := agentruntime.CodexReasoningEffortConfigValue(req.Backend.ReasoningEffort); eff != "" {
		spec.config = append(spec.config, `model_reasoning_effort="`+eff+`"`)
	}
	spec.model = codexEffectiveModel(req)
	if sb := strings.TrimSpace(req.Backend.Sandbox); sb != "" {
		spec.sandbox = codex.SandboxMode(sb)
	}
	if ap := strings.TrimSpace(req.Backend.Approval); ap != "" {
		spec.approval = codex.ApprovalPolicy(ap)
	}
	if opensSandboxNetwork(req) {
		spec.config = append(spec.config, workspaceWriteNetworkConfig)
	}
	return spec
}

// opensSandboxNetwork 是决策 21 的唯一判据：沙箱内的 agrctl 要连回本机网关。app-server 的
// thread 参数只带沙箱模式字符串、没有 networkAccess 字段，所以只能在 app-server 进程启动时
// 用 -c 覆盖；它因此也是启动身份的一部分（launchIdentity）。空沙箱 = 交给 Codex 自己的配置
// （默认 workspace-write；那份配置是 read-only 时这项覆盖不起作用）；read-only 不放开，
// danger-full-access 本就不受限。
func opensSandboxNetwork(req agentruntime.RunRequest) bool {
	if !req.CtlCredentials().Injectable() {
		return false
	}
	sb := codex.SandboxMode(strings.TrimSpace(req.Backend.Sandbox))
	return sb == "" || sb == codex.SandboxWorkspaceWrite
}

// workspaceWriteNetworkConfig 打开 workspace-write 沙箱的网络访问。
const workspaceWriteNetworkConfig = "sandbox_workspace_write.network_access=true"

// mcpToolTimeoutSec 是注入的 MCP server 单次工具调用的上限(秒),取一个实际不会触到的值。
const mcpToolTimeoutSec = "999999"

func buildMCPServerConfig(specs []agentruntime.MCPServerSpec) []string {
	if len(specs) == 0 {
		return nil
	}
	out := make([]string, 0, len(specs)*4)
	for _, s := range specs {
		name := strings.TrimSpace(s.Name)
		url := strings.TrimSpace(s.URL)
		if name == "" || url == "" {
			continue
		}
		prefix := "mcp_servers." + tomlKey(name)
		out = append(out, prefix+".url="+strconv.Quote(url))
		// Agentre 的写工具会挂起等用户审批,审批不设时限;Codex 默认按单次调用 60s 截断,
		// 这里放宽到约 11.6 天(与 claudecode 的 MCP_TOOL_TIMEOUT 同量级)。
		out = append(out, prefix+".tool_timeout_sec="+mcpToolTimeoutSec)
		if len(s.Headers) > 0 {
			keys := make([]string, 0, len(s.Headers))
			for k := range s.Headers {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				out = append(out, prefix+".http_headers."+tomlKey(k)+"="+strconv.Quote(s.Headers[k]))
			}
		}
		if len(s.Tools) > 0 {
			out = append(out, prefix+".enabled_tools="+tomlStringArray(s.Tools))
			out = append(out, prefix+".default_tools_approval_mode="+strconv.Quote("approve"))
		}
	}
	return out
}

func tomlKey(s string) string {
	return s
}

func tomlStringArray(items []string) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Quote(item))
	}
	b.WriteByte(']')
	return b.String()
}

func (s codexLaunchSpec) options() []codex.Option {
	opts := []codex.Option{
		codex.WithBinary(s.binary),
		codex.WithCwd(s.cwd),
		codex.WithEnv(s.env),
		codex.WithSystemPrompt(s.systemPrompt),
		codex.WithRawSink(cxRawFrameSink(s.sessionID, s.providerSessionID)),
	}
	if s.model != "" {
		opts = append(opts, codex.WithModel(s.model))
	}
	for _, c := range s.config {
		opts = append(opts, codex.WithConfig(c))
	}
	if s.sandbox != "" {
		opts = append(opts, codex.WithSandbox(s.sandbox))
	}
	if s.approval != "" {
		opts = append(opts, codex.WithApproval(s.approval))
	}
	return opts
}

// cxRawFrameSink 返回一个把 codex app-server 每行原始 stdout 帧打到 debug 日志的回调。
// 语义同 claudecode 的 ccRawFrameSink:由「Debug Logging」开关热控(关时 zap 直接丢弃,
// 近零开销),用 logger.Default() 取当前全局 logger 故热重载即时生效。
func cxRawFrameSink(sessionID int64, providerSessionID string) func([]byte) {
	return func(line []byte) {
		logger.Default().Debug("codex runtime: raw frame",
			zap.Int64("sessionID", sessionID),
			zap.String("providerSessionID", providerSessionID),
			zap.ByteString("frame", line))
	}
}

// cxSessionFactory 生产路径;测试 SetSessionFactoryForTest 替换。
var cxSessionFactory = func(req agentruntime.RunRequest, env map[string]string, cwd string) (cxSessionHandle, error) {
	client := codex.New(buildLaunchSpec(req, env, cwd).options()...)
	return &cxClientAdapter{client: client, sid: req.ProviderSessionID}, nil
}

// SetSessionFactoryForTest 仅测试用;restore 闭包恢复默认。
func SetSessionFactoryForTest(fn func(agentruntime.RunRequest, map[string]string, string) (cxSessionHandle, error)) func() {
	old := cxSessionFactory
	cxSessionFactory = fn
	return func() { cxSessionFactory = old }
}
