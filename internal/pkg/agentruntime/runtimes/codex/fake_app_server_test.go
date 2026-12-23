package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	pkgcodex "github.com/agentre-hub/agentre/pkg/codex"
)

const (
	peerWait      = 5 * time.Second
	steerTestSess = int64(31)
)

// fakeAppServer 是一台会 turn/steer 的假 codex app-server，隔着真的 pkg/codex 客户端说 JSON-RPC。
// 它照实测行事：读到一条插话时回一条带 clientId 的 userMessage；中断时丢掉还没读的插话。
type fakeAppServer struct {
	t *testing.T
	// prompts 送来每一轮的输入；started 数着 Run 返回过几次：之后 runtime 才收得下插话。
	prompts chan []serverInput
	started chan struct{}
	// steerGate 非 nil 时，turn/steer 要等它关上才应答；steers 在收到时就送来编号。
	steerGate chan struct{}
	steers    chan string
	// rejectSteer 非空时 turn/steer 以这句话拒绝；ignoreInterrupt 让 turn/interrupt 没有应答。
	rejectSteer     string
	ignoreInterrupt bool
	// interruptGrace 是客户端等中断生效的时限。
	interruptGrace time.Duration

	mu    sync.Mutex
	proc  *fakeProcess
	turns int
	items int
	turn  *serverTurn
	// spent 是这条线程累计花掉的输入 token。
	spent int64
}

type serverTurn struct {
	id    string
	queue []serverSteer
	// interrupted 在收到 turn/interrupt 时关上；autoStop 之后收到中断就自己收尾。
	interrupted chan struct{}
	autoStop    bool
}

type serverSteer struct {
	clientID string
	input    []serverInput
}

type serverInput struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	Path string `json:"path,omitempty"`
}

type rpcFrame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ExpectedTurnID      string        `json:"expectedTurnId"`
		ClientUserMessageID string        `json:"clientUserMessageId"`
		Input               []serverInput `json:"input"`
	} `json:"params"`
}

type fakeProcess struct {
	stdinR, stdoutR *io.PipeReader
	stdinW, stdoutW *io.PipeWriter
	done            chan struct{}
	once            sync.Once
}

func (p *fakeProcess) Stdin() io.Writer  { return p.stdinW }
func (p *fakeProcess) Stdout() io.Reader { return p.stdoutR }
func (*fakeProcess) Stderr() io.Reader   { return strings.NewReader("") }
func (p *fakeProcess) Wait() error       { <-p.done; return nil }
func (p *fakeProcess) Kill() error {
	p.once.Do(func() { _ = p.stdinW.Close(); _ = p.stdoutW.Close(); close(p.done) })
	return nil
}
func (p *fakeProcess) Signal(os.Signal) error { return p.Kill() }

func (p *fakeProcess) send(v any) {
	data, _ := json.Marshal(v)
	_, _ = p.stdoutW.Write(append(data, '\n'))
}

// newFakeAppServer 装一台假 app-server，交回接着它的 runtime。
func newFakeAppServer(t *testing.T) (*fakeAppServer, servedRuntime) {
	t.Helper()
	s := &fakeAppServer{t: t, prompts: make(chan []serverInput, 8), started: make(chan struct{}, 8), steers: make(chan string, 8), interruptGrace: peerWait}
	t.Cleanup(SetSessionFactoryForTest(func(req agentruntime.RunRequest, env map[string]string, cwd string) (cxSessionHandle, error) {
		opts := append(buildLaunchSpec(req, env, cwd).options(),
			pkgcodex.WithAppServerRunnerForTesting(s), pkgcodex.WithKillGrace(s.interruptGrace))
		return &cxClientAdapter{client: pkgcodex.New(opts...), sid: req.ProviderSessionID}, nil
	}))
	r := servedRuntime{Runtime: NewWithPool(agentruntime.NewCLISessionPool(8)), server: s}
	t.Cleanup(func() { r.CloseAllSessions(context.Background()) })
	return s, r
}

func steerRunRequest(t *testing.T, text string) agentruntime.RunRequest {
	t.Helper()
	return agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeCodex), EnvJSON: "{}",
		}},
		SessionID: steerTestSess, Cwd: t.TempDir(), UserText: text,
	}
}

// servedRuntime 把「Run 返回了」和「宿主取消了这一轮」告诉假 app-server。
type servedRuntime struct {
	*Runtime
	server *fakeAppServer
}

