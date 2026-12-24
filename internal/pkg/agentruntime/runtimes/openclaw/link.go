package openclaw

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
	"github.com/agentre-hub/agentre/internal/pkg/orderedpipe"
)

var (
	_ agentruntime.AutonomousTurnSource = (*Runtime)(nil)
	_ agentruntime.SessionCloser        = (*Runtime)(nil)
	_ agentruntime.AllSessionsCloser    = (*Runtime)(nil)
)

const (
	// processesChangedEvent 在一条会话的后台命令跑完时到达；网关收拾那条命令的记录时还会再来
	// 一次，所以只当成「该去看看还有几条」的提醒。
	processesChangedEvent = "sessions.processes.changed"
	// backgroundTrigger 与 claudecode 的自主续轮同一个取值。
	backgroundTrigger = "background_task"
	// announceRunPrefix 是网关替子会话向父会话报告结果的 run，不是后台命令的。
	announceRunPrefix = "announce:"
	// stillRunningPrefix 是一次命令调用转到后台时的输出开头，见 observe。
	stillRunningPrefix = "Command still running (session "
)

// link 是一条会话与网关的连接。平时随一轮开、随一轮关；会话里有转到后台的命令时留到网关为它们
// 开的 run 都到了为止。
//
// 网关为每条转到后台的命令各开一个 run：命令跑完、会话也空下来才开。会话正忙时发去的消息排在
// 后面，按自己的 runId 跑。停掉一个 run，它转到后台的命令也被停掉，之后没有 run。命令刚起就被
// 新消息打断时没有转到后台。
//
// 除标明的以外，字段只归此刻持有它的那一方读写：在跑的一轮的 consume，或 wait。claims 把它交给
// 用户的下一轮。
type link struct {
	runtime   *Runtime
	sessionID int64
	// ctx 在会话关闭时取消；done 在连接放掉后关闭。这两个谁都能读。
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	claims chan struct{}

	config       openclawgateway.Config
	client       *openclawgateway.Client // 换新时由 Runtime.mu 护着，CloseSession 要关它
	hello        openclawgateway.Hello
	requestedKey string
	sessionKey   string
	keyCanonical bool
	agentID      string
	subscribed   bool

	// alive 是上次看到的、还在跑的后台命令数；owed 是还没见到 run 的命令数，跑完的也算在内。
	alive, owed int
	// known 是不该再开出自主续轮的 run：我们自己的、别的客户端发起的、已经交出去过的。
	known map[string]bool
	// queue 是已经收到、还没处理的帧。
	queue []openclawgateway.Event
	// lossy 表示上次对账之后可能丢过帧。
	lossy bool

	// mark、row 是上一轮记完账时的位置，下一轮从这里接着记；mark 为 nil = 没有可接的。
	mark *historyMark
	row  rowBaseline
}

func (r *Runtime) newLink(sessionID int64, config openclawgateway.Config) *link {
	ctx, cancel := context.WithCancel(context.Background())
	return &link{
		runtime: r, sessionID: sessionID, config: config, ctx: ctx, cancel: cancel,
		done: make(chan struct{}), claims: make(chan struct{}), known: map[string]bool{},
	}
}

// serves 报告这条连接是否还合用于一轮：引擎配置换了网关、token、agent，或会话换了网关会话，
// 都要另连。
func (l *link) serves(config openclawgateway.Config, sessionKey, agentID string) bool {
	return l.config.URL == config.URL && l.config.Token == config.Token && l.agentID == agentID &&
		(sessionKey == l.sessionKey || sessionKey == l.requestedKey)
}

func (l *link) has(method string) bool { return slices.Contains(l.hello.Features.Methods, method) }

// dial 连上网关；已经有连接时用新的换掉旧的。
func (l *link) dial(ctx context.Context) error {
	client, err := openclawgateway.NewClient(l.config)
	if err != nil {
		return err
	}
	hello, err := client.Start(ctx)
	if err == nil {
		err = openclawgateway.ValidateRuntimeFeatures(hello)
	}
	if err != nil {
		client.Close()
		return err
	}
	// Start 会把第一次的 hello 也报成就绪；取走它，之后收到的每一个都是重连，要对账。
	select {
	case <-client.Ready():
	default:
	}
	l.runtime.mu.Lock()
	old := l.client
	l.client = client
	l.runtime.mu.Unlock()
	l.hello, l.subscribed = hello, false
	if old != nil {
		old.Close()
		l.lossy = true
	}
	return nil
}

