package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/agents/provider"
)

type Client struct {
	binary       string
	cwd          string
	env          map[string]string
	model        string
	systemPrompt string
	sandbox      SandboxMode
	approval     ApprovalPolicy
	config       []string
	extraArgs    []string
	killGrace    time.Duration
	// interruptGrace 是点「停止」发出 turn/interrupt 之后等 Codex 收尾这一轮的时限(沿用
	// 原来的 10 秒);等不到才结束进程,结束进程用 killGrace。
	interruptGrace time.Duration
	runner         appServerRunner

	// rawSink 若非 nil,app-server 每读到一行原始 stdout(未解析的 JSON-RPC 帧)就同步
	// 回调一次。debug 级原始帧转储用;经 startApp → newAppClient 注入 appClient.readLoop。
	rawSink func([]byte)
}

// Session is a persistent codex app-server process that can host multiple
// turns for one Agentre chat session. Turns are still serialized and exposed as
// Stream values; closing the Session terminates the underlying app-server.
type Session struct {
	client *Client
	app    *appClient

	mu          sync.Mutex
	turnMu      sync.Mutex
	sid         string
	lastTurnID  string
	model       string
	threadReady bool
	closed      bool
	active      *Stream
	history     *turnHistory
}

func New(opts ...Option) *Client {
	c := &Client{
		binary:         "codex",
		approval:       ApprovalNever,
		killGrace:      5 * time.Second,
		interruptGrace: 10 * time.Second,
		runner:         execAppServerRunner{},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

func (c *Client) Stream(ctx context.Context, prompt string, opts ...RunOption) (*Stream, error) {
	return c.StreamInput(ctx, userInput(prompt), opts...)
}

func (c *Client) StreamInput(ctx context.Context, input []UserInput, opts ...RunOption) (*Stream, error) {
	spec := c.defaultRunSpec()
	for _, o := range opts {
		o(&spec)
	}
	app, err := c.startApp(ctx)
	if err != nil {
		return nil, err
	}
	cleanup := func() {
		_ = app.terminate(context.Background(), c.killGrace)
	}
	if err := initializeApp(ctx, app); err != nil {
		cleanup()
		return nil, err
	}
	thread, err := c.startOrResumeThread(ctx, app, spec)
	if err != nil {
		cleanup()
		return nil, err
	}
	turnParams, err := turnStartParamsInput(thread, input, spec.collaborationMode, c.model, spec.turnModel)
	if err != nil {
		cleanup()
		return nil, err
	}
	app.usage.attend(thread.ThreadID, spec.turnModel)
	raw, err := app.Call(ctx, appMethodTurnStart, turnParams)
	if err != nil {
		cleanup()
		return nil, err
	}
	var turn appTurnStartResponse
	if err := json.Unmarshal(raw, &turn); err != nil {
		cleanup()
		return nil, err
	}
	if turn.Turn.ID == "" {
		cleanup()
		return nil, errors.New("codex: turn/start response missing id")
	}
	stream := c.newStream(app, thread.ThreadID, turn.Turn.ID, "")
	// The stream is intentionally scoped to the caller's context so cancellation interrupts the active turn.
	go stream.drain(ctx) //nolint:gosec // G118: request context defines this goroutine's lifecycle.
	return stream, nil
}

func (c *Client) OpenSession(ctx context.Context, opts ...RunOption) (*Session, error) {
	spec := c.defaultRunSpec()
	for _, o := range opts {
		o(&spec)
	}
	app, err := c.startApp(ctx)
	if err != nil {
		return nil, err
	}
	cleanup := func() {
		_ = app.terminate(context.Background(), c.killGrace)
	}
	if err := initializeApp(ctx, app); err != nil {
		cleanup()
		return nil, err
	}
	return &Session{client: c, app: app, sid: spec.resumeID, history: newTurnHistory()}, nil
}

func (s *Session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sid
}

func (s *Session) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *Session) LastTurnID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastTurnID
}

// SessionEvents 返回会话级异步通知流（thread/prediction/updated 与 thread/name/updated）。
// app-server 进程退出时关闭。
func (s *Session) SessionEvents() <-chan Event {
	if s == nil || s.app == nil {
		return nil
	}
	return s.app.SessionEvents()
}

