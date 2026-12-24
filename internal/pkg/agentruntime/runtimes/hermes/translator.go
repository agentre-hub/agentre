// Package hermes drives a running Hermes Agent `serve` through its TUI-gateway
// JSON-RPC protocol (newline-delimited JSON over a WebSocket).
//
// Hermes serves that protocol over both stdio and WebSocket — its
// `tui_gateway/ws.py` reuses `tui_gateway/server.py`'s dispatch — so the method
// and event catalog below is the gateway's own, not a transport-specific subset.
// The server accepts the WebSocket and immediately sends `gateway.ready`.
// Transport-independent frame coding lives in frame.go; client.go owns the
// WebSocket dial, token handshake and error classification. A turn covers
// create/resume session, prompt.submit, streaming the frames into sealed
// agentruntime events, and abort via session.interrupt. See docs/agent-backend.md
// and the Hermes source under tui_gateway/ for the method/event catalog.
package hermes

import (
	"encoding/json"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/shellloc"
)

// EventKind is one gateway event `params.type` (or a synthetic kind for unit
// tests). Unknown kinds translate to zero events.
type EventKind string

const (
	EventGatewayReady    EventKind = "gateway.ready"
	EventMessageStart    EventKind = "message.start"
	EventMessageDelta    EventKind = "message.delta"
	EventMessageInterim  EventKind = "message.interim"
	EventMessageComplete EventKind = "message.complete"
	EventThinkingDelta   EventKind = "thinking.delta"
	EventReasoningDelta  EventKind = "reasoning.delta"
	EventReasoningAvail  EventKind = "reasoning.available"
	EventToolStart       EventKind = "tool.start"
	EventToolGenerating  EventKind = "tool.generating"
	EventToolComplete    EventKind = "tool.complete"
	EventTodoUpdated     EventKind = "todo.updated"
	EventStatusUpdate    EventKind = "status.update"
	EventSessionUsage    EventKind = "session.usage"
	// EventSessionInfo says, among other things, whether a turn runs in the session.
	EventSessionInfo EventKind = "session.info"
	// EventSubagentStart / EventSubagentComplete bracket a delegated child;
	// nested children are relayed up through their parents to this session.
	EventSubagentStart    EventKind = "subagent.start"
	EventSubagentComplete EventKind = "subagent.complete"
	EventError            EventKind = "error"
	// EventRequestCancel withdraws an open server->client request; the turn,
	// not the translator, converges the matching card.
	EventRequestCancel EventKind = "request.cancel"
	// EventServerRequest is synthetic: the codec wraps a routed server->client
	// JSON-RPC request (Event.Request) into the ordered event stream.
	EventServerRequest EventKind = "agentre.server_request"
	// EventUnsupportedRequest is synthetic: the codec already answered a known-
	// unsupported reverse request (frame.go's unsupportedServerRequests)
	// immediately and queues this so the turn can map Event.Method onto a
	// readable purpose and leave a transcript notice (see approvals.go).
	EventUnsupportedRequest EventKind = "agentre.unsupported_request"
)

// Event is one decoded gateway event frame.
//
// Session is the live runtime session id the gateway stamped on the frame
// (`params.session_id`). The turn path filters by it; empty means a
// session-less frame (gateway.ready) that no turn owns.
type Event struct {
	Kind    EventKind
	Session string
	Payload json.RawMessage
	// Request is set only on EventServerRequest.
	Request *ServerRequest
	// Method is set only on EventUnsupportedRequest: the reverse-request
	// method Hermes sent that Agentre already answered immediately with no
	// card. Never carries params — see frame.go's answerUnsupportedRequest.
	Method string
}

// eventParams mirrors the gateway's event envelope:
// `{"method":"event","params":{"type":..,"session_id":..,"payload":..}}`.
type eventParams struct {
	Type      string          `json:"type"`
	SessionID string          `json:"session_id"`
	Payload   json.RawMessage `json:"payload"`
}

