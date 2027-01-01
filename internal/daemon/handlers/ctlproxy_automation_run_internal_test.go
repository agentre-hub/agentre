package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ctlproxy_automation_run_internal_test.go 钉住 `agrctl run automation` 在 agentred 上的两条归属：
// 桌面端拥有的会话照旧整条转发（并替它报出等待行），控制台拥有的会话在本轮里出审批卡、批准后
// 才把运行请求交给 server 的 /v1/ctl/automation-run。

// awaitAutomationCard 等本轮里那张待审批卡出现；等不到就以失败收场（而不是一直挂着）。
func awaitAutomationCard(t *testing.T, sink *fakeApprovalSink) string {
	t.Helper()
	select {
	case requestID := <-sink.begunC:
		return requestID
	case <-time.After(5 * time.Second):
		t.Fatal("no approval card for the run appeared")
		return ""
	}
}

// automationRunBody 是 agrctl 发来的运行请求（与桌面端 ctl_svc 同一份 JSON）。
const automationRunBody = `{"automationId":5,"caller":"session","command":"agrctl run automation 每早审查"}`

// automationFactBody 同一个 resources 端点按 op 回答:自动化定义、Agent 与引擎名字都来自
// server 自己的答案(卡上的事实不能取自调用方的正文),运行请求交 runReply。
func automationFactBody(path string, body []byte) (int, string) {
	if path != serverResourcesPath {
		return http.StatusOK, `{}`
	}
	var req agentrewire.CtlRequest
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &req); err != nil {
		return http.StatusBadRequest, `{"error":"invalid request body"}`
	}
	switch {
	case req.GetGet() != nil:
		return http.StatusOK, `{"get":{"resource":{"automation":{"id":5,"name":"每早审查","agentId":12,"engineId":31,` +
			`"executionDevice":"sha256:ab","executionDeviceName":"build-box","device":"sha256:cd","deviceName":"test-box"}}}}`
	case req.GetList().GetKind() == agentrewire.CtlKind_CTL_KIND_AGENT:
		return http.StatusOK, `{"list":{"items":[{"agent":{"id":12,"name":"reviewer"}}]}}`
	case req.GetList().GetKind() == agentrewire.CtlKind_CTL_KIND_ENGINE:
		return http.StatusOK, `{"list":{"items":[{"engine":{"id":31,"name":"claude-main"}}]}}`
	}
	return http.StatusOK, `{}`
}

// automationServer 是控制台路径上的 server:资源读按 automationFactBody 回答,运行请求交
// runReply(正文里的 outcome / tag 为空时回空 JSON)。
func automationServer(runReply string) *fakeCtlServer {
	return &fakeCtlServer{answerBody: func(path string, body []byte) (int, string) {
		if path == serverAutomationRunPath {
			return http.StatusOK, runReply
		}
		return automationFactBody(path, body)
	}}
}

// changeFields 把卡上一条变更的字段读成 map。
func changeFields(t *testing.T, change transcriptblocks.CtlApprovalChange) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range change.Fields {
		require.NotNil(t, f.After, f.Field)
		out[f.Field] = *f.After
	}
	return out
}

