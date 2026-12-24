package hermes

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// Hermes keeps running a turn whose client went away, and may run one it opened
// itself. A prompt submitted meanwhile is folded into that turn or gets its
// completion mixed up with it, so a turn first waits until the session is free
// and then for its own start.

// openedSession is a gateway session this connection is attached to.
type openedSession struct {
	liveSID   string
	storedKey string
	// busy: a turn was running at that moment. Its remaining events arrive here.
	busy bool
}

// openGatewaySession creates a fresh Hermes session or resumes the persisted
// stored session key. The live runtime id differs from the stored key and is
// what every later RPC (submit/interrupt/usage) must use.
func openGatewaySession(ctx context.Context, sess Session, req agentruntime.RunRequest, cwd string) (openedSession, error) {
	if stored := strings.TrimSpace(req.ProviderSessionID); stored != "" {
		live, busy, err := sess.Resume(ctx, stored)
		if err != nil {
			return openedSession{}, mapResumeError(err)
		}
		return openedSession{liveSID: live, storedKey: stored, busy: busy}, nil
	}
	live, stored, err := sess.Create(ctx, cwd)
	if err != nil {
		return openedSession{}, err
	}
	return openedSession{liveSID: live, storedKey: stored}, nil
}

// awaitFree waits until nothing runs in the session any more, including the turn
// Hermes may open for what the running one did not read. An image attached before
// that would go to the wrong turn.
func (a *activeTurn) awaitFree(ctx context.Context, waits followUpWaits) error {
	logger.Ctx(ctx).Info("hermes.Runtime: waiting for the turn Hermes is still running",
		zap.Int64("sessionID", a.sessionID), zap.String("liveSessionID", a.liveSID))
	passOver := func(ev Event) { a.passOver(ctx, ev) }
	for running := true; running; {
		if _, err := a.feed.awaitEnd(ctx, passOver); err != nil {
			return err
		}
		running = a.feed.awaitStart(followUpWaits{limit: waits.grace, grace: waits.asked}, nil, ctx.Done(), passOver)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

// awaitOwnStart passes over the turn that kept the prompt queued. otherRuns says
// that one is known to be running or about to start.
func (a *activeTurn) awaitOwnStart(ctx context.Context, otherRuns bool) error {
	otherStarted := false
	for {
		ev, ok, err := a.feed.next(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return streamEndedError(a.sess)
		}
		a.passOver(ctx, ev)
		if _, snapshot, _ := translate(ev); snapshot != nil {
			if err := a.usage.rebase(ctx, snapshot); err != nil {
				logger.Ctx(ctx).Error("hermes.Runtime: advance usage baseline failed", zap.Error(err))
			}
		}
		switch {
		case ev.Kind == EventMessageStart && (!otherRuns || otherStarted):
			return nil
		case ev.Kind == EventMessageStart:
			otherStarted = true
		case endsTurn(ev):
			otherRuns, otherStarted = false, false
		}
	}
}
