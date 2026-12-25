package claudecode

import (
	"github.com/agentre-hub/agentre/internal/pkg/orderedpipe"

	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/agents/provider"
)

// claudeStartupCheckTimeout 是 OpenSession 在 spawn 完之后等子进程"是不是立刻
// 自杀"的窗口。健康 CLI 启动后只会阻塞读 stdin（几毫秒内不会自然 exit），坏
// CLI（resume 不存在 / 二进制路径错）会在百毫秒内写 stderr + exit。200ms 留出
// 慢机的余量，错过这个窗口的早退由 Turn / 0-frame fallback 兜底（也走 ExitErr）。
var claudeStartupCheckTimeout = 200 * time.Millisecond

// interruptAckBound 是 Interrupt / StopTask 等 control_request 写帧后等 ack 的
// 上界（与 chat_svc 的 piStopAbortWriteBound=500ms 同值）。CLI 不回执（卡在别的
// 处理上）时超时返回 ErrInterruptPending —— 帧已写、请求在途,不无界挂住调用方
// 的 goroutine,也不因超时杀子进程。
const interruptAckBound = 500 * time.Millisecond

// unansweredTurnBound 见 Session.endIfUnanswered。中断一轮时 CLI 的 result 与回执几乎同时到。
const unansweredTurnBound = 3 * time.Second

// Session 是一个常驻的 claude 子进程。多个 Turn 复用同一个 stdin/stdout，
// 适合"每个 chat session 一个子进程"的部署形态——避免每轮 spawn 的 cold start，
// 也让 hooks/--settings 注入只做一次。
//
// 调用约束：
//   - Turn 串行调用；上一个 Turn 的事件 channel 必须完全 drain（或上下文取消）
//     之后再调下一个 Turn。
//   - Close 之后 Turn 必须返回错误。
//
// 与 Stream 的区别：Stream 是一次性会话（spawn+drain+exit），Session 跨多轮。
// pkg 内两套并存：probe / 简单一次性问答继续用 Stream；chat_svc 这类需要长会话
// 的走 Session。
type Session struct {
	proc            *process
	cleanupSettings func()

	scanner *bufio.Scanner

	// rawSink 若非 nil,readLoop 每读到一行非空 stdout 就同步回调一次(未解析的
	// stream-json 帧)。debug 级原始帧转储用;由 OpenSession 从 Client.rawSink 注入。
	// 回调收到的 []byte 是 scanner 复用缓冲,不得跨调用留存。
	rawSink func([]byte)

	sessionID string // 由 system init 帧填入；首次 Turn 后稳定
	model     string // 由 system init 帧 model 字段填入；新一轮如果换 model CLI 会重新发 init

	// turnMu 串行化 user Turn 生命周期 —— 上一个 Turn 的事件 channel 收尾(done)之前
	// 拒绝下一个 Turn 启动。Turn 的 waiter goroutine 持有该锁直到本轮 done。
	// 自主轮不走 turnMu(它没有对应的 Turn 调用)。
	turnMu sync.Mutex
	// stdinMu 串行化对 proc.stdin 的写 —— Turn 的 user frame 写完就释放，
	// Interrupt 的 control_request 写时再单独获取。**绝不**跨 turn 生命周期持有。
	stdinMu sync.Mutex
	closed  bool // Close / Kill 已发起关闭，stdinMu 保护

	// 优雅关闭与硬杀是两个独立状态：Close 正在 wait 时，Kill 仍必须能给进程组
	// 投递 SIGKILL。settings 文件则无论从哪条关闭路径进入都只清理一次。
	killOnce            sync.Once
	cleanupSettingsOnce sync.Once

	// control_request → 等 control_response 的 channel registry。
	// key = request_id（Interrupt 生成的 v4 UUID）；parseLine 看到 control_response
	// 帧时按 request_id 路由。
	ctrlMu      sync.Mutex
	ctrlPending map[string]chan controlResponse
	// ctrlOnReply 是由 readLoop 在分派回执时先执行的处理,不论调用方还在不在等。
	ctrlOnReply map[string]func(controlResponse)

	// lastErr 来自 routeUntilResult / Close 路径检测到的退出错误（typically
	// proc.exitErrIfDone），ExitErr 优先读它再 fallback 到 proc。原子的 *error
	// 兼容多 goroutine 读写。
	lastErr atomic.Value // holds *error

	// lastAssistantUsage 跟踪当前 turn 内最后一帧 assistant.message.usage。
	// result.usage 是整轮所有内部 API call 用量的累加，不能直接拿来当"当前
	// 上下文占用"（工具循环越多越虚高）。EventDone 优先吐 lastAssistantUsage
	// 反映模型这一刻看到的输入大小；缺省 fallback 到 result.usage。
	// 每个 result 帧吐完 EventDone 后置 nil，避免跨 turn 串味。
	// 仅 readLoop(单 goroutine)读写,无需额外锁。
	lastAssistantUsage *rawUsage

	// partials 记录哪些 message 的正文/思考已由 stream_event 增量流出,merged
	// assistant 帧据此跳过同一段文字。与 lastAssistantUsage 同 lifecycle(result
	// 帧 reset),同样只由 readLoop 单 goroutine 读写。见 partial.go。
	partials partialText
	// modelCalls 把主线的每次模型调用折成一条 EventModelCall,见 modelcall.go。同样只由
	// readLoop 单 goroutine 读写,收尾帧时清账。
	modelCalls modelCalls
	// usage 给收尾帧里的累计用量配齐上下文,见 usagetotals.go。
	usage usageMeter

	// sawError 记这一轮有没有已经交出过一条 EventError。终态帧的 is_error 兜底
	// 据此去重(见 resultErrorEvent):同一句 "API Error: ..." 既在合成错误帧里、
	// 又在 result.result 里,两条都放出去就是同一个错误在转录里出现两次。
	// 与 partials 同 lifecycle(result 帧 reset),同样只由 readLoop 单 goroutine 读写。
	sawError bool

	// —— 常驻 demux reader 状态(sinkMu 保护)——
	// readLoop 占住 scanner 整个子进程生命周期,把每帧 demux 到「当前活跃轮」的 ch。
	// 主线(user 轮 / 自主续轮)一刻只有一个,每轮 result 收尾;归属规则:某轮以「后台型
	// task_notification」开头 → 自主轮(经 autoCh 吐出);否则按 FIFO 取一个 pendingTurns
	// 里等待的 user Turn。
	//
	// 后台 subagent 的内部活动**与主线真正并发**,不占 active 槽:见 sideActivities。
	sinkMu       sync.Mutex
	active       *activeTurn      // 当前正在投递帧的主线轮;nil = 轮间空闲
	pendingTurns chan *activeTurn // 已写 stdin、等待其帧到达的 user Turn(FIFO)
	userTurn     *activeTurn      // 还没收尾的 user Turn(turnMu 保证最多一个);与 active 相同 = 已认领到帧
	queue        messageQueue     // CLI 内置队列的账,见 queue.go
	capabilities []string         // 最近一次 init 帧报的能力清单
	cliVersion   string           // 最近一次 init 帧报的 CLI 版本
	autoCh       chan *AutoTurn   // AutonomousTurns() 返回的 channel;子进程退出时 close
	// subagentCh 是旁路活动轮的出口。刻意是 pipe:同一主线轮里可以同时挂多路
	// 活动轮,而消费方是串行认领的 —— 有界 channel 灌满就把 readLoop 焊死在交出
	// 途中(sess-3110)。autoCh 不需要,自主续轮由 active 单槽位严格串行,交出第
	// N+1 轮时第 N 轮必然已被 close,消费方永远走得下去。
	subagentCh *orderedpipe.Pipe[*SubagentActivity]
	// sessionEventsCh 承载会话级轮间异步通知(prompt_suggestion / session_title_changed)。
	// 用无界 orderedpipe 保证 readLoop 永不因无人消费而阻塞；readLoop 收尾时关闭。
	sessionEventsCh *orderedpipe.Pipe[Event]

	// sideActivities 是主线轮活跃期间、按 owner(Agent 工具 tool_use_id)并行开着的
	// 后台 subagent 活动轮。key 为 owner,一个 owner 一路。
	//
	// 为什么不能复用 active 单槽位(sess-2980):run_in_background 的 subagent 与主线是
	// 真并发的,CLI 把两边的帧**交错**吐出来 ——
	//
	//	init(主线) → subagent A 帧 → 主线 thinking → subagent B 帧 → 主线 tool_use → ...
	//
	// 单槽位下主线轮认领 active 之后,让位判据的前置 `s.active.subagentToolUseID != ""`
	// 对主线轮恒假,交错进来的 subagent 帧既不让位也无处可去,被整段喂进主线轮;消费方
	// 按 ParentToolCallID 找不到归属再整段丢弃,用户那一轮的正文就此落库成空 []。
	// 让它们各走各的旁路,主线轮只收主线帧,subagent 卡片也不再被切成上百段。
	sideActivities map[string]*activeTurn

	// subagentToolUseIDs 是本会话里**由后台 subagent 派出**的 tool_use id 集合(它们所在
	// 的 assistant 帧带 parent_tool_use_id)。用途只有一个:后台型 task_notification 不带
	// parent_tool_use_id,单看帧形分不出「主线派的后台任务完成」和「子 agent 自己派的
	// run_in_background 命令完成」—— 见 startsAutonomousTurnLocked。派发帧一定先于完成
	// 通知到达,查这张表即可定性。只在持 sinkMu 时读写。
	subagentToolUseIDs map[string]struct{}

	// backgroundTaskIDs 是 tool_use id → CLI task_id 的绑定,来自 system{subtype:
	// "task_started"}(该帧同时带这两个字段)。用途是「停止这张派遣卡对应的子任务」:
	// stop_task 认的是 task_id,而用户点的那张卡只认得 tool_use id。
	//
	// 它是**活着的子进程此刻真能停什么**的第一手来源,比宿主库里那份 subagent_state
	// overlay 权威 —— overlay 会因为一轮没能落库而缺失(sess-3797),而任务照跑不误。
	// 子进程 evict 后本表随会话一起消失,那时任务也确实不在了,查不到即「已经没了」。
	// 只在持 sinkMu 时读写。
	backgroundTaskIDs map[string]string

	// work 是主线那一轮之外仍在跑的后台工作清单,见 background_work.go。
	work backgroundWork

	// resumeBootstrapPending 只在 --resume 重开的会话上为真,由 readLoop 单 goroutine
	// 读写。它标出恢复前奏可能还没走完:期间的 result 可能是恢复应答而不是某一轮的终点,
	// 任务通知说的是上个进程的任务。何时落下见 swallowResumeBootstrap。
	resumeBootstrapPending bool

	// unansweredTurnExpired 给停止之后还没认领到帧的 user Turn 计时,见 endIfUnanswered。
	unansweredTurnExpired func() <-chan time.Time

	// boundaryInit 是最近一帧没有归属轮的 init 的事件。它可能就是排队消息那一轮的开头,
	// 只是说明归属的回执还没到。只由 readLoop 读写。
	boundaryInit []Event

	// readerDone 在 readLoop 收尾(子进程 EOF / Close)时 close。等 control_response
	// 的调用方必须一并 select 它:reader 一走就再没有人 dispatch 回执,只等 ch / ctx
	// 会永久静默挂起(Wails RPC 的 ctx 没有 deadline,表现为「发送没反应且不报错」)。
	// 刻意用它而不是 proc.exit —— 子进程退出后 reader 可能还在 drain 缓冲里的帧,
	// 那期间合法回执仍会到达;readLoop 真正收尾才是「回执不可能再来」的准确时点。
	readerDone chan struct{}
}

