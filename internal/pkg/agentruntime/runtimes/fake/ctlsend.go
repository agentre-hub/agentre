package fake

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// CtlSendDirectivePrefix 触发「会话 token 的 agrctl send」接缝:
// e2e-agrctl-send:<fg|bg|late|async>:<agentID>:<label>[:<steps>]。
//
// 本轮回显后,fake 像 Claude Code 那样发出一条外层 Bash ToolCall(命令文本含
// `agrctl send --agent-id <id> --wait`;bg 变体入参带 run_in_background:true),紧接着
// (不等消费方登记)用 req.CtlCredentials() 进程内 POST /ctl/v1/send {wait:true},等 send
// 返回后才给前台调用结果并收尾。bg 变体的 Bash 立刻拿到结果(后台任务语义),send 仍在途。
//
// late 变体是 Codex 的顺序:先 POST,等子会话开始出步骤之后才登记那条前台 shell 调用
// (Codex 的 command_execution 在命令跑起来、send 已经到达之后才开始)。
//
// async 变体是不带 --wait 的异步 send(命令文本没有 --wait,POST {wait:false}):响应
// 一到就给 shell 调用结果(响应里的会话 id)并收尾父轮,不等子会话;子会话仍在自己的
// 轮次里跑,因而父轮结束后还会往卡片上写嵌套步骤。它可带可选的步骤数(默认 2),
// 供 E2E 要一条更长的子会话。
//
// 子会话的任务文本是 ChildStepsDirectivePrefix+<label>:目标 agent 的子会话由本 fake 执行,
// 因而会产出嵌套 Bash 步骤。
const CtlSendDirectivePrefix = "e2e-agrctl-send:"

// ChildStepsDirectivePrefix 触发「慢速产出 n 条成对 Bash 步骤」:e2e-child-steps:<n>。
// 步骤之间停 AGENTRE_E2E_FAKE_STEP_DELAY_MS(默认 4000ms),给 spec 在高负载机器上也留足观察实时嵌套步骤的窗口。
const ChildStepsDirectivePrefix = "e2e-child-steps:"

// childStepsPerSend 是 ctl-send 接缝派给子会话的步骤数。
const childStepsPerSend = 2

type ctlSendDirective struct {
	background bool
	// callAfterSend shell 调用在 send 发出、子会话开始出步骤之后才登记(late 变体)。
	callAfterSend bool
	// async 不带 --wait 的异步 send:shell 调用拿到响应就收尾,不等子会话。
	async   bool
	agentID int64
	label   string
	// steps 是派给子会话的步骤数;只有异步变体可以在指令里指定。
	steps int
}

func parseCtlSendDirective(text string) (ctlSendDirective, bool) {
	raw, ok := parseOnePartDirective(text, CtlSendDirectivePrefix)
	if !ok {
		return ctlSendDirective{}, false
	}
	parts := strings.SplitN(raw, ":", 3)
	if len(parts) != 3 {
		return ctlSendDirective{}, false
	}
	mode := parts[0]
	if mode != "fg" && mode != "bg" && mode != "late" && mode != "async" {
		return ctlSendDirective{}, false
	}
	id, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	label := strings.TrimSpace(parts[2])
	if err != nil || id <= 0 {
		return ctlSendDirective{}, false
	}
	d := ctlSendDirective{
		background: mode == "bg", callAfterSend: mode == "late", async: mode == "async",
		agentID: id, label: label, steps: childStepsPerSend,
	}
	// 异步变体可带可选的步骤数:async:<agentID>:<label>:<steps>(尾段不是正整数时
	// 仍算标签的一部分)。
	if d.async {
		if i := strings.LastIndexByte(label, ':'); i > 0 {
			if n, convErr := strconv.Atoi(strings.TrimSpace(label[i+1:])); convErr == nil && n > 0 {
				d.steps, d.label = n, strings.TrimSpace(label[:i])
			}
		}
	}
	if d.label == "" {
		return ctlSendDirective{}, false
	}
	return d, true
}

