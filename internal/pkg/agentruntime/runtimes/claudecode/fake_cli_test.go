//go:build !windows

package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// 假 CLI:真的 claudecode.Session 接一个真子进程,子进程只把 stdin / stdout 转到这里;读写 stream-json 帧的逻辑全在 fakeCLI。帧的形状与先后取自真 CLI 2.1.357 的录制
// (.dev-kit/artifacts/2026-12-23-running-message-delivery/probe-claude/out)。

const (
	fakeCLIDirEnv   = "AGENTRE_FAKE_CLI_DIR"
	fakeCLIWait     = 10 * time.Second
	fakeCLIModel    = "claude-opus-5"
	fakeSyncTask    = "fake-sync"
	builtinQueueCap = `["interrupt_receipt_v1","interrupt_cancel_queued_v1","interrupt_send_now_v1","msg_lifecycle_v1"]`
)

// fakeFirstToken:模型开始回话。为排队消息开的一轮最迟到这一帧交给宿主。
const fakeFirstToken = `{"type":"stream_event","session_id":"fake-session","parent_tool_use_id":null,"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`

// relayScript 把子进程的 stdin / stdout 接到 fakeCLIDirEnv 里的两根管道上。
const relayScript = "#!/bin/sh\ncat \"$AGENTRE_FAKE_CLI_DIR/stdout\" &\nexec cat > \"$AGENTRE_FAKE_CLI_DIR/stdin\"\n"

// lateExitScript:测试一关 stdout,子进程先关掉自己的输出,过一会儿才以 $code 退出。
func lateExitScript(code int) string {
	return fmt.Sprintf("#!/bin/sh\nexec 3<&0\ncat <&3 > \"$%[1]s/stdin\" 2>/dev/null &\ncat \"$%[1]s/stdout\"\nexec >&-\nsleep 0.3\nexit %[2]d\n", fakeCLIDirEnv, code)
}

// cliKind 是要扮演的 CLI 版本。
type cliKind struct {
	// script 替换 relayScript。
	script string
	// queue:有内置队列。
	queue   bool
	version string
	// nowKills:「立即」中止正在跑的命令,被打断的一轮以错误收尾(2.1.286 之前)。
	nowKills bool
}

var (
	currentCLI = cliKind{queue: true, version: "2.1.357"}
	killingCLI = cliKind{queue: true, version: "2.1.285", nowKills: true}
	oldCLI     = cliKind{version: "2.0.10"}
)

type startedTurn struct {
	n   int
	msg steertest.Message
}

type fakeMessage struct {
	uuid     string
	text     string
	images   int
	priority string
}

func (m fakeMessage) rank() int { return slices.Index([]string{"now", "next", "later"}, m.priority) }

func (m fakeMessage) compact() bool { return strings.HasPrefix(m.text, "/compact") }

// fakeCLI 扮演一个 claude 进程。
type fakeCLI struct {
	kind   cliKind
	sess   *claudecode.Session
	dir    string
	stdin  *os.File
	stdout *os.File

	// rushed:出错的一轮一收尾就去取下一条,不给撤回留时间。真 CLI 两者只差一两毫秒。
	rushed bool
	// holdInit 关闭之前 init 不发出。
	holdInit chan struct{}
	// silent:模型一直没开始回话。
	silent bool
	// outpaced:停止到的时候这一轮已经答完,照常收尾。
	outpaced bool
	// projects 非空时把转录写进这个 projects 根目录。
	projects string
	// handedOver 报告 runtime 有没有把收下的消息都交过来:init 比用户的话晚一步,对端读得到什么要等它。
	handedOver func() bool
	// tapped 在每份用量到达宿主之后收到一次。
	tapped chan struct{}

	started chan startedTurn

	mu         sync.Mutex
	prompted   int // 用例读过的最近一轮(turns 里的第几轮)
	aborted    int // 被中断的最近一轮
	queue      []fakeMessage
	running    []fakeMessage // 正在回答的几条;nil = 空闲
	read       []string      // 这一轮里读到的编号
	turns      int
	replies    int
	calls      int
	spent      int64
	interrupts int
	stopsSeen  int
	refuse     map[string]bool // 撤回时答「不认识」的编号
	seen       []map[string]any
}