// SetThreadName 调用 app-server 的 thread/name/set 同步会话标题。
func (s *Session) SetThreadName(ctx context.Context, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return errors.New("codex: thread name must not be empty")
	}
	threadID := strings.TrimSpace(s.ID())
	if threadID == "" {
		return errors.New("codex: thread id is required for thread/name/set")
	}
	thread, err := s.ensureThread(ctx, runSpec{
		resumeID: threadID,
		cwd:      s.client.cwd,
		sandbox:  s.client.sandbox,
		approval: s.client.approval,
	})
	if err != nil {
		return err
	}
	_, err = s.app.Call(ctx, appMethodThreadNameSet, map[string]any{
		"threadId": thread.ThreadID,
		"name":     trimmed,
	})
	return err
}

// RequestThreadPrediction 调用实验性协议 thread/prediction/request 请求预测下一条用户输入。
// 预测结果由 app-server 异步通过 thread/prediction/updated 推送到 SessionEvents()。
func (s *Session) RequestThreadPrediction(ctx context.Context, sourceTurnID string) error {
	threadID := strings.TrimSpace(s.ID())
	sourceTurnID = strings.TrimSpace(sourceTurnID)
	if threadID == "" {
		return errors.New("codex: thread id is required for thread/prediction/request")
	}
	if sourceTurnID == "" {
		return errors.New("codex: sourceTurnId is required for thread/prediction/request")
	}
	_, err := s.app.Call(ctx, appMethodThreadPredictionRequest, map[string]any{
		"threadId":     threadID,
		"sourceTurnId": sourceTurnID,
	})
	return err
}

func (s *Session) Stream(ctx context.Context, prompt string, opts ...RunOption) (*Stream, error) {
	return s.StreamInput(ctx, userInput(prompt), opts...)
}

func (s *Session) StreamInput(ctx context.Context, input []UserInput, opts ...RunOption) (*Stream, error) {
	s.turnMu.Lock()
	spec := s.client.defaultRunSpec()
	for _, o := range opts {
		o(&spec)
	}
	if strings.TrimSpace(spec.resumeID) != "" {
		s.mu.Lock()
		s.sid = strings.TrimSpace(spec.resumeID)
		s.model = ""
		s.threadReady = false
		s.mu.Unlock()
	}
	thread, err := s.ensureThread(ctx, spec)
	if err != nil {
		s.turnMu.Unlock()
		return nil, err
	}
	turnParams, err := turnStartParamsInput(thread, input, spec.collaborationMode, s.client.model, spec.turnModel)
	if err != nil {
		s.turnMu.Unlock()
		return nil, err
	}
	s.app.usage.attend(thread.ThreadID, spec.turnModel)
	raw, err := s.app.Call(ctx, appMethodTurnStart, turnParams)
	if err != nil {
		s.app.usage.unattend()
		s.turnMu.Unlock()
		return nil, err
	}
	var turn appTurnStartResponse
	if err := json.Unmarshal(raw, &turn); err != nil {
		s.app.usage.unattend()
		s.turnMu.Unlock()
		return nil, err
	}
	if turn.Turn.ID == "" {
		s.app.usage.unattend()
		s.turnMu.Unlock()
		return nil, errors.New("codex: turn/start response missing id")
	}
	// turn/start 的 model 覆盖本轮及其后各轮（codex 语义），被接受之后线程跑的就是它。
	// app-server 不在 turn/start 应答里回报 model，这里按「请求值已生效」记账；
	// 之后任何一次 thread/start|resume 都以 CLI 回报的 model 为准覆盖。
	s.mu.Lock()
	s.lastTurnID = turn.Turn.ID
	if spec.turnModel != "" {
		s.model = spec.turnModel
	}
	s.mu.Unlock()
	stream := s.client.newStream(s.app, thread.ThreadID, turn.Turn.ID, "")
	stream.closeAppOnDrain = false
	stream.history = s.history
	s.setActive(stream)
	go func() {
		defer s.turnMu.Unlock()
		stream.drain(ctx)
		s.app.usage.unattend()
		s.clearActive(stream)
		if sid := stream.SessionID(); sid != "" {
			s.mu.Lock()
			s.sid = sid
			s.threadReady = true
			s.mu.Unlock()
		}
	}()
	return stream, nil
}

