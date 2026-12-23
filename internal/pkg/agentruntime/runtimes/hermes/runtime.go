package hermes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

// gatewayTurnError marks a turn failure reported by the gateway (as opposed to a
// local I/O failure), so logs can tell the two apart without inspecting text.
type gatewayTurnError struct{ msg string }

func (e *gatewayTurnError) Error() string { return "hermes gateway: " + e.msg }

func errGatewayTurn(msg string) error { return &gatewayTurnError{msg: msg} }

// Runtime is the Hermes `serve` runtime. It dials one WebSocket connection per
// Run (the connection is the per-session ownership unit the fence guards) and
// keeps it for the turns Hermes opens right behind that one, see followup.go.
type Runtime struct {
	factory SessionFactory
	// credentials supplies access tokens for gated serves. nil means only the
	// loopback `?token=` path is available.
	credentials CredentialSource

	waits     followUpWaits
	lastToken atomic.Uint64

	// mu guards everything below: whether a turn is running and where a message
	// goes must be one decision.
	mu     sync.Mutex
	active map[int64]*activeTurn
	// abandoning are stopped turns whose connection stays open behind the host's
	// back, until Hermes has nothing of them left to run.
	abandoning map[int64]*activeTurn
	streams    map[int64]*sessionStreams
	// kept are messages Hermes may still hold although their turn ended.
	kept map[int64]openSteers
	// held are messages waiting on this side for the next turn, sent the ones
	// Hermes accepted into the running turn (see steer.go).
	held *agentruntime.NextTurnSteers
	sent *agentruntime.SteerLedger
}

// activeTurn is one turn from the moment Run was called until its event stream
// is about to close.
type activeTurn struct {
	// ctx is the context Run was given; the host ends it to stop the turn.
	ctx       context.Context
	sessionID int64
	token     atomic.Uint64
	// followUp marks a turn Hermes opened itself for messages the one before did
	// not read.
	followUp bool
	// answers are the messages it was opened for.
	answers []agentruntime.SteerRequest
	// sess and liveSID are set, under Runtime.mu, right before prompt.submit.
	sess    Session
	liveSID string
	feed    *eventFeed
	// starting, guarded by Runtime.mu, is open while the turn is about to run and
	// closes once that is settled: it runs, failed to start or waits for another one.
	starting chan struct{}
	// waiting, guarded by Runtime.mu, says that the turn is held up by another one
	// Hermes is running, for as long as that takes. The user stopping it means that
	// one, too.
	waiting bool
	// cancelStart ends a start that is waiting. It is set together with sess.
	cancelStart context.CancelFunc
	// running, guarded by Runtime.mu, says that prompt.submit was accepted.
	running bool
	// idling, guarded by Runtime.mu, says that the turn is held open only by
	// background subagents: Hermes runs nothing that could read a message.
	idling bool
	// settling, guarded by Runtime.mu, says that the turn takes no more messages
	// and what became of the ones it had is being found out.
	settling bool
	// over closes with the event stream, quiet once the connection is done with too.
	over, quiet chan struct{}
	// after is the stopped turn whose leftovers have to be gone first.
	after *activeTurn

	// asked is signaled when something waits for the turn to settle; halted closes
	// when the user stops it.
	asked  chan struct{}
	halted chan struct{}
	halt   func()
	// interrupted is signaled once Hermes took an interrupt. While nothing runs
	// there, no frame says that it did.
	interrupted chan struct{}

	// ended, failed, userRows and followed belong to the goroutine that ends the
	// turn: its last event came, it reported a failure, the user rows it named, and
	// Hermes has started another turn since.
	ended    bool
	failed   bool
	userRows []int64
	followed bool
	// The rest of the drain goroutine's state. background are the subagents the
	// turn waits for, missed the messages it had not read when that wait began.
	background delegations
	missed     openSteers
	// textSeen is per Hermes message; textBreak sets a later one apart from the
	// text before it.
	textSeen, textBreak bool

	preempt *agentruntime.TurnPreempt
	// steerMu serializes changes to this turn's messages, see lockSteers;
	// steering counts session.steer calls that are not answered yet.
	steerMu  sync.Mutex
	steering sync.WaitGroup

	abortRequested atomic.Bool
	// usage is owned by the drain goroutine.
	usage *usageMeter

	// out is the turn's event stream. The drain goroutine owns it; approval
	// answers arrive on other goroutines and write through emit, which never
	// sends after closeOut.
	out       chan agentruntime.Event
	outMu     sync.Mutex
	outClosed bool

	approvalMu        sync.Mutex
	approvalResolveMu sync.Mutex
	approvals         map[string]*approvalState

	askMu        sync.Mutex
	askResolveMu sync.Mutex
	asks         map[string]*askState
}