// childStarts 是 late 变体的会合点:子会话标签 → 子会话出完第一步时关闭的 channel。父子两轮
// 都由本 fake 执行(同一进程),父轮据此在子会话开始干活之后才登记 shell 调用。
var childStarts sync.Map

// awaitChildStart 登记一个会合点;stop 撤销登记。
func awaitChildStart(label string) (started <-chan struct{}, stop func()) {
	ch := make(chan struct{})
	childStarts.Store(label, ch)
	return ch, func() { childStarts.CompareAndDelete(label, ch) }
}

// markChildStarted 子会话出完第一步时调用;没有父轮在等就是空操作。
func markChildStarted(label string) {
	if v, ok := childStarts.LoadAndDelete(label); ok {
		close(v.(chan struct{}))
	}
}

type ctlSendResult struct {
	text string
	err  error
}

// runCtlSend 执行 ctl-send 接缝。返回 false 表示 ctx 已取消,调用方应直接收尾。
func runCtlSend(ctx context.Context, out chan<- agentruntime.Event, req agentruntime.RunRequest, d ctlSendDirective) bool {
	task := fmt.Sprintf("%s%d %s", ChildStepsDirectivePrefix, d.steps, d.label)
	callID := fmt.Sprintf("e2e-ctl-send-%d", req.SessionID)
	command := fmt.Sprintf("agrctl send --agent-id %d --wait %q", d.agentID, task)
	description := "e2e agrctl send --wait"
	if d.async {
		command = fmt.Sprintf("agrctl send --agent-id %d %q", d.agentID, task)
		description = "e2e agrctl send"
	}
	input := map[string]any{"command": command, "description": description}
	if d.background {
		input["run_in_background"] = true
	}
	raw, _ := json.Marshal(input)
	call := agentruntime.ToolCall{ID: callID, Name: "Bash", Input: raw}
	if d.async {
		return runAsyncCtlSend(ctx, out, req, d, task, call)
	}
	if d.callAfterSend {
		return runLateCtlSend(ctx, out, req, d, task, call)
	}
	if !emit(ctx, out, call) {
		return false
	}
	if d.background {
		if !emit(ctx, out, agentruntime.ToolResult{ToolCallID: callID, Content: "Command running in background"}) {
			return false
		}
	}
	text, err := postCtlSend(ctx, req.CtlCredentials(), d.agentID, task)
	if ctx.Err() != nil {
		return false
	}
	if d.background {
		return true
	}
	return emit(ctx, out, agentruntime.ToolResult{ToolCallID: callID, Content: text, IsError: err != nil})
}

// runLateCtlSend 是 late 变体:send 先发出,子会话开始出步骤(或 send 已经返回)之后才登记
// 前台 shell 调用,再等 send 返回给它结果。
func runLateCtlSend(ctx context.Context, out chan<- agentruntime.Event, req agentruntime.RunRequest,
	d ctlSendDirective, task string, call agentruntime.ToolCall) bool {
	started, stop := awaitChildStart(d.label)
	defer stop()
	sent := make(chan ctlSendResult, 1)
	go func() {
		text, err := postCtlSend(ctx, req.CtlCredentials(), d.agentID, task)
		sent <- ctlSendResult{text: text, err: err}
	}()
	var res ctlSendResult
	returned := false
	select {
	case <-ctx.Done():
		return false
	case <-started:
	case res = <-sent:
		returned = true
	}
	if !emit(ctx, out, call) {
		return false
	}
	if !returned {
		select {
		case <-ctx.Done():
			return false
		case res = <-sent:
		}
	}
	return emit(ctx, out, agentruntime.ToolResult{ToolCallID: call.ID, Content: res.text, IsError: res.err != nil})
}

// runAsyncCtlSend 是不带 --wait 的异步 send:shell 调用拿到响应(会话 id)就给结果并
// 收尾父轮,不等子会话——子会话在自己的轮次里继续跑,父轮结束后仍会往卡片上写步骤。
func runAsyncCtlSend(ctx context.Context, out chan<- agentruntime.Event, req agentruntime.RunRequest,
	d ctlSendDirective, task string, call agentruntime.ToolCall) bool {
	if !emit(ctx, out, call) {
		return false
	}
	text, err := postCtlSendAsync(ctx, req.CtlCredentials(), d.agentID, task)
	if ctx.Err() != nil {
		return false
	}
	return emit(ctx, out, agentruntime.ToolResult{ToolCallID: call.ID, Content: text, IsError: err != nil})
}