func (s *Session) Compact(ctx context.Context) (*Stream, error) {
	s.turnMu.Lock()
	threadID := strings.TrimSpace(s.ID())
	if threadID == "" {
		s.turnMu.Unlock()
		return nil, errors.New("codex: compact thread id is required")
	}
	thread, err := s.ensureThread(ctx, runSpec{
		resumeID: threadID,
		cwd:      s.client.cwd,
		sandbox:  s.client.sandbox,
		approval: s.client.approval,
	})
	if err != nil {
		s.turnMu.Unlock()
		return nil, err
	}
	s.app.usage.attend(thread.ThreadID, "")
	if _, err := s.app.Call(ctx, appMethodThreadCompact, map[string]any{
		"threadId": thread.ThreadID,
	}); err != nil {
		s.app.usage.unattend()
		s.turnMu.Unlock()
		return nil, err
	}
	stream := s.client.newStream(s.app, thread.ThreadID, "", "manual")
	stream.closeAppOnDrain = false
	stream.history = s.history
	s.setActive(stream)
	go func() {
		defer s.turnMu.Unlock()
		stream.drain(ctx)
		s.app.usage.unattend()
		s.clearActive(stream)
	}()
	return stream, nil
}

func (s *Session) RewindTo(ctx context.Context, anchor string) (string, error) {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	if strings.TrimSpace(s.ID()) == "" {
		return "", errors.New("codex: missing thread id for rollback")
	}
	numTurns, err := strconv.Atoi(strings.TrimSpace(anchor))
	if err != nil || numTurns <= 0 {
		return "", errors.New("codex: thread/rollback numTurns must be >= 1")
	}
	thread, err := s.ensureThread(ctx, runSpec{
		resumeID: s.ID(),
		cwd:      s.client.cwd,
		sandbox:  s.client.sandbox,
		approval: s.client.approval,
	})
	if err != nil {
		return "", err
	}
	res, err := revertLastTurns(ctx, s.app, thread.ThreadID, numTurns)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.sid = res.Thread.ID
	s.threadReady = true
	s.mu.Unlock()
	return res.Thread.ID, nil
}

// ErrThreadNotFound 表示**派生源**的 thread 在 CLI 侧已经不在了:线程被清理、或它的
// rollout 文件被删。只有 ForkThread 会用它标记源线程的报错 —— 普通轮次里的同类报文
// 语义不同(那一轮自己的线程),不在这里归类。
var ErrThreadNotFound = errors.New("codex: source thread no longer exists")

// forkSourceGoneMarkers 是 app-server 报「源线程不在」的实测报文(codex-cli 0.172.0,
// 都是 JSON-RPC -32600):thread/fork 找不到 rollout、分叉前读轮次时线程没被装载、
// 线程曾经存在但 rollout 文件随后被删。
var forkSourceGoneMarkers = []string{
	"no rollout found for thread id",
	"thread not loaded:",
	"missing source rollout",
}

// classifyForkSourceGone 把「源线程已不在」的 rpc 报错包成 ErrThreadNotFound,原错误
// 留在链上(errors.Is 仍命中 *rpcError);其余错误原样返回。
func classifyForkSourceGone(err error) error {
	var rpc *rpcError
	if !errors.As(err, &rpc) {
		return err
	}
	message := strings.ToLower(rpc.Message)
	for _, marker := range forkSourceGoneMarkers {
		if strings.Contains(message, marker) {
			return fmt.Errorf("%w: %w", ErrThreadNotFound, err)
		}
	}
	return err
}