// newFakeCLI 起一个假 CLI 进程和接着它的会话。
func newFakeCLI(kind cliKind, binary string) (*fakeCLI, error) {
	dir, err := os.MkdirTemp("", "fake-claude-")
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"stdin", "stdout"} {
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
			return nil, err
		}
	}
	client := claudecode.New(claudecode.WithBinary(binary), claudecode.WithEnv(map[string]string{fakeCLIDirEnv: dir}))
	sess, err := client.OpenSession(context.Background())
	if err != nil {
		return nil, err
	}
	c := &fakeCLI{kind: kind, sess: sess, dir: dir, started: make(chan startedTurn, 64)}
	if c.stdin, err = os.Open(filepath.Join(dir, "stdin")); err != nil {
		return nil, err
	}
	if c.stdout, err = os.OpenFile(filepath.Join(dir, "stdout"), os.O_WRONLY, 0); err != nil {
		return nil, err
	}
	go c.readStdin()
	return c, nil
}

func (c *fakeCLI) close() {
	_ = c.stdout.Close()
	_ = c.sess.Close(context.Background())
	_ = c.stdin.Close()
	_ = os.RemoveAll(c.dir)
}

// —— 收 stdin ——

type fakeStdinFrame struct {
	Type      string `json:"type"`
	UUID      string `json:"uuid"`
	Priority  string `json:"priority"`
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype      string `json:"subtype"`
		CancelQueued bool   `json:"cancel_queued"`
		MessageUUID  string `json:"message_uuid"`
	} `json:"request"`
	Message struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
}

func (c *fakeCLI) readStdin() {
	sc := bufio.NewScanner(c.stdin)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var f fakeStdinFrame
		var raw map[string]any
		_ = json.Unmarshal(sc.Bytes(), &raw)
		if json.Unmarshal(sc.Bytes(), &f) != nil {
			continue
		}
		c.mu.Lock()
		c.seen = append(c.seen, raw)
		switch f.Type {
		case "user":
			c.accept(f)
		case "control_request":
			c.control(f)
		}
		c.mu.Unlock()
	}
}

func (c *fakeCLI) accept(f fakeStdinFrame) {
	m := fakeMessage{uuid: f.UUID, priority: f.Priority}
	if m.priority == "" || !c.kind.queue {
		m.priority = "next"
	}
	if m.uuid == "" || !c.kind.queue {
		m.uuid = "cli-" + uuid.NewString()
	}
	for _, b := range f.Message.Content {
		if b.Type == "image" {
			m.images++
		} else {
			m.text += b.Text
		}
	}
	c.queue = append(c.queue, m)
	if c.running == nil {
		c.next()
	}
}

func (c *fakeCLI) control(f fakeStdinFrame) {
	reply := func(payload string) {
		c.emit(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":%s}}`, f.RequestID, payload))
	}
	switch f.Request.Subtype {
	case "cancel_async_message":
		at := slices.IndexFunc(c.queue, func(m fakeMessage) bool { return m.uuid == f.Request.MessageUUID })
		if at < 0 || c.refuse[f.Request.MessageUUID] {
			reply(`{"cancelled":false}`)
			return
		}
		c.queue = slices.Delete(c.queue, at, at+1)
		reply(`{"cancelled":true}`)
	case "interrupt":
		c.interrupts++
		cancelled := []string{}
		if f.Request.CancelQueued && c.kind.queue {
			for _, m := range c.queue {
				cancelled = append(cancelled, m.uuid)
			}
			c.queue = nil
		}
		list, _ := json.Marshal(cancelled)
		reply(fmt.Sprintf(`{"still_queued":[],"cancelled":%s}`, list))
		switch {
		case c.running == nil:
		case c.outpaced:
			c.result(`"subtype":"success","is_error":false,"result":"done","terminal_reason":"completed"`)
		default:
			c.aborted = c.turns
			c.endAborted()
		}
	default:
		reply(`{}`)
	}
}

// —— 写 stdout ——

func (c *fakeCLI) emit(frames ...string) {
	for _, f := range frames {
		_, _ = c.stdout.WriteString(f + "\n")
	}
}

func (c *fakeCLI) emitLocked(frames ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.emit(frames...)
}

func (c *fakeCLI) initFrame() string {
	caps := ""
	if c.kind.queue {
		caps = `,"capabilities":` + builtinQueueCap
	}
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":"fake-session","cwd":"/tmp","model":%q,"claude_code_version":%q%s}`,
		fakeCLIModel, c.kind.version, caps)
}

func replayOf(m fakeMessage) string {
	return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":%q}]},"session_id":"fake-session","parent_tool_use_id":null,"uuid":%q,"isReplay":true}`, m.text, m.uuid)
}

