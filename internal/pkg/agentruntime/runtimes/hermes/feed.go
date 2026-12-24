package hermes

import (
	"context"
	"errors"
	"time"
)

// eventFeed is the ordered view of a connection's events: those read while a
// call was in flight come first. One goroutine uses it at a time; it outlives a
// turn when Hermes opens another one on the same connection.
type eventFeed struct {
	sess  Session
	ahead []Event
	// idle: going by the events handed out so far, Hermes confirmed that no turn
	// runs in the session.
	idle bool
}

func (f *eventFeed) pop() (Event, bool) {
	if len(f.ahead) == 0 {
		return Event{}, false
	}
	ev := f.ahead[0]
	f.ahead = f.ahead[1:]
	f.note(ev)
	return ev, true
}

// note keeps idle up to date with an event handed out.
func (f *eventFeed) note(ev Event) {
	switch {
	case ev.Kind == EventMessageStart, endsTurn(ev):
		f.idle = false
	case reportsIdle(ev):
		f.idle = true
	}
}

var (
	errGraceOver   = errors.New("hermes gateway: no event came in time")
	errInterrupted = errors.New("hermes gateway: interrupted while waiting")
)

// next waits for the next event. ok is false once the connection ended, err is
// ctx's.
func (f *eventFeed) next(ctx context.Context) (ev Event, ok bool, err error) {
	return f.nextOr(ctx, nil, nil)
}

// nextOr is next with two more things that end the wait, each with an error of
// its own. An event that is already there comes first.
func (f *eventFeed) nextOr(ctx context.Context, grace <-chan time.Time, interrupted <-chan struct{}) (ev Event, ok bool, err error) {
	if ev, ok = f.pop(); ok {
		return ev, true, nil
	}
	select {
	case <-ctx.Done():
		return Event{}, false, ctx.Err()
	case <-grace:
		return Event{}, false, errGraceOver
	case <-interrupted:
		return Event{}, false, errInterrupted
	case ev, ok = <-f.sess.Events():
		f.note(ev)
		return ev, ok, nil
	}
}

// during keeps taking events off the connection while fn waits for an answer:
// the read loop blocks on an event nobody takes, and with it that answer.
func (f *eventFeed) during(fn func()) {
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-done:
				return
			case ev, ok := <-f.sess.Events():
				if !ok {
					return
				}
				f.ahead = append(f.ahead, ev)
			}
		}
	}()
	fn()
	close(done)
	<-finished
	for {
		select {
		case ev, ok := <-f.sess.Events():
			if ok {
				f.ahead = append(f.ahead, ev)
				continue
			}
		default:
		}
		return
	}
}

// followUpWaits bound the wait for the turn Hermes opens on its own after one
// ended. In 0.23.4 that turn starts at most 0.32 s after Hermes reported the
// session idle, which itself came up to 0.7 s after message.complete.
type followUpWaits struct {
	// limit applies while Hermes has not reported the session idle.
	limit time.Duration
	// grace runs from that report, asked when a message is waiting to go out.
	grace, asked time.Duration
	// report is how long a stop waits to hear what the stopped turn had read. That
	// came 0.1 to 0.8 s after the interrupt.
	report time.Duration
}

var defaultFollowUpWaits = followUpWaits{
	limit: 10 * time.Second, grace: 3 * time.Second, asked: time.Second, report: time.Second,
}

// sure is w where a message is known to be unread, and less patient where that is
// only possible: mostly nothing follows then.
func (w followUpWaits) sure(known bool) followUpWaits {
	if !known {
		w.limit, w.grace = w.grace, w.asked
	}
	return w
}

// awaitStart reads on after the end of a turn and reports whether Hermes started
// another one. asked fires when somebody waits for the outcome, stop ends the
// wait; each sees every event passed over.
func (f *eventFeed) awaitStart(w followUpWaits, asked, stop <-chan struct{}, each func(Event)) bool {
	first, wait, idle := w.limit, w.grace, f.idle
	if idle {
		first = w.grace
	}
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		ev, ok := f.pop()
		if !ok {
			select {
			case <-stop:
				return false
			case <-timer.C:
				return false
			case <-asked:
				// Once: more messages must not stretch the wait.
				asked = nil
				if wait = w.asked; idle {
					timer.Reset(wait)
				}
				continue
			case ev, ok = <-f.sess.Events():
				if !ok {
					return false
				}
				f.note(ev)
			}
		}
		switch {
		case ev.Kind == EventMessageStart:
			return true
		case endsTurn(ev):
			// Hermes gave that turn up before it started.
			each(ev)
			return false
		case reportsIdle(ev) && !idle:
			idle = true
			timer.Reset(wait)
		}
		each(ev)
	}
}

// awaitEnd reads on to the event that ends the running turn: its last one, or the
// report that the session is idle where that one was lost with a connection.
func (f *eventFeed) awaitEnd(ctx context.Context, each func(Event)) (Event, error) {
	for {
		ev, ok, err := f.next(ctx)
		if err != nil {
			return Event{}, err
		}
		if !ok {
			return Event{}, streamEndedError(f.sess)
		}
		each(ev)
		if endsTurn(ev) || reportsIdle(ev) {
			return ev, nil
		}
	}
}

func endsTurn(ev Event) bool { return ev.Kind == EventMessageComplete || ev.Kind == EventError }

// reportsIdle: Hermes says no turn runs in the session. The next one may still be
// waiting to start.
func reportsIdle(ev Event) bool {
	if ev.Kind != EventSessionInfo {
		return false
	}
	p, ok := decodePayload[sessionInfoPayload](ev.Payload)
	return ok && p.Running != nil && !*p.Running
}
