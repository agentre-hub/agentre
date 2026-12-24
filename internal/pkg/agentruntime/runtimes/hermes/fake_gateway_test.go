package hermes

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
)

const peerWait = 10 * time.Second

// fakeGateway is a scripted `hermes serve` holding one session across
// connections, the way the real one does: staged attachments and the running
// turn belong to the session, not to the socket.
//
// The order and shape of what follows a turn is the one recorded from Hermes
// 0.23.4: message.complete names the user rows of the turn, session.info reports
// the session idle, and then the steers no step read are joined into one prompt
// that Hermes runs as a turn of its own, also after a stop. A stop reaching that
// turn at its message.start ends it before the model sees anything.
type fakeGateway struct {
	url     string
	prompts chan steertest.Message

	mu          sync.Mutex
	conn        *websocket.Conn // the connection attached last
	running     bool
	interrupted chan struct{} // closed when the current turn is asked to stop
	steers      []string      // accepted, not read yet
	queue       []string      // prompts submitted while a turn was running
	rows        []string      // texts of the session's user rows; the id is the index + 1
	turnRow     int           // index of the running turn's prompt row, -1 while it has none
	staged      []string      // attachment paths the next prompt.submit takes
	uploads     []uploadedImage
	attachCalls int
	calls       []string
	refuse      map[string]string   // method -> error answered instead of doing it
	gates       map[string]chan any // method -> reply withheld until the channel closes
	spent       int64               // input tokens the session has cost so far

	// hideSteerRows leaves user_row_ids out once a steer was read, as Hermes does
	// when a row of the turn is not committed.
	hideSteerRows bool
	// hideRows leaves the rows of every turn out.
	hideRows bool
	// stopsItself ends an interrupted turn even when the test does not, with Stopped.
	stopsItself bool
	// noFollowUp keeps the steers nobody read past the end of the turn, as Hermes
	// does with one it accepts in the last moments: the next turn finds them.
	noFollowUp bool
	// tooLate is how many of the steers it keeps so while it runs the others.
	tooLate int
	// folded are prompts that ended up inside a running turn.
	folded []string
	// followUpGate, when set, is awaited between a turn's end and the next start.
	followUpGate chan struct{}
	// results are the finished background delegations Hermes has yet to hand back,
	// each in a turn of its own behind the missed steers; resultsFirst swaps the two.
	results      []string
	resultsFirst bool
	// stopped has the next turn wait for its stop before the model reads it.
	stopped bool
	open    int // connections
	answers map[string]json.RawMessage
}

type uploadedImage struct {
	filename string
	data     string
}

func newFakeGateway(t *testing.T) *fakeGateway {
	t.Helper()
	g := &fakeGateway{
		prompts: make(chan steertest.Message, 64), interrupted: make(chan struct{}),
		refuse: map[string]string{}, gates: map[string]chan any{}, turnRow: -1,
		answers: map[string]json.RawMessage{},
	}
	g.url = newHermesTestServer(t, "tok", func(conn *websocket.Conn) {
		g.count(1)
		defer g.count(-1)
		writeReady(t, conn)
		for {
			_, line, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			if req.Method != "" {
				g.serve(conn, req.ID, req.Method, req.Params)
				continue
			}
			g.mu.Lock()
			g.answers[idString(req.ID)] = append(req.Result, req.Error...)
			g.mu.Unlock()
		}
	}).URL
	return g
}

func (g *fakeGateway) serve(conn *websocket.Conn, id json.RawMessage, method string, params map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, method)
	reply := map[string]any{"jsonrpc": "2.0", "id": id}
	if message, refused := g.refuse[method]; refused {
		reply["error"] = map[string]any{"code": 4010, "message": message}
	} else {
		reply["result"] = g.handle(conn, method, params)
	}
	if gate := g.gates[method]; gate != nil {
		go func() {
			<-gate
			g.mu.Lock()
			defer g.mu.Unlock()
			_ = conn.WriteJSON(reply)
		}()
		return
	}
	_ = conn.WriteJSON(reply)
}