func (c *fakeCLI) say(text string) {
	c.replies++
	id := fmt.Sprintf("reply-%d", c.replies)
	c.emit(fmt.Sprintf(`{"type":"assistant","uuid":%q,"message":{"id":%q,"content":[{"type":"text","text":%q}]},"parent_tool_use_id":null}`, id, id, text))
	c.record(fmt.Sprintf(`{"type":"assistant","uuid":%q,"message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`, id, text))
}

// result 收尾这一轮;fields 接在公共字段后面。
func (c *fakeCLI) result(fields string) {
	uuids := append([]string{}, c.read...)
	list, _ := json.Marshal(uuids)
	models := ""
	if c.spent > 0 {
		models = fmt.Sprintf(`,"modelUsage":{%q:{"inputTokens":%d}}`, fakeCLIModel, c.spent)
	}
	c.running, c.read = nil, nil
	c.emit(fmt.Sprintf(`{"type":"result","session_id":"fake-session","num_turns":1,"duration_api_ms":5,"uuid":%q,"usage":{"input_tokens":1,"output_tokens":1},"user_message_uuids":%s%s,%s}`,
		uuid.NewString(), list, models, fields))
	c.next()
}

func (c *fakeCLI) endAborted() {
	c.result(`"subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools","errors":["[ede_diagnostic] result_type=user"]`)
}

// next 取队列里排在最前的一批开一轮:同一档的合成一轮,/compact 单独一轮。
func (c *fakeCLI) next() {
	if len(c.queue) == 0 {
		return
	}
	head := slices.MinFunc(c.queue, func(a, b fakeMessage) int { return a.rank() - b.rank() })
	batch := []fakeMessage{head}
	if !head.compact() {
		for _, m := range c.queue[slices.Index(c.queue, head)+1:] {
			if m.compact() {
				break
			}
			if m.rank() == head.rank() {
				batch = append(batch, m)
			}
		}
	}
	c.queue = slices.DeleteFunc(c.queue, func(m fakeMessage) bool { return slices.Contains(batch, m) })
	c.running, c.read = batch, nil
	c.turns++
	msg := steertest.Message{}
	texts := make([]string, 0, len(batch))
	replays := make([]string, 0, len(batch))
	for _, m := range batch {
		texts = append(texts, m.text)
		msg.Images += m.images
		c.read = append(c.read, m.uuid)
		replays = append(replays, replayOf(m))
	}
	msg.Text = strings.Join(texts, "\n")
	content, _ := json.Marshal([]map[string]string{{"type": "text", "text": msg.Text}})
	c.record(fmt.Sprintf(`{"type":"user","uuid":%q,"message":{"role":"user","content":%s}}`, batch[len(batch)-1].uuid, content))
	c.started <- startedTurn{c.turns, msg}

	if hold := c.holdInit; hold != nil {
		c.holdInit = nil
		c.mu.Unlock()
		<-hold
		c.mu.Lock()
	}
	firstToken := []string{fakeFirstToken}
	if c.silent {
		firstToken = nil
	}
	requesting := `{"type":"system","subtype":"status","status":"requesting","session_id":"fake-session"}`
	switch {
	case head.compact():
		c.emit(`{"type":"system","subtype":"status","status":"compacting","session_id":"fake-session"}`, c.initFrame(),
			`{"type":"system","subtype":"compact_boundary","session_id":"fake-session","compact_metadata":{"trigger":"manual","pre_tokens":10}}`)
		c.emit(replays...)
	case c.turns%2 == 0: // 一轮开头 init 与回执谁先到都有
		c.emit(replays...)
		c.emit(c.initFrame(), requesting)
	default:
		c.emit(c.initFrame(), requesting)
		c.emit(replays...)
	}
	c.emit(firstToken...)
}

func (c *fakeCLI) record(row string) {
	if c.projects == "" {
		return
	}
	dir := filepath.Join(c.projects, "proj")
	_ = os.MkdirAll(dir, 0o755)
	f, err := os.OpenFile(filepath.Join(dir, "fake-session.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.WriteString(row + "\n")
}

// —— steertest.UsagePeer ——

// sync 等到此刻之前写进 stdin 的都处理完。
func (c *fakeCLI) sync(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fakeCLIWait)
	defer cancel()
	require.NoError(t, c.sess.StopTask(ctx, fakeSyncTask))
}

// when 等 cond 成立,然后在锁里执行 fn。
func (c *fakeCLI) when(t *testing.T, what string, cond func() bool, fn func()) {
	t.Helper()
	require.Eventually(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if !cond() {
			return false
		}
		fn()
		return true
	}, fakeCLIWait, time.Millisecond, what)
}