// newTurn 在这条连接上开一轮的记录，跟踪 runID 这个 run。
func (l *link) newTurn(ctx context.Context, runID string) *activeTurn {
	turn := &activeTurn{
		runtime:             l.runtime,
		link:                l,
		ctx:                 ctx,
		client:              l.client,
		sessionID:           l.sessionID,
		sessionKey:          l.sessionKey,
		sessionKeyCanonical: l.keyCanonical,
		agentID:             l.agentID,
		subscribeMessages:   l.subscribed,
		sessionDescribe:     l.has(sessionDescribeMethod),
		runID:               runID,
		out:                 make(chan agentruntime.Event, 64),
		result:              &agentruntime.RunResult{ProviderSessionID: l.sessionKey},
		approvals:           make(map[string]*approvalState),
		questions:           make(map[string]*questionState),
		yieldedRuns:         make(map[string]struct{}),
		inserted:            make(map[string]*insertedSteer),
		stopped:             make(chan struct{}),
		preempt:             agentruntime.NewTurnPreempt(),
		viaChatSend:         true,
		turnToken:           l.runtime.turnSeq.Add(1),
		owedBefore:          l.owed,
		historyMark:         l.mark,
		row:                 l.row,
	}
	turn.result.TurnToken = turn.turnToken
	turn.spend = l.runtime.spendOf(l.sessionID, l.mark)
	turn.applyApprovalFeatures(l.hello)
	return turn
}

func (l *link) subscribe(ctx context.Context) error {
	key, err := subscribeSessionMessages(ctx, l.client, l.sessionKey, l.agentID)
	if err != nil {
		return err
	}
	l.subscribed = true
	if key != "" {
		l.sessionKey, l.keyCanonical = key, true
	}
	return nil
}

// claim 接过一条会话留着的连接；没有时为 nil。网关自己的 run 在跑时等它结束。
func (r *Runtime) claim(ctx context.Context, sessionID int64) (*link, error) {
	for {
		r.mu.RLock()
		l := r.links[sessionID]
		r.mu.RUnlock()
		if l == nil {
			return nil, nil
		}
		select {
		case l.claims <- struct{}{}:
			return l, nil
		case <-l.done:
		case <-ctx.Done():
			return nil, agentruntime.ErrAborted
		}
	}
}

// carryOn 在一轮结束后决定连接的去留。没有人接自主续轮的宿主用不着留。
func (l *link) carryOn() {
	if l.pending() && !l.subscribed {
		if err := l.subscribe(l.ctx); err != nil {
			logger.Ctx(l.ctx).Warn("openclaw.link.carryOn: cannot subscribe; the gateway's own runs will not be shown",
				zap.Int64("sessionId", l.sessionID), zap.Error(err))
			l.owed = 0
		}
	}
	l.wait()
}

func (l *link) pending() bool {
	if l.owed == 0 || l.ctx.Err() != nil {
		return false
	}
	l.runtime.mu.RLock()
	defer l.runtime.mu.RUnlock()
	return l.runtime.autoTurns[l.sessionID] != nil
}

// wait 守着连接，把网关自己开的 run 逐个交出去，直到都到齐、会话关闭，或用户的下一轮接手。
// 帧先于接手处理：网关那边已经开始的 run 排在用户的消息前面。
func (l *link) wait() {
	if l.lossy && l.pending() {
		l.resync()
	}
	for {
		for len(l.queue) > 0 {
			event := l.queue[0]
			l.queue = l.queue[1:]
			if runID := l.opensRun(event); runID != "" {
				l.queue = slices.Insert(l.queue, 0, event)
				l.runOwn(runID, "", false)
				continue
			}
			l.observe(event)
		}
		select {
		case event := <-l.client.Events():
			l.queue = append(l.queue, event)
			continue
		default:
		}
		if !l.pending() {
			l.release()
			return
		}
		select {
		case event := <-l.client.Events():
			l.queue = append(l.queue, event)
		case <-l.client.Gaps():
			l.resync()
		case hello := <-l.client.Ready():
			l.hello = hello
			if err := l.subscribe(l.ctx); err != nil {
				logger.Ctx(l.ctx).Warn("openclaw.link.wait: resubscribe session messages failed",
					zap.Int64("sessionId", l.sessionID), zap.Error(err))
			}
			l.resync()
		case err := <-l.client.Errors():
			_ = err
			// 断线由 client 自己按退避重连，之后走 Ready。
		case <-l.claims:
			return
		case <-l.ctx.Done():
		}
	}
}

func (l *link) release() {
	r := l.runtime
	r.mu.Lock()
	if r.links[l.sessionID] == l {
		delete(r.links, l.sessionID)
	}
	r.mu.Unlock()
	l.cancel()
	l.client.Close()
	close(l.done)
}

// gatewayFrameHead 是认一条帧属于谁所需的字段。
type gatewayFrameHead struct {
	RunID       string `json:"runId"`
	SessionKey  string `json:"sessionKey"`
	State       string `json:"state"`
	Stream      string `json:"stream"`
	IsHeartbeat bool   `json:"isHeartbeat"`
	Data        struct {
		Phase    string `json:"phase"`
		ExitCode *int   `json:"exitCode"`
		Output   string `json:"output"`
	} `json:"data"`
	Message struct {
		Role           string `json:"role"`
		IdempotencyKey string `json:"idempotencyKey"`
	} `json:"message"`
}

