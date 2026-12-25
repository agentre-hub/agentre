// Package pluginhosttest 提供按 pluginhost 的约定实现的假插件，供需要真实插件进程或真实
// HTTP 插件服务的测试共用。
package pluginhosttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// CallPlugin 是按 pluginhost/open_call.go 的约定实现的假插件，stdio 子进程与 HTTP 服务共用。
// 它把自己看到的事实写进 stateDir，供测试断言插件一侧的观察。
type CallPlugin struct {
	stateDir string
	deaf     atomic.Bool
	// quit 关闭后所有工具返回：HTTP 连接断掉时，官方 SDK 的服务端不会取消还在运行的工具。
	quit  chan struct{}
	mu    sync.Mutex
	calls map[string]*pluginCall
}

type pluginCall struct {
	id     string
	key    string
	mode   string
	token  any
	sess   *mcp.ServerSession
	limits struct {
		WindowBytes    int `json:"windowBytes"`
		WindowMessages int `json:"windowMessages"`
	}

	mu       sync.Mutex
	change   chan struct{}
	seq      int
	bytes    int
	ackBytes int
	ackMsgs  int
	inbox    []string
}

// CallArgs 是假插件各工具的参数；Mode 选择行为，Key 区分写进 stateDir 的文件。
type CallArgs struct {
	Mode    string `json:"mode"`
	Key     string `json:"key"`
	Count   int    `json:"count"`
	Size    int    `json:"size"`
	Payload string `json:"payload"`
}

const stateDirEnv = "AGENTRE_CALL_PLUGIN_STATE_DIR"

// RunStdioHelper 在被 StdioServer 重新执行的测试进程里充当假插件，不再返回；平时什么都不做。
// 用到 StdioServer 的测试包要有一个只调用它的测试。
func RunStdioHelper() {
	stateDir := os.Getenv(stateDirEnv)
	if stateDir == "" {
		return
	}
	ServeStdio(stateDir)
	os.Exit(0)
}

// StdioServer 返回重新执行当前测试程序的命令：helperTest 是只调用 RunStdioHelper 的那个测试。
func StdioServer(helperTest, stateDir string) (command string, args []string, env map[string]string) {
	return os.Args[0], []string{"-test.run=^" + helperTest + "$"}, map[string]string{stateDirEnv: stateDir}
}

// ServeStdio 可以按测试的要求停止读取标准输入，但进程继续运行。
func ServeStdio(stateDir string) {
	p, srv := NewCallPlugin(stateDir)
	_ = srv.Run(context.Background(), &mcp.IOTransport{Reader: deafReader{p}, Writer: os.Stdout})
}

type deafReader struct{ p *CallPlugin }

func (r deafReader) Read(b []byte) (int, error) {
	if r.p.deaf.Load() {
		select {}
	}
	return os.Stdin.Read(b)
}

func (deafReader) Close() error { return nil }