// controlResponse 是 control_response 帧 response 字段的最小子集。
// subtype 通常是 "success" / "error"。
type controlResponse struct {
	Subtype  string          `json:"subtype"`
	Error    string          `json:"error,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
}

// OpenSession spawns a persistent claude subprocess in stream-json mode.
//
// 与 Client.Stream 的差异：不写任何 user frame，留给后续 Turn 触发。返回时
// 进程已启动但还没有 frame 流过——首个 frame 由首个 Turn 的 user input 触发。
func (c *Client) OpenSession(ctx context.Context, opts ...RunOption) (*Session, error) {
	spec := runSpec{
		model:                c.model,
		systemPrompt:         c.systemPrompt,
		permissionMode:       c.permissionMode,
		sessionID:            c.sessionID,
		settings:             c.settings,
		mcpConfig:            c.mcpConfig,
		allowedTools:         c.allowedTools,
		disallowedTools:      c.disallowedTools,
		effort:               c.effort,
		permissionPromptTool: c.permissionPromptTool,
		promptSuggestions:    c.promptSuggestions,
		replayUserMessages:   true,
	}
	for _, o := range opts {
		o(&spec)
	}
	if spec.resumeSessionAtUUID != "" && !spec.forkSession {
		return nil, errors.New("claudecode: ResumeSessionAt requires ForkSession (would destructively rewind source session)")
	}
	settings, cleanupSettings, err := prepareSettings(spec.settings, c.settingsEnv)
	if err != nil {
		return nil, err
	}
	spec.settings = settings

	p, err := c.spawn(ctx, processSpec{
		binary: c.binary,
		args:   buildArgs(spec),
		cwd:    c.cwd,
		env:    c.env,
	})
	if err != nil {
		cleanupSettings()
		return nil, err
	}

	// 健康检查窗口：claude CLI 命中 "No conversation found"、二进制路径错、
	// 启动参数被拒等启动期失败都会几十毫秒内 exit + 写 stderr。这里 200ms 内
	// 等 reaper goroutine close exit channel，命中就把分类后的退出错误返出去，
	// 避免后续 Turn 拿到 broken pipe + 用户看不到真错。
	select {
	case <-p.exit:
		exitErr := p.exitErrIfDone()
		if exitErr == nil {
			// exit 0 但根本没 frame —— 不太可能但兜底一下。
			exitErr = errors.New("claudecode: subprocess exited during OpenSession without emitting init frame")
		}
		cleanupSettings()
		return nil, exitErr
	case <-time.After(claudeStartupCheckTimeout):
		// 进程仍存活 → 视为健康，由后续 Turn 接管 stdout。
	case <-ctx.Done():
		// 调用方取消（极少见）→ 照平时关闭的规则在后台收掉进程，调用方立刻拿到 ctx.Err。
		// 读循环还没起，stdout 由收尾自己读空。
		p.discardStdout()
		go func() { _ = p.shutdown(context.WithoutCancel(ctx), true) }()
		cleanupSettings()
		return nil, ctx.Err()
	}

	s := newSession(p, c.rawSink, spec.sessionID)
	s.resumeBootstrapPending = spec.resumeID != "" || spec.resumeSessionAtUUID != ""
	s.usage = newUsageMeter(spec)
	if root := c.transcriptRoot; root != "" {
		s.usage.exitState = exitStateOf(root, c.cwd, spec)
	}
	s.cleanupSettings = cleanupSettings
	go s.readLoop()
	return s, nil
}

// newSession 组装一个 Session(不起读循环 —— 由调用方决定)。所有 channel 字段只在
// 这里初始化:手写 &Session{...} 字面量漏掉一个,就是 nil channel 上的永久阻塞,
// 所以构造只此一处。
func newSession(p *process, rawSink func([]byte), sessionID string) *Session {
	sc := bufio.NewScanner(p.stdout)
	sc.Buffer(make([]byte, 0, 64<<10), maxFrameBytes)
	return &Session{
		proc:            p,
		scanner:         sc,
		rawSink:         rawSink,
		sessionID:       sessionID,
		pendingTurns:    make(chan *activeTurn, 4),
		autoCh:          make(chan *AutoTurn, 8),
		subagentCh:      orderedpipe.New[*SubagentActivity](),
		sessionEventsCh: orderedpipe.New[Event](),
		readerDone:      make(chan struct{}),

		sideActivities:     make(map[string]*activeTurn),
		subagentToolUseIDs: make(map[string]struct{}),
		backgroundTaskIDs:  make(map[string]string),

		unansweredTurnExpired: func() <-chan time.Time { return time.After(unansweredTurnBound) },
	}
}

// SessionID 返回 claude 报告的 session_id。Open 后到首个 Turn 完成之前可能为空——
// 优先取 system init / result 帧里的 session_id；调用方如果只关心"我们传给 CLI
// 的那个 UUID"，应直接保留 WithSessionID 的入参。
func (s *Session) SessionID() string {
	s.sinkMu.Lock()
	defer s.sinkMu.Unlock()
	return s.sessionID
}

// noteSessionID 由 readLoop 调;它自己读 sessionID 不必加锁。空值不覆盖已知的。
func (s *Session) noteSessionID(id string) {
	if id == "" || id == s.sessionID {
		return
	}
	s.sinkMu.Lock()
	s.sessionID = id
	s.sinkMu.Unlock()
}

// Turn 写一条 user frame，返回本轮的事件 channel。channel 在 result 帧到达后关闭。
//
// 并发约束：同一时刻只能有一个 Turn 在飞。第二个 Turn 调用会阻塞直到上一个 Turn
// 的事件 channel 被完全 drain（result 帧出现 → goroutine 关 channel → 释放 mu）。
func (s *Session) Turn(ctx context.Context, prompt string, images ...Image) (<-chan Event, error) {
	s.turnMu.Lock() // 抢 user turn slot —— 上一个 turn 没收尾(done)不让进
	s.stdinMu.Lock()
	if s.closed {
		s.stdinMu.Unlock()
		s.turnMu.Unlock()
		return nil, errors.New("claudecode: session closed")
	}

	// images 非空时 user frame 携带 base64 image content block(图片在前,文本在后)。
	frame := userFrame(prompt, images)
	uuid, order := s.nextUserTurnID()
	if uuid != "" {
		frame["uuid"] = uuid
	}
	enc, err := json.Marshal(frame)
	if err != nil {
		s.stdinMu.Unlock()
		s.turnMu.Unlock()
		return nil, err
	}
	// 先登记到 FIFO、再写 stdin。顺序是「登记在前」而不是反过来:这样「本轮的响应帧
	// 到达时队列里一定已有本轮」成为硬不变量,currentTurn 才能对 pendingTurns 做**非
	// 阻塞**认领 —— 空闲(无 Turn 在途)时到达的帧一律丢弃,而不是把 readLoop 永久卡在
	// <-pendingTurns 上(见 currentTurn / canStartUserTurn 里的 sess-2187)。
	at := newActiveTurn(false)
	at.uuid, at.order = uuid, order
	s.sinkMu.Lock()
	s.userTurn = at
	s.pendingTurns <- at
	s.sinkMu.Unlock()

	if _, err := fmt.Fprintf(s.proc.stdin, "%s\n", enc); err != nil {
		s.dropUserTurn(at) // 没写进去 = 本轮的帧永远不会来,别留在队里错配下一轮
		s.stdinMu.Unlock()
		s.turnMu.Unlock()
		return nil, s.stdinWriteErr(err)
	}
	s.stdinMu.Unlock() // stdin 写完立刻释放，给 Interrupt 让路

	go func() {
		defer s.turnMu.Unlock() // 本轮 done(result/EOF)后再放 turn 锁
		select {
		case <-at.done:
		case <-ctx.Done():
			// 消费方放弃:标记 abandon 让 reader 停投递、丢弃余帧;等 reader 真正
			// 读到本轮 result(或子进程 EOF)关 done 后再放 turnMu,避免下一轮帧串味。
			at.abandon()
			<-at.done
		}
	}()
	return at.events.Out(), nil
}

// nextUserTurnID 给即将写出的 user Turn 取编号与先后。会话没用过内置队列时编号为空,
// user 帧与以往逐字一致。
func (s *Session) nextUserTurnID() (uuid string, order int) {
	s.sinkMu.Lock()
	defer s.sinkMu.Unlock()
	if s.queue.used {
		uuid = newControlRequestID()
	}
	return uuid, s.queue.nextOrder()
}

// stdinWriteErr 给写 stdin 的失败换上更准的原因。broken pipe 几乎一定意味着子进程已经
// 死了 —— 这种情况下用 reaper 抓到的分类后退出错误（含 ErrSessionNotFound）替换原始 err，
// 让上层能用 errors.Is 判定 + 给用户人话提示。
func (s *Session) stdinWriteErr(err error) error {
	if exitErr := s.proc.exitErrIfDone(); exitErr != nil {
		s.rememberExitErr(exitErr)
		return exitErr
	}
	return err
}

// AutonomousTurns 返回 CLI 自己开的轮(后台任务完成续轮、排队消息那一轮等)的 channel。子进程退出
// (scanner EOF / Close)时 close。消费方 range 它,每个 *AutoTurn 是一轮独立的
// 事件流。缓冲(8)满后 readLoop 在交出下一轮时阻塞 —— 这里的 back-pressure 是安全的:
// 自主续轮由 active 单槽位严格串行,交出第 N+1 轮时第 N 轮必然已在 finishActiveTurn
// 里收尾,消费方永远能自己走完,不会和 readLoop 结成闭环(对比 subagentCh)。
func (s *Session) AutonomousTurns() <-chan *AutoTurn { return s.autoCh }

// SubagentActivity 返回「后台 subagent 活动轮」的 channel。子进程退出时 close。消费方 range
// 它,每个 *SubagentActivity 是一轮独立事件流(见类型注释)。出口非阻塞(见 subagentCh):
// 同一主线轮里可以并发挂多路活动,消费方串行认领也不会把 readLoop 卡住。
func (s *Session) SubagentActivity() <-chan *SubagentActivity { return s.subagentCh.Out() }

// SessionEvents 返回会话级异步通知流（prompt_suggestion / session_title_changed）。
// 子进程退出、readLoop 收尾后关闭。
func (s *Session) SessionEvents() <-chan Event { return s.sessionEventsCh.Out() }

// readLoop 占住 scanner 整个子进程生命周期,把每帧 demux 到当前活跃轮。
// 归属:某轮以「后台型 task_notification」开头 → 自主轮(经 AutonomousTurns 吐出);
// 否则按 FIFO 取一个 pendingTurns 里等待的 user Turn。每轮以 result 收尾。
//
// scanner 退出(EOF / 错误)= 子进程死亡:snapshot 真错给 Session.ExitErr 用,
// 再收尾所有未决轮 + close autoCh。
func (s *Session) readLoop() {
	for s.scanner.Scan() {
		line := s.scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		if s.rawSink != nil {
			s.rawSink(line)
		}
		// 每行只解码一次:同一个 rawFrame 既喂 parseFrame 也供 route 做归属判定
		// (后台型 task_notification)。解码失败时 f 保持 json 留下的样子(通常零值),
		// 与此前「再解一遍并忽略错误」的路由输入一致。
		f, err := decodeRawFrame(line)
		var events []Event
		var done bool
		if err == nil {
			events, done = s.parseFrame(line, f) // 同时把 control_response dispatch 给 ctrlPending
		}
		s.route(f, events, done)
	}
	// scanner 也会因读错(如一行超过 maxFrameBytes)提前收场,此时进程可能还活着、还在写:
	// 此后没人读 stdout,转发 goroutine 就卡在无缓冲的管道上,reaper 等不到它、进程永远不被
	// 回收 —— Close / Exited 一起挂住。读循环不再读了,就由它把剩下的输出读空。
	s.proc.discardStdout()
	// 进程在一次调用中途退出:它已经报过的用量随当前这一轮最后送出。
	ended := s.usage.note(s.modelCalls.finish(s.sessionID))
	s.sinkMu.Lock()
	at := s.active
	s.sinkMu.Unlock()
	if at != nil {
		s.deliverLast(at, ended)
	}
	s.reportUsageAside(s.usage.atExit(s.sessionID, s.model))
	// 输出先断、退出状态后到:等到它再收尾,否则调用方看到这一轮结束时 ExitErr 还是空的,
	// 中途没了的 CLI 就像没出过错。超长的一行是我们自己不读了,进程还活着,没有可等的。
	if !errors.Is(s.scanner.Err(), bufio.ErrTooLong) {
		s.proc.awaitExit(exitStatusWait)
	}
	if exitErr := s.proc.exitErrIfDone(); exitErr != nil {
		s.rememberExitErr(exitErr)
	}
	s.shutdownReader()
}

// swallowResumeBootstrap 吃掉 --resume 重开会话时的「恢复应答」result,并报告本帧是否已被
// 吃掉。只在 resumeBootstrapPending 开着时看。
//
// sess-3321:被空闲清扫回收过的会话重开后,首条 user frame 到达时 CLI 先补发一段恢复前奏
// (SessionStart:resume 的 hook 两帧、上个进程留下的 task_notification),然后是一对**不属于
// 任何一轮**的 init/result,真正回答这条 user frame 的 init/assistant/result 排在后面。前奏
// 里的 init 认领了排队中的 user Turn,紧随其后的这条 result 把它收尾:用户看到一个空气泡,
// 十几秒后 CLI 真正开口时已经没有轮认领它,整轮(含工具调用)被逐帧丢弃,而会话状态是 idle、
// 不报错。
//
// 判据是「一次 API 轮都没跑」:恢复应答的 num_turns 与 duration_api_ms 同时为 0(用量、
// 花费也全是 0),而任何真跑过的一轮两者都非零。只吞不喂也不收尾,那一轮的归属留给紧随其
// 后的真 init/assistant —— 它们落进同一个已认领的轮里,由真正的 result 收尾。
//
// 光看这两个数不够(sess-4051):本地命令(/compact 等斜杠命令由 CLI 自己执行、不经 API)
// 的收尾 result 同样 num_turns / duration_api_ms 全 0、is_error 为 false,与恢复应答逐字
// 同形。resume 重开后用户发的第一条消息恰是 /compact 时,窗口还开着,这一轮真正的收尾就
// 被吃掉:事件 channel 永不 close,会话停在 running 直到子进程退出(真机卡了 75 分钟)。
// 本地命令的 result 一定带 local_command,恢复应答不带 —— 据此把两者分开。
//
// 恢复应答可以不止一条(sess-5721):上个进程留下几个没跑完的子代理,就可能有几对 init/result。
// CLI 2.1.358 在 origin 里写明它们由任务通知引起,用户的一轮不会带,所以这样的照吞、窗口不落。
//
// 其余的 result 都让窗口落下(含本地命令的收尾):不带 origin 的恢复应答只能靠上面的判据猜,
// 哪怕它将来失准,一个子进程也最多错吞一条,而不会变成每轮都吞。
func (s *Session) swallowResumeBootstrap(f rawFrame) bool {
	if !s.resumeBootstrapPending || f.Type != "result" {
		return false
	}
	reply := f.LocalCommand == "" && f.NumTurns == 0 && f.DurationAPIMs == 0 && !f.IsError
	s.resumeBootstrapPending = reply && f.causedByTaskNotification()
	return reply
}

// route 把一帧的事件投给当前活跃轮;done 时收尾该轮。
func (s *Session) route(f rawFrame, events []Event, done bool) {
	if s.swallowResumeBootstrap(f) {
		return
	}
	if f.Type == "user" && f.IsReplay && len(events) == 0 { // 带工具结果的不是消息回显,照常归属
		s.routeReplay(f)
		return
	}
	// 归属登记先于路由:子 agent 派出的 tool_use 要在它的完成通知到达之前记下来
	// (通知帧自己不带 parent_tool_use_id),且与本帧最终有没有归属轮无关。
	for _, ev := range events {
		if ev.Kind == EventPreToolUse && ev.ParentToolUseID != "" && ev.Tool != nil {
			s.rememberSubagentToolUse(ev.Tool.ID)
		}
	}
	// 同理,tool_use id → task_id 的绑定只在 task_started 里出现这一次,且与本帧最终
	// 有没有归属轮无关 —— 那一轮落不落得了库,任务都已经在跑了(sess-3797)。
	if f.Type == "system" && f.Subtype == "task_started" {
		s.rememberBackgroundTask(f.ToolUseID, f.TaskID)
	}
	s.work.observe(f, events)
	at := s.currentTurn(f)
	if isInitFrame(f) && (at == nil || at.subagentToolUseID != "" || (at.autonomous && !at.progressed && at.handoff == nil)) {
		s.boundaryInit = events
	}
	if at == nil {
		// 自主轮起始标记(已建立 active 并吐 autoCh),或空闲态的非 turn 帧
		// (control_response / status):均无归属轮,本帧事件不下发。
		return
	}
	if at.subagentToolUseID == "" {
		for _, ev := range events {
			if ev.Kind == EventPreToolUse && ev.ParentToolUseID == "" && ev.Tool != nil {
				at.rememberMainToolUse(ev.Tool.ID)
			}
		}
	}
	queuedTurnRequests := at.handoff != nil && at.handoff.Trigger == triggerQueuedMessage && f.Status == "requesting"
	if showsProgress(f) || queuedTurnRequests {
		at.progressed = true
		s.handOff(at)
	}
	if done && at.subagentToolUseID == "" {
		at.feed(s.consumedByResult(f))
	}
	s.deliver(at, events, done)
	if done {
		s.finishActiveTurn(at)
		if at.subagentToolUseID == "" {
			s.boundaryInit = nil // 一轮已经结束,之前的 init 不属于下一轮
		}
	}
}

// subagentOwnerID 取一帧空闲后台 subagent 活动帧所属的 Agent 工具 tool_use_id。
// 有效来源仅限 assistant/user 帧携带的 parent_tool_use_id —— 这是子 agent 内部
// API 轮的归属标识符。系统帧(task_notification 等)不携带有效 owner:它们要么
// 已被 isBackgroundTaskNotification 认领起自主续轮,要么因 canStartUserTurn 为 false
// 被丢弃。
// 让 system 帧的 tool_use_id 充当 owner 会在空闲态收到非后台 task_notification
// 时错误地开启一个活动轮,与无 user Turn 等待时的 Phase-1 丢弃语义冲突。
// 取不到返回 ""(调用方按 Phase-1 丢弃)。
func subagentOwnerID(f rawFrame) string {
	if (f.Type == "assistant" || f.Type == "user") && f.ParentToolUseID != "" {
		return f.ParentToolUseID
	}
	return ""
}

// isMainThreadTurnFrame 判定一帧属于「主 agent 自己这一轮」而非某个后台 subagent 的
// 内部活动:user 轮起步的 system:init,以及不带 parent_tool_use_id 的 assistant / user
// 内容帧。
//
// 判据只收这两类是有意的:stream_event / system:task_* / result 在一轮子 agent 活动里
// 也合法出现(且都不带 parent_tool_use_id),拿它们判让位会把一轮正常的活动切得粉碎。
// init 是 CLI 为新 user 轮起步时必发的首帧(2.1.216 抓帧实证),用它当让位点,主线这一轮
// 的第一帧就能落到正确的轮上。
func isMainThreadTurnFrame(f rawFrame) bool {
	switch f.Type {
	case "system":
		return f.Subtype == "init"
	case "assistant", "user":
		return f.ParentToolUseID == ""
	}
	return false
}

// currentTurn 返回当前活跃轮;轮间(active==nil)时按归属规则建立新轮:
//   - 活动轮收到「后台型完成通知」→ 收尾活动轮,落到下方起自主续轮。
//   - 活动轮收到**另一个** owner 的空闲 subagent 帧 → 收尾当前活动轮,落到下方按新 owner
//     另开一轮。同一轮里可以并发派多个 run_in_background subagent,它们在空闲态交替说话;
//     不切轮的话单槽位被先到的 owner 占住,另一个的帧全被塞进它的活动轮,消费方按
//     ToolUseID 过滤子块时整段丢弃(sess-2275)。
//   - 活动轮收到主线帧(system:init / 无 parent_tool_use_id 的 assistant·user)且确有 user
//     Turn 在排队 → 收尾当前活动轮,落到下方认领那一轮。用户在活动轮开着时发消息,CLI 为
//     它起的整轮都是主线帧;不让位的话这一轮会被整段喂进活动轮、连 result 都收错轮,
//     user 的 activeTurn 永远留在 pendingTurns(sess-2974)。
//   - 活动轮收到主线 assistant 帧而没有 user Turn 排队 → 同样收尾活动轮,落到下方开外部轮:
//     这是 CLI 自起的一轮主线撞上了开着的活动轮(sess-4629)。
//   - 后台型 task_notification → 自主轮,经 autoCh 吐出,返回 nil(调用方丢弃起始标记)。
//     有排队消息时推迟交出:CLI 可能先回答消息,见 queue.go 的 handOff / addToQueuedTurn。
//   - 压缩状态帧 / 带编号的 result 认得出是排队消息那一轮的开头 → 开排队轮(queuedTurnStartLocked)。
//     其余排队轮由回执开,回执不走本函数(见 routeReplay)。
//   - 有排队消息时,带编号的 user Turn 不凭 init 认领:init 说明不了这一轮回答的是谁。
//   - 无资格起轮的帧(control_response / 空闲 status / 后台任务状态帧 / 任何未知
//     类型)→ 返回 nil,不认领排队的 user Turn;否则读循环会被这些会话级帧卡死在
//     <-pendingTurns 上,后续 Turn / 自主轮再也读不到 stdout(见 canStartUserTurn)。
//   - 空闲后台 subagent 帧(有 owner) → 开活动轮,经 subagentCh 吐出,首帧也喂进去。
//   - 空闲后台 subagent 帧(无 owner) → 丢弃(兜底,不卡读循环)。
//   - 否则 → **非阻塞**取 FIFO 队首 user Turn;队空(无 Turn 在途)就丢弃本帧。
//     Turn 的登记先于 stdin 写,所以真属于某轮的首帧到达时队首一定已就位。
func (s *Session) currentTurn(f rawFrame) *activeTurn {
	s.sinkMu.Lock()
	// 旁路(sess-2980):主线轮(user 轮 / 自主续轮,subagentToolUseID == "")活跃期间,
	// 上一轮后台 subagent 的内部活动帧既不抢 active 槽也不喂进主线轮 —— 按 owner 各开一路
	// 并发活动轮。主线轮收尾时由 finishActiveTurn 一并收尾(见 sideActivities)。
	//
	// 例外(sess-3090):owner 是本轮刚派的 Agent/Task(含 run_in_background:false 的前台
	// spawn)时,内部帧必须留在当前主线轮。此时发起消息还在 inflight accumulator,进
	// subagentCh 会被 driveSubagentActivity 因找不到 launch 消息而 drain 丢光子步骤。
	if s.active != nil && s.active.subagentToolUseID == "" {
		if owner := subagentOwnerID(f); owner != "" && isIdleBackgroundSubagentFrame(f) {
			if s.active.launchedOnThisTurn(owner) {
				at := s.active
				s.sinkMu.Unlock()
				return at
			}
			if at := s.sideActivities[owner]; at != nil {
				s.sinkMu.Unlock()
				return at
			}
			at := newActiveTurn(true)
			at.subagentToolUseID = owner
			s.sideActivities[owner] = at
			s.sinkMu.Unlock()
			s.subagentCh.Push(&SubagentActivity{ToolUseID: owner, Events: at.events.Out(), SessionID: s.sessionID})
			return at // 首帧(子 agent 内部活动)要喂进这一路
		}
	}
	if s.active != nil {
		// 后台 subagent 活动轮要让位的三种情况:收到「后台型完成通知」(收尾后落到下方起
		// 自主续轮),收到另一个 subagent 的空闲活动帧(收尾后落到下方按新 owner 另开一轮),
		// 或收到主线帧**且确有 user Turn 在排队**(收尾后落到下方认领那一轮)。
		//
		// 第三条是 sess-2974:用户在活动轮开着时发新消息,CLI 为它起主线 init → 回答 →
		// result,这些帧 parent_tool_use_id 全是 null、owner 为空,旧规则不让位,于是整轮
		// 被喂进活动轮 —— 回答被消费方按 ParentToolCallID 过滤掉,result 收尾的还是活动轮,
		// user 那一轮的 activeTurn 永远留在 pendingTurns、ch 不 close,会话就此卡死。
		// 必须带 len(pendingTurns)>0 这个前提:空闲态 CLI 会自发重播 system:init(sess-2187),
		// 没有轮在排队时让位只会白白腰斩一轮正常的子 agent 活动。
		//
		// 没有轮排队时,主线 assistant 帧(startsExternalTurn)照样让位,落到下方开外部轮
		// (sess-4629):后台完成通知落在上一轮**轮内**时,CLI 收尾后自起下一轮,首帧只有
		// init(空闲到达被丢弃),子 agent 的内部帧又抢先开了活动轮。不让位的话这一轮的正文、
		// AskUserQuestion 与它的许可请求全被喂进活动轮、被消费方滤掉,CLI 却卡在等回答。
		// 判据与空闲态起外部轮同一条:init 仍然不算,它会被空手重播。
		owner := subagentOwnerID(f)
		yield := s.active.subagentToolUseID != "" &&
			(s.startsAutonomousTurnLocked(f) ||
				(owner != "" && owner != s.active.subagentToolUseID) ||
				(isMainThreadTurnFrame(f) && len(s.pendingTurns) > 0) ||
				len(s.queuedTurnStartLocked(f)) > 0 ||
				startsExternalTurn(f))
		if !yield {
			at := s.active
			s.sinkMu.Unlock()
			return at
		}
		done := s.active
		s.sinkMu.Unlock()
		s.finishActiveTurn(done) // 清 active 槽 + close 活动轮 ch/done
		s.sinkMu.Lock()
	}
	if s.startsAutonomousTurnLocked(f) {
		at := newActiveTurn(true)
		s.active = at
		auto := &AutoTurn{
			Events:    at.events.Out(),
			SessionID: s.sessionID,
			Trigger:   triggerBackgroundTask,
			CompletedTask: &CompletedBackgroundTask{
				ToolUseID: f.ToolUseID,
				TaskID:    f.TaskID,
				Status:    normalizeTaskStatus(f.Status),
				Summary:   f.Summary,
			},
		}
		if s.queueContestedLocked() {
			// 接下来这一轮回答的可能是排队消息而不是这个任务,等回执或正文来定。
			at.handoff = auto
			if ev, ok := parseSystemTask(f, s.sessionID); ok {
				at.completion = []Event{ev}
			}
			s.sinkMu.Unlock()
			return nil
		}
		s.sinkMu.Unlock()
		s.autoCh <- auto
		return nil
	}
	if uuids := s.queuedTurnStartLocked(f); len(uuids) > 0 {
		at := s.openQueuedTurnLocked(uuids)
		s.sinkMu.Unlock()
		return at
	}
	if waiting := s.waitingUserTurnLocked(); isInitFrame(f) && waiting != nil && waiting.uuid != "" && s.queue.head() != nil {
		// 这个 init 可能是 user Turn 的,也可能是排队消息那一轮的:先不认领,由回执来定
		// (routeReplay);等不到回执时,首帧正文照旧认领队首。
		s.sinkMu.Unlock()
		return nil
	}
	if !canStartUserTurn(f) {
		// status:"compacting" 例外:它是手动 /compact 轮的起步首帧 —— 既是子进程「正在压缩、
		// 还活着」的存活证据,又是该轮的进度信号。轮起步(active==nil)有 user Turn 排队时认领
		// 它并把进度喂进去:让 runtime 起步看门狗解除(否则大上下文压缩 >120s 会被误判卡死硬杀
		// 成 errStartupTimeout),前端也能显示「压缩中」。非阻塞 select 保住 canStartUserTurn 的
		// 「无资格帧不认领排队轮」不变量:确有排队轮才认领,没有则退回按会话级帧丢弃,
		// 不会把 readLoop 卡死在 <-pendingTurns 上。
		//
		// 恢复前奏的 task_notification 同理(sess-4295):--resume 重开时,CLI 在 init 之前补发
		// 「上个进程没跑完的后台任务」的 stopped 通知,它们不起自主续轮。
		// 前奏本就由正被唤醒的这一轮认领,通知随它交出去,派遣卡才翻得了终态;丢掉它,卡就
		// 永远停在「运行中」。
		if isCompactingStatusFrame(f) || isTaskNotificationFrame(f) {
			select {
			case at := <-s.pendingTurns:
				s.active = at
				s.sinkMu.Unlock()
				s.feedBoundaryInit(at)
				return at
			default:
			}
		}
		s.sinkMu.Unlock()
		return nil // 会话级帧,空闲到达无归属轮:不认领 user Turn slot
	}
	if owner := subagentOwnerID(f); owner != "" && isIdleBackgroundSubagentFrame(f) {
		at := newActiveTurn(true)
		at.subagentToolUseID = owner
		s.active = at
		s.sinkMu.Unlock()
		s.subagentCh.Push(&SubagentActivity{ToolUseID: owner, Events: at.events.Out(), SessionID: s.sessionID})
		return at // 与 AutoTurn 不同:首帧(子 agent 内部活动)要喂进活动轮
	}
	if isIdleBackgroundSubagentFrame(f) {
		s.sinkMu.Unlock()
		return nil // owner 取不到的兜底:仍按 Phase 1 丢弃,不卡读循环
	}
	s.sinkMu.Unlock()
	select {
	case at := <-s.pendingTurns: // user 轮起始:取队首(登记先于 stdin 写,故一定已在队)
		s.sinkMu.Lock()
		s.active = at
		s.sinkMu.Unlock()
		s.feedBoundaryInit(at)
		return at
	default:
	}
	// 空闲(没有任何 Turn 在途)。分两类:
	//
	//   - **主线 assistant 帧** → 子进程被 agentre 之外的东西叫醒、自己起了一轮
	//     (sess-3797)。它是真内容,丢掉就是整轮蒸发:转录里什么都没有、会话停在
	//     idle、派出去的子 agent 因此没有任何停止入口。开一条外部轮经 autoCh 吐出,
	//     首帧喂进去。
	//   - **其余** → 丢弃。这是「readLoop 永不阻塞在 pendingTurns 上」的最后一道保险,
	//     与 canStartUserTurn 白名单互补 —— 白名单挡的是 CLI 新增的会话级 system 子
	//     类型,这里挡的是白名单**内部**的帧被子进程在空闲态自发重播(sess-2187 的
	//     system{subtype:"init"})。
	if !startsExternalTurn(f) {
		return nil
	}
	at := newActiveTurn(true)
	s.sinkMu.Lock()
	s.active = at
	s.sinkMu.Unlock()
	s.autoCh <- &AutoTurn{
		Events:    at.events.Out(),
		SessionID: s.sessionID,
		Trigger:   triggerExternal,
	}
	return at // 与后台完成续轮不同:首帧(assistant 正文)要喂进这一轮
}

// startsExternalTurn 判定一帧是否有资格在**空闲态**开一条外部轮 —— 即「这一轮不是
// agentre 发起的,但它确实在跑」。
//
// 判据只取不带 parent_tool_use_id 的 assistant,刻意比 isMainThreadTurnFrame 更窄:
//
//   - **不取 system:init**。它是一轮的首帧不假,但子进程也会在空闲态自发重播它
//     (sess-2187:会话 cwd 下的 skill 目录被后台 subagent 改动,CLI 重新广播了一次
//     会话初始化)。据它起轮就造出一个等不到 result 的空轮 —— 会话长期停在 running
//     且毫无输出,还占住 active 槽,正是 sess-3504 踩过的形态。
//   - **不取 stream_event**。上一轮后台 subagent 的尾巴也会在空闲态漏出 stream_event。
//     代价是外部轮**首块**的逐 token 流失 —— 但紧随其后的那条 assistant 帧带着该块的
//     完整内容,转录不缺,后续帧全部落进已经开好的这一轮。
//   - **不取 user**。空闲态的 user 帧是工具结果回灌与 [Request interrupted by user]
//     一类的回声,不是「模型开始产出」的证据。
//
// 判据里没有任何「谁叫醒的」:今天已知的成因是别的 Claude 会话经 UDS 发来的消息
// (sess-3797),但那条消息本身不写进 stdout,宿主看不见,也不该假装看得见。
func startsExternalTurn(f rawFrame) bool {
	return f.Type == "assistant" && f.ParentToolUseID == ""
}

// unregisterPendingTurn 把一个已登记、但最终没能写进 stdin 的轮从 FIFO 里摘掉,
// 保持其余元素的顺序 —— 它的帧永远不会来,留在队里会被下一轮的首帧错配认领。
func (s *Session) unregisterPendingTurn(target *activeTurn) {
	keep := make([]*activeTurn, 0, cap(s.pendingTurns))
	for drained := false; !drained; {
		select {
		case at := <-s.pendingTurns:
			if at != target {
				keep = append(keep, at)
			}
		default:
			drained = true
		}
	}
	for _, at := range keep {
		s.pendingTurns <- at
	}
}

// dropUserTurn 放弃一个还没认领到帧的 user Turn:摘掉登记,并收掉它的出口。
func (s *Session) dropUserTurn(at *activeTurn) {
	s.unregisterPendingTurn(at)
	s.sinkMu.Lock()
	if s.userTurn == at {
		s.userTurn = nil
	}
	s.sinkMu.Unlock()
	at.finish()
}

// endIfUnanswered 在停止得到回执之后,收掉一个 CLI 始终没有回应的 user Turn。没有它,停止对这样
// 的一轮不起作用:CLI 此刻空闲就不会再给 result,这一轮要等到进程退出才结束(sess-5794)。
//
// 等 unansweredTurnBound 再收:CLI 可能刚取走这条消息,它的 init / result 紧跟在回执后面到。
func (s *Session) endIfUnanswered() {
	s.sinkMu.Lock()
	waiting := s.waitingUserTurnLocked()
	s.sinkMu.Unlock()
	if waiting == nil {
		return
	}
	go func() {
		select {
		case <-waiting.done:
			return
		case <-s.unansweredTurnExpired():
		}
		s.sinkMu.Lock()
		unanswered := s.waitingUserTurnLocked() == waiting
		s.sinkMu.Unlock()
		if unanswered {
			s.dropUserTurn(waiting)
		}
	}()
}

// feedBoundaryInit 把先到的 init 补给刚认领到帧的 user Turn。只有带编号的 Turn 会因为等
// 回执而错过它的 init。
func (s *Session) feedBoundaryInit(at *activeTurn) {
	if at.uuid != "" {
		s.deliver(at, s.boundaryInit, false)
		s.boundaryInit = nil
	}
}

// canStartUserTurn 判定一帧是否有资格认领一个排队中的 user Turn(pendingTurns 队首)。
//
// 这里刻意是**正向白名单**:只有「轮内容帧」——即 parseLine 会为其产出 turn 事件的
// 那几类 —— 才允许起一轮;其余一律不认领,空闲到达时直接丢弃。
//
//   - assistant / user / stream_event / result:一轮的正文与收尾。
//   - system{subtype:"init"}:每轮起手的会话初始化帧,通常就是一轮的首帧。
//   - system{subtype:"compact_boundary"}:压缩轮的正文帧(压缩轮首帧是
//     status:"compacting",见 isCompactingStatusFrame 的非阻塞认领)。
//
// 其余全部返回 false,含:control_response(control_request 的回执,已在 parseLine
// 按 request_id dispatch 给等待者)、system{subtype:"status"}(会话级状态推送)、
// 后台任务生命周期帧(task_started / task_updated / task_progress /
// background_tasks_changed / task_notification)、以及**任何未知的 system 子类型或
// 未知顶层类型**。
//
// 为什么是白名单而不是黑名单:这里原本是一张「非 turn 帧」黑名单,CLI 每加一个会话级
// 子类型就要手工补一个名字,补漏一次就是一次生产事故 —— 帧落到函数末尾的
// `<-s.pendingTurns` 上永久阻塞,readLoop 死掉,该 session 之后既收不到任何 CLI 输出
// (自主续轮再也浮不出来),也拿不到任何 control_request 回执(SetPermissionMode 永久
// 挂起 → 前端「发不出去」且无报错)。已经复发三次:
//
//	sess-429  (CLI 2.1.162 新增 task_updated)
//	sess-1535 (CLI 2.1.205 新增 background_tasks_changed)
//	sess-2014 (CLI 2.1.216 新增 post_turn_summary / task_summary / hook_* /
//	           session_state_changed)
//
// 反转成白名单后,默认行为从「阻塞」变成「丢弃」:CLI 将来再加新帧类型,最坏是少渲染
// 一条会话级状态,而不是整条会话卡死。
//
// 白名单**本身**并不足以保证不阻塞:sess-2187(CLI 2.1.220)漏的是白名单内部的
// system{subtype:"init"} —— 它确实通常是一轮的首帧,但 CLI 也会在 result 之后的空闲态
// 自发重播它(会话 cwd 下的 skill 目录被后台 subagent 改动时)。真正的兜底在
// currentTurn:认领 pendingTurns 改成非阻塞,空闲即丢弃。
func canStartUserTurn(f rawFrame) bool {
	switch f.Type {
	case "assistant", "user", "stream_event", "result":
		return true
	case "system":
		return f.Subtype == "init" || f.Subtype == "compact_boundary"
	}
	return false
}

// isCompactingStatusFrame 判定一帧是否是 status:"compacting" —— 手动 /compact(及自动
// 压缩)起步时 CLI 立刻推的进度帧。它虽属 system{subtype:"status"}(canStartUserTurn
// 为 false 的会话级帧),但在轮起步、有 user Turn 排队时必须由 currentTurn 认领该轮:
// 它是压缩进行中子进程仍存活的唯一信号,丢了会让 runtime 起步看门狗把一次正常的长压缩
// 误判为卡死。
func isCompactingStatusFrame(f rawFrame) bool {
	return f.Type == "system" && f.Subtype == "status" && f.Status == "compacting"
}

// isTaskNotificationFrame 判定一帧是否是 system{subtype:"task_notification"}。后台型完成
// 通知已在 currentTurn 里先行起自主续轮,走到 canStartUserTurn 之后的只剩其余形态(恢复
// 前奏里的 stopped 通知等)。
func isTaskNotificationFrame(f rawFrame) bool {
	return f.Type == "system" && f.Subtype == "task_notification"
}

// isIdleBackgroundSubagentFrame 判定一帧是否为「后台 subagent(run_in_background 的
// Agent/Task 工具)在空闲态(轮间)产生的内部活动」。这类帧既非后台型 task_notification
// (isBackgroundTaskNotification 已在 currentTurn 中先行认领、起自主续轮),又恰好是
// canStartUserTurn 放行的 assistant / user 帧,但同样不该认领一个排队的 user Turn ——
// 否则 readLoop 卡死在 <-pendingTurns 上,后台 subagent 完成的续轮永远读不到
// (与 sess-429 同类)。
//
// 真 CLI 2.1.185 抓帧实测:后台 subagent 起一轮后主 agent 即 result 收尾、会话转空闲,
// 子 agent 的内部子对话随后在空闲态实时流出。两类需要在此拦下:
//   - assistant / user 帧带 parent_tool_use_id:子 agent 内部 API 轮的文本 / 工具调用 /
//     工具结果。前台 subagent 的同类帧由 currentTurn 在 owner 属于当前主线轮 tool_use
//     时拦下、留给 active 轮(sess-3090);空闲到达者 / 上一轮后台 subagent 的交错帧才走旁路。
//   - 非后台型 task_notification:子 agent 内层 bash 完成通知(output_file 为空)等。后台
//     型(output_file 非空、无 subagent_type)已被 isBackgroundTaskNotification 先认领,
//     故走到这里的 task_notification 一律非后台型。
//
// 注意:Phase 1 止血仅丢弃这类帧;Phase 2(当前)改为经 subagentCh 路由进独立活动轮,
// 按 parent_tool_use_id 嵌套渲染回发起 subagent 的那张卡。
func isIdleBackgroundSubagentFrame(f rawFrame) bool {
	if (f.Type == "assistant" || f.Type == "user") && f.ParentToolUseID != "" {
		return true
	}
	return f.Type == "system" && f.Subtype == "task_notification"
}

// finishActiveTurn 收尾一轮:清 active 槽 + 收尾本轮(唤醒消费方 range 与 waiter)。
//
// 收尾的是**主线轮**(subagentToolUseID == "")时,与它并发的旁路活动轮一并收尾:主线一轮
// 结束即这批后台活动的天然分段点,消费方(subagent 卡片)据此结帐。subagent 若仍在跑,
// 下一帧会重新开一路 —— 与让位语义一致,不丢流(sess-2980)。
func (s *Session) finishActiveTurn(at *activeTurn) {
	s.sinkMu.Lock()
	if s.active == at {
		s.active = nil
	}
	if s.userTurn == at {
		s.userTurn = nil
	}
	var sides []*activeTurn
	if at.subagentToolUseID == "" && len(s.sideActivities) > 0 {
		sides = make([]*activeTurn, 0, len(s.sideActivities))
		for owner, side := range s.sideActivities {
			sides = append(sides, side)
			delete(s.sideActivities, owner)
		}
	}
	s.sinkMu.Unlock()
	at.finish()
	for _, side := range sides {
		side.finish()
	}
}

// shutdownReader 在 scanner 退出后收尾:打醒等 control_response 的调用方 + close
// 当前活跃轮 + 排空 pendingTurns(让各自 Turn 的 waiter 解除阻塞)+ close autoCh。
//
// readerDone 必须**第一个**关:后面几步会 close 一串 channel、可能触发调用方立刻
// 重试,让「回执不会再来」这个事实先对所有等待者可见,少一个中间态。
func (s *Session) shutdownReader() {
	close(s.readerDone)
	s.work.book.Close()
	s.sinkMu.Lock()
	at := s.active
	s.active = nil
	sides := make([]*activeTurn, 0, len(s.sideActivities))
	for owner, side := range s.sideActivities {
		sides = append(sides, side)
		delete(s.sideActivities, owner)
	}
	s.sinkMu.Unlock()
	var unclaimed *AutoTurn // 还没交出的一轮:CLI 已经取走它的消息,要让消费方知道
	if at != nil {
		unclaimed = at.handoff
		at.release()
		at.finish()
	}
	for _, side := range sides { // 与主线并发的旁路活动轮同样要唤醒消费方
		side.finish()
	}
	for {
		select {
		case p := <-s.pendingTurns:
			p.finish()
		default:
			if unclaimed != nil {
				s.autoCh <- unclaimed
			}
			close(s.autoCh)
			s.subagentCh.Close()
			if s.sessionEventsCh != nil {
				s.sessionEventsCh.Close()
			}
			return
		}
	}
}

// rememberExitErr 写到 lastErr，多次写以第一次为准（首因优先 —— 后续路径多半
// 是 broken pipe 这种 derivative error）。
func (s *Session) rememberExitErr(err error) {
	if err == nil {
		return
	}
	s.lastErr.CompareAndSwap(nil, &err)
}

// ExitErr 子进程已退出时返其分类后的退出错误（含 ErrSessionNotFound）；
// 还活着或 exit 0 + 无 stderr 命中 → 返 nil。
//
// 优先读 Session.lastErr（首次检测点的真错），fallback 到 proc.exitErrIfDone
// 拿当前快照。runtime 层 0-frame fallback 用它替换通用 StopErr 消息。
func (s *Session) ExitErr() error {
	if v := s.lastErr.Load(); v != nil {
		if pe, ok := v.(*error); ok && pe != nil {
			return *pe
		}
	}
	if s.proc == nil {
		return nil
	}
	return s.proc.exitErrIfDone()
}

// parseLine 是 frameDecoder.decodeLine 的"无状态副本"——session 多轮场景下不能
// 用 frameDecoder.done 把 reader 钉死。返回 (events, isResult)。
func (s *Session) parseLine(line []byte) ([]Event, bool) {
	f, err := decodeRawFrame(line)
	if err != nil {
		return nil, false
	}
	return s.parseFrame(line, f)
}

func decodeRawFrame(line []byte) (rawFrame, error) {
	var f rawFrame
	err := json.Unmarshal(line, &f)
	return f, err
}

// parseFrame 翻译已解码的帧;line 仅供 control_* 帧按各自 schema 再取内层字段。
func (s *Session) parseFrame(line []byte, f rawFrame) ([]Event, bool) {
	s.usage.observe(f)
	switch f.Type {
	case "system":
		if f.Subtype == "init" {
			s.noteSessionID(f.SessionID)
			if f.Model != "" {
				s.model = f.Model
			}
			s.noteCLI(f)
			started := s.usage.start(s.sessionID)
			if f.Model != "" || f.Cwd != "" {
				return append([]Event{{Kind: EventInit, SessionID: s.sessionID, Model: f.Model, Cwd: f.Cwd}}, started...), false
			}
			return started, false
		}
		if ev, ok := modelFallbackEvent(f, s.sessionID, s.model); ok {
			if s.model != "" {
				s.usage.switchedFrom = append(s.usage.switchedFrom, s.model)
			}
			// 本轮剩下的内容由新模型答完,Done 要报它,不能还是 init 帧那个。
			s.model = ev.Model
			return []Event{ev}, false
		}
		if ev, ok := parseSystemTask(f, s.sessionID); ok {
			return []Event{ev}, false
		}
		// system{subtype:"status",...} — CLI 通报会话级状态。两个独立维度,允许同一帧同时填:
		//   - permissionMode: mode 变化 (主动 set_permission_mode 回执 / 被动 ExitPlanMode 切换)
		//   - status: 运行态字符串 ("compacting" 等)
		// 两者都空 → 静默忽略 (前向兼容,可能是 CLI 引入了新字段)。
		if f.Subtype == "status" {
			return statusEvents(s.sessionID, f), false
		}
		if f.Subtype == "session_title_changed" {
			s.noteSessionID(f.SessionID)
			if title := strings.TrimSpace(f.Title); title != "" && s.sessionEventsCh != nil {
				s.sessionEventsCh.Push(Event{
					Kind:      EventSessionTitleChanged,
					SessionID: s.sessionID,
					Text:      title,
				})
			}
			return nil, false
		}
		return nil, false
	case "prompt_suggestion":
		s.noteSessionID(f.SessionID)
		if suggestion := strings.TrimSpace(f.Suggestion); suggestion != "" && s.sessionEventsCh != nil {
			s.sessionEventsCh.Push(Event{
				Kind:      EventPromptSuggestion,
				SessionID: s.sessionID,
				Text:      suggestion,
			})
		}
		return nil, false
	case "assistant":
		// isApiErrorMessage:true —— CLI 合成的 API 错误帧(model:"<synthetic>"),不是模型
		// 正文。翻成 EventError 走上层 stopErr → error_text → 独立 ErrorCard,不拼进文本
		// block(见 sess-2153)。非终结:turn 结束仍由随后的 result 帧驱动。
		if f.apiError() {
			if ev, ok := apiErrorEvent(f, s.sessionID); ok {
				s.sawError = true
				return []Event{ev}, false
			}
		}
		events, usage := parseAssistantContentWithUsage(f.Message, s.sessionID, f.ParentToolUseID, f.apiError(), &s.partials)
		// 仅记录主 agent 帧的 usage：parent_tool_use_id != "" 的帧来自 Task/Agent
		// subagent 内部 API call，那是独立 Anthropic 会话（自己的 system prompt /
		// context window），用它的用量覆盖主 agent 的会让进度条骤降到 subagent 的
		// 小上下文，明显错。
		//
		// 额外:--include-partial-messages 模式下 CLI 把每次 API call 的真实 usage
		// 放在 stream_event message_delta 上,随后这条 merged assistant 帧的
		// usage 字段是 message_start 状态的 0 拷贝。zero-clobber guard:全 0 视为
		// "没新信息",不要覆盖已经从 stream_event 抓到的真值。
		if usage != nil && f.ParentToolUseID == "" && !isZeroUsage(usage) &&
			!s.partials.placeholderUsage(assistantMessageID(f.Message)) {
			s.lastAssistantUsage = usage
			// 每个主 agent 帧附加一条 EventUsage，让上层在 turn 内实时刷新
			// 「已用上下文」。EventDone 仍按 resolveDoneUsage 兜底，不变。
			events = append(events, Event{
				Kind:      EventUsage,
				SessionID: s.sessionID,
				Usage: provider.Usage{
					PromptTokens:        usage.InputTokens,
					CompletionTokens:    usage.OutputTokens,
					CachedTokens:        usage.CacheReadInputTokens,
					CacheCreationTokens: usage.CacheCreationInputTokens,
				},
			})
		}
		if f.ParentToolUseID == "" {
			events = append(events, s.usage.note(s.modelCallsOfAssistant(f.Message))...)
		}
		return events, false
	case "stream_event":
		return s.usage.note(s.parseStreamEvent(f)), false
	case "user":
		return parseUserContent(f.Message, s.sessionID, f.ParentToolUseID, f.toolUseResult()), false
	case "result":
		s.noteSessionID(f.SessionID)
		ev := Event{Kind: EventDone, SessionID: s.sessionID, Model: s.model}
		ev.Usage = resolveDoneUsage(s.lastAssistantUsage, f.Usage)
		events := s.usage.note(s.modelCalls.endTurn(s.sessionID))
		events = append(events, s.usage.reading(f, s.sessionID, s.model)...)
		errEv, hasErr := resultErrorEvent(f, s.sessionID, s.sawError)
		// 当前 turn 结束，下一轮重新累积 lastAssistantUsage / 增量正文账本 /
		// 「这一轮报过错了没有」。
		s.lastAssistantUsage = nil
		s.partials.reset()
		s.sawError = false
		if hasErr {
			// 错误在前、Done 在后:Done 是「这一轮到此为止」的信号。
			return append(events, errEv, ev), true
		}
		return append(events, ev), true
	case "control_response":
		// 路由给在 ctrlPending 上等的 Interrupt 调用者；不产生 Event。
		// 解 request_id 失败 / 没有匹配的等待者 → 直接丢，下游 Interrupt 会
		// 因 ctx 超时返回 ctx.Err。
		s.dispatchControlResponse(line)
		return nil, false
	case "control_request":
		// claude → host：can_use_tool 许可请求。把 ControlRequestEvent 塞到
		// 主 Event 流，runtime 层异步处理（解析 input、emit EventAskUserQuestion、
		// 等用户答完后 Session.RespondToControl 回写）。
		if ev, ok := parseControlRequest(line); ok {
			return []Event{{Kind: EventControlRequest, SessionID: s.sessionID, ControlRequest: ev}}, false
		}
		return nil, false
	case "control_cancel_request":
		if id := parseControlCancel(line); id != "" {
			return []Event{{Kind: EventControlCancel, SessionID: s.sessionID, CanceledRequestID: id}}, false
		}
		return nil, false
	}
	return nil, false
}

// dispatchControlResponse 按 request_id 投递 control_response 给 ctrlPending
// 上的等待者。frame schema（实测 Claude CLI 2.1.145 + SDK 0.1.77，
// request_id 在 response **内层**，不是顶层）：
//
//	{"type":"control_response","response":{"subtype":"success"|"error","request_id":"...","error":"..."}}
func (s *Session) dispatchControlResponse(line []byte) {
	resp, reqID, ok := parseControlResponse(line)
	if !ok {
		return
	}
	s.ctrlMu.Lock()
	ch := s.ctrlPending[reqID]
	onReply := s.ctrlOnReply[reqID]
	delete(s.ctrlOnReply, reqID)
	s.ctrlMu.Unlock()
	if onReply != nil && resp.Subtype == "success" {
		onReply(resp)
	}
	if ch == nil {
		return
	}
	select {
	case ch <- resp:
	default:
	}
}

// parseControlResponse 拆 control_response 帧；返回 (response payload, request_id, ok)。
// 与真 CLI 对齐：request_id 在 response 内层。空 request_id 视为无效。
func parseControlResponse(line []byte) (controlResponse, string, bool) {
	var f struct {
		Response struct {
			Subtype   string          `json:"subtype"`
			RequestID string          `json:"request_id"`
			Error     string          `json:"error,omitempty"`
			Response  json.RawMessage `json:"response,omitempty"`
		} `json:"response"`
	}
	if err := json.Unmarshal(line, &f); err != nil || f.Response.RequestID == "" {
		return controlResponse{}, "", false
	}
	return controlResponse{Subtype: f.Response.Subtype, Error: f.Response.Error, Response: f.Response.Response}, f.Response.RequestID, true
}

// Interrupt 写一帧 control_request{subtype:"interrupt"} 让 CLI 软中断当前 turn。
// CLI 会回一帧 control_response 标 success / error，本方法阻塞等这条回执（或 ctx
// 取消 / 子进程收尾 / interruptAckBound 超时）。中断成功后 CLI 还会发一个 result 帧
// （subtype 通常是 "interrupted" /
// "error_during_execution"）让正在 drain 的 Turn 自然返 done —— **子进程保留**，
// 下一轮可以直接复用同一个 Session。
//
// ack 等待有界（interruptAckBound=500ms）：CLI 不回执（卡在别的处理上）时超时返回
// ErrInterruptPending —— 帧已写、中断在途，CLI 处理到后会自然收尾；调用方应把它视
// 为「中断已下发」而非失败，不得因此杀子进程。
//
// 调用约束：可以和 Turn 并发调用（stdinMu 只在写帧期间持有，turnMu 不参与）。
// Close 之后调返错。同一个 Session 并发多次 Interrupt 不冲突（各自 request_id）
// 但意义不大 —— CLI 一时刻只一个 turn。
func (s *Session) Interrupt(ctx context.Context) error {
	s.stdinMu.Lock()
	if s.closed {
		s.stdinMu.Unlock()
		return errors.New("claudecode: session closed")
	}
	reqID := newControlRequestID()
	ch := make(chan controlResponse, 1)
	s.ctrlMu.Lock()
	if s.ctrlPending == nil {
		s.ctrlPending = map[string]chan controlResponse{}
	}
	s.ctrlPending[reqID] = ch
	s.ctrlMu.Unlock()

	frame := map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    map[string]any{"subtype": "interrupt"},
	}
	enc, mErr := json.Marshal(frame)
	if mErr != nil {
		s.stdinMu.Unlock()
		s.forgetControlRequest(reqID)
		return mErr
	}
	if _, err := fmt.Fprintf(s.proc.stdin, "%s\n", enc); err != nil {
		s.stdinMu.Unlock()
		s.forgetControlRequest(reqID)
		return err
	}
	s.stdinMu.Unlock()

	defer s.forgetControlRequest(reqID)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.readerDone:
		return s.controlRequestAbortedErr("interrupt")
	case <-time.After(interruptAckBound):
		// CLI 不回执：中断帧已写、在途，CLI 处理到后 readLoop 会 dispatch 迟到的
		// control_response / result 让本轮自然收尾。有界返回独立哨兵，不无界挂死。
		return ErrInterruptPending
	case resp := <-ch:
		if resp.Subtype != "success" {
			if resp.Error != "" {
				return fmt.Errorf("claudecode: interrupt rejected: %s", resp.Error)
			}
			return fmt.Errorf("claudecode: interrupt rejected (subtype=%q)", resp.Subtype)
		}
		return nil
	}
}

// StopTask 写一帧 control_request{subtype:"stop_task", task_id:…} 让 CLI 停掉某个
// 具体的后台任务(run_in_background Bash / subagent),而非中断整个 turn —— 后台任务
// 在 turn 结束后仍存活,常驻 readLoop 在轮间照样 dispatch control_response(见
// SetPermissionMode 注释),所以空闲态也能停。CLI 停掉任务后会另发一帧后台型
// task_notification(status cancelled/failed),经既有自主续轮把 subagent_state 翻终态。
//
// 调用约束同 Interrupt:与 Turn 可并发(只持 stdinMu 写帧);Close 后返错。
// CLI 若回执 not_found / not_running(任务已自然结束/竞态)视为幂等成功返 nil。
func (s *Session) StopTask(ctx context.Context, taskID string) error {
	s.stdinMu.Lock()
	if s.closed {
		s.stdinMu.Unlock()
		return errors.New("claudecode: session closed")
	}
	reqID := newControlRequestID()
	ch := make(chan controlResponse, 1)
	s.ctrlMu.Lock()
	if s.ctrlPending == nil {
		s.ctrlPending = map[string]chan controlResponse{}
	}
	s.ctrlPending[reqID] = ch
	s.ctrlMu.Unlock()

	frame := map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    map[string]any{"subtype": "stop_task", "task_id": taskID},
	}
	enc, mErr := json.Marshal(frame)
	if mErr != nil {
		s.stdinMu.Unlock()
		s.forgetControlRequest(reqID)
		return mErr
	}
	if _, err := fmt.Fprintf(s.proc.stdin, "%s\n", enc); err != nil {
		s.stdinMu.Unlock()
		s.forgetControlRequest(reqID)
		return err
	}
	s.stdinMu.Unlock()

	defer s.forgetControlRequest(reqID)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.readerDone:
		return s.controlRequestAbortedErr("stop_task")
	case <-time.After(interruptAckBound):
		// 与 Interrupt 同款有界：stop_task 帧已写、在途，CLI 停掉任务后会另发
		// task_notification 收尾。超时返回 ErrInterruptPending，不无界挂死。
		return ErrInterruptPending
	case resp := <-ch:
		return stopTaskResponseErr(resp)
	}
}

// stopTaskResponseErr 把 control_response 翻成 StopTask 返回错误。subtype=="success"
// → nil;CLI 报 not_found / not_running 表示任务已不在跑,当幂等成功;其它 subtype
// 带原始 error 文本以便排查。
func stopTaskResponseErr(resp controlResponse) error {
	if resp.Subtype == "success" {
		return nil
	}
	if strings.Contains(resp.Error, "not_found") || strings.Contains(resp.Error, "not_running") {
		return nil
	}
	if resp.Error != "" {
		return fmt.Errorf("claudecode: stop_task rejected: %s", resp.Error)
	}
	return fmt.Errorf("claudecode: stop_task rejected (subtype=%q)", resp.Subtype)
}

// controlRequestAbortedErr 给「readLoop 已收尾、回执不可能再来」的等待者一个明确
// 错误。带上 ExitErr 的首因(ErrSessionNotFound / 非 0 退出等),让上层能 errors.Is
// 判定并给用户人话提示 —— 而不是静默挂到天荒地老。
func (s *Session) controlRequestAbortedErr(subtype string) error {
	if err := s.ExitErr(); err != nil {
		return fmt.Errorf("claudecode: %s aborted, session ended: %w", subtype, err)
	}
	return fmt.Errorf("claudecode: %s aborted: session ended before control_response", subtype)
}

func (s *Session) forgetControlRequest(reqID string) {
	s.ctrlMu.Lock()
	delete(s.ctrlPending, reqID)
	s.ctrlMu.Unlock()
}

// validPermissionModes 是 claude --permission-mode 接受的全集。运行时切换走
// control_request{set_permission_mode} 也用同一组取值。
var validPermissionModes = map[string]struct{}{
	"default":           {},
	"acceptEdits":       {},
	"plan":              {},
	"bypassPermissions": {},
}

// SetPermissionMode 写一帧 control_request{subtype:"set_permission_mode"} 让 CLI
// 切换 permission mode，对齐 Claude TUI 的 Shift+Tab 行为 —— 包括 Turn 在飞时
// 用户点击 mode pill 的场景。
//
// 调用约束：
//   - mode 必须在 {default, acceptEdits, plan, bypassPermissions} 之中，否则
//     直接返错，不发任何帧。
//   - Close 之后调用返错。
//   - 可在 Turn 期间并发调用（与 Interrupt 同模型）—— 写帧只持 stdinMu；等
//     control_response 走 ctrlPending channel，由 Turn goroutine 的 scanner
//     reader 通过 parseLine.dispatchControlResponse 路由回来。Turn 之间调用
//     则用 TryLock 抢 turnMu 自己 drain 一次 scanner（避免 Turn 不在场时
//     channel 永远等不到 dispatcher）。
//
// CLI 在 set_permission_mode 之后还会发 system{subtype:"status",permissionMode:...}
// 帧；同 ExitPlanMode 路径，会被 parseLine 抬成 EventPermissionModeChanged
// 让上层把 DB / UI mode 同步到 CLI 实际状态。
func (s *Session) SetPermissionMode(ctx context.Context, mode string) error {
	if _, ok := validPermissionModes[mode]; !ok {
		return fmt.Errorf("claudecode: invalid permission mode %q (want default|acceptEdits|plan|bypassPermissions)", mode)
	}

	s.stdinMu.Lock()
	if s.closed {
		s.stdinMu.Unlock()
		return errors.New("claudecode: session closed")
	}
	reqID := newControlRequestID()
	ch := make(chan controlResponse, 1)
	s.ctrlMu.Lock()
	if s.ctrlPending == nil {
		s.ctrlPending = map[string]chan controlResponse{}
	}
	s.ctrlPending[reqID] = ch
	s.ctrlMu.Unlock()

	frame := map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    map[string]any{"subtype": "set_permission_mode", "mode": mode},
	}
	enc, mErr := json.Marshal(frame)
	if mErr != nil {
		s.stdinMu.Unlock()
		s.forgetControlRequest(reqID)
		return mErr
	}
	if _, err := fmt.Fprintf(s.proc.stdin, "%s\n", enc); err != nil {
		s.stdinMu.Unlock()
		s.forgetControlRequest(reqID)
		return err
	}
	s.stdinMu.Unlock()

	defer s.forgetControlRequest(reqID)

	// 持久 readLoop 一直在 drain scanner,control_response 一定被 dispatch 到 ch
	// (不论此刻有没有 user turn 在飞),这里只需等 ch / readerDone / ctx —— 不再需要
	// 在 Turn 不在场时自己 TryLock turnMu drain scanner(那会和 readLoop 抢同一个
	// scanner)。readerDone 是必须的第三条腿:reader 一走就没人 dispatch 回执了,
	// 只等 ch 与一个无 deadline 的 ctx = 永久静默挂起。
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.readerDone:
		return s.controlRequestAbortedErr("set_permission_mode")
	case resp := <-ch:
		return setPermissionModeResponseErr(resp)
	}
}

// setPermissionModeResponseErr 把 control_response 翻译成 SetPermissionMode 的
// 返回错误。subtype=="success" → nil；其它 subtype 带原始 error 文本以便排查。
func setPermissionModeResponseErr(resp controlResponse) error {
	if resp.Subtype == "success" {
		return nil
	}
	if resp.Error != "" {
		return fmt.Errorf("claudecode: set_permission_mode rejected: %s", resp.Error)
	}
	return fmt.Errorf("claudecode: set_permission_mode rejected (subtype=%q)", resp.Subtype)
}

// sendControlRequest 向 CLI 写一帧 control_request 并等待对应 request_id 的 control_response。
func (s *Session) sendControlRequest(ctx context.Context, subtype string, request map[string]any) (controlResponse, error) {
	return s.controlRoundTrip(ctx, subtype, request, nil, nil)
}

// controlRoundTrip 是 sendControlRequest 的完整形态。bound 先到则返回 ErrInterruptPending
// (nil = 不设上界);onReply 由 readLoop 在收到成功回执时调用,晚到的回执也算。
func (s *Session) controlRoundTrip(
	ctx context.Context, subtype string, request map[string]any, bound <-chan time.Time, onReply func(controlResponse),
) (controlResponse, error) {
	s.stdinMu.Lock()
	if s.closed {
		s.stdinMu.Unlock()
		return controlResponse{}, errors.New("claudecode: session closed")
	}
	reqID := newControlRequestID()
	ch := make(chan controlResponse, 1)
	s.ctrlMu.Lock()
	if s.ctrlPending == nil {
		s.ctrlPending = map[string]chan controlResponse{}
	}
	s.ctrlPending[reqID] = ch
	if onReply != nil {
		if s.ctrlOnReply == nil {
			s.ctrlOnReply = map[string]func(controlResponse){}
		}
		s.ctrlOnReply[reqID] = onReply
	}
	s.ctrlMu.Unlock()

	frame := map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    request,
	}
	enc, mErr := json.Marshal(frame)
	if mErr != nil {
		s.stdinMu.Unlock()
		s.forgetControlRequest(reqID)
		return controlResponse{}, mErr
	}
	if _, err := fmt.Fprintf(s.proc.stdin, "%s\n", enc); err != nil {
		s.stdinMu.Unlock()
		s.forgetControlRequest(reqID)
		return controlResponse{}, err
	}
	s.stdinMu.Unlock()

	defer s.forgetControlRequest(reqID)
	select {
	case <-ctx.Done():
		return controlResponse{}, ctx.Err()
	case <-s.readerDone:
		return controlResponse{}, s.controlRequestAbortedErr(subtype)
	case <-bound:
		return controlResponse{}, ErrInterruptPending
	case resp := <-ch:
		return resp, nil
	}
}

// rejectedControlErr 把非 success 的回执翻成错误。
func rejectedControlErr(subtype string, resp controlResponse) error {
	if resp.Subtype == "success" {
		return nil
	}
	if resp.Error != "" {
		return fmt.Errorf("claudecode: %s rejected: %s", subtype, resp.Error)
	}
	return fmt.Errorf("claudecode: %s rejected (subtype=%q)", subtype, resp.Subtype)
}

// RenameSession 写一帧 control_request{subtype:"rename_session"} 同步会话标题到 CLI。
func (s *Session) RenameSession(ctx context.Context, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return errors.New("claudecode: rename_session requires non-empty title")
	}
	resp, err := s.sendControlRequest(ctx, "rename_session", map[string]any{
		"subtype": "rename_session",
		"title":   title,
		"source":  "host",
	})
	if err != nil {
		return err
	}
	if resp.Subtype == "success" {
		return nil
	}
	if resp.Error != "" {
		return fmt.Errorf("claudecode: rename_session rejected: %s", resp.Error)
	}
	return fmt.Errorf("claudecode: rename_session rejected (subtype=%q)", resp.Subtype)
}

// GenerateSessionTitle 写一帧 control_request{subtype:"generate_session_title"} 请 CLI
// 原生生成会话短标题。只要结果:persist=true 时 CLI 看的是会话自己的状态而不是描述 —— 首条
// 消息太短的会话直接回空,用户改过名的会话交回旧名字(2.1.357 实测)。要写进 CLI 用 RenameSession。
func (s *Session) GenerateSessionTitle(ctx context.Context, description string) (string, error) {
	req := map[string]any{
		"subtype": "generate_session_title",
		"persist": false,
	}
	if desc := strings.TrimSpace(description); desc != "" {
		req["description"] = desc
	}
	resp, err := s.sendControlRequest(ctx, "generate_session_title", req)
	if err != nil {
		return "", err
	}
	if resp.Subtype != "success" {
		if resp.Error != "" {
			return "", fmt.Errorf("claudecode: generate_session_title rejected: %s", resp.Error)
		}
		return "", fmt.Errorf("claudecode: generate_session_title rejected (subtype=%q)", resp.Subtype)
	}
	var payload struct {
		Title string `json:"title"`
	}
	if len(resp.Response) > 0 {
		if err := json.Unmarshal(resp.Response, &payload); err != nil {
			return "", fmt.Errorf("claudecode: decode generate_session_title response: %w", err)
		}
	}
	title := strings.TrimSpace(payload.Title)
	if title == "" {
		return "", errors.New("claudecode: generate_session_title returned empty title")
	}
	return title, nil
}

// newControlRequestID 生成 v4 UUID 作 request_id。crypto/rand 失败时退到
// 时间戳兜底（不破坏唯一性 —— Interrupt 调频极低）。
func newControlRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("req-%d", len(b))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Exited 在这个会话背后的 CLI 子进程退出(被回收)后关闭。宿主据此判断进程已不在:事件流
// 关了不等于进程退出。读循环先把进程退出前写出的帧读完,进程才算被回收。
func (s *Session) Exited() <-chan struct{} {
	if s == nil || s.proc == nil {
		return nil
	}
	return s.proc.exit
}

// PID 交出这个会话背后的 CLI 子进程号,进程已退时为 0。排查用:把机器上的 claude
// 进程和界面上的会话对上。
func (s *Session) PID() int {
	if s == nil {
		return 0
	}
	return s.proc.pid()
}

// Kill 硬杀子进程（SIGKILL），用于 Close / Terminate 之外要立刻收掉进程的场景（如池的
// 兜底：CLI 卡在 MCP 初始化、阻塞在 socket 上、不读 stdin）。SIGKILL 不可
// 被忽略 → 子进程死亡 → reaper 关 stdout pipe → readLoop 拿 EOF → shutdownReader
// 收尾所有未决轮，等在 Turn channel 上的消费方解阻塞。重入安全。
func (s *Session) Kill() {
	s.stdinMu.Lock()
	s.closed = true
	s.stdinMu.Unlock()
	s.killOnce.Do(s.proc.kill)
	s.removeSettings()
}

// Close 平时关闭:关 stdin,等 3 秒让 CLI 自己退出;没退出就发 SIGTERM,再最多等
// 5 秒,仍没退出就强杀整个进程组(见 process.shutdown)。stdout 一直读到进程退出,
// 退出前写出的帧照常投递。重入安全：多次调用只第一次生效。
func (s *Session) Close(ctx context.Context) error {
	s.stdinMu.Lock()
	if s.closed {
		s.stdinMu.Unlock()
		s.removeSettings()
		return nil
	}
	s.closed = true
	s.stdinMu.Unlock()
	defer s.removeSettings()
	return s.proc.shutdown(ctx, true)
}

func (s *Session) removeSettings() {
	s.cleanupSettingsOnce.Do(func() {
		if s.cleanupSettings != nil {
			s.cleanupSettings()
		}
	})
}

// parseAssistantContentWithUsage 把 assistant 帧 inner message 解码成 Event 列表，
// 同时返回 inner message.usage（本次 API call 的 per-call 用量）。
//
// parentToolUseID 对应原始帧顶层的 parent_tool_use_id；主 agent 自己的帧传 ""；
// subagent 内部帧透传外层 Agent.tool_use_id。
//
// isAPIErrorMessage 对应原始帧顶层的 isApiErrorMessage，是判定该帧是否为 CLI 合成
// API 错误帧的权威标志（见下方模型解析处的用法），调用方需原样透传 rawFrame 上的值。
//
// 返回的 *rawUsage == nil 表示这一帧没带 usage 字段（老 CLI 或简化 stub）；
// 调用方据此跟踪"最后一次 per-call 用量"以正确计算上下文窗口占用，参见
// [resolveDoneUsage]。
// parseStreamEvent 处理 type=stream_event 帧。--include-partial-messages 模式
// 下,CLI 把每次内部 API call 的 Anthropic SSE delta 包成这种帧推到 STDOUT。
// 我们只关心 event.type == message_delta 上挂的 usage —— 那是本次 API call
// 的最终 per-call 用量,GLM / openrouter 等 provider 经 gateway 走时这是唯一
// 可信来源(随后 merged assistant 帧的 usage 是 0 占位)。
//
// 其它子类型(message_start / content_block_* / message_stop)目前不消费 —— 内容
// 仍由 merged assistant 帧承载,parser 不需要重复解。
//
// subagent 过滤:沿用 assistant 帧的语义,parent_tool_use_id != "" 的 stream_event
// 来自 Task/Agent 子会话,其 message_delta usage 不能影响主 agent 的进度条。
func (s *Session) parseStreamEvent(f rawFrame) []Event {
	return parseStreamEventFrame(f, s.sessionID, s.model, &s.partials, &s.modelCalls, func(u *rawUsage) {
		s.lastAssistantUsage = u
	})
}

// modelCallsOfAssistant 见 modelCalls.onAssistant。走流式的调用已经在 stream_event 上记过,
// 绝大多数帧在这里只解出 message id 就返回。
func (s *Session) modelCallsOfAssistant(raw json.RawMessage) []Event {
	if s.modelCalls.known[assistantMessageID(raw)] {
		return nil
	}
	var m rawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return s.modelCalls.onAssistant(m, s.sessionID, s.model)
}

// isZeroUsage 判定一份 rawUsage 是否四项全 0。用于 zero-clobber guard:
// stream_event message_delta 写过的真值,不能被随后 merged assistant 帧的全 0
// usage 打回 0。
func isZeroUsage(u *rawUsage) bool {
	if u == nil {
		return true
	}
	return u.InputTokens == 0 && u.OutputTokens == 0 &&
		u.CacheReadInputTokens == 0 && u.CacheCreationInputTokens == 0
}

// apiErrorEvent 把 CLI 的 isApiErrorMessage:true 合成 assistant 帧翻成 EventError。
//
// 文本取 message.content 里第一个非空 text block(即 "API Error: ..." 提示);缺失时
// 用顶层 error 分类码(f.ErrorField)兜底。两个 decoder —— Session.parseLine 与
// frameDecoder.decodeLine —— 共用本函数,避免平行副本漂移。返回 (Event{}, false)
// 表示这帧没有可用文本,调用方回退到正常 assistant 解析(不吞帧)。
func apiErrorEvent(f rawFrame, sid string) (Event, bool) {
	text := firstAssistantText(f.Message)
	if text == "" {
		text = f.errorCode()
	}
	if text == "" {
		return Event{}, false
	}
	return Event{Kind: EventError, SessionID: sid, Err: &APIError{Text: text, Code: f.errorCode()}}, true
}

// resultErrorEvent 把 result 帧自己声明的失败翻成一条 EventError。
//
// 终态帧的 `subtype` 在出错时**照样是 "success"**(实测 CLI 2.1.224:subtype=success
// + is_error=true + terminal_reason=api_error + api_error_status=403),所以这一轮成
// 没成只有 `is_error` 说了算。正文取 `result`,缺失时用顶层 error 分类码兜底。
//
// 这是第二道网,不是主路:正常情况下合成错误帧已经在前面翻成 EventError 了,
// `sawError` 为真时这里不再放一条 —— 同一句话在转录里出现两次比不出现更糟。
// 留着它是因为第一道网靠的是 CLI 顶层标志的拼法,而那个拼法**已经变过一次**。
//
// 正文有三处可能:`result` 正文、顶层 `error` 分类码、`errors` 数组。三处都空才
// 认输 —— 少看一处,那一类失败就静默成一轮空回答(见 Errors 字段注释)。
//
// 分类:`result` 帧说的可能是「要恢复 / 派生的源会话已不存在」(真实 CLI 在
// `--resume <missing> --fork-session` 时回 `errors:["No conversation found with
// session ID: …"]`,与 stderr 同一句话、只是先到)。这条事实由 isSessionNotFoundText
// 与 classifyStderr 共用:命中时 Err 仍带原文,同时 errors.Is 命中 ErrSessionNotFound,
// 上层才能把分支首轮失败说成「原对话的 CLI 会话已不存在」。
func resultErrorEvent(f rawFrame, sid string, sawError bool) (Event, bool) {
	if !f.IsError || sawError {
		return Event{}, false
	}
	// 三个候选位置一次取出:第一个非空的当正文,分类则在三处里任找一处。
	candidates := []string{f.resultText(), f.errorCode(), f.errorsText()}
	text := ""
	for _, candidate := range candidates {
		if candidate != "" {
			text = candidate
			break
		}
	}
	if text == "" {
		return Event{}, false
	}
	err := &APIError{Text: text, Code: f.errorCode()}
	if isSessionNotFoundText(candidates...) {
		// 两个 sentinel 都要命中:ErrSessionNotFound 给「源会话已不存在」的分类,
		// ErrAPIError 是这条通道既有的分类,不能因为分清来源就丢掉。
		return Event{Kind: EventError, SessionID: sid, Err: fmt.Errorf("%w: %w", ErrSessionNotFound, err)}, true
	}
	return Event{Kind: EventError, SessionID: sid, Err: err}, true
}

// firstAssistantText 返回 assistant message.content 里第一个非空 text block 的文本;
// 没有则返回空串。
func firstAssistantText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m rawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, c := range m.Content {
		if c.Type == "text" && c.Text != "" {
			return c.Text
		}
	}
	return ""
}

func parseAssistantContentWithUsage(
	raw json.RawMessage, sid, parentToolUseID string, isAPIErrorMessage bool, partials *partialText,
) ([]Event, *rawUsage) {
	if len(raw) == 0 {
		return nil, nil
	}
	var m rawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil
	}
	out := make([]Event, 0, len(m.Content))
	for _, c := range m.Content {
		switch c.Type {
		case "text":
			// 这一段已经按 text_delta 逐帧流过就跳过,否则转录里同一段话出现两遍。
			if c.Text == "" || partials.streamedText(m.ID) {
				continue
			}
			out = append(out, Event{Kind: EventTextDelta, SessionID: sid, Text: c.Text, ParentToolUseID: parentToolUseID})
		case "thinking":
			if c.Thinking == "" || partials.streamedThinking(m.ID) {
				continue
			}
			out = append(out, Event{Kind: EventThinkingDelta, SessionID: sid, Text: c.Thinking, ParentToolUseID: parentToolUseID})
		case "tool_use":
			out = append(out, Event{
				Kind:            EventPreToolUse,
				SessionID:       sid,
				Tool:            &ToolEvent{ID: c.ID, Name: c.Name, Input: c.Input},
				ParentToolUseID: parentToolUseID,
			})
		}
	}
	// R2：subagent 内部帧（parent_tool_use_id 非空）携带非空 message.model 时，
	// 抬成独立事件透传给上游翻译层。主 agent 帧（parentToolUseID == ""）即便带
	// model 也不产出——那是 EventInit/EventDone 的既有职责，不得被污染（R5）。
	// 老 CLI 不发 message.model 时同样不产出。
	//
	// first-wins（R3，同一子代理只认第一个实际模型）由上游累计态负责去重，这里
	// 每次遇到都如实产出一条，不做去重判断。
	//
	// isAPIErrorMessage 过滤:CLI 合成的 API 错误帧(isApiErrorMessage:true)的
	// message.model 是占位符而非真实模型(见 errors.go 顶部注释)。正常情况下
	// apiErrorEvent 会把这类帧接住翻成 EventError,不会走到这里;但若该帧首个
	// text 块与顶层 error 都为空,apiErrorEvent 判定「无可用文本」而放行,帧就会
	// 落进本函数的正常 assistant 解析路径。判定必须以调用方传入的权威标志为准
	// (R2 修订),不能嗅探占位符字符串的值——占位符取值可能随 CLI 版本变化,而
	// R3 的 first-wins 意味着一旦记错就永久钉进 subagent_state.model 与数据库。
	if parentToolUseID != "" && m.Model != "" && !isAPIErrorMessage {
		out = append(out, Event{
			Kind:            EventSubagentModel,
			SessionID:       sid,
			Model:           m.Model,
			ParentToolUseID: parentToolUseID,
		})
	}
	return out, m.Usage
}

