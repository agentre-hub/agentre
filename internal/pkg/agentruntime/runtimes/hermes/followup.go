package hermes

import (
	"context"
	"slices"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/orderedpipe"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

var (
	_ agentruntime.AutonomousTurnSource   = (*Runtime)(nil)
	_ agentruntime.SubagentActivitySource = (*Runtime)(nil)
)

// A steer the running turn never read does not get lost in Hermes: right after
// message.complete it runs what is left, joined into one prompt, as a turn of its
// own on the same connection — also when the turn was stopped. After a normal end
// that turn is handed to the host as an AutonomousTurn. After a stop or an error the
// message counts as undelivered, after a "now" it goes out with that one: either way
// Hermes must not answer it on its own, so its turn is stopped as it starts.

// triggerQueuedMessage is the trigger claudecode gives the same kind of turn.
const triggerQueuedMessage = "queued_message"

// triggerExternal names a follow-up whose messages are all in the transcript already.
const triggerExternal = "external"

// sessionStreams carry what a session yields outside of Run. They last until the
// session is closed.
type sessionStreams struct {
	turns *orderedpipe.Pipe[agentruntime.AutonomousTurn]
	// spent has the usage of the turns the host never sees.
	spent *orderedpipe.Pipe[agentruntime.SubagentActivity]
}

func newSessionStreams() *sessionStreams {
	return &sessionStreams{
		turns: orderedpipe.New[agentruntime.AutonomousTurn](),
		spent: orderedpipe.New[agentruntime.SubagentActivity](),
	}
}

func (s *sessionStreams) close() {
	if s != nil {
		s.turns.Close()
		s.spent.Close()
	}
}

// AutonomousTurns implements agentruntime.AutonomousTurnSource. The channel
// closes with the session; an unknown one has no turns.
func (r *Runtime) AutonomousTurns(sessionID int64) <-chan agentruntime.AutonomousTurn {
	r.mu.Lock()
	defer r.mu.Unlock()
	if streams := r.streams[sessionID]; streams != nil {
		return streams.turns.Out()
	}
	return closedChan[agentruntime.AutonomousTurn]()
}

// SubagentActivity implements agentruntime.SubagentActivitySource. It only ever
// carries usage, so ToolCallID is empty.
func (r *Runtime) SubagentActivity(sessionID int64) <-chan agentruntime.SubagentActivity {
	r.mu.Lock()
	defer r.mu.Unlock()
	if streams := r.streams[sessionID]; streams != nil {
		return streams.spent.Out()
	}
	return closedChan[agentruntime.SubagentActivity]()
}

func closedChan[T any]() <-chan T {
	ch := make(chan T)
	close(ch)
	return ch
}

// openSteers are the messages whose fate the end of a turn has to settle, in the
// order Hermes holds them. First come the told ones: Hermes kept them past the end
// of an earlier turn, and what became of them was reported then.
//
// That happens to a message accepted in the last moments of a turn: no frame shows
// it, and Hermes runs it after the turn that comes next.
type openSteers struct {
	reqs []agentruntime.SteerRequest
	told int
	// unwanted and unsure are about the told ones: nobody wants them answered any
	// more, and it is not known whether Hermes has them at all.
	unwanted, unsure bool
}

func (o openSteers) untold() []agentruntime.SteerRequest { return o.reqs[o.told:] }

// first are the untold among the first n messages.
func (o openSteers) first(n int) []agentruntime.SteerRequest { return o.reqs[min(o.told, n):n] }

func (o openSteers) after(n int) openSteers {
	o.reqs, o.told = o.reqs[n:], max(o.told-n, 0)
	return o
}

// wanted: a turn answering these messages is to be shown.
func (o openSteers) wanted() bool {
	return len(o.untold()) > 0 || o.told > 0 && !o.unwanted
}

func (o openSteers) onlyUnsure() bool { return o.unsure && len(o.untold()) == 0 }

// keep remembers the messages no turn followed for. Those already kept once had a
// whole turn since; only one that failed may have left them where they were. as
// carries the flags. The caller holds r.mu.
func (r *Runtime) keep(turn *activeTurn, open, as openSteers) {
	left := open.untold()
	if turn.failed {
		left = open.reqs
	}
	if len(left) == 0 || r.streams[turn.sessionID] == nil {
		return
	}
	as.reqs, as.told = left, len(left)
	r.kept[turn.sessionID] = as
}

// keepUnanswered finds out whether a turn Hermes opened answers all it was opened
// for: a message accepted while the turn before was closing is left for the next.
// And where a subagent's result was due as well, it may have been that.
func (r *Runtime) keepUnanswered(turn *activeTurn) {
	answers := turn.answers
	turn.answers = nil // only its first message can be the answer
	resultDue := turn.background.owed > 0
	if len(answers) == 0 || len(answers) == 1 && !resultDue || len(turn.userRows) == 0 {
		return
	}
	ctx, cancel := r.settleContext(turn, turn.stoppedByUser())
	defer cancel()
	prompt := turn.userRows[:1]
	texts, err := turn.userTexts(ctx)
	if err != nil {
		return
	}
	answered, ok := readInto(prompt, texts, answers)
	switch {
	case !ok && resultDue && texts[prompt[0]] != "":
		turn.background.reentered()
		answered = 0
	case !ok || answered == len(answers):
		return
	}
	left := answers[answered:]
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.streams[turn.sessionID] != nil {
		r.kept[turn.sessionID] = openSteers{reqs: left, told: len(left)}
	}
}

// settleContext is for finding out what became of the turn's messages. A stop
// waits only briefly for that.
func (r *Runtime) settleContext(turn *activeTurn, stopped bool) (context.Context, context.CancelFunc) {
	if !stopped {
		return context.WithCancel(turn.ctx)
	}
	return context.WithTimeout(context.WithoutCancel(turn.ctx), r.waits.report)
}

func (a *activeTurn) userTexts(ctx context.Context) (texts map[int64]string, err error) {
	a.feed.during(func() { texts, err = a.sess.UserTexts(ctx, a.liveSID) })
	if err != nil {
		logger.Ctx(ctx).Warn("hermes.Runtime: read session history failed",
			zap.Int64("sessionID", a.sessionID), zap.Error(err))
	}
	return texts, err
}

// findRead counts how many of the messages the turn read; known is false where
// Hermes does not say.
func (r *Runtime) findRead(turn *activeTurn, open openSteers, result *agentruntime.RunResult, stopped bool) (read int, known bool) {
	if len(open.reqs) == 0 {
		return 0, true
	}
	ctx, cancel := r.settleContext(turn, stopped)
	defer cancel()
	if stopped && !turn.ended && len(open.untold()) > 0 {
		end, err := turn.feed.awaitEnd(ctx, func(ev Event) {
			turn.passOver(ctx, ev)
			turn.reportUsage(ctx, ev, result)
		})
		if err == nil {
			turn.noteEnd(end)
		}
	}
	return turn.messagesRead(ctx, open)
}

// messagesRead compares the messages, which Hermes reads in the order it holds
// them, with the user rows of the turn that ended.
func (a *activeTurn) messagesRead(ctx context.Context, open openSteers) (read int, known bool) {
	// The first user row is the prompt. Hermes joins what it reads at one point, so
	// the others hold at least one message each.
	rows := len(a.userRows) - 1
	switch {
	case rows < 0:
		return 0, false
	case rows == 0:
		return 0, true
	case rows == len(open.reqs):
		return rows, true
	}
	texts, err := a.userTexts(ctx)
	if err != nil {
		return 0, false
	}
	if n, ok := readInto(a.userRows[1:], texts, open.reqs); ok {
		return n, true
	}
	// Hermes did not have the told ones after all.
	n, ok := readInto(a.userRows[1:], texts, open.untold())
	if !ok {
		return 0, false
	}
	return open.told + n, true
}

// readInto counts the messages the rows are made of.
func readInto(rows []int64, texts map[int64]string, reqs []agentruntime.SteerRequest) (int, bool) {
	next := 0
	for _, id := range rows {
		row := texts[id]
		if row == "" {
			return 0, false
		}
		for joined := ""; joined != row; next++ {
			if next == len(reqs) {
				return 0, false
			}
			if joined != "" {
				joined += "\n"
			}
			joined += strings.TrimSpace(promptText(reqs[next].Text, reqs[next].Blocks))
		}
	}
	return next, true
}

// passOver deals with an event of a turn, or between turns, that the host does
// not see. A request is declined: nobody would answer it.
func (a *activeTurn) passOver(ctx context.Context, ev Event) {
	if ev.Kind == EventServerRequest && ev.Request != nil {
		a.reject(ctx, ev.Request)
	}
}

// nudge says that something waits for this turn's follow-up to be settled.
func (a *activeTurn) nudge() {
	select {
	case a.asked <- struct{}{}:
	default:
	}
}

// openFollowUp hands the turn Hermes just started to the host and closes the one
// before it. Messages find the new turn from then on. It returns nil when there
// is nobody to hand it to.
func (r *Runtime) openFollowUp(turn *activeTurn, result *agentruntime.RunResult, missed openSteers) (*activeTurn, *agentruntime.RunResult) {
	next := newActiveTurn(context.WithoutCancel(turn.ctx), turn.sessionID)
	next.followUp, next.running, next.answers = true, true, missed.reqs
	next.sess, next.liveSID, next.feed, next.usage = turn.sess, turn.liveSID, turn.feed, turn.usage.next()
	next.background = turn.background
	next.token.Store(r.lastToken.Add(1))
	nextResult := &agentruntime.RunResult{ProviderSessionID: result.ProviderSessionID, TurnToken: next.token.Load()}

	r.mu.Lock()
	streams := r.streams[turn.sessionID]
	if streams == nil || turn.stoppedByUser() {
		r.mu.Unlock()
		return nil, nil
	}
	r.active[turn.sessionID] = next
	r.mu.Unlock()
	result.Usage = turn.usage.total()
	turn.emit(agentruntime.Done{})
	turn.closeOut()
	close(turn.over)

	queued := make([]agentruntime.ConsumedSteer, 0, len(missed.untold()))
	for _, req := range missed.untold() {
		queued = append(queued, req.Consumed())
	}
	trigger := triggerQueuedMessage
	if len(queued) == 0 {
		trigger = triggerExternal
	}
	streams.turns.Push(agentruntime.AutonomousTurn{
		Events: next.out, Result: nextResult, Trigger: trigger,
		TurnToken: nextResult.TurnToken, Queued: queued,
	})
	logger.Ctx(turn.ctx).Info("hermes.Runtime: Hermes answers unread messages in a turn of its own",
		zap.Int64("sessionID", turn.sessionID), zap.Int("messages", len(queued)))
	return next, nextResult
}

// abandonFollowUp keeps Hermes from answering messages nobody wants answered any
// more. The host is not waiting; only the next prompt does. What the stopped turns
// still cost is reported.
func (r *Runtime) abandonFollowUp(turn *activeTurn, open openSteers) {
	ctx := context.WithoutCancel(turn.ctx)
	var spent []usage.Entry
	passOver := func(ev Event) {
		turn.passOver(ctx, ev)
		_, report, _ := turn.spentIn(ctx, ev)
		spent = append(spent, report.Entries...)
	}
	defer func() {
		_ = turn.sess.Close(ctx)
		defer close(turn.quiet)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.abandoning[turn.sessionID] == turn {
			delete(r.abandoning, turn.sessionID)
		}
		if streams := r.streams[turn.sessionID]; streams != nil && len(spent) > 0 {
			events := make(chan agentruntime.Event, 1)
			events <- agentruntime.UsageReported{Entries: spent}
			close(events)
			streams.spent.Push(agentruntime.SubagentActivity{Events: events})
		}
	}()

	if !turn.ended {
		end, err := r.awaitEndFor(ctx, turn, passOver)
		if err != nil {
			return
		}
		turn.noteEnd(end)
	}
	limited, cancel := context.WithTimeout(ctx, r.waits.limit)
	read, known := turn.messagesRead(limited, open)
	cancel()
	if open = open.after(read); len(open.reqs) == 0 {
		return
	}
	if !turn.followed && !turn.feed.awaitStart(r.waits.sure(known && !open.onlyUnsure()), turn.asked, nil, passOver) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.keep(turn, open, openSteers{unwanted: true, unsure: !known})
		return
	}
	var err error
	turn.feed.during(func() { err = turn.sess.Interrupt(ctx, turn.liveSID) })
	logger.Ctx(ctx).Info("hermes.Runtime: stopped the turn Hermes opened after a stopped one",
		zap.Int64("sessionID", turn.sessionID), zap.Error(err))
	_, _ = r.awaitEndFor(ctx, turn, passOver)
}

// awaitEndFor bounds the wait for a turn that was told to stop: one that never
// answers must not hold up the next prompt, which looks for itself whether
// Hermes is still busy.
func (r *Runtime) awaitEndFor(ctx context.Context, turn *activeTurn, each func(Event)) (Event, error) {
	limited, cancel := context.WithTimeout(ctx, r.waits.limit)
	defer cancel()
	return turn.feed.awaitEnd(limited, each)
}

// noteEnd remembers what the event that ended the turn says about it.
func (a *activeTurn) noteEnd(ev Event) {
	a.ended = true
	if ev.Kind != EventMessageComplete {
		a.failed = ev.Kind == EventError
		return
	}
	p, _ := decodePayload[messageCompletePayload](ev.Payload)
	a.failed = p.Status == "error"
	if p.PersistedTurn != nil {
		a.userRows = slices.Clone(p.PersistedTurn.UserRowIDs)
	}
}