func (r servedRuntime) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	events, result, err := r.Runtime.Run(ctx, req)
	if err == nil {
		turn := r.server.current()
		context.AfterFunc(ctx, func() { r.server.stopItself(turn) })
		r.server.started <- struct{}{}
	}
	return events, result, err
}

func (s *fakeAppServer) Start(context.Context, cliprocess.Options) (cliprocess.Handle, error) {
	p := &fakeProcess{done: make(chan struct{})}
	p.stdinR, p.stdinW = io.Pipe()
	p.stdoutR, p.stdoutW = io.Pipe()
	s.mu.Lock()
	s.proc = p
	s.mu.Unlock()
	go func() {
		in := bufio.NewScanner(p.stdinR)
		for in.Scan() {
			var f rpcFrame
			if err := json.Unmarshal(in.Bytes(), &f); err != nil {
				s.t.Errorf("fake app-server: %v", err)
				return
			}
			if len(f.ID) > 0 {
				s.serve(p, f)
			}
		}
	}()
	return p, nil
}

func (s *fakeAppServer) serve(p *fakeProcess, f rpcFrame) {
	reply := func(result any) { p.send(map[string]any{"id": f.ID, "result": result}) }
	refuse := func(message string) {
		p.send(map[string]any{"id": f.ID, "error": map[string]any{"code": -32600, "message": message}})
	}
	switch f.Method {
	case "thread/start", "thread/resume":
		reply(map[string]any{"thread": map[string]any{"id": "thr"}, "model": "gpt-test"})
	case "turn/start":
		s.mu.Lock()
		s.turns++
		turn := &serverTurn{id: "turn-" + strconv.Itoa(s.turns), interrupted: make(chan struct{})}
		s.turn = turn
		s.mu.Unlock()
		reply(map[string]any{"turn": map[string]any{"id": turn.id, "status": "inProgress"}})
		s.notify("turn/started", turn, map[string]any{"turn": map[string]any{"id": turn.id, "status": "inProgress"}})
		s.echo(turn, serverSteer{input: f.Params.Input})
		s.prompts <- f.Params.Input
	case "turn/steer":
		s.steers <- f.Params.ClientUserMessageID
		if gate := s.steerGate; gate != nil {
			go func() { <-gate; s.steer(f, reply, refuse) }()
			return
		}
		s.steer(f, reply, refuse)
	case "turn/interrupt":
		turn := s.current()
		if turn == nil {
			refuse("no active turn to interrupt")
			return
		}
		if !s.ignoreInterrupt {
			reply(map[string]any{})
		}
		s.mu.Lock()
		close(turn.interrupted)
		auto := turn.autoStop
		s.mu.Unlock()
		if auto {
			s.end(turn, "interrupted")
		}
	default:
		reply(map[string]any{})
	}
}

func (s *fakeAppServer) steer(f rpcFrame, reply func(any), refuse func(string)) {
	s.mu.Lock()
	turn, rejected := s.turn, s.rejectSteer
	switch {
	case turn == nil || turn.id != f.Params.ExpectedTurnID:
		rejected = "no active turn to steer"
	case rejected == "":
		turn.queue = append(turn.queue, serverSteer{clientID: f.Params.ClientUserMessageID, input: f.Params.Input})
	}
	s.mu.Unlock()
	if rejected != "" {
		refuse(rejected)
		return
	}
	reply(map[string]any{"turnId": turn.id})
}

func (s *fakeAppServer) current() *serverTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn
}

func (s *fakeAppServer) notify(method string, turn *serverTurn, params map[string]any) {
	s.mu.Lock()
	p := s.proc
	s.mu.Unlock()
	params["threadId"], params["turnId"] = "thr", turn.id
	p.send(map[string]any{"method": method, "params": params})
}

// echo 报出模型读到的一条用户消息。codex 会改写文字，编号原样带回。
func (s *fakeAppServer) echo(turn *serverTurn, st serverSteer) {
	s.mu.Lock()
	s.items++
	item := map[string]any{"type": "userMessage", "id": "item-" + strconv.Itoa(s.items), "content": rewritten(st.input)}
	s.mu.Unlock()
	if st.clientID != "" {
		item["clientId"] = st.clientID
	}
	s.notify("item/started", turn, map[string]any{"item": item})
	s.notify("item/completed", turn, map[string]any{"item": item})
}