// decodeEventFrame parses the `params` object of a gateway event frame.
// A frame without a type is not an event and reports ok=false.
func decodeEventFrame(params []byte) (Event, bool) {
	if len(params) == 0 {
		return Event{}, false
	}
	var p eventParams
	if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.Type) == "" {
		return Event{}, false
	}
	return Event{Kind: EventKind(p.Type), Session: p.SessionID, Payload: p.Payload}, true
}

// decodePayload is the translator's tolerant decoder: a malformed or absent
// payload yields ok=false and the frame is dropped. The gateway is a separate
// process whose schema can drift; a bad frame must never wedge a live turn.
func decodePayload[T any](payload json.RawMessage) (T, bool) {
	var v T
	if len(payload) == 0 {
		return v, false
	}
	if err := json.Unmarshal(payload, &v); err != nil {
		return v, false
	}
	return v, true
}

type deltaPayload struct {
	Text string `json:"text"`
}

type toolStartPayload struct {
	ToolID  string          `json:"tool_id"`
	Name    string          `json:"name"`
	Context string          `json:"context"`
	Args    json.RawMessage `json:"args"`
}

type toolCompletePayload struct {
	ToolID  string          `json:"tool_id"`
	Name    string          `json:"name"`
	Args    json.RawMessage `json:"args"`
	Result  json.RawMessage `json:"result"`
	Summary string          `json:"summary"`
}

type messageCompletePayload struct {
	Text   string       `json:"text"`
	Status string       `json:"status"`
	Error  string       `json:"error"`
	Usage  usagePayload `json:"usage"`
	// PersistedTurn names the stored rows of the turn; Hermes leaves it, or the
	// list in it, out when it does not know them all.
	PersistedTurn *persistedTurn `json:"persisted_turn"`
}

// persistedTurn.UserRowIDs is the prompt's row, then one for each time the turn
// read messages sent meanwhile.
type persistedTurn struct {
	UserRowIDs []int64 `json:"user_row_ids"`
}

type sessionInfoPayload struct {
	Running *bool `json:"running"`
}

type usageEnvelope struct {
	Usage usagePayload `json:"usage"`
}

type usagePayload struct {
	Model      string `json:"model"`
	Input      int    `json:"input"`
	Output     int    `json:"output"`
	Reasoning  int    `json:"reasoning"`
	Prompt     int    `json:"prompt"`
	Completion int    `json:"completion"`
	Total      int    `json:"total"`
	Calls      int    `json:"calls"`
}