// parseUserContent 把 user 帧的 message + 顶层 tool_use_result 翻译成
// EventPostToolUse 列表。
//
// toolUseResult 是 CLI 在 user 帧顶层（跟 message 同级）吐的工具结构化元数据
// （TaskCreate 的 {"task":{"id":"1"}} 之类）；一条 user 帧通常只承载一个 tool_result
// block,所以 meta 与 block 一对一,直接挂到对应 ToolEvent.ResultMeta 上即可。
// 缺省（普通工具帧没这个字段）时为 nil,ResultMeta 也留 nil。
func parseUserContent(raw json.RawMessage, sid, parentToolUseID string, toolUseResult json.RawMessage) []Event {
	if len(raw) == 0 {
		return nil
	}
	var m struct {
		Content []rawContentBlock `json:"content"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	out := make([]Event, 0, len(m.Content))
	for _, c := range m.Content {
		if c.Type != "tool_result" {
			continue
		}
		tool := &ToolEvent{
			ID:         c.ToolUseID,
			Response:   decodeToolResultContent(c.Content),
			ResultMeta: toolUseResult,
		}
		if c.IsError {
			tool.Err = errIfToolError(c.IsError)
		}
		out = append(out, Event{Kind: EventPostToolUse, SessionID: sid, Tool: tool, ParentToolUseID: parentToolUseID})
	}
	return out
}

// parseSystemTask 与 frameDecoder.decodeSystemTask 等价，给 Session 共用。
//
// 处理两类系统帧：
//   - task_started / task_progress / task_notification ── subagent 生命周期
//   - api_retry ── CLI 把 Anthropic SDK 的可重试错误抬成 first-class 协议帧，
//     字段（attempt / max_retries / retry_delay_ms / error_status / error）直接在帧顶层
//
// 返回 (Event, false) 表示既不是 task_* 也不是 api_retry。
func parseSystemTask(f rawFrame, sid string) (Event, bool) {
	if f.Subtype == "api_retry" {
		return Event{
			Kind:      EventRetry,
			SessionID: sid,
			Retry: &RetryEvent{
				Attempt:     f.Attempt,
				MaxAttempts: f.MaxRetries,
				DelayMs:     f.RetryDelayMs,
				ErrorStatus: f.ErrorStatus,
				ErrorCode:   f.errorCode(),
			},
		}, true
	}
	// api_error 是 api_retry 的磁盘方言:CLI 写进 ~/.claude/projects/*.jsonl 的
	// 重试记录,字段全是驼峰、error 是对象。语义与 stdout 那份一致,翻成同一个
	// EventRetry —— 磁盘上没有第二种"重试"。
	if f.Subtype == "api_error" {
		status, code := f.apiErrorStatusCode()
		return Event{
			Kind:      EventRetry,
			SessionID: sid,
			Retry: &RetryEvent{
				Attempt:     f.RetryAttempt,
				MaxAttempts: f.MaxRetriesCamel,
				DelayMs:     f.RetryInMs,
				ErrorStatus: status,
				ErrorCode:   code,
			},
		}, true
	}
	if f.Subtype == "compact_boundary" {
		ev := Event{Kind: EventCompactBoundary, SessionID: sid, Compact: &CompactEvent{}}
		if raw := f.compactMetadata(); len(raw) > 0 {
			var m struct {
				PreTokens  int    `json:"pre_tokens"`
				PostTokens int    `json:"post_tokens"`
				Trigger    string `json:"trigger"`
				DurationMs int    `json:"duration_ms"`
			}
			// 字段缺失/类型不符时保持零值,UI 自行退化展示。
			_ = json.Unmarshal(raw, &m)
			ev.Compact.PreTokens = m.PreTokens
			ev.Compact.PostTokens = m.PostTokens
			ev.Compact.Trigger = m.Trigger
			ev.Compact.DurationMs = m.DurationMs
		}
		return ev, true
	}
	var kind EventKind
	switch f.Subtype {
	case "task_started":
		kind = EventTaskStarted
	case "task_progress":
		kind = EventTaskProgress
	case "task_notification":
		kind = EventTaskNotification
	default:
		return Event{}, false
	}
	meta := &SubagentMeta{
		TaskID:          f.TaskID,
		SubagentType:    f.SubagentType,
		TaskType:        f.TaskType,
		TaskDescription: f.Description,
		Prompt:          f.Prompt,
		LastToolName:    f.LastToolName,
		Status:          normalizeTaskStatus(f.Status),
		Summary:         f.Summary,
	}
	if len(f.Usage) > 0 {
		var u taskUsage
		if err := json.Unmarshal(f.Usage, &u); err == nil {
			meta.TotalTokens = u.TotalTokens
			meta.ToolUses = u.ToolUses
			meta.DurationMs = u.DurationMs
		}
	}
	return Event{
		Kind:      kind,
		SessionID: sid,
		Tool:      &ToolEvent{ID: f.ToolUseID, Subagent: meta},
	}, true
}

// statusEvents 把 system{subtype:"status"} 帧拆成最多两条独立事件 (Status / PermissionMode),
// 互相不互斥 —— 同一帧两字段都非空时两条都 emit。两字段都空则返回 nil
// (前向兼容:未来 CLI 加新字段不要因为 Status / PermissionMode 都空就误触发).
func statusEvents(sid string, f rawFrame) []Event {
	var out []Event
	if f.Status != "" {
		out = append(out, Event{Kind: EventStatus, SessionID: sid, Status: f.Status})
	}
	if f.PermissionMode != "" {
		out = append(out, Event{Kind: EventPermissionModeChanged, SessionID: sid, PermissionMode: f.PermissionMode})
	}
	return out
}

// errIfToolError 把 tool_result.is_error 翻译成 error。抽出来仅是为了让
// parseUserContent 保持纯函数（与 frameDecoder.decodeUser 的内联 errors.New
// 等价）。
func errIfToolError(isErr bool) error {
	if !isErr {
		return nil
	}
	return errToolReported
}

var errToolReported = errors.New("tool reported error")