// ForkThread 从当前 thread **派生**出一条新线程(thread/fork),原 thread 一行不动。
//
// turnsAfter 是分叉点**之后**的轮数(十进制,chat_svc 按 user msg count 算):空 / "0"
// = 整条 thread 都带过去(省略 lastTurnId);N > 0 = 只带到倒数第 N 轮为止(含),
// 其后那 N 轮留在原线程。派生成功后会话切到新线程,下一轮 turn/start 落在新线程上。
//
// 绝不调用 thread/revert:那是原地截断,会改写原对话(见 spec 2026-12-04 决策 9)。
//
// 也绝不调用 thread/resume 源线程:resume 会把本进程变成该线程的 active writer,
// 于是源对话自己的 app-server 再续聊就报 "thread <id> already has an active writer"。
// thread/fork 自己按 threadId 从磁盘装载线程,不需要先 resume(实机 codex-cli 0.172.0 验证)。
func (s *Session) ForkThread(ctx context.Context, turnsAfter string) (string, error) {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	sourceID := strings.TrimSpace(s.ID())
	if sourceID == "" {
		return "", errors.New("codex: missing thread id for fork")
	}
	turns, err := forkTurnsAfter(turnsAfter)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return "", errors.New("codex: session closed")
	}
	params := threadParams(s.client, runSpec{
		cwd:      s.client.cwd,
		sandbox:  s.client.sandbox,
		approval: s.client.approval,
	})
	params["threadId"] = sourceID
	if turns > 0 {
		// fork 到倒数第 turns+1 轮为止,其后的 turns 轮不带过去。
		lastTurnID, err := nthNewestTurnID(ctx, s.app, sourceID, turns+1)
		if err != nil {
			return "", classifyForkSourceGone(err)
		}
		params["lastTurnId"] = lastTurnID
	}
	raw, err := s.app.Call(ctx, appMethodThreadFork, params)
	if err != nil {
		return "", classifyForkSourceGone(err)
	}
	var res appThreadResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	forkedID := strings.TrimSpace(res.Thread.ID)
	if forkedID == "" {
		return "", errors.New("codex: thread/fork response missing id")
	}
	s.mu.Lock()
	s.sid = forkedID
	// 与 thread/resume 后一致:后续 turn 按分叉响应回报的 model 跑。
	s.model = strings.TrimSpace(res.Model)
	s.threadReady = true
	s.mu.Unlock()
	return forkedID, nil
}

func (s *Session) ActiveStream() *Stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

// Exited 在这条会话的 app-server 进程退出(无论谁让它退的)时关闭。会话空闲时进程被杀,
// 靠它才能在下一次使用之前发现。
func (s *Session) Exited() <-chan struct{} { return s.app.Done() }

func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	app := s.app
	s.mu.Unlock()
	if app == nil {
		return nil
	}
	return app.terminate(ctx, s.client.killGrace)
}

func (c *Client) Text(ctx context.Context, prompt string, opts ...RunOption) (string, error) {
	stream, err := c.Stream(ctx, prompt, opts...)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	var stopErr error
	for stream.Next() {
		ev := stream.Event()
		switch ev.Kind {
		case EventTextDelta:
			b.WriteString(ev.Text)
		case EventError:
			if ev.Err != nil {
				stopErr = ev.Err
			}
		}
	}
	if err := stream.Close(ctx); err != nil && stopErr == nil {
		stopErr = err
	}
	if stopErr != nil {
		return "", stopErr
	}
	return b.String(), nil
}

type appThreadTurnsListResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// listTurnIDs 按最近在前(desc)读出最近 limit 轮 turn 的 id,第 0 项最新。
func listTurnIDs(ctx context.Context, app *appClient, threadID string, limit int) ([]string, error) {
	raw, err := app.Call(ctx, appMethodThreadTurnsList, map[string]any{
		"threadId":      threadID,
		"limit":         limit,
		"sortDirection": "desc",
		"itemsView":     "summary",
	})
	if err != nil {
		return nil, err
	}
	var page appThreadTurnsListResponse
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(page.Data))
	for _, turn := range page.Data {
		ids = append(ids, turn.ID)
	}
	return ids, nil
}

