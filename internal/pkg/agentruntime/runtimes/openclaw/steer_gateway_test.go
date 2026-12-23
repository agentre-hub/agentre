package openclaw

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

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
)

const steerWait = 5 * time.Second

// steerGateway 照 2026.12.18 的行为假扮网关：会话状态跨连接保留；queueMode steer 的消息等
// 当前 run 的下一个步骤，被读到时按它自己的 runId 发一条 final；run 结束时还没读到的，网关会
// 紧接着自己拿它开一轮，除非先被 chat.abort 掉。
type steerGateway struct {
	t  *testing.T
	rt *Runtime

	scopes      []string
	dropMethods []string
	// addMethods 是另外广播的方法;有 chat.history 时按 history 应答它。
	addMethods []string
	// refuse 非空时按它拒绝某些请求（返回错误码）。
	refuse func(method string, params map[string]any) (code string)
	// waitStatus 是 agent.wait 报告的状态，空 = 还在跑。
	waitStatus string
	// beforeReply 在应答写出之前执行，用来插进别的帧或断开连接。
	beforeReply func(g *steerGateway, method string, params map[string]any)

	prompts chan steerGatewayRun
	stops   chan map[string]any

	mu     sync.Mutex
	conn   *websocket.Conn
	seq    int
	run    *steerGatewayRun
	steers []steerGatewayRun
	// owned 是网关自己拿去开过一轮的插话。
	owned []string
	calls []steerGatewayCall
	// history 是会话历史里的助手消息,从旧到新。
	history []map[string]any

	// connections 是来过几条连接,open 是还连着的;background 是会话记录里还在跑的后台命令数。
	connections, open, background int
	// waiting 是网关自己那一轮在跑时收到的用户消息:它们排在后面,各按自己的 runId 开轮。
	waiting []steerGatewayRun
	lastRun string
	// due 表示有后台命令刚跑完、网关正要为它开 run;absorbed 是这时被那个 run 吃掉的用户消息。
	due      bool
	absorbed []string
}

type steerGatewayCall struct {
	method string
	params map[string]any
}

type steerGatewayRun struct {
	id         string
	sessionKey string
	msg        steertest.Message
	// own 表示这是网关自己拿一条没赶上的插话开的 run。
	own bool
	// background 表示这是网关为跑完的后台命令开的 run。
	background bool
	// stopping 表示已经收到 chat.abort、终态还没发，见 waitStop。
	stopping bool
	seq      int
}

func newSteerGateway(t *testing.T) *steerGateway {
	t.Helper()
	g := &steerGateway{
		t: t, scopes: openclawgateway.RequiredOperatorScopes,
		prompts: make(chan steerGatewayRun, 16), stops: make(chan map[string]any, 16),
	}
	g.rt = New(runtimeResolver(t, runtimeGateway(t, func(conn *websocket.Conn, connection int) {
		runtimeHandshakeWith(t, conn, connection, g.scopes, g.addMethods, g.dropMethods...)
		g.mu.Lock()
		g.conn, g.seq = conn, 1
		g.connections++
		g.open++
		g.mu.Unlock()
		startupServe(conn, func(req runtimeRequestFrame) map[string]any {
			g.serve(req)
			return nil
		})
		g.mu.Lock()
		g.open--
		g.mu.Unlock()
	})))
	return g
}

func (g *steerGateway) request(sessionID int64) agentruntime.RunRequest {
	return agentruntime.RunRequest{
		Backend: runtimeBackend(), EngineProfileID: runtimeEngineProfileID,
		SessionID: sessionID, ConversationID: runtimeConversationID(sessionID),
	}
}