func (l *link) head(event openclawgateway.Event) (head gatewayFrameHead, ok bool) {
	return head, json.Unmarshal(event.Payload, &head) == nil && head.SessionKey != "" && head.SessionKey == l.sessionKey
}

// observe 从一条帧里看后台命令的变化。命令转到后台时没有专门的帧：一次命令调用没有退出码就结束，
// 可能是转到了后台，也可能是被打断。输出说明还在跑的直接算一条，免得问的时候它已经跑完；认不出
// 输出时问会话记录还有几条在跑。
func (l *link) observe(event openclawgateway.Event) {
	if l == nil || event.Name != processesChangedEvent && event.Name != "session.message" && event.Name != "agent" {
		return
	}
	head, ok := l.head(event)
	if !ok {
		return
	}
	switch {
	case event.Name == "session.message":
		// 用户消息的编号就是它那个 run 的：别的客户端发的，它的 run 与我们无关。
		if runID, ok := strings.CutSuffix(head.Message.IdempotencyKey, ":user"); ok && head.Message.Role == "user" {
			l.known[runID] = true
		}
		return
	case event.Name == "agent" && (head.Stream != "command_output" || head.Data.Phase != "end" || head.Data.ExitCode != nil):
		return
	case strings.HasPrefix(head.Data.Output, stillRunningPrefix):
		l.alive++
		l.owed++
		return
	}
	l.recount()
}

func (l *link) recount() *sessionRecord {
	if !l.has(sessionDescribeMethod) {
		return nil
	}
	ctx, cancel := context.WithTimeout(l.ctx, sessionUsageTimeout)
	defer cancel()
	record := describeSession(ctx, l.client, l.sessionKey)
	l.counted(record)
	return record
}

// counted 记下会话记录里还在跑的后台命令数。变少的跑完了，它们的 run 还没到。
func (l *link) counted(record *sessionRecord) {
	if record == nil {
		return
	}
	l.owed += max(record.BackgroundProcesses-l.alive, 0)
	l.alive = record.BackgroundProcesses
}

// ownRun 交回一条帧所属的、网关自己开的 run；不是就为空。
func (l *link) ownRun(event openclawgateway.Event) (string, gatewayFrameHead) {
	if event.Name != "agent" && event.Name != "chat" {
		return "", gatewayFrameHead{}
	}
	head, ok := l.head(event)
	if !ok || head.IsHeartbeat || l.known[head.RunID] || strings.HasPrefix(head.RunID, announceRunPrefix) {
		return "", head
	}
	return head.RunID, head
}

// opensRun 交回一条帧开启的 run。只有终态、没有内容的不算：那是某条消息的回执，不是一轮。
func (l *link) opensRun(event openclawgateway.Event) string {
	if l.owed == 0 {
		return ""
	}
	runID, head := l.ownRun(event)
	switch {
	case event.Name == "chat" && head.State != "delta",
		head.Stream == "lifecycle" && (head.Data.Phase == "end" || head.Data.Phase == "error"):
		return ""
	}
	return runID
}

// runOwn 把网关自己开的一个 run 当作一轮自主续轮跑完。replay 是断线期间错过的正文；over 表示
// 它在网关那边已经结束。
func (l *link) runOwn(runID, replay string, over bool) {
	r := l.runtime
	l.known[runID] = true
	l.owed = max(l.owed-1, 0)
	l.alive = min(l.alive, l.owed)
	turn := l.newTurn(l.ctx, runID)
	turn.own = true
	turn.backlog, l.queue = l.queue, nil
	r.mu.Lock()
	turns := r.autoTurns[l.sessionID]
	if l.ctx.Err() != nil || turns == nil {
		r.mu.Unlock()
		return
	}
	// 先登记再交出:宿主一拿到这一轮就可能插话或停止。
	r.active[l.sessionID] = turn
	r.mu.Unlock()
	logger.Ctx(l.ctx).Info("openclaw.link.runOwn: the gateway opened a run for a background command",
		zap.Int64("sessionId", l.sessionID), zap.String("runId", runID))
	turns.Push(agentruntime.AutonomousTurn{
		Events: turn.out, Result: turn.result, Trigger: backgroundTrigger, TurnToken: turn.turnToken,
	})
	if l.lossy {
		l.lossy = false
		turn.reconcileApprovals()
		turn.reconcileQuestions()
	}
	if replay != "" {
		turn.emit(agentruntime.TextDelta{Text: replay})
	}
	if over {
		turn.reconcile(reconcileSeqGap)
		if !turn.finished() {
			turn.finish(nil)
		}
	}
	turn.consume()
}