// subagentPayload is what `subagent.start` and `subagent.complete` say about a
// child: who it is and, on completion, what it spent. input_tokens includes
// cache (the child's session_prompt_tokens). Depth 0 is a child of this session.
type subagentPayload struct {
	SubagentID   string `json:"subagent_id"`
	DelegationID string `json:"delegation_id"`
	TaskIndex    int    `json:"task_index"`
	Depth        int    `json:"depth"`
	Model        string `json:"model"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
}

type errorPayload struct {
	Message string `json:"message"`
}

type statusPayload struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// translate is a pure function: one gateway event in, 0/1/n sealed
// agentruntime events out. It does not read or write runtime state; usage is
// returned as the gateway's cumulative snapshot and the drain loop's usageMeter
// turns it into per-turn deltas.
func translate(ev Event) (events []agentruntime.Event, usage *usagePayload, stopErr error) {
	switch ev.Kind {
	case EventMessageDelta, EventMessageInterim:
		p, ok := decodePayload[deltaPayload](ev.Payload)
		if !ok || p.Text == "" {
			return nil, nil, nil
		}
		return []agentruntime.Event{agentruntime.TextDelta{Text: p.Text}}, nil, nil

	case EventThinkingDelta, EventReasoningDelta, EventReasoningAvail:
		p, ok := decodePayload[deltaPayload](ev.Payload)
		if !ok || p.Text == "" {
			return nil, nil, nil
		}
		return []agentruntime.Event{agentruntime.ThinkingDelta{Text: p.Text}}, nil, nil

	case EventToolStart:
		p, ok := decodePayload[toolStartPayload](ev.Payload)
		if !ok || strings.TrimSpace(p.Name) == "" {
			return nil, nil, nil
		}
		call := agentruntime.ToolCall{
			ID:        strings.TrimSpace(p.ToolID),
			Name:      strings.TrimSpace(p.Name),
			Input:     cloneRaw(p.Args),
			Canonical: recognizeCanonical(p.Name, p.Args),
			Cwd:       terminalWorkdir(p.Name, p.Args),
		}
		return []agentruntime.Event{call}, nil, nil

	case EventToolGenerating:
		// The model began producing a tool call: a pure output-activity timing
		// signal (mirrors claudecode's content_block_start).
		return []agentruntime.Event{agentruntime.OutputActivity{}}, nil, nil

	case EventToolComplete:
		p, ok := decodePayload[toolCompletePayload](ev.Payload)
		if !ok || strings.TrimSpace(p.ToolID) == "" {
			return nil, nil, nil
		}
		return []agentruntime.Event{agentruntime.ToolResult{
			ToolCallID: strings.TrimSpace(p.ToolID),
			Content:    toolResultContent(p.Result),
			IsError:    toolResultIsError(p.Result),
			Cwd:        terminalResultCwd(p),
		}}, nil, nil

	case EventTodoUpdated:
		plan, ok := planFromTodoPayload(ev.Payload)
		if !ok {
			return nil, nil, nil
		}
		return []agentruntime.Event{agentruntime.PlanUpdated{Plan: plan}}, nil, nil

	case EventStatusUpdate:
		p, ok := decodePayload[statusPayload](ev.Payload)
		if !ok {
			return nil, nil, nil
		}
		text := strings.TrimSpace(p.Text)
		if text == "" {
			text = strings.TrimSpace(p.Kind)
		}
		if text == "" {
			return nil, nil, nil
		}
		return []agentruntime.Event{agentruntime.RuntimeStatus{Status: text}}, nil, nil

	case EventSessionUsage:
		// The gateway emits session.usage as `{"usage":{...}}`; the
		// session.usage RPC returns the inner object directly. Accept both.
		if env, ok := decodePayload[usageEnvelope](ev.Payload); ok && (env.Usage.Model != "" || env.Usage.Prompt != 0) {
			return nil, counters(env.Usage), nil
		}
		p, ok := decodePayload[usagePayload](ev.Payload)
		if !ok {
			return nil, nil, nil
		}
		return nil, counters(p), nil

	case EventError:
		p, _ := decodePayload[errorPayload](ev.Payload)
		msg := strings.TrimSpace(p.Message)
		if msg == "" {
			msg = "hermes gateway reported an error"
		}
		err := errGatewayTurn(msg)
		return []agentruntime.Event{agentruntime.ErrorEvent{Err: err}}, nil, err

	case EventMessageComplete:
		p, ok := decodePayload[messageCompletePayload](ev.Payload)
		if !ok {
			return nil, nil, nil
		}
		usage = counters(p.Usage)
		switch strings.TrimSpace(p.Status) {
		case "error":
			msg := strings.TrimSpace(p.Error)
			if msg == "" {
				msg = strings.TrimSpace(p.Text)
			}
			if msg == "" {
				msg = "hermes turn failed"
			}
			err := errGatewayTurn(msg)
			return []agentruntime.Event{agentruntime.ErrorEvent{Err: err}}, usage, err
		case "interrupted":
			return nil, usage, agentruntime.ErrAborted
		default:
			return nil, usage, nil
		}
	}

	// Every unknown frame produces no events, so a frame we do not understand
	// can never wedge the turn. Server requests and request.cancel are turn
	// state and handled by the drain loop, never here.
	return nil, nil, nil
}

// terminalWorkdir is the `workdir` a terminal call ran in; other tools, a missing
// or non-absolute workdir → "" (unknown).
func terminalWorkdir(name string, args json.RawMessage) string {
	if strings.TrimSpace(name) != "terminal" {
		return ""
	}
	var in struct {
		Workdir string `json:"workdir"`
	}
	if json.Unmarshal(args, &in) != nil {
		return ""
	}
	return shellloc.AbsDir(in.Workdir)
}

// terminalResultCwd prefers the `cwd` the terminal result reports, falling back
// to the call's workdir.
func terminalResultCwd(p toolCompletePayload) string {
	if strings.TrimSpace(p.Name) != "terminal" {
		return ""
	}
	var res struct {
		Cwd string `json:"cwd"`
	}
	if json.Unmarshal(p.Result, &res) == nil {
		if cwd := shellloc.AbsDir(res.Cwd); cwd != "" {
			return cwd
		}
	}
	return terminalWorkdir(p.Name, p.Args)
}

func cloneRaw(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return append(json.RawMessage(nil), b...)
}

// counters normalizes one cumulative snapshot: nil when the gateway reported no
// counter at all, and prompt / completion filled from input / output on builds
// that only send the latter.
func counters(u usagePayload) *usagePayload {
	if u.Model == "" && u.Prompt == 0 && u.Completion == 0 && u.Input == 0 &&
		u.Output == 0 && u.Total == 0 && u.Calls == 0 {
		return nil
	}
	if u.Prompt == 0 {
		// Some builds only fill `input`; it is the same canonical prompt total
		// once cache reads/writes are folded in.
		u.Prompt = u.Input
	}
	if u.Completion == 0 {
		u.Completion = u.Output
	}
	u.Model = strings.TrimSpace(u.Model)
	return &u
}

// messageCompleteText extracts the final assistant text from a message.complete
// payload, used only when no streamed delta arrived.
func messageCompleteText(payload json.RawMessage) string {
	p, _ := decodePayload[messageCompletePayload](payload)
	return p.Text
}

func toolResultContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

// toolResultIsError recognizes the common Hermes error shapes: an `error` key,
// or an explicit success/ok=false.
func toolResultIsError(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	if e, ok := m["error"]; ok && e != nil {
		if s, isString := e.(string); !isString || strings.TrimSpace(s) != "" {
			return true
		}
	}
	if v, ok := m["success"].(bool); ok && !v {
		return true
	}
	if v, ok := m["ok"].(bool); ok && !v {
		return true
	}
	return false
}

func planFromTodoPayload(payload json.RawMessage) (canonical.PlanUpdate, bool) {
	var p struct {
		Todos []map[string]any `json:"todos"`
	}
	if err := json.Unmarshal(payload, &p); err != nil || len(p.Todos) == 0 {
		return canonical.PlanUpdate{}, false
	}
	steps := make([]canonical.PlanStep, 0, len(p.Todos))
	for _, todo := range p.Todos {
		step := firstString(todo, "content", "task", "text", "step")
		if strings.TrimSpace(step) == "" {
			continue
		}
		steps = append(steps, canonical.PlanStep{
			ID:     firstString(todo, "id"),
			Step:   step,
			Status: normalizeTodoStatus(firstString(todo, "status")),
		})
	}
	if len(steps) == 0 {
		return canonical.PlanUpdate{}, false
	}
	return canonical.PlanUpdate{Steps: steps}, true
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func normalizeTodoStatus(status string) canonical.PlanStepStatus {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "in_progress", "inprogress", "active", "running":
		return canonical.StepInProgress
	case "completed", "complete", "done":
		return canonical.StepCompleted
	case "cancelled", "canceled": //nolint:misspell // accept both spellings from the gateway
		return canonical.StepCancelled
	default:
		return canonical.StepPending
	}
}

// recognizeCanonical maps Hermes' tool calls onto the shared canonical shapes via
// canonical.FromToolUse — the same rule set the end-of-turn recompute applies to
// the persisted blocks (write_file / patch / agent spawn). Everything else stays
// a raw tool card.
func recognizeCanonical(name string, rawInput json.RawMessage) canonical.CanonicalTool {
	if len(rawInput) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(rawInput, &m); err != nil {
		return nil
	}
	if c, ok := canonical.FromToolUse(name, m); ok {
		return c
	}
	return nil
}