func TestCtlProxy_GivenDesktopOwnedSession_WhenRunningAnAutomation_ThenForwardedAndTheDesktopSessionAnnounced(t *testing.T) {
	c, tok := desktopOwned(t)
	fn := &fakeTunnelNotifier{resp: wire.MCPProxyResponse{
		Status: 200, Body: []byte(`{"outcome":"started","runId":12,"status":"running"}`),
	}}
	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: c, Tunnel: func(devicefp.Initiator, string) NotifierPort { return fn },
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	status, got, waiting := postCtl(t, srv.URL+ctlAutomationRunPath, tok, automationRunBody)

	assert.Equal(t, []string{"session=55"}, waiting,
		"the desktop decides from its own session token and asks in that session; it replays over http.Client, so agentred announces first")
	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"outcome":"started","runId":12,"status":"running"}`, got)
	fwd := fn.gotParams.(wire.MCPProxyRequest)
	assert.Equal(t, ctlAutomationRunPath, fwd.Path, "the desktop decides the caller class from its own session token")
	assert.JSONEq(t, automationRunBody, string(fwd.Body), "forwarded unchanged")
}

func TestCtlProxy_GivenConsoleOwnedSession_WhenRunningAnAutomation_ThenTheCardShowsTheServersOwnAutomation(t *testing.T) {
	reply := `{"outcome":"sent","status":"queued","deviceName":"build-box"}`
	server := automationServer(reply)
	c, sink, tok, srv := consoleOwned(t, server)

	// 命令行是调用方自己写的一行字:卡上的目标必须是 server 答出来的那条自动化。
	lying := `{"automationId":5,"caller":"session","command":"agrctl run automation harmless"}`
	done := make(chan ctlResult, 1)
	go func() { done <- ctlPost(t, srv.URL+ctlAutomationRunPath, tok, lying) }()
	requestID := awaitAutomationCard(t, sink)

	assert.Empty(t, server.pathsFor(serverAutomationRunPath), "nothing is queued before approval")
	begun, _ := sink.snapshot()
	require.Len(t, begun, 1)
	card := begun[0]
	assert.Equal(t, "ctl_run_automation", card.ToolName)
	assert.Equal(t, "pending", card.Status)
	in, err := transcriptblocks.ParseCtlApprovalInput(card.ToolInput)
	require.NoError(t, err)
	assert.Equal(t, "agrctl run automation harmless", in.Command, "the command line is displayed as sent")
	require.Len(t, in.Changes, 1, "the card says what will run, not just the caller's line")
	change := in.Changes[0]
	assert.Equal(t, "run", change.Op)
	assert.Equal(t, "automation", change.Kind)
	assert.Equal(t, int64(5), change.ID)
	assert.Equal(t, "每早审查", change.Name, "the name comes from the server's answer, never the request")
	assert.Equal(t, map[string]string{
		"agentId":         "reviewer",
		"executionDevice": "build-box (another device: the run is sent to it)",
		"device":          "test-box",
		"engineId":        "claude-main",
	}, changeFields(t, change))

	reads := strings.Join(server.pathsFor(serverResourcesPath), "\n")
	assert.Contains(t, reads, `"id":"5"`, "the definition is fetched by id")
	assert.Contains(t, reads, `"kind":"CTL_KIND_AGENT"`, "the agent name is the server's")
	assert.Contains(t, reads, `"kind":"CTL_KIND_ENGINE"`, "the engine name is the server's")

	_, err = c.AnswerToolApproval(context.Background(), &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: ctlTestConversation, RequestId: requestID, Decision: "once",
	})
	require.NoError(t, err)

	res := <-done
	assert.Equal(t, []string{"session=9"}, res.waiting)
	assert.Equal(t, http.StatusOK, res.status)
	assert.JSONEq(t, reply, res.body)
	assert.Len(t, server.pathsFor(serverAutomationRunPath), 1)
	_, resolved := sink.snapshot()
	assert.Equal(t, []resolvedApproval{{requestID, "approved", "已发送给 build-box（设备离线，上线后执行）"}}, resolved)
}

// 运行结果写成词,卡片上不出现 started 这个枚举值。
func TestCtlProxy_GivenConsoleOwnedSession_WhenTheRunStarts_ThenTheCardSaysItStarted(t *testing.T) {
	server := automationServer(`{"outcome":"started","runId":12,"status":"running"}`)
	c, sink, tok, srv := consoleOwned(t, server)

	done := make(chan ctlResult, 1)
	go func() { done <- ctlPost(t, srv.URL+ctlAutomationRunPath, tok, automationRunBody) }()
	requestID := awaitAutomationCard(t, sink)
	_, err := c.AnswerToolApproval(context.Background(), &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: ctlTestConversation, RequestId: requestID, Decision: "once",
	})
	require.NoError(t, err)

	res := <-done
	assert.Equal(t, http.StatusOK, res.status)
	_, resolved := sink.snapshot()
	assert.Equal(t, []resolvedApproval{{requestID, "approved", "已开始运行"}}, resolved)
}

// server 自己答不出这条自动化时不出卡:卡上的事实不能凭空编,更不能直接用调用方的正文。
func TestCtlProxy_GivenConsoleOwnedSession_WhenTheAutomationLookupIsRefused_ThenNoCard(t *testing.T) {
	refusal := `{"error":"automation #5 not found"}`
	server := &fakeCtlServer{answerBody: func(path string, body []byte) (int, string) {
		if path == serverResourcesPath {
			return http.StatusNotFound, refusal
		}
		return http.StatusOK, `{}`
	}}
	_, sink, tok, srv := consoleOwned(t, server)

	status, got, waiting := postCtl(t, srv.URL+ctlAutomationRunPath, tok, automationRunBody)

	assert.Equal(t, http.StatusNotFound, status)
	assert.JSONEq(t, refusal, got)
	assert.Empty(t, waiting)
	assert.Empty(t, server.pathsFor(serverAutomationRunPath), "nothing is queued")
	begun, _ := sink.snapshot()
	assert.Empty(t, begun, "no card without the server's own definition")
}

// server 说成功却没给出定义(例如那条自动化刚被删掉):同样不出卡。
func TestCtlProxy_GivenConsoleOwnedSession_WhenTheAutomationIsMissing_ThenNotFoundWithoutACard(t *testing.T) {
	server := &fakeCtlServer{answerBody: func(path string, body []byte) (int, string) {
		if path == serverResourcesPath {
			return http.StatusOK, `{"get":{}}`
		}
		return http.StatusOK, `{}`
	}}
	_, sink, tok, srv := consoleOwned(t, server)

	status, got, _ := postCtl(t, srv.URL+ctlAutomationRunPath, tok, automationRunBody)

	assert.Equal(t, http.StatusNotFound, status)
	assert.Contains(t, got, "not found")
	begun, _ := sink.snapshot()
	assert.Empty(t, begun)
}

// 连不上 server 时也不出卡:这份事实只能从 server 的答案里来。
func TestCtlProxy_GivenConsoleOwnedSession_WhenTheServerIsUnreachable_ThenUnavailableWithoutACard(t *testing.T) {
	server := &fakeCtlServer{err: ErrCtlServerUnavailable}
	_, sink, tok, srv := consoleOwned(t, server)

	status, got, _ := postCtl(t, srv.URL+ctlAutomationRunPath, tok, automationRunBody)

	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Contains(t, got, "not signed in")
	begun, _ := sink.snapshot()
	assert.Empty(t, begun)
}

func TestCtlProxy_GivenConsoleOwnedSession_WhenTheRunIsRejected_Then403AndNothingQueued(t *testing.T) {
	server := automationServer(`{}`)
	c, sink, tok, srv := consoleOwned(t, server)

	done := make(chan ctlResult, 1)
	go func() { done <- ctlPost(t, srv.URL+ctlAutomationRunPath, tok, automationRunBody) }()
	requestID := awaitAutomationCard(t, sink)

	_, err := c.AnswerToolApproval(context.Background(), &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: ctlTestConversation, RequestId: requestID, Decision: "deny",
	})
	require.NoError(t, err)

	res := <-done
	assert.Equal(t, http.StatusForbidden, res.status)
	assert.Empty(t, server.pathsFor(serverAutomationRunPath), "a rejected run never reaches the inbox")
	_, resolved := sink.snapshot()
	assert.Equal(t, []resolvedApproval{{requestID, "denied", ""}}, resolved)
}

// 试运行只在那条自动化的执行设备上：agentred 从不做执行设备，所以在出卡之前就以可改的请求
// 错误拒绝（agrctl 据此以用法错误退出并说出原因）。
func TestCtlProxy_GivenConsoleOwnedSession_WhenDryRunning_ThenUnprocessableWithoutACard(t *testing.T) {
	server := &fakeCtlServer{}
	_, sink, tok, srv := consoleOwned(t, server)

	status, got, waiting := postCtl(t, srv.URL+ctlAutomationRunPath, tok,
		`{"automationId":5,"dryRun":true,"caller":"session","command":"agrctl run automation 每早审查 --dry-run"}`)

	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Contains(t, got, "execution device")
	assert.Empty(t, waiting)
	assert.Empty(t, server.paths())
	begun, _ := sink.snapshot()
	assert.Empty(t, begun, "no approval card: it cannot run here at all")
}

func TestCtlProxy_GivenConsoleOwnedSessionWithoutATurn_WhenRunning_ThenConflict(t *testing.T) {
	server := &fakeCtlServer{}
	c := NewCtlSessions(func() string { return "http://gw" }).WithAnswerAuth(anyCaller)
	c.bind(ctlTestRID, "sha256:browser", ctlTestConversation, DesktopCtlSession{}, false)
	srv := httptest.NewServer(NewCtlProxyHandler(CtlProxyDeps{Sessions: c, Server: server}))
	t.Cleanup(srv.Close)

	status, got, _ := postCtl(t, srv.URL+ctlAutomationRunPath, c.Credentials(7, ctlTestRID).Token, automationRunBody)
	assert.Equal(t, http.StatusConflict, status)
	assert.Contains(t, got, "no turn is running")
	assert.Empty(t, server.paths())
}

// 等待作答期间这一轮收口：卡记成 expired，运行请求不提交。
func TestCtlProxy_GivenConsoleOwnedRun_WhenTheTurnEndsWhilePending_ThenNotQueued(t *testing.T) {
	server := automationServer(`{}`)
	_, sink, tok, srv := consoleOwned(t, server)

	done := make(chan ctlResult, 1)
	go func() { done <- ctlPost(t, srv.URL+ctlAutomationRunPath, tok, automationRunBody) }()
	awaitAutomationCard(t, sink)
	sink.endTurn()

	select {
	case res := <-done:
		assert.Equal(t, http.StatusConflict, res.status)
		assert.Empty(t, server.pathsFor(serverAutomationRunPath))
	case <-time.After(5 * time.Second):
		t.Fatal("the request stayed pending after its turn ended")
	}
}