// postCtlSend 与 `agrctl send --wait` 同一请求;失败返回错误描述文本供前台结果展示。
func postCtlSend(ctx context.Context, c agentruntime.CtlCredentials, agentID int64, task string) (string, error) {
	raw, message, err := postCtlSendHTTP(ctx, c, agentID, task, true)
	if err != nil {
		return message, err
	}
	var out struct {
		Status string `json:"status"`
		Text   string `json:"text"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err.Error(), err
	}
	// 子轮以错误收场时控制 API 回 200 + status failed(与 agrctl send --wait 退出码 1 同一判据)。
	if out.Status == "failed" {
		err := fmt.Errorf("send: turn failed: %s", out.Error)
		return err.Error(), err
	}
	return out.Text, nil
}

// postCtlSendAsync 与不带 --wait 的 `agrctl send` 同一请求:响应只带会话 id
// (conversationId,即 agrctl 打到 stdout 的那一行),没有子轮结果。失败返回错误描述
// 文本供前台结果展示。
func postCtlSendAsync(ctx context.Context, c agentruntime.CtlCredentials, agentID int64, task string) (string, error) {
	raw, message, err := postCtlSendHTTP(ctx, c, agentID, task, false)
	if err != nil {
		return message, err
	}
	var out struct {
		ConversationID string `json:"conversationId"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err.Error(), err
	}
	if out.ConversationID == "" {
		err := fmt.Errorf("send: no conversation id in the response")
		return err.Error(), err
	}
	return out.ConversationID, nil
}

// postCtlSendHTTP 发出一次会话 token 的 POST /ctl/v1/send,返回原始响应体。message 在
// 失败时是错误描述文本,同时就是前台结果要展示的内容。
func postCtlSendHTTP(ctx context.Context, c agentruntime.CtlCredentials,
	agentID int64, task string, wait bool) (raw []byte, message string, err error) {
	if c.Endpoint == "" || c.Token == "" {
		err := fmt.Errorf("no agrctl session credentials")
		return nil, err.Error(), err
	}
	body, _ := json.Marshal(map[string]any{"agentId": agentID, "text": task, "wait": wait})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint+"/ctl/v1/send", bytes.NewReader(body))
	if err != nil {
		return nil, err.Error(), err
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.Token)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, err.Error(), err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ = io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		err := fmt.Errorf("send: unexpected status %d: %s", resp.StatusCode, raw)
		return raw, err.Error(), err
	}
	return raw, "", nil
}

// runChildSteps 产出 n 对 Bash 步骤(调用+结果),每对之后停一个步骤间隔。第一对出完时
// 通知在等这个标签的 late 父轮(markChildStarted)。
func runChildSteps(ctx context.Context, out chan<- agentruntime.Event, sessionID int64, n int, label string) bool {
	delay := envDuration("AGENTRE_E2E_FAKE_STEP_DELAY_MS", 4000*time.Millisecond)
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("e2e-step-%d-%d", sessionID, i)
		raw, _ := json.Marshal(map[string]any{"command": fmt.Sprintf("echo e2e-step-%d", i)})
		if !emit(ctx, out, agentruntime.ToolCall{ID: id, Name: "Bash", Input: raw}) ||
			!emit(ctx, out, agentruntime.ToolResult{ToolCallID: id, Content: fmt.Sprintf("e2e-step-%d", i)}) {
			return false
		}
		if i == 1 {
			markChildStarted(label)
		}
		if !sleepCtx(ctx, delay) {
			return false
		}
	}
	return true
}

func emit(ctx context.Context, out chan<- agentruntime.Event, ev agentruntime.Event) bool {
	select {
	case <-ctx.Done():
		return false
	case out <- ev:
		return true
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