func newActiveTurn(ctx context.Context, sessionID int64) *activeTurn {
	halted := make(chan struct{})
	return &activeTurn{
		ctx: ctx, sessionID: sessionID,
		over:   make(chan struct{}),
		quiet:  make(chan struct{}),
		asked:  make(chan struct{}, 1),
		halted: halted,
		halt:   sync.OnceFunc(func() { close(halted) }),

		interrupted: make(chan struct{}, 1),

		preempt:   agentruntime.NewTurnPreempt(),
		out:       make(chan agentruntime.Event, 32),
		approvals: map[string]*approvalState{},
		asks:      map[string]*askState{},
	}
}

// steerable reports whether the turn is under way and still open for messages.
// Callers hold Runtime.mu.
func (a *activeTurn) steerable() bool { return a != nil && a.running }

// stoppable reports whether there is something to stop: a running turn, or one
// that waits for background subagents. Callers hold Runtime.mu.
func (a *activeTurn) stoppable() bool { return a != nil && (a.running || a.idling) }

func (a *activeTurn) stoppedByUser() bool {
	return a.abortRequested.Load() || a.ctx.Err() != nil
}

// callContext is for a call whose outcome the turn has to know: it outlives the
// caller and ends when the host stops the turn.
func (a *activeTurn) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(a.ctx, cancel)
	return callCtx, func() { stop(); cancel() }
}

// interrupt asks Hermes to stop the running turn.
func (a *activeTurn) interrupt(ctx context.Context) error {
	err := a.sess.Interrupt(ctx, a.liveSID)
	// The connection was already torn down while the map entry lingered: the
	// turn is over, so this is "no in-flight turn", not a stop failure.
	if errors.Is(err, errSessionClosed) {
		return agentruntime.ErrNoActiveTurn
	}
	if err == nil {
		select {
		case a.interrupted <- struct{}{}:
		default:
		}
	}
	return err
}

// emit writes an event from any goroutine; after the turn closed it is dropped.
func (a *activeTurn) emit(ev agentruntime.Event) {
	a.outMu.Lock()
	defer a.outMu.Unlock()
	if !a.outClosed {
		a.out <- ev
	}
}

func (a *activeTurn) closeOut() {
	a.outMu.Lock()
	defer a.outMu.Unlock()
	if !a.outClosed {
		a.outClosed = true
		close(a.out)
	}
}

var defaultRuntime = New()

func init() {
	agentruntime.RegisterRuntime(engine_profile_entity.TypeHermes, defaultRuntime)
}

// New returns a Runtime wired to the real gateway dialer and the process-wide
// credential source.
func New() *Runtime {
	return NewWithCredentials(defaultSessionFactory, DefaultCredentialSource())
}

// NewWithCredentials wires both seams: the dial factory and the gated-serve
// credential source. A nil factory falls back to the real dialer.
func NewWithCredentials(factory SessionFactory, creds CredentialSource) *Runtime {
	if factory == nil {
		factory = defaultSessionFactory
	}
	return &Runtime{
		factory:     factory,
		credentials: creds,
		waits:       defaultFollowUpWaits,
		active:      map[int64]*activeTurn{},
		abandoning:  map[int64]*activeTurn{},
		streams:     map[int64]*sessionStreams{},
		kept:        map[int64]openSteers{},
		held:        agentruntime.NewNextTurnSteers(engine_profile_entity.TypeHermes),
		sent:        agentruntime.NewSteerLedger(),
	}
}

// Capabilities declares only what this runtime actually implements: abort via
// session.interrupt, approvals via the `approval` server request, answering
// questions via the `clarify` server request, messages for a running turn
// (steer.go), the turns Hermes opens for them (followup.go) and image input. Permissions, compaction, fork and native session
// reuse are not wired yet and must honestly report unsupported.
func (r *Runtime) Capabilities() capability.Capabilities {
	return capability.Capabilities{
		Set: map[capability.Capability]bool{
			capability.CapAbort:          true,
			capability.CapExecApproval:   true,
			capability.CapAnswerUserAsk:  true,
			capability.CapSteer:          true,
			capability.CapCancelSteer:    true,
			capability.CapDrainSteer:     true,
			capability.CapImageInput:     true,
			capability.CapAutonomousTurn: true,
		},
	}
}