func (g *steerGateway) serve(req runtimeRequestFrame) {
	var params map[string]any
	_ = json.Unmarshal(req.Params, &params)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, steerGatewayCall{req.Method, params})
	if g.refuse != nil {
		if code := g.refuse(req.Method, params); code != "" {
			g.write(map[string]any{"type": "res", "id": req.ID, "ok": false, "error": map[string]any{"code": code, "message": "refused"}})
			return
		}
	}
	var payload any = map[string]any{}
	switch req.Method {
	case "exec.approval.list":
		payload = []any{}
	case "sessions.messages.subscribe":
		payload = map[string]any{"subscribed": true, "key": runtimeCanonicalKey(g.t, req.Params)}
	case "chat.send", "agent":
		payload = g.send(params)
	case "chat.abort":
		payload = g.abort(params)
	case "chat.history":
		payload = map[string]any{"messages": append([]map[string]any{}, g.history...)}
	case "sessions.describe":
		payload = map[string]any{"session": map[string]any{
			"backgroundProcessCount": g.background, "hasActiveRun": g.run != nil, "lastRunId": g.lastRun,
		}}
	case "agent.wait":
		payload = map[string]any{"status": g.waitStatus}
	}
	if g.beforeReply != nil {
		g.beforeReply(g, req.Method, params)
	}
	g.write(map[string]any{"type": "res", "id": req.ID, "ok": true, "payload": payload})
}

func (g *steerGateway) send(params map[string]any) any {
	id, _ := params["idempotencyKey"].(string)
	key, _ := params["sessionKey"].(string)
	run := steerGatewayRun{id: id, sessionKey: key, msg: steerGatewayMessage(params)}
	steer := params["queueMode"] == "steer"
	switch {
	case g.due && !steer && params["queueMode"] != "followup":
		// 网关正要为跑完的命令开 run:没点名 followup 的消息被它一起吃掉,只留下一条空回执。
		g.absorbed = append(g.absorbed, run.msg.Text)
		g.prompts <- run
		g.chat(&run, "final")
	case g.run != nil && g.run.background:
		g.waiting = append(g.waiting, run)
	case steer && g.run != nil:
		g.steers = append(g.steers, run)
	default:
		if g.run != nil && !g.run.stopping {
			// 上一条没赶上的插话没有被撤走：网关已经把它读掉了。
			g.prompts <- *g.run
		}
		run.own = steer
		g.run = &run
		if !steer {
			g.prompts <- run
		}
	}
	return map[string]any{"runId": id, "status": "started"}
}

func steerGatewayMessage(params map[string]any) steertest.Message {
	text, _ := params["message"].(string)
	msg := steertest.Message{Text: text}
	attachments, _ := params["attachments"].([]any)
	for _, raw := range attachments {
		a, _ := raw.(map[string]any)
		content, _ := a["content"].(string)
		if data, err := base64.StdEncoding.DecodeString(content); err == nil && len(data) > 0 && a["type"] == "image" {
			msg.Images++
		}
	}
	return msg
}

func (g *steerGateway) abort(params map[string]any) any {
	aborted := []string{}
	id, single := params["runId"].(string)
	kept := g.steers[:0:0]
	for _, st := range g.steers {
		if single && st.id != id {
			kept = append(kept, st)
			continue
		}
		aborted = append(aborted, st.id)
		g.chat(&st, "aborted")
	}
	g.steers = kept
	g.waiting = slices.DeleteFunc(g.waiting, func(st steerGatewayRun) bool {
		if single && st.id != id {
			return false
		}
		aborted = append(aborted, st.id)
		g.chat(&st, "aborted")
		return true
	})
	if g.run != nil && (!single || g.run.id == id) {
		aborted = append(aborted, g.run.id)
		if g.run.own {
			g.chat(g.run, "aborted")
			g.next()
		} else {
			g.run.stopping = true
			g.stops <- params
		}
	} else if !single {
		g.stops <- params
	}
	return map[string]any{"ok": true, "aborted": len(aborted) > 0, "runIds": aborted}
}

// next 是一个 run 结束之后：还排着的第一条插话由网关自己开一轮。
func (g *steerGateway) next() {
	g.lastRun, g.run = g.run.id, nil
	if len(g.waiting) > 0 {
		run := g.waiting[0]
		g.waiting = g.waiting[1:]
		g.run = &run
		g.prompts <- run
		return
	}
	if len(g.steers) == 0 {
		return
	}
	run := g.steers[0]
	run.own = true
	g.steers = g.steers[1:]
	g.run = &run
	g.owned = append(g.owned, run.msg.Text)
	g.agent(g.run, "lifecycle", map[string]any{"phase": "start"})
}

func (g *steerGateway) write(frame map[string]any) {
	if g.conn != nil {
		_ = g.conn.WriteJSON(frame)
	}
}

func (g *steerGateway) event(name string, payload map[string]any) {
	g.seq++
	g.write(map[string]any{"type": "event", "event": name, "seq": g.seq, "payload": payload})
}

