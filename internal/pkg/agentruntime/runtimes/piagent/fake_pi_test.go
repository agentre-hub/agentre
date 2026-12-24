package piagent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	pkgpi "github.com/agentre-hub/agentre/pkg/piagent"
)

const fakePiWait = 5 * time.Second

// fakePi 照 Pi 1.10 实测的行为应答 RPC：排队的消息每一步取走一条、回显成不带编号的 user
// 消息，正常收尾前会取完；只收到 abort 时把还排着的写进对话。对话跨进程留着（会话文件），
// 队列随进程走。
type fakePi struct {
	// old：0.84.4 之前的版本，不认识 clear_queue，这里连 queue_update 也不发。
	old bool
	// intercept 在一条命令生效之前调用（持 mu），交回 true 表示已经替 Pi 应答过了。
	intercept func(p *fakePiProcess, cmd fakePiCommand) bool

	prompts chan steertest.Message

	mu           sync.Mutex
	changed      *sync.Cond
	current      *fakePiProcess
	conversation []string
	commands     []string
	spawned      int
	calls        int
}

type fakePiCommand struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Message string `json:"message"`
	Images  []any  `json:"images"`
}

type fakePiQueued struct {
	text   string
	images int
}

type fakePiProcess struct {
	pi      *fakePi
	stdinR  *io.PipeReader
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	exit    sync.Once
	exited  chan struct{}

	// 以下由 fakePi.mu 保护。
	outbox  []string
	queue   []fakePiQueued
	running bool
	compact bool
	aborted bool
}

func newFakePi() *fakePi {
	f := &fakePi{prompts: make(chan steertest.Message, 16)}
	f.changed = sync.NewCond(&f.mu)
	return f
}

// install 让 runtime 的每条会话都跑在这台假 Pi 上。
func (f *fakePi) install(t *testing.T) {
	t.Helper()
	t.Cleanup(SetSessionFactoryForTest(func(req agentruntime.RunRequest, _ map[string]string, _ string) (sessionHandle, error) {
		client := pkgpi.New(
			pkgpi.WithRPCProcessRunnerForTesting(f),
			pkgpi.WithSession(req.ProviderSessionID),
			pkgpi.WithKillGrace(time.Second),
		)
		return &clientAdapter{client: client, sid: req.ProviderSessionID}, nil
	}))
}

func (f *fakePi) Start(context.Context, cliprocess.Options) (cliprocess.Handle, error) {
	p := &fakePiProcess{pi: f, exited: make(chan struct{})}
	p.stdinR, p.stdinW = io.Pipe()
	p.stdoutR, p.stdoutW = io.Pipe()
	f.mu.Lock()
	f.current = p
	f.spawned++
	f.mu.Unlock()
	go p.read()
	go p.write()
	return p, nil
}

func (p *fakePiProcess) Stdin() io.Writer  { return p.stdinW }
func (p *fakePiProcess) Stdout() io.Reader { return p.stdoutR }
func (p *fakePiProcess) Stderr() io.Reader { return strings.NewReader("") }
func (p *fakePiProcess) Wait() error       { <-p.exited; return nil }
func (p *fakePiProcess) Kill() error       { p.stop(); return nil }
func (p *fakePiProcess) Signal(os.Signal) error {
	p.stop()
	return nil
}

func (p *fakePiProcess) stop() {
	p.exit.Do(func() {
		_ = p.stdinR.Close()
		_ = p.stdoutW.Close()
		p.pi.mu.Lock()
		close(p.exited)
		p.pi.changed.Broadcast()
		p.pi.mu.Unlock()
	})
}

func (p *fakePiProcess) dead() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

func (p *fakePiProcess) read() {
	scanner := bufio.NewScanner(p.stdinR)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var cmd fakePiCommand
		if json.Unmarshal(scanner.Bytes(), &cmd) == nil {
			p.pi.mu.Lock()
			p.pi.commands = append(p.pi.commands, cmd.Type)
			if p.pi.intercept == nil || !p.pi.intercept(p, cmd) {
				p.handle(cmd)
			}
			p.pi.changed.Broadcast()
			p.pi.mu.Unlock()
		}
	}
}

// write 把应答与事件按先后写出去；没人读时只是攒着，不卡住假 Pi 自己。
func (p *fakePiProcess) write() {
	for {
		p.pi.mu.Lock()
		for len(p.outbox) == 0 && !p.dead() {
			p.pi.changed.Wait()
		}
		if p.dead() {
			p.pi.mu.Unlock()
			return
		}
		line := p.outbox[0]
		p.outbox = p.outbox[1:]
		p.pi.mu.Unlock()
		if _, err := io.WriteString(p.stdoutW, line+"\n"); err != nil {
			return
		}
	}
}

func (p *fakePiProcess) emit(frame map[string]any) {
	data, err := json.Marshal(frame)
	if err != nil {
		panic(err)
	}
	p.outbox = append(p.outbox, string(data))
	p.pi.changed.Broadcast()
}

func (p *fakePiProcess) reply(cmd fakePiCommand, data any) {
	p.emit(map[string]any{"id": cmd.ID, "type": "response", "command": cmd.Type, "success": true, "data": data})
}

func (p *fakePiProcess) refuse(cmd fakePiCommand, message string) {
	p.emit(map[string]any{"id": cmd.ID, "type": "response", "command": cmd.Type, "success": false, "error": message})
}