// Run starts one turn against a fresh gateway connection and streams sealed
// events. The submitted session key (stored session id) is returned as
// RunResult.ProviderSessionID so the next turn can resume it.
func (r *Runtime) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	active := newActiveTurn(ctx, req.SessionID)
	if err := r.openTurn(ctx, active); err != nil {
		return nil, nil, err
	}
	result, err := r.startTurn(ctx, req, active)
	if err != nil {
		if active.abortRequested.Load() {
			err = agentruntime.ErrAborted
		}
		failed := &agentruntime.RunResult{StopErr: err}
		r.settle(active, failed)
		r.closeTurn(active, failed, nil)
		close(active.over)
		return nil, nil, err
	}
	go r.finishTurns(active, result)
	return active.out, result, nil
}

// startTurn dials the gateway and submits the prompt with its images.
func (r *Runtime) startTurn(ctx context.Context, req agentruntime.RunRequest, active *activeTurn) (*agentruntime.RunResult, error) {
	if req.Backend == nil {
		return nil, errors.New("hermes runtime: nil backend")
	}
	images, err := promptImages(req.UserBlocks)
	if err != nil {
		return nil, err
	}
	cwd := req.Cwd
	if cwd == "" {
		cwd, err = agentruntime.ResolveAgentCwd(req.AgentID, req.AgentSyncID)
		if err != nil {
			return nil, err
		}
	}
	if err := active.awaitAbandoned(ctx); err != nil {
		return nil, err
	}
	spec := sessionSpec{
		URL:          strings.TrimSpace(req.Backend.HermesURL),
		AuthProvider: strings.TrimSpace(req.Backend.HermesAuthProvider),
		Credentials:  r.credentials,
	}
	// The process-wide credential source is registered by the service package, whose
	// init runs after this package's defaultRuntime is constructed. Resolve it at call
	// time so the registered source is honored instead of the nil captured at init.
	if spec.Credentials == nil {
		spec.Credentials = DefaultCredentialSource()
	}
	sess, err := r.factory(ctx, spec)
	if err != nil {
		logger.Ctx(ctx).Error("hermes.Runtime: gateway dial failed",
			zap.Int64("sessionID", req.SessionID), zap.String("gatewayURL", spec.URL), zap.Error(err))
		return nil, err
	}
	// Only the start ends with it, not the turn or its connection.
	ctx, cancelStart := context.WithCancel(ctx)
	defer cancelStart()
	feed := &eventFeed{sess: sess}
	active.feed = feed
	started := false
	var staged *stagedImages
	defer func() {
		if !started {
			waited := active.waiting
			_ = r.setStart(ctx, active, startFailed)
			abandonStart(ctx, active, sess, staged, waited)
		}
	}()

	var opened openedSession
	feed.during(func() { opened, err = openGatewaySession(ctx, sess, req, cwd) })
	if err != nil {
		return nil, err
	}
	liveSID, storedKey := opened.liveSID, opened.storedKey
	r.mu.Lock()
	active.sess, active.liveSID, active.cancelStart = sess, liveSID, cancelStart
	active.waiting, active.starting = opened.busy, make(chan struct{})
	if opened.busy {
		close(active.starting)
	}
	r.mu.Unlock()
	feed.idle = !opened.busy
	if opened.busy {
		if err := active.awaitFree(ctx, r.waits); err != nil {
			return nil, err
		}
		if err := r.setStart(ctx, active, startUnderway); err != nil {
			return nil, err
		}
	}
	// Pre-submit cumulative usage is the turn's baseline: the gateway reports
	// session totals, so the per-turn figure is the growth over them.
	var pre *usagePayload
	var preErr error
	feed.during(func() { pre, preErr = sess.Usage(ctx, liveSID) })
	if preErr != nil {
		logger.Ctx(ctx).Warn("hermes.Runtime: read usage baseline failed",
			zap.Int64("sessionID", req.SessionID), zap.Error(preErr))
	}
	// Only a resumed session can hold history we failed to read.
	active.usage, err = newUsageMeter(ctx, storedKey, pre, preErr != nil && strings.TrimSpace(req.ProviderSessionID) != "")
	if err != nil {
		return nil, err
	}
	if len(images) > 0 {
		feed.during(func() { staged, err = stageImages(ctx, sess, liveSID, images) })
		if err != nil {
			return nil, err
		}
	}
	active.token.Store(r.lastToken.Add(1))
	result := &agentruntime.RunResult{ProviderSessionID: storedKey, TurnToken: active.token.Load()}
	var queued bool
	feed.during(func() { queued, err = sess.Submit(ctx, liveSID, promptText(req.UserText, req.UserBlocks)) })
	if err != nil {
		return nil, err
	}
	staged = nil // the prompt took them
	if queued {
		// Where Hermes had just said the session is free, another turn claimed it since.
		if err := r.setStart(ctx, active, startWaiting); err != nil {
			return nil, err
		}
		if err := active.awaitOwnStart(ctx, feed.idle); err != nil {
			return nil, err
		}
	}
	if err := r.setStart(ctx, active, startDone); err != nil {
		return nil, err
	}
	started = true
	logger.Ctx(ctx).Info("hermes.Runtime: turn started",
		zap.Int64("sessionID", req.SessionID),
		zap.String("providerSessionID", storedKey),
		zap.String("liveSessionID", liveSID),
		zap.String("cwd", cwd),
		zap.Int("images", len(images)))
	return result, nil
}