func rewritten(input []serverInput) []serverInput {
	out := slices.Clone(input)
	for i := range out {
		if out[i].Type == "text" {
			out[i].Text = "\n<user>" + out[i].Text + "</user>\n"
		}
	}
	return out
}

// read 让模型读到排着的几条插话；不点名就全读。
func (s *fakeAppServer) read(ids ...string) []serverSteer {
	s.mu.Lock()
	turn := s.turn
	var got, left []serverSteer
	for _, st := range turn.queue {
		if len(ids) == 0 || slices.Contains(ids, st.clientID) {
			got = append(got, st)
		} else {
			left = append(left, st)
		}
	}
	turn.queue = left
	s.mu.Unlock()
	for _, st := range got {
		s.echo(turn, st)
	}
	return got
}

// end 以给定状态结束一轮；没读到的插话随之丢掉。
func (s *fakeAppServer) end(turn *serverTurn, status string) {
	s.mu.Lock()
	if turn == nil || s.turn != turn {
		s.mu.Unlock()
		return
	}
	s.turn = nil
	s.mu.Unlock()
	done := map[string]any{"id": turn.id, "status": status}
	if status == "failed" {
		done["error"] = map[string]any{"message": "model unavailable"}
	}
	s.notify("turn/completed", turn, map[string]any{"turn": done})
}

func (s *fakeAppServer) stopItself(turn *serverTurn) {
	if turn == nil {
		return
	}
	s.mu.Lock()
	turn.autoStop = true
	s.mu.Unlock()
	select {
	case <-turn.interrupted:
		s.end(turn, "interrupted")
	default:
	}
}

func (s *fakeAppServer) waitInterrupt(t *testing.T) {
	t.Helper()
	turn := s.current()
	require.NotNil(t, turn)
	select {
	case <-turn.interrupted:
	case <-time.After(peerWait):
		t.Fatal("codex never received turn/interrupt")
	}
}

// ── steertest.Peer ──

func (s *fakeAppServer) Prompt(t *testing.T) steertest.Message {
	t.Helper()
	var input []serverInput
	for _, wait := range []func() bool{
		func() bool {
			select {
			case input = <-s.prompts:
				return true
			case <-time.After(peerWait):
				return false
			}
		},
		func() bool {
			select {
			case <-s.started:
				return true
			case <-time.After(peerWait):
				return false
			}
		},
	} {
		if !wait() {
			t.Fatal("codex never received the next turn")
		}
	}
	return message(t, input)
}

func (s *fakeAppServer) ReadInserted(t *testing.T) steertest.Message {
	t.Helper()
	var input []serverInput
	for _, st := range s.read() {
		input = append(input, st.input...)
	}
	return message(t, input)
}

func (s *fakeAppServer) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	s.Stopped(t)
	return s.Prompt(t)
}

// Spend 报一次模型调用:total 是线程累计值,last 是这一次的。
func (s *fakeAppServer) Spend(_ *testing.T, input int64) {
	s.mu.Lock()
	s.spent += input
	total, turn := s.spent, s.turn
	s.mu.Unlock()
	tokens := func(n int64) map[string]any { return map[string]any{"totalTokens": n, "inputTokens": n} }
	s.notify("thread/tokenUsage/updated", turn, map[string]any{
		"tokenUsage": map[string]any{"total": tokens(total), "last": tokens(input)},
	})
}

func (s *fakeAppServer) Finish(*testing.T) { s.end(s.current(), "completed") }
func (s *fakeAppServer) Fail(*testing.T)   { s.end(s.current(), "failed") }

func (s *fakeAppServer) Stopped(t *testing.T) {
	t.Helper()
	turn := s.current()
	s.waitInterrupt(t)
	s.end(turn, "interrupted")
}

func message(t *testing.T, input []serverInput) steertest.Message {
	t.Helper()
	var msg steertest.Message
	var texts []string
	for _, in := range input {
		if in.Type == "text" {
			texts = append(texts, in.Text)
			continue
		}
		data, err := os.ReadFile(in.Path)
		require.NoError(t, err, "the image must still be there when codex reads it")
		require.NotEmpty(t, data)
		msg.Images++
	}
	msg.Text = strings.Join(texts, "\n")
	return msg
}