// resync 在可能丢过帧之后对账：错过的 run 从会话历史里补出来，正在跑的等它的帧。
func (l *link) resync() {
	l.lossy = true
	record := l.recount()
	if record == nil {
		return
	}
	type missedRun struct{ id, text string }
	var missed []missedRun
	if l.mark != nil && l.has(chatHistoryMethod) {
		messages, _ := readHistory(l.ctx, l.client, l.sessionKey, *l.mark, historyFullText)
		slices.SortStableFunc(messages, func(a, b historyMessage) int { return cmp.Compare(a.at(), b.at()) })
		for i := range messages {
			m := &messages[i]
			if m.Role != "assistant" || m.Meta.RunID == "" || l.known[m.Meta.RunID] ||
				strings.HasPrefix(m.Meta.RunID, announceRunPrefix) || l.mark.covers(m) {
				continue
			}
			at := slices.IndexFunc(missed, func(run missedRun) bool { return run.id == m.Meta.RunID })
			if at < 0 {
				at = len(missed)
				missed = append(missed, missedRun{id: m.Meta.RunID})
			}
			missed[at].text += m.text()
		}
	}
	// 没写下任何内容就结束的（出错、被停）历史里没有。
	if last := record.LastRunID; last != "" && !record.HasActiveRun && !l.known[last] &&
		!strings.HasPrefix(last, announceRunPrefix) &&
		!slices.ContainsFunc(missed, func(run missedRun) bool { return run.id == last }) {
		missed = append(missed, missedRun{id: last})
	}
	for i, run := range missed {
		if l.owed == 0 {
			return
		}
		l.runOwn(run.id, run.text, !record.HasActiveRun || i < len(missed)-1)
	}
}

// ended 在一轮收场时把它的结果记到连接上。
func (l *link) ended(turn *activeTurn, record *sessionRecord, stopped bool) {
	l.counted(record)
	if stopped {
		// 它转到后台的命令随它停掉了，之后没有 run。
		l.owed = min(l.owed, turn.owedBefore)
	}
	l.sessionKey, l.keyCanonical = turn.sessionKey, turn.sessionKeyCanonical
	l.queue = append(turn.aside, turn.backlog...)
	turn.aside, turn.backlog = nil, nil
	maps.Copy(l.known, turn.runs())
}

// setAside 把轮次期间到的、网关自己那个 run 的帧留到这一轮之后。等待后续 run 时，只有对得上
// 已经跑完的命令的才留，其余的是后续 run。
func (a *activeTurn) setAside(event openclawgateway.Event) bool {
	l := a.link
	if l == nil || l.owed == 0 {
		return false
	}
	runID, _ := l.ownRun(event)
	if runID == "" || a.runs()[runID] {
		return false
	}
	if _, awaiting := a.currentRun(); awaiting && !a.asideRuns[runID] && len(a.asideRuns) >= l.owed-l.alive {
		return false
	}
	if a.asideRuns == nil {
		a.asideRuns = map[string]bool{}
	}
	a.asideRuns[runID] = true
	a.aside = append(a.aside, event)
	return true
}

// AutonomousTurns 实现 agentruntime.AutonomousTurnSource：网关为跑完的后台命令开的 run。订阅
// 跨连接一直有效，会话关闭时结束。
func (r *Runtime) AutonomousTurns(sessionID int64) <-chan agentruntime.AutonomousTurn {
	r.mu.Lock()
	defer r.mu.Unlock()
	turns := r.autoTurns[sessionID]
	if turns == nil {
		turns = orderedpipe.New[agentruntime.AutonomousTurn]()
		r.autoTurns[sessionID] = turns
	}
	return turns.Out()
}

// CloseSession 实现 agentruntime.SessionCloser。只断开连接，网关那边的工作归网关管；用户在跑的
// 一轮由宿主取消，它结束时不再留连接。
func (r *Runtime) CloseSession(_ context.Context, sessionID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeSessionLocked(sessionID)
}

// CloseAllSessions 实现 agentruntime.AllSessionsCloser。
func (r *Runtime) CloseAllSessions(context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for sessionID := range r.links {
		r.closeSessionLocked(sessionID)
	}
	for sessionID := range r.autoTurns {
		r.closeSessionLocked(sessionID)
	}
}

func (r *Runtime) closeSessionLocked(sessionID int64) {
	r.held.Forget(sessionID)
	if turns := r.autoTurns[sessionID]; turns != nil {
		delete(r.autoTurns, sessionID)
		turns.Close()
	}
	l := r.links[sessionID]
	if l == nil {
		return
	}
	if turn := r.active[sessionID]; turn == nil || turn.own {
		// 先断开再取消：否则那一轮会当成被用户停止，去停网关上的 run。
		l.client.Close()
	}
	l.cancel()
}