func (g *steerGateway) agent(run *steerGatewayRun, stream string, data map[string]any) {
	run.seq++
	g.event("agent", map[string]any{"runId": run.id, "sessionKey": run.sessionKey, "seq": run.seq, "stream": stream, "data": data})
}

func (g *steerGateway) chat(run *steerGatewayRun, state string) {
	run.seq++
	g.event("chat", map[string]any{"runId": run.id, "sessionKey": run.sessionKey, "seq": run.seq, "state": state})
}

// say 让当前 run 说一句话。
func (g *steerGateway) say(text string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.agent(g.run, "assistant", map[string]any{"delta": text})
}

// sentRunID 交回某句话是以哪个 runId 送来的；调用方持有 mu。
func (g *steerGateway) sentRunID(text string) string {
	for _, call := range g.calls {
		if call.method == "chat.send" && call.params["message"] == text {
			id, _ := call.params["idempotencyKey"].(string)
			return id
		}
	}
	return ""
}

// drop 断开当前连接，之后客户端会自己重连。
func (g *steerGateway) drop() {
	if g.conn != nil {
		_ = g.conn.Close()
		g.conn = nil
	}
}

func (g *steerGateway) sent(method string) []map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []map[string]any{}
	for _, call := range g.calls {
		if call.method == method {
			out = append(out, call.params)
		}
	}
	return out
}

// ── steertest.Peer ──

func (g *steerGateway) Prompt(t *testing.T) steertest.Message {
	t.Helper()
	select {
	case run := <-g.prompts:
		// 网关收到开轮请求时，runtime 还没认下应答；等它把这一轮登记好才算在跑。
		require.Eventually(t, func() bool {
			g.rt.mu.RLock()
			defer g.rt.mu.RUnlock()
			return slices.ContainsFunc(activeTurns(g.rt), func(a *activeTurn) bool {
				id, _ := a.currentRun()
				return id == run.id
			})
		}, steerWait, 100*time.Microsecond, "the turn for %q never became active", run.msg.Text)
		return run.msg
	case <-time.After(steerWait):
		t.Fatal("the gateway got no prompt")
		return steertest.Message{}
	}
}

func activeTurns(rt *Runtime) []*activeTurn {
	out := make([]*activeTurn, 0, len(rt.active))
	for _, a := range rt.active {
		out = append(out, a)
	}
	return out
}

func (g *steerGateway) ReadInserted(*testing.T) steertest.Message {
	g.mu.Lock()
	defer g.mu.Unlock()
	var msg steertest.Message
	texts := make([]string, 0, len(g.steers))
	for _, st := range g.steers {
		texts = append(texts, st.msg.Text)
		msg.Images += st.msg.Images
		g.chat(&st, "final")
	}
	g.steers = nil
	msg.Text = strings.Join(texts, "\n")
	return msg
}

func (g *steerGateway) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	g.Stopped(t)
	return g.Prompt(t)
}

// Spend 让当前 run 写下一条带用量的助手消息。
func (g *steerGateway) Spend(_ *testing.T, input int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := len(g.history) + 1
	g.history = append(g.history, map[string]any{
		"role": "assistant", "model": "m", "timestamp": 1000 + n, "usage": map[string]any{"input": input},
		"__openclaw": map[string]any{"id": fmt.Sprintf("msg-%d", n), "seq": n},
	})
}

func (g *steerGateway) Finish(*testing.T) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.agent(g.run, "lifecycle", map[string]any{"phase": "end"})
	g.chat(g.run, "final")
	g.next()
}

func (g *steerGateway) Fail(*testing.T) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.agent(g.run, "lifecycle", map[string]any{"phase": "error", "error": "model unavailable"})
	g.next()
}

func (g *steerGateway) Stopped(t *testing.T) {
	t.Helper()
	g.waitStop(t)
}

// waitStop 等停止到达，让当前 run 随之以 aborted 结束，交回停止的参数。
func (g *steerGateway) waitStop(t *testing.T) map[string]any {
	t.Helper()
	select {
	case params := <-g.stops:
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.run != nil && g.run.stopping {
			g.chat(g.run, "aborted")
			g.next()
		}
		return params
	case <-time.After(steerWait):
		t.Fatal("the gateway got no chat.abort")
		return nil
	}
}