// nthNewestTurnID 取倒数第 nth 轮(1 = 最新)的 turn id。
func nthNewestTurnID(ctx context.Context, app *appClient, threadID string, nth int) (string, error) {
	ids, err := listTurnIDs(ctx, app, threadID, nth)
	if err != nil {
		return "", err
	}
	if len(ids) < nth {
		return "", fmt.Errorf("codex: cannot fork %d turns after the fork point: thread contains %d", nth-1, len(ids))
	}
	id := strings.TrimSpace(ids[nth-1])
	if id == "" {
		return "", errors.New("codex: thread/turns/list response missing turn id")
	}
	return id, nil
}

// forkTurnsAfter 解析 ForkThread 的 turnsAfter:空串 = 0(整段分叉)。
func forkTurnsAfter(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	turns, err := strconv.Atoi(raw)
	if err != nil || turns < 0 {
		return 0, fmt.Errorf("codex: invalid fork turns-after value %q", raw)
	}
	return turns, nil
}

func revertLastTurns(ctx context.Context, app *appClient, threadID string, numTurns int) (appThreadResponse, error) {
	ids, err := listTurnIDs(ctx, app, threadID, numTurns)
	if err != nil {
		return appThreadResponse{}, err
	}
	if len(ids) < numTurns {
		return appThreadResponse{}, fmt.Errorf("codex: cannot revert %d turns: thread contains %d", numTurns, len(ids))
	}
	beforeTurnID := strings.TrimSpace(ids[numTurns-1])
	if beforeTurnID == "" {
		return appThreadResponse{}, errors.New("codex: thread/turns/list response missing turn id")
	}
	raw, err := app.Call(ctx, appMethodThreadRevert, map[string]any{
		"threadId":     threadID,
		"beforeTurnId": beforeTurnID,
	})
	if err != nil {
		return appThreadResponse{}, err
	}
	var res appThreadResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return appThreadResponse{}, err
	}
	if res.Thread.ID == "" {
		return appThreadResponse{}, errors.New("codex: thread/revert response missing id")
	}
	return res, nil
}

func (c *Client) Close(_ context.Context) error { return nil }

// Model 返回 Client 当前持有的 model id（即下一次 thread/start|resume 会下发的
// model）。WithModel 没设置时返空串。供调用方装配后做 invariant 校验，也便于单测
// 断言 WithModel 实际进了 Client（与 pkg/claudecode.Client.Model 同形）。
func (c *Client) Model() string { return c.model }

// Binary 返回解析后的 CLI 启动路径。
func (c *Client) Binary() string { return c.binary }

// Env 返回 Client 持有的增量 env map（WithEnv 没设置时为 nil）。
func (c *Client) Env() map[string]string { return c.env }

// Config 返回 Client 持有的 -c 配置覆盖项（WithConfig 累加的结果）。
func (c *Client) Config() []string { return c.config }

func (c *Client) defaultRunSpec() runSpec {
	return runSpec{
		cwd:      c.cwd,
		sandbox:  c.sandbox,
		approval: c.approval,
	}
}

func (c *Client) startApp(ctx context.Context) (*appClient, error) {
	return newAppClient(ctx, c.runner, procOptions{
		Binary: c.binary,
		Args:   buildAppServerArgs(c.config, c.extraArgs),
		Cwd:    c.cwd,
		Env:    buildEnv(c.env),
	}, c.rawSink)
}

func initializeApp(ctx context.Context, app *appClient) error {
	if _, err := app.Call(ctx, appMethodInitialize, map[string]any{
		"clientInfo": map[string]any{
			"name":    "agentre",
			"title":   "Agentre",
			"version": "0.0.0",
		},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		return err
	}
	return app.Notify(ctx, appMethodInitialized, nil)
}

func (c *Client) startOrResumeThread(ctx context.Context, app *appClient, spec runSpec) (appThreadStartResult, error) {
	params := threadParams(c, spec)
	method := appMethodThreadStart
	if spec.resumeID != "" {
		method = appMethodThreadResume
		params["threadId"] = spec.resumeID
		params["excludeTurns"] = true
	}
	raw, err := app.Call(ctx, method, params)
	if err != nil {
		return appThreadStartResult{}, err
	}
	var res appThreadResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return appThreadStartResult{}, err
	}
	if res.Thread.ID != "" {
		return appThreadStartResult{ThreadID: res.Thread.ID, Model: res.Model}, nil
	}
	return appThreadStartResult{}, errors.New("codex: thread response missing id")
}