func (c *fakeCLI) busy() bool { return c.running != nil }

func (c *fakeCLI) Prompt(t *testing.T) steertest.Message {
	t.Helper()
	select {
	case turn := <-c.started:
		c.mu.Lock()
		defer c.mu.Unlock()
		c.prompted = turn.n
		return turn.msg
	case <-time.After(fakeCLIWait):
		t.Fatal("the CLI got no input for a new turn")
		return steertest.Message{}
	}
}

// catchUp 等 runtime 看过 init、把扣着的消息交过来。真 CLI 上从 init 到第一个步骤边界隔着一次模型调用。
func (c *fakeCLI) catchUp(t *testing.T) {
	t.Helper()
	require.Eventually(t, c.handedOver, fakeCLIWait, time.Millisecond, "the runtime still holds messages back")
}

func (c *fakeCLI) ReadInserted(t *testing.T) steertest.Message {
	t.Helper()
	c.catchUp(t)
	c.sync(t)
	var out steertest.Message
	c.when(t, "no turn to read into", c.busy, func() {
		c.replies++
		tool := fmt.Sprintf("tool-%d", c.replies)
		c.emit(
			fmt.Sprintf(`{"type":"assistant","message":{"id":"m-%s","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{}}]},"parent_tool_use_id":null}`, tool, tool),
			fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"out"}]},"parent_tool_use_id":null}`, tool))
		var texts []string
		c.queue = slices.DeleteFunc(c.queue, func(m fakeMessage) bool {
			if m.priority != "next" || m.compact() {
				return false
			}
			texts, out.Images = append(texts, m.text), out.Images+m.images
			c.read = append(c.read, m.uuid)
			c.record(fmt.Sprintf(`{"type":"attachment","uuid":%q,"attachment":{"type":"queued_command","source_uuid":%q}}`, uuid.NewString(), m.uuid))
			c.emit(replayOf(m))
			return true
		})
		out.Text = strings.Join(texts, "\n")
	})
	return out
}

func (c *fakeCLI) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	if !c.kind.queue {
		c.Stopped(t)
		return c.Prompt(t)
	}
	c.when(t, "no message to take now", func() bool {
		return c.busy() && slices.ContainsFunc(c.queue, func(m fakeMessage) bool { return m.priority == "now" })
	}, func() {
		if c.kind.nowKills {
			c.endAborted()
			return
		}
		c.result(`"subtype":"success","is_error":false,"result":"","terminal_reason":"aborted_tools"`)
	})
	return c.Prompt(t)
}

func (c *fakeCLI) Finish(t *testing.T) {
	t.Helper()
	// 停没停掉要和收尾在同一次加锁里看:两步之间它可能刚好被停掉、重发的一轮刚好开起来。
	stopped := func() bool { return c.prompted > 0 && c.prompted == c.aborted }
	c.when(t, "no turn to finish", func() bool { return stopped() || c.busy() }, func() {
		if stopped() {
			return
		}
		if !c.running[0].compact() {
			c.say("done")
		}
		c.result(`"subtype":"success","is_error":false,"result":"done","terminal_reason":"completed"`)
	})
}

func (c *fakeCLI) Fail(t *testing.T) {
	t.Helper()
	c.catchUp(t)
	c.sync(t)
	c.when(t, "no turn to fail", c.busy, func() {
		c.emit(`{"type":"assistant","isApiErrorMessage":true,"error":"invalid_request","message":{"id":"e","model":"<synthetic>","content":[{"type":"text","text":"API Error: 400 boom"}]},"parent_tool_use_id":null}`)
	})
	if !c.rushed {
		// 真 CLI 此时还在读 stdin;撤回来得及的话,收尾时队列已空。
		for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			c.mu.Lock()
			left := len(c.queue)
			c.mu.Unlock()
			if left == 0 {
				break
			}
		}
	}
	c.when(t, "no turn to fail", c.busy, func() {
		c.result(`"subtype":"success","is_error":true,"result":"API Error: 400 boom","terminal_reason":"api_error"`)
	})
}

func (c *fakeCLI) Stopped(t *testing.T) {
	t.Helper()
	c.when(t, "the runtime never interrupted the CLI",
		func() bool { return c.interrupts > c.stopsSeen },
		func() { c.stopsSeen = c.interrupts })
}

func (c *fakeCLI) Spend(t *testing.T, input int64) {
	t.Helper()
	c.when(t, "no turn to spend in", c.busy, func() {
		c.calls++
		c.spent += input
		c.emit(
			fmt.Sprintf(`{"type":"stream_event","session_id":"fake-session","parent_tool_use_id":null,"event":{"type":"message_start","message":{"id":"call-%d","model":%q,"usage":{"input_tokens":%d,"output_tokens":0}}}}`, c.calls, fakeCLIModel, input),
			`{"type":"stream_event","session_id":"fake-session","parent_tool_use_id":null,"event":{"type":"message_stop"}}`)
	})
	if c.tapped == nil {
		return
	}
	select {
	case <-c.tapped:
	case <-time.After(fakeCLIWait):
		t.Fatal("the call was never reported")
	}
}

func (c *fakeCLI) frames(kind string) []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(c.seen), func(f map[string]any) bool { return f["type"] != kind })
}

func (c *fakeCLI) queued() []fakeMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.queue)
}

// —— 接到 runtime 上 ——

// cliFleet 预先起好一批假 CLI:每个会话都等一遍启动检查太慢。
type cliFleet struct {
	ready chan *fakeCLI
	mu    sync.Mutex
	byID  map[int64]*fakeCLI
}

var fakeSessionID atomic.Int64

func newCLIFleet(t *testing.T, kind cliKind, size int) *cliFleet {
	t.Helper()
	f := &cliFleet{ready: make(chan *fakeCLI, size), byID: map[int64]*fakeCLI{}}
	binary := filepath.Join(t.TempDir(), "claude")
	script := relayScript
	if kind.script != "" {
		script = kind.script
	}
	require.NoError(t, os.WriteFile(binary, []byte(script), 0o755))
	quit := make(chan struct{})
	var wg sync.WaitGroup
	for range size {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-quit:
					return
				default:
				}
				c, err := newFakeCLI(kind, binary)
				if err != nil {
					t.Errorf("start fake CLI: %v", err)
					return
				}
				select {
				case f.ready <- c:
				case <-quit:
					c.close()
					return
				}
			}
		}()
	}
	restore := SetSessionFactoryForTest(func(spec ccLaunchSpec) (ccSessionHandle, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		c := f.byID[spec.Req.SessionID]
		if c == nil {
			return nil, fmt.Errorf("no fake CLI for session %d", spec.Req.SessionID)
		}
		delete(f.byID, spec.Req.SessionID)
		return &ccClientAdapter{sess: c.sess, sid: "fake-session"}, nil
	})
	t.Cleanup(func() {
		close(quit)
		wg.Wait()
		close(f.ready)
		for c := range f.ready {
			c.close()
		}
		restore()
	})
	return f
}

// attach 取一个假 CLI,交回接着它的 runtime 与请求。
func (f *cliFleet) attach(t *testing.T) (*Runtime, *fakeCLI, agentruntime.RunRequest) {
	t.Helper()
	c := <-f.ready
	sid := 7_100_000 + fakeSessionID.Add(1)
	f.mu.Lock()
	f.byID[sid] = c
	f.mu.Unlock()
	rt := New()
	c.handedOver = func() bool {
		a := rt.activeOf(sid)
		if a == nil {
			return false
		}
		a.opMu.Lock() // 交到一半的不算
		defer a.opMu.Unlock()
		rt.steerMu.Lock()
		defer rt.steerMu.Unlock()
		return a.features != nil && len(a.waiting) == 0
	}
	t.Cleanup(func() {
		_ = c.stdout.Close() // 让子进程一关 stdin 就退,关会话不必等它
		rt.CloseAllSessions(context.Background())
		c.close()
	})
	be := &engine_profile_entity.Backend{}
	be.Type = string(engine_profile_entity.TypeClaudeCode)
	return rt, c, agentruntime.RunRequest{Backend: be, SessionID: sid, Cwd: t.TempDir()}
}

// prime 先跑完一轮,CLI 因此已经报过自己支持什么。
func (c *fakeCLI) prime(t *testing.T, rt *Runtime, req agentruntime.RunRequest) {
	t.Helper()
	req.UserText = "prime"
	events, result, err := rt.Run(context.Background(), req)
	require.NoError(t, err)
	c.Prompt(t)
	c.Finish(t)
	for range events { //nolint:revive // 抽干
	}
	require.NoError(t, result.StopErr)
}