func (g *fakeGateway) handle(conn *websocket.Conn, method string, params map[string]any) any {
	str := func(key string) string { s, _ := params[key].(string); return s }
	switch method {
	case "session.create":
		return map[string]any{"session_id": "live-1", "stored_session_id": "stored-1"}
	case "session.resume":
		g.conn = conn
		return map[string]any{"session_id": "live-1", "running": g.running}
	case "session.history":
		messages := []any{}
		for i, text := range g.rows {
			messages = append(messages, map[string]any{"role": "user", "row_id": i + 1, "text": text},
				map[string]any{"role": "assistant", "text": "ok"})
		}
		return map[string]any{"count": len(messages), "messages": messages}
	case "image.attach_bytes":
		g.attachCalls++
		data, _ := base64.StdEncoding.DecodeString(str("content_base64"))
		g.uploads = append(g.uploads, uploadedImage{filename: str("filename"), data: string(data)})
		path := fmt.Sprintf("/images/upload_%d.png", g.attachCalls)
		g.staged = append(g.staged, path)
		return map[string]any{"attached": true, "path": path, "count": len(g.staged)}
	case "image.detach":
		before := len(g.staged)
		g.staged = slices.DeleteFunc(g.staged, func(p string) bool { return p == str("path") })
		return map[string]any{"detached": len(g.staged) != before, "count": len(g.staged)}
	case "prompt.submit":
		g.conn = conn
		if g.running {
			if queued, _ := params["queued"].(bool); !queued {
				g.folded = append(g.folded, str("text"))
				return map[string]any{"status": "redirected"}
			}
			g.queue = append(g.queue, str("text"))
			return map[string]any{"status": "queued"}
		}
		g.begin()
		g.read(str("text"))
		return map[string]any{"status": "streaming", "user_row_id": len(g.rows)}
	case "session.steer":
		if !g.running {
			return map[string]any{"status": "rejected"}
		}
		g.steers = append(g.steers, str("text"))
		return map[string]any{"status": "queued"}
	case "session.interrupt":
		select {
		case <-g.interrupted:
		default:
			close(g.interrupted)
			if g.stopsItself && g.turnRow >= 0 {
				stopped := g.interrupted
				time.AfterFunc(200*time.Millisecond, func() { g.endStopped(stopped) })
			}
		}
		return map[string]any{"status": "interrupted"}
	case "session.usage":
		return g.usage()
	default:
		return map[string]any{}
	}
}

// usage is the session total the gateway reports; the caller holds mu.
func (g *fakeGateway) usage() map[string]any {
	if g.spent == 0 {
		return map[string]any{}
	}
	return map[string]any{"model": "hermes-3", "input": g.spent, "prompt": g.spent, "total": g.spent, "calls": 1}
}

// begin starts a turn; the caller holds mu.
func (g *fakeGateway) begin() {
	g.running, g.interrupted, g.turnRow = true, make(chan struct{}), -1
	g.event("message.start", map[string]any{"turn_id": "t"})
}

// read hands the running turn's prompt to the model; the caller holds mu.
func (g *fakeGateway) read(text string) {
	g.turnRow, g.rows = len(g.rows), append(g.rows, text)
	g.prompts <- steertest.Message{Text: text, Images: len(g.staged)}
	g.staged = nil
}

func (g *fakeGateway) end(payload map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.complete(payload)
}

// complete ends the running turn and starts whatever comes next; the caller
// holds mu.
func (g *fakeGateway) complete(payload map[string]any) {
	payload["usage"] = g.usage()
	if g.turnRow >= 0 && !g.hideRows {
		receipt := map[string]any{"user_row_id": g.turnRow + 1}
		if len(g.rows)-g.turnRow == 1 || !g.hideSteerRows {
			ids := []int{}
			for i := g.turnRow; i < len(g.rows); i++ {
				ids = append(ids, i+1)
			}
			receipt["user_row_ids"] = ids
		}
		payload["persisted_turn"] = receipt
	}
	g.event("message.complete", payload)
	g.running = false
	g.event("session.info", map[string]any{"running": false, "usage": g.usage()})
	if gate := g.followUpGate; gate != nil {
		go func() {
			<-gate
			g.mu.Lock()
			defer g.mu.Unlock()
			g.next(payload["status"] == "complete" && !g.stopped)
		}()
		return
	}
	g.next(payload["status"] == "complete")
}

// next runs the turn after one that ended; the caller holds mu.
func (g *fakeGateway) next(normally bool) {
	if len(g.results) > 0 && (g.resultsFirst || len(g.steers) == 0 || g.noFollowUp) {
		text := g.results[0]
		g.results = g.results[1:]
		g.begin()
		g.read(text)
		return
	}
	if len(g.steers) > 0 && !g.noFollowUp {
		now := len(g.steers) - g.tooLate
		text := strings.Join(g.steers[:now], "\n")
		g.steers, g.tooLate = g.steers[now:], 0
		g.begin()
		if normally {
			g.read(text)
			return
		}
		stop := g.interrupted
		go func() {
			select {
			case <-stop:
				g.end(map[string]any{"text": "Stopped before this turn started.", "status": "interrupted"})
			case <-time.After(2 * time.Second):
				g.mu.Lock()
				defer g.mu.Unlock()
				g.read(text)
			}
		}()
		return
	}
	if len(g.queue) > 0 {
		text := g.queue[0]
		g.queue = g.queue[1:]
		g.begin()
		g.read(text)
	}
}