func (s *Session) ensureThread(ctx context.Context, spec runSpec) (appThreadStartResult, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return appThreadStartResult{}, errors.New("codex: session closed")
	}
	if s.threadReady && strings.TrimSpace(s.sid) != "" {
		thread := appThreadStartResult{ThreadID: s.sid, Model: s.model}
		s.mu.Unlock()
		return thread, nil
	}
	if spec.resumeID == "" {
		spec.resumeID = s.sid
	}
	s.mu.Unlock()

	thread, err := s.client.startOrResumeThread(ctx, s.app, spec)
	if err != nil {
		return appThreadStartResult{}, err
	}
	s.mu.Lock()
	s.sid = thread.ThreadID
	s.model = strings.TrimSpace(thread.Model)
	s.threadReady = true
	s.mu.Unlock()
	return thread, nil
}

func (s *Session) setActive(stream *Stream) {
	s.mu.Lock()
	s.active = stream
	s.mu.Unlock()
}

func (s *Session) clearActive(stream *Stream) {
	s.mu.Lock()
	if s.active == stream {
		s.active = nil
	}
	s.mu.Unlock()
}

type Stream struct {
	app       *appClient
	killGrace time.Duration
	// interruptWait 是中断之后等这一轮收尾的时限,0 = 沿用 killGrace(见 interruptGrace)。
	interruptWait time.Duration
	events        chan Event

	mu            sync.RWMutex
	sessionID     string
	turnID        string
	cur           Event
	err           error
	usage         provider.Usage
	contextWindow int
	state         *turnStateMachine
	reusable      bool
	history       *turnHistory

	userInputMu       sync.Mutex
	userInputRequests map[string]json.RawMessage
	approvalRequests  map[string]approvalRequest
	compactSeen       map[string]struct{}
	completedItems    map[string]struct{}
	planText          map[string]string
	compactTrigger    string
	interruptSignal   chan struct{}

	closeOnce       sync.Once
	closeAppOnDrain bool
}

// newStream 用这个客户端的时限开一条 Stream。
func (c *Client) newStream(app *appClient, threadID, turnID, compactTrigger string) *Stream {
	s := newStream(app, c.killGrace, threadID, turnID, compactTrigger)
	s.interruptWait = c.interruptGrace
	return s
}

func newStream(app *appClient, killGrace time.Duration, threadID, turnID, compactTrigger string) *Stream {
	state := newTurnStateMachine()
	_, _ = state.Transition(TurnStateRunning)
	return &Stream{
		app:               app,
		killGrace:         killGrace,
		events:            make(chan Event, 64),
		sessionID:         threadID,
		turnID:            turnID,
		userInputRequests: map[string]json.RawMessage{},
		approvalRequests:  map[string]approvalRequest{},
		compactSeen:       map[string]struct{}{},
		completedItems:    map[string]struct{}{},
		planText:          map[string]string{},
		compactTrigger:    compactTrigger,
		interruptSignal:   make(chan struct{}, 1),
		state:             state,
		reusable:          true,
		history:           newTurnHistory(),
		closeAppOnDrain:   true,
	}
}

func (s *Stream) Next() bool {
	ev, ok := <-s.events
	if !ok {
		return false
	}
	s.cur = ev
	return true
}

func (s *Stream) Event() Event { return s.cur }

func (s *Stream) SessionID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessionID
}

func (s *Stream) Err() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.err
}

func (s *Stream) State() TurnState {
	if s == nil || s.state == nil {
		return TurnStateFailed
	}
	return s.state.State()
}

// Reusable reports whether a persistent Session may safely start another turn
// on this Stream's app-server process.
func (s *Stream) Reusable() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.reusable
}

func (s *Stream) Close(ctx context.Context) error {
	if !s.closeAppOnDrain {
		return s.Err()
	}
	var err error
	s.closeOnce.Do(func() {
		err = s.app.terminate(ctx, s.killGrace)
	})
	if err != nil {
		return err
	}
	return s.Err()
}