// startState is how far a turn with a gateway session has come in starting.
type startState int

const (
	startUnderway startState = iota // about to run
	startWaiting                    // held up by another turn
	startFailed
	startDone // running
)

// setStart moves the turn on. A wait that Abort has given up meanwhile is over: the
// turn stays where it was and ctx's error comes back.
func (r *Runtime) setStart(ctx context.Context, turn *activeTurn, state startState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil && turn.waiting && state != startFailed {
		return err
	}
	if state == startUnderway {
		turn.starting = make(chan struct{})
	} else if !turn.waiting && turn.starting != nil {
		close(turn.starting)
	}
	turn.waiting, turn.running = state == startWaiting, state == startDone
	return nil
}

// lockStarted locks r.mu once the session's turn is not about to run any more and
// returns that turn, nil when there is none. With an error the lock is not held.
func (r *Runtime) lockStarted(ctx context.Context, sessionID int64) (*activeTurn, error) {
	for {
		r.mu.Lock()
		turn := r.active[sessionID]
		if turn == nil || turn.starting == nil {
			return turn, nil
		}
		starting := turn.starting
		select {
		case <-starting:
			return turn, nil
		default:
		}
		r.mu.Unlock()
		select {
		case <-starting:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// promptText is the text of a user message: the index text the host built, or
// the message's own text blocks when it built none.
func promptText(text string, blocks []cagoblocks.ContentBlock) string {
	if strings.TrimSpace(text) != "" {
		return text
	}
	var parts []string
	for _, b := range blocks {
		switch v := b.(type) {
		case cagoblocks.TextBlock:
			parts = append(parts, v.Text)
		case *cagoblocks.TextBlock:
			if v != nil {
				parts = append(parts, v.Text)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// abandonStart takes the attachments back and closes the connection of a turn
// that did not start. It waits for that unless the user stopped the turn, who
// must not wait for the gateway. waited says that another turn held this one up.
func abandonStart(ctx context.Context, active *activeTurn, sess Session, staged *stagedImages, waited bool) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		active.feed.during(func() {
			if waited && ctx.Err() != nil {
				_ = sess.Interrupt(context.WithoutCancel(ctx), active.liveSID)
			}
			if staged != nil {
				staged.discard(ctx)
			}
		})
		_ = sess.Close(context.WithoutCancel(ctx))
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// finishTurns streams the turn and the ones Hermes opens behind it, then closes
// the connection.
func (r *Runtime) finishTurns(turn *activeTurn, result *agentruntime.RunResult) {
	sess := turn.sess
	defer func() { _ = sess.Close(context.Background()) }()
	for turn != nil {
		turn, result = r.finishTurn(turn, result)
	}
}

// finishTurn streams the turn and closes it. What happened to the messages sent
// into it is settled before the event that ends the turn goes out; one that is
// known to be unread when the turn was stopped is not reported, the host offers it
// to the user again. It returns the turn Hermes opened for the ones it did not
// read, if there is one.
func (r *Runtime) finishTurn(turn *activeTurn, result *agentruntime.RunResult) (*activeTurn, *agentruntime.RunResult) {
	ctx := turn.ctx
	failure := r.drainTurn(ctx, turn, result)
	var open openSteers
	turn.feed.during(func() { open = r.settle(turn, result) })
	stopped := result.StopErr != nil || result.Preempted || turn.stoppedByUser()
	readNote := agentruntime.SteerNote("")
	if stopped {
		readNote = agentruntime.SteerNoteSentBeforeStop
	}
	read, known := r.findRead(turn, open, result, stopped)
	turn.report(open.first(read), readNote)
	open = open.after(read)

	if !stopped && open.wanted() {
		defer context.AfterFunc(ctx, turn.halt)()
		turn.followed = turn.followed || turn.feed.awaitStart(r.waits.sure(known && !open.onlyUnsure()), turn.asked, turn.halted, func(ev Event) {
			turn.passOver(ctx, ev)
			turn.reportUsage(ctx, ev, result)
		})
		if turn.followed {
			if next, nextResult := r.openFollowUp(turn, result, open); next != nil {
				return next, nextResult
			}
		}
	}

	var requeue []agentruntime.SteerRequest
	if result.Preempted && known {
		requeue = open.untold()
	}
	stopped = r.closeTurn(turn, result, requeue) || result.Preempted
	for _, ev := range turn.feed.ahead {
		turn.reportUsage(ctx, ev, result)
	}
	// abandonFollowUp still reads on from here. Session totals yield nothing the
	// second time, these would.
	turn.feed.ahead = slices.DeleteFunc(turn.feed.ahead, func(ev Event) bool { return ev.Kind == EventSubagentComplete })
	result.Usage = turn.usage.total()
	switch {
	case !stopped:
		turn.report(open.untold(), agentruntime.SteerNoteUnconfirmed)
	case !known:
		turn.report(open.untold(), agentruntime.SteerNoteSentBeforeStop)
	}
	switch {
	case result.StopErr == nil:
		turn.emit(agentruntime.Done{})
	case failure != nil:
		turn.emit(failure)
	}
	abandon := len(open.reqs) > 0 && (stopped || !open.wanted())
	r.mu.Lock()
	if abandon {
		r.abandoning[turn.sessionID] = turn
	} else {
		r.keep(turn, open, openSteers{unsure: !known})
	}
	r.mu.Unlock()
	turn.closeOut()
	close(turn.over)
	if abandon {
		r.abandonFollowUp(turn, open)
	}
	return nil, nil
}

// report says what became of messages Hermes had accepted.
func (a *activeTurn) report(sent []agentruntime.SteerRequest, note agentruntime.SteerNote) {
	if len(sent) == 0 {
		return
	}
	steers := make([]agentruntime.ConsumedSteer, 0, len(sent))
	for _, req := range sent {
		consumed := req.Consumed()
		consumed.Note = note
		steers = append(steers, consumed)
	}
	a.emit(agentruntime.SteerConsumed{Steers: steers})
}

// spentIn is what ev says was spent since the last time: what goes on the
// message, what goes on the books, and the model.
func (a *activeTurn) spentIn(ctx context.Context, ev Event) (delta *provider.Usage, report agentruntime.UsageReported, model string) {
	if ev.Kind == EventSubagentComplete {
		return nil, a.usage.subagent(ev.Payload), ""
	}
	_, snapshot, _ := translate(ev)
	if snapshot == nil {
		return nil, report, ""
	}
	delta, report, err := a.usage.observe(ctx, snapshot)
	if err != nil {
		logger.Ctx(ctx).Error("hermes.Runtime: advance usage failed", zap.Error(err))
	}
	return delta, report, snapshot.Model
}

// reportUsage puts what ev says was spent into the turn's stream.
func (a *activeTurn) reportUsage(ctx context.Context, ev Event, result *agentruntime.RunResult) {
	delta, report, model := a.spentIn(ctx, ev)
	if len(report.Entries) > 0 {
		a.out <- report
	}
	if delta != nil {
		a.out <- agentruntime.UsageUpdate{Usage: delta, TotalInputTokens: delta.PromptTokens}
	}
	if model != "" {
		result.Model = model
	}
}

// mapResumeError turns the gateway's "session not found" into the shared
// sentinel so chat_svc clears the stale provider session id and fails the turn
// instead of silently starting a replacement session.
func mapResumeError(err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *rpcCallError
	// 4007 is Hermes' `session not found` from session.resume; 4001 is the
	// generic session-not-found code. Either clears the stale provider id.
	if errors.As(err, &rpcErr) && (rpcErr.Code == 4007 || rpcErr.Code == 4001 || strings.Contains(strings.ToLower(rpcErr.Message), "not found")) {
		return fmt.Errorf("%w: %w", agentruntime.ErrSessionNotFound, err)
	}
	return err
}

// drainTurn consumes the gateway event stream until the terminal frame, a
// process death, or ctx cancellation. A message that completes while background
// subagents still owe their results is not terminal (see delegations). It owns the
// per-turn usage meter and the final-text fallback; the translator stays stateless.
//
// It leaves the event that ends the turn to the caller: a failure is returned,
// nil means a normal end or an interrupted turn. turn.followed says that Hermes
// has started the answer to the missed messages meanwhile.
func (r *Runtime) drainTurn(ctx context.Context, active *activeTurn, result *agentruntime.RunResult) (failure agentruntime.Event) {
	// waiting: the message is complete, the turn is not. Only then can the grace
	// period or an interrupt end it here.
	var waiting bool
	var grace <-chan time.Time
	var interrupted <-chan struct{}
	for {
		ev, ok, err := active.feed.nextOr(ctx, grace, interrupted)
		switch {
		case errors.Is(err, errGraceOver):
			logger.Ctx(ctx).Info("hermes.Runtime: background subagents finished without a follow-up; ending the turn",
				zap.Int64("sessionID", active.sessionID))
			active.background = delegations{}
			active.expirePending()
			return nil
		case errors.Is(err, errInterrupted):
			if active.abortRequested.Load() {
				result.StopErr = agentruntime.ErrAborted
			}
			active.expirePending()
			return nil
		case err != nil:
			if active.abortRequested.Load() {
				result.StopErr = agentruntime.ErrAborted
			} else {
				result.StopErr = ctx.Err()
			}
			active.feed.during(func() { _ = active.sess.Interrupt(context.Background(), active.liveSID) })
			active.expirePending()
			return agentruntime.ErrorEvent{Err: result.StopErr}
		case !ok:
			if result.StopErr == nil {
				result.StopErr = streamEndedError(active.sess)
			}
			active.expirePending()
			return agentruntime.ErrorEvent{Err: result.StopErr}
		}
		switch ev.Kind {
		case EventServerRequest:
			active.handleServerRequest(ctx, ev.Request)
			continue
		case EventRequestCancel:
			active.handleRequestCancel(ev.Payload)
			continue
		case EventUnsupportedRequest:
			active.handleUnsupportedRequest(ev.Method)
			continue
		case EventSubagentStart:
			active.background.started(ev.Payload)
		case EventSubagentComplete:
			active.background.finished(ev.Payload)
			if waiting {
				grace = active.background.grace()
			}
		case EventMessageStart:
			if waiting {
				if active.startAnswersMissed() {
					active.followed = true
					return nil
				}
				r.resume(active)
				waiting, grace, interrupted = false, nil, nil
			}
		}
		events, _, stopErr := translate(ev)
		active.reportUsage(ctx, ev, result)
		terminal := endsTurn(ev)
		if ev.Kind == EventMessageComplete && !active.textSeen {
			if text := messageCompleteText(ev.Payload); text != "" {
				active.emitText(text)
			}
		}
		if terminal {
			active.noteEnd(ev)
			r.keepUnanswered(active)
		}
		if ev.Kind == EventMessageComplete && stopErr == nil && active.background.pending() {
			terminal = false
			r.pause(active, result)
			waiting, grace, interrupted = true, active.background.grace(), active.interrupted
		}
		if terminal {
			// Unanswered cards expire before the turn's terminal event.
			active.expirePending()
		}
		for _, e := range events {
			if terminal {
				failure = e
				continue
			}
			if d, isText := e.(agentruntime.TextDelta); isText {
				active.emitText(d.Text)
				continue
			}
			active.out <- e
		}
		if stopErr != nil {
			result.StopErr = stopErr
		}
		if terminal {
			return failure
		}
	}
}

func (a *activeTurn) emitText(text string) {
	if a.textBreak {
		text = "\n\n" + text
	}
	a.textSeen, a.textBreak = true, false
	a.out <- agentruntime.TextDelta{Text: text}
}

// streamEndedError distinguishes a clean end of stream (the connection closed
// before the turn completed) from a genuine read error.
func streamEndedError(sess Session) error {
	if err := sess.Err(); err != nil && !cleanStreamEnd(err) {
		return fmt.Errorf("hermes gateway: read failed: %w", err)
	}
	return errors.New("hermes gateway: stream ended before the turn completed")
}

// cleanStreamEnd reports whether a terminal transport error means "the stream
// ended" rather than "the read failed": a normal EOF, a closed socket, or an
// explicit teardown (session deletion / host shutdown) are all ends, not faults.
func cleanStreamEnd(err error) bool {
	return err == nil ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, ErrGatewayClosed) ||
		errors.Is(err, errSessionClosed)
}

// Abort interrupts the in-flight turn via session.interrupt. It is idempotent
// and safe to call concurrently with the drain goroutine. An interrupt overtaking
// prompt.submit would stop nothing, so a turn that is about to run is waited for;
// one that another turn holds up is given up, together with that other turn.
func (r *Runtime) Abort(ctx context.Context, sessionID int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	a, err := r.lockStarted(ctx, sessionID)
	if err != nil {
		return agentruntime.AbortOutcome{}, err
	}
	if a == nil || a.sess == nil {
		r.mu.Unlock()
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	if turnToken != 0 && a.token.Load() != turnToken {
		r.mu.Unlock()
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, nil
	}
	a.abortRequested.Store(true)
	if a.waiting {
		a.cancelStart()
		r.mu.Unlock()
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
	}
	r.mu.Unlock()
	if err := a.interrupt(ctx); err != nil {
		a.abortRequested.Store(false)
		return agentruntime.AbortOutcome{}, err
	}
	a.halt()
	if a.followUp {
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindAutonomous}, nil
	}
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
}

// ResolveExecApproval answers a pending Hermes approval card of the session's
// in-flight turn with a normalized decision.
func (r *Runtime) ResolveExecApproval(ctx context.Context, sessionID int64, approvalID, decision string) (agentruntime.ExecApprovalResolution, error) {
	r.mu.Lock()
	a := r.active[sessionID]
	r.mu.Unlock()
	if a == nil {
		return agentruntime.ExecApprovalResolution{}, agentruntime.ErrNoActiveTurn
	}
	return a.resolveApproval(ctx, approvalID, decision)
}

// SubmitAnswer answers a pending Hermes clarify card of the session's
// in-flight turn. It implements agentruntime.AskAnswerSink; questions may be
// nil, since this runtime already cached them when it became the waiter (see
// clarify.go's askState).
func (r *Runtime) SubmitAnswer(ctx context.Context, sessionID int64, requestID string, questions []agentruntime.AskQuestion, answers []agentruntime.AskAnswer, skipped bool) error {
	r.mu.Lock()
	a := r.active[sessionID]
	r.mu.Unlock()
	if a == nil {
		return agentruntime.ErrNoActiveTurn
	}
	return a.resolveAsk(ctx, requestID, questions, answers, skipped)
}

// CloseSession tears down the gateway connections owned by this chat session.
func (r *Runtime) CloseSession(ctx context.Context, sessionID int64) {
	if sessionID <= 0 {
		return
	}
	r.mu.Lock()
	r.held.Forget(sessionID)
	r.streams[sessionID].close()
	delete(r.streams, sessionID)
	delete(r.kept, sessionID)
	owned := ownedSessions(r.active[sessionID], r.abandoning[sessionID])
	r.mu.Unlock()
	for _, sess := range owned {
		if err := sess.Close(ctx); err != nil {
			logger.Ctx(ctx).Warn("hermes runtime: close session failed",
				zap.Int64("sessionID", sessionID), zap.Error(err))
		}
	}
}

func ownedSessions(turns ...*activeTurn) []Session {
	var owned []Session
	for _, turn := range turns {
		if turn != nil && turn.sess != nil {
			owned = append(owned, turn.sess)
		}
	}
	return owned
}

// CloseAllSessions tears down every gateway connection (host shutdown).
func (r *Runtime) CloseAllSessions(ctx context.Context) {
	r.mu.Lock()
	r.held.Clear()
	for _, streams := range r.streams {
		streams.close()
	}
	clear(r.streams)
	clear(r.kept)
	owned := append(ownedSessions(slices.Collect(maps.Values(r.active))...),
		ownedSessions(slices.Collect(maps.Values(r.abandoning))...)...)
	r.mu.Unlock()
	for _, sess := range owned {
		if err := sess.Close(ctx); err != nil {
			logger.Ctx(ctx).Warn("hermes runtime: close session failed on shutdown", zap.Error(err))
		}
	}
}