// NewCallPlugin 构造一个假插件与承载它的 MCP server。
func NewCallPlugin(stateDir string) (*CallPlugin, *mcp.Server) {
	p := &CallPlugin{stateDir: stateDir, quit: make(chan struct{}), calls: make(map[string]*pluginCall)}
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-calls", Version: "1.0.0"}, nil)
	object := map[string]any{"type": "object"}
	holdOpen := map[string]any{"holdOpen": true}
	visibleTo := func(who string) map[string]any { return map[string]any{"visibility": []any{who}} }
	// live 与 plain 对 agent 和界面都可见；其余按名称所示。
	srv.AddTool(&mcp.Tool{Name: "live", InputSchema: object, Meta: mcp.Meta{"agentre/call": holdOpen}}, p.live)
	srv.AddTool(&mcp.Tool{Name: "ui_live", InputSchema: object, Meta: mcp.Meta{"agentre/call": holdOpen, "ui": visibleTo("app")}}, p.live)
	srv.AddTool(&mcp.Tool{Name: "plain", InputSchema: object}, p.plain)
	srv.AddTool(&mcp.Tool{Name: "read_only", InputSchema: object, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, p.plain)
	srv.AddTool(&mcp.Tool{Name: "agent_only", InputSchema: object, Meta: mcp.Meta{"ui": visibleTo("model")}}, p.plain)
	srv.AddTool(&mcp.Tool{Name: "agentre_receive", InputSchema: object}, p.receive)
	return p, srv
}

// note 以追加方式记录一行，行数就是发生的次数。
func (p *CallPlugin) note(name, line string) {
	f, err := os.OpenFile(filepath.Join(p.stateDir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: 测试写临时目录
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(f, line)
	_ = f.Close()
}

// Stop 让所有还在运行的工具返回；测试关闭 HTTP 插件服务之前调用。
func (p *CallPlugin) Stop() { close(p.quit) }

func (p *CallPlugin) untilQuit(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-p.quit:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func (p *CallPlugin) waitFile(ctx context.Context, name string) error {
	for {
		if _, err := os.Stat(filepath.Join(p.stateDir, name)); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func (p *CallPlugin) plain(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := p.untilQuit(ctx)
	defer cancel()
	var args CallArgs
	_ = json.Unmarshal(req.Params.Arguments, &args)
	p.note("runs-"+args.Key, "run")
	switch args.Mode {
	case "wait":
		if err := p.waitFile(ctx, "release-"+args.Key); err != nil {
			p.note("canceled-"+args.Key, err.Error())
			return nil, err
		}
	case "exit":
		os.Exit(7)
	case "tool_error":
		res := textResult("tool said no")
		res.IsError = true
		return res, nil
	case "rpc_error":
		return nil, errors.New("plugin broke")
	case "big_result":
		return textResult(strings.Repeat("r", args.Size)), nil
	}
	_, hasMeta := req.Params.Meta["agentre/call"]
	return textResult(fmt.Sprintf("plain:%s:held=%v:token=%v", args.Payload, hasMeta, req.Params.GetProgressToken() != nil)), nil
}

func (p *CallPlugin) live(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := p.untilQuit(ctx)
	defer cancel()
	var args CallArgs
	_ = json.Unmarshal(req.Params.Arguments, &args)
	p.note("runs-"+args.Key, "run")
	rawMeta, opened := req.Params.Meta["agentre/call"]
	if !opened {
		return textResult("not opened"), nil
	}

	c := &pluginCall{key: args.Key, mode: args.Mode, token: req.Params.GetProgressToken(), sess: req.Session, change: make(chan struct{})}
	c.id, _ = c.token.(string)
	raw, _ := json.Marshal(rawMeta)
	_ = json.Unmarshal(raw, &c.limits)
	p.note("opened-"+args.Key, string(raw))
	p.mu.Lock()
	p.calls[c.id] = c
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.calls, c.id)
		p.mu.Unlock()
		if ctx.Err() != nil {
			p.note("canceled-"+args.Key, ctx.Err().Error())
		}
	}()

	switch args.Mode {
	case "echo", "exit_on_bye":
		c.notify(ctx, 0, "")
		p.note("ready-"+args.Key, "ready")
		for {
			msg, err := c.next(ctx)
			if err != nil {
				return nil, err
			}
			if msg == "bye" {
				if args.Mode == "exit_on_bye" {
					os.Exit(7)
				}
				return c.result("done"), nil
			}
			if err := c.send(ctx, "echo:"+msg); err != nil {
				return nil, err
			}
		}
	case "deaf":
		p.deaf.Store(true)
		c.notify(ctx, 0, "")
		select {}
	case "burst":
		for i := range args.Count {
			if err := c.send(ctx, Numbered(i, args.Size)); err != nil {
				return nil, err
			}
			p.note("sent-"+args.Key, strconv.Itoa(i))
		}
		return c.result("burst done"), nil
	case "flood":
		for i := range args.Count {
			c.seq++
			c.notify(ctx, c.seq, Numbered(i, args.Size))
		}
		<-ctx.Done()
		return nil, ctx.Err()
	case "gap":
		c.notify(ctx, 1, "one")
		c.notify(ctx, 3, "three")
		<-ctx.Done()
		return nil, ctx.Err()
	case "no_count":
		_ = c.send(ctx, "one")
		return textResult("forgot the count"), nil
	case "short_count":
		_ = c.send(ctx, "one")
		c.seq = 2
		return c.result("claims two"), nil
	case "fail_after_message":
		_ = c.send(ctx, "one")
		return nil, errors.New("plugin broke")
	case "big_result":
		return c.result(strings.Repeat("r", args.Size)), nil
	case "stuck_receive", "refuse_receive", "slow_receive":
		c.notify(ctx, 0, "")
		for i := range args.Count {
			if err := c.send(ctx, Numbered(i, args.Size)); err != nil {
				return nil, err
			}
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return nil, fmt.Errorf("unknown mode %q", args.Mode)
}

func (p *CallPlugin) receive(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct {
		Call     string   `json:"call"`
		Messages []string `json:"messages"`
		Consumed *struct {
			Bytes    int `json:"bytes"`
			Messages int `json:"messages"`
		} `json:"consumed"`
		End *struct {
			Reason string `json:"reason"`
		} `json:"end"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		return nil, err
	}
	p.mu.Lock()
	c := p.calls[args.Call]
	p.mu.Unlock()
	if c == nil {
		return textResult("ignored"), nil
	}
	if len(args.Messages) > 0 && c.mode == "stuck_receive" {
		ctx, cancel := p.untilQuit(ctx)
		defer cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if c.mode == "slow_receive" {
		if args.End != nil {
			p.note("order-"+c.key, "end")
		} else {
			what := strings.Join(args.Messages, "+")
			if args.Consumed != nil {
				what = "receipt"
			}
			p.note("order-"+c.key, "begin "+what)
			ctx, cancel := p.untilQuit(ctx)
			defer cancel()
			if err := p.waitFile(ctx, "release-"+c.key); err != nil {
				return nil, err
			}
			p.note("order-"+c.key, "took "+what)
		}
	}
	if len(args.Messages) > 0 && c.mode == "refuse_receive" {
		return nil, errors.New("cannot take it")
	}
	c.mu.Lock()
	c.inbox = append(c.inbox, args.Messages...)
	if args.Consumed != nil {
		c.ackBytes = max(c.ackBytes, args.Consumed.Bytes)
		c.ackMsgs = max(c.ackMsgs, args.Consumed.Messages)
	}
	if args.End != nil {
		p.note("end-"+c.key, args.End.Reason)
	}
	close(c.change)
	c.change = make(chan struct{})
	c.mu.Unlock()
	return textResult("ok"), nil
}

func (c *pluginCall) next(ctx context.Context) (string, error) {
	for {
		c.mu.Lock()
		if len(c.inbox) > 0 {
			msg := c.inbox[0]
			c.inbox = c.inbox[1:]
			c.mu.Unlock()
			return msg, nil
		}
		ch := c.change
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func (c *pluginCall) send(ctx context.Context, msg string) error {
	for {
		c.mu.Lock()
		if c.bytes-c.ackBytes+len(msg) <= c.limits.WindowBytes && c.seq-c.ackMsgs+1 <= c.limits.WindowMessages {
			c.seq++
			c.bytes += len(msg)
			seq := c.seq
			c.mu.Unlock()
			c.notify(ctx, seq, msg)
			return nil
		}
		ch := c.change
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *pluginCall) notify(ctx context.Context, seq int, msg string) {
	_ = c.sess.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: c.token, Progress: float64(seq), Message: msg})
}

func (c *pluginCall) result(text string) *mcp.CallToolResult {
	res := textResult(text)
	res.Meta = mcp.Meta{"agentre/call": map[string]any{"messages": c.seq}}
	return res
}

// Numbered 生成以序号开头、总长 size 的消息，内容各不相同。
func Numbered(i, size int) string {
	s := strconv.Itoa(i) + ":"
	if len(s) < size {
		s += strings.Repeat("x", size-len(s))
	}
	return s
}