func (p *fakePiProcess) handle(cmd fakePiCommand) {
	switch cmd.Type {
	case "get_state":
		p.reply(cmd, map[string]any{"sessionId": "pi-session"})
	case "get_entries":
		p.reply(cmd, map[string]any{"entries": []any{}, "leafId": nil})
	case "get_session_stats":
		p.reply(cmd, map[string]any{})
	case "prompt":
		p.running, p.aborted = true, false
		p.reply(cmd, nil)
		p.say(cmd.Message)
		p.pi.prompts <- steertest.Message{Text: cmd.Message, Images: len(cmd.Images)}
	case "compact":
		p.running, p.aborted, p.compact = true, false, true
		p.pi.prompts <- steertest.Message{Text: compactPrompt}
	case "steer":
		p.queue = append(p.queue, fakePiQueued{text: cmd.Message, images: len(cmd.Images)})
		p.queueUpdate()
		p.reply(cmd, map[string]any{"disposition": "queued"})
	case "clear_queue":
		if p.pi.old {
			p.refuse(cmd, "Unknown command: clear_queue")
			return
		}
		steering := p.queued()
		p.queue = nil
		p.queueUpdate()
		p.reply(cmd, map[string]any{"steering": steering, "followUp": []string{}})
	case "abort":
		for len(p.queue) > 0 {
			p.take()
		}
		p.aborted = true
		p.reply(cmd, nil)
	default:
		p.refuse(cmd, "Unknown command: "+cmd.Type)
	}
}

const compactPrompt = "/compact"

func (p *fakePiProcess) queued() []string {
	texts := make([]string, 0, len(p.queue))
	for _, q := range p.queue {
		texts = append(texts, q.text)
	}
	return texts
}

func (p *fakePiProcess) queueUpdate() {
	if !p.pi.old {
		p.emit(map[string]any{"type": "queue_update", "steering": p.queued(), "followUp": []string{}})
	}
}

// say 把一条 user 消息写进对话并回显。
func (p *fakePiProcess) say(text string) {
	p.pi.conversation = append(p.pi.conversation, text)
	p.emit(map[string]any{"type": "message_start", "message": map[string]any{
		"role": "user", "content": []any{map[string]any{"type": "text", "text": text}},
	}})
}

// take 取走队首一条，交给模型。
func (p *fakePiProcess) take() fakePiQueued {
	head := p.queue[0]
	p.queue = p.queue[1:]
	p.queueUpdate()
	p.say(head.text)
	return head
}

func (p *fakePiProcess) assistant() {
	p.emit(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant", "content": []any{}}})
}

// step 走完一步：取走一条，开始下一次回答。
func (p *fakePiProcess) step() fakePiQueued {
	p.emit(map[string]any{"type": "turn_end"})
	var head fakePiQueued
	if len(p.queue) > 0 {
		head = p.take()
	}
	p.emit(map[string]any{"type": "turn_start"})
	p.assistant()
	return head
}

func (p *fakePiProcess) end(stopReason string) {
	p.running = false
	if p.compact {
		p.compact = false
		if stopReason == "stop" {
			p.reply(fakePiCommand{Type: "compact"}, nil)
		} else {
			p.refuse(fakePiCommand{Type: "compact"}, stopReason)
		}
		return
	}
	p.emit(map[string]any{"type": "agent_end", "willRetry": false, "messages": []any{
		map[string]any{"role": "assistant", "content": []any{}, "stopReason": stopReason},
	}})
	p.emit(map[string]any{"type": "agent_settled"})
}

// ── 用例驱动 ──

func (f *fakePi) Prompt(t *testing.T) steertest.Message {
	t.Helper()
	select {
	case msg := <-f.prompts:
		return msg
	case <-time.After(fakePiWait):
		t.Fatal("pi received no prompt")
		return steertest.Message{}
	}
}

func (f *fakePi) ReadInserted(*testing.T) steertest.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	head := f.current.step()
	return steertest.Message{Text: head.text, Images: head.images}
}

func (f *fakePi) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	f.Stopped(t)
	return f.Prompt(t)
}

// Spend 让一条 assistant 消息带着用量结束。
func (f *fakePi) Spend(_ *testing.T, input int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.current.emit(map[string]any{"type": "message_end", "message": map[string]any{
		"role": "assistant", "content": []any{}, "stopReason": "toolUse", "model": "m",
		"responseId": fmt.Sprintf("call-%d", f.calls), "usage": map[string]any{"input": input},
	}})
}

func (f *fakePi) Finish(*testing.T) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for !f.current.compact && len(f.current.queue) > 0 {
		f.current.step()
	}
	f.current.end("stop")
}

func (f *fakePi) Fail(*testing.T) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current.end("error")
}

func (f *fakePi) Stopped(t *testing.T) {
	t.Helper()
	f.wait(t, "pi received no abort", func(p *fakePiProcess) bool { return p.aborted })
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current.end("aborted")
}

func (f *fakePi) wait(t *testing.T, what string, ok func(p *fakePiProcess) bool) {
	t.Helper()
	require.Eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.current != nil && ok(f.current)
	}, fakePiWait, time.Millisecond, what)
}

func (f *fakePi) said() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.conversation)
}

func (f *fakePi) queuedTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current.queued()
}