// delegate starts a background subagent.
func (g *fakeGateway) delegate(id string) {
	g.push("subagent.start", map[string]any{"subagent_id": "sub-" + id, "delegation_id": id, "depth": 0})
}

// delegationDone finishes it; Hermes hands the result back as soon as it is free.
func (g *fakeGateway) delegationDone(id string, input int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.event("subagent.complete", map[string]any{
		"subagent_id": "sub-" + id, "delegation_id": id, "depth": 0, "model": "hermes-3", "input_tokens": input,
	})
	g.results = append(g.results, "result "+id)
	if !g.running {
		g.next(true)
	}
}

// event pushes one gateway event; the caller holds mu.
func (g *fakeGateway) event(kind string, payload map[string]any) {
	_ = g.conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "event",
		"params": map[string]any{"type": kind, "session_id": "live-1", "payload": payload}})
}

// dropConnection cuts the socket; the turn goes on without it.
func (g *fakeGateway) dropConnection() {
	g.mu.Lock()
	defer g.mu.Unlock()
	_ = g.conn.UnderlyingConn().Close()
}

// refuseCalls makes the gateway answer method with an error; "" lifts it.
func (g *fakeGateway) refuseCalls(method, message string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if message == "" {
		delete(g.refuse, method)
		return
	}
	g.refuse[method] = message
}

// withholdReplies carries method out but answers only once the returned func runs.
func (g *fakeGateway) withholdReplies(method string) (release func()) {
	gate := make(chan any)
	g.mu.Lock()
	g.gates[method] = gate
	g.mu.Unlock()
	return sync.OnceFunc(func() {
		g.mu.Lock()
		delete(g.gates, method)
		g.mu.Unlock()
		close(gate)
	})
}

func (g *fakeGateway) count(delta int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open += delta
}

func (g *fakeGateway) connections() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open
}

// ask sends the client a request; answered returns what came back.
func (g *fakeGateway) ask(id, method string, params map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	_ = g.conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func (g *fakeGateway) answered(id string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return string(g.answers[id])
}

func (g *fakeGateway) push(kind string, payload map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.event(kind, payload)
}

func (g *fakeGateway) foldedPrompts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.folded)
}

func (g *fakeGateway) called(method string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, m := range g.calls {
		if m == method {
			n++
		}
	}
	return n
}

func (g *fakeGateway) stagedImages() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.staged)
}

func (g *fakeGateway) uploadedImages() []uploadedImage {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.uploads)
}

// The steertest.Peer side.

func (g *fakeGateway) Prompt(t *testing.T) steertest.Message {
	t.Helper()
	select {
	case msg := <-g.prompts:
		return msg
	case <-time.After(peerWait):
		t.Fatal("no prompt.submit arrived")
		return steertest.Message{}
	}
}

func (g *fakeGateway) ReadInserted(*testing.T) steertest.Message {
	g.mu.Lock()
	defer g.mu.Unlock()
	read := strings.Join(g.steers, "\n")
	if read != "" {
		g.rows = append(g.rows, read)
	}
	g.steers = nil
	return steertest.Message{Text: read}
}

func (g *fakeGateway) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	g.Stopped(t)
	return g.Prompt(t)
}

// Spend finishes one model call: the gateway pushes the new session total.
func (g *fakeGateway) Spend(_ *testing.T, input int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.spent += input
	g.event("session.usage", map[string]any{"usage": g.usage()})
}

func (g *fakeGateway) Finish(*testing.T) { g.end(map[string]any{"text": "ok", "status": "complete"}) }

func (g *fakeGateway) Fail(*testing.T) {
	g.end(map[string]any{"status": "error", "error": "model unavailable"})
}

func (g *fakeGateway) Stopped(t *testing.T) {
	t.Helper()
	g.mu.Lock()
	interrupted := g.interrupted
	g.mu.Unlock()
	select {
	case <-interrupted:
	case <-time.After(peerWait):
		require.Fail(t, "the gateway was never asked to stop")
	}
	g.endStopped(interrupted)
}

// endStopped ends the turn whose interruption is given, unless it already ended.
func (g *fakeGateway) endStopped(interrupted chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running && g.interrupted == interrupted {
		g.complete(map[string]any{"text": "", "status": "interrupted"})
	}
}

func (g *fakeGateway) noteStopped() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
}

// runOther has the session run a turn some other client asked for.
func (g *fakeGateway) runOther(text string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.begin()
	g.read(text)
}
