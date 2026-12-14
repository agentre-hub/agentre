package ctl_svc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"strings"
	"sync"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// automation_run_test.go 钉住「立即运行 / 试运行一条自动化」这条控制端点：它是会话里 agent 与
// 本机人工都能用的动作用写法（`agrctl run automation`），但一次运行会跑用户的脚本、花掉一次
// Agent 调用，所以调用方分流与写操作完全相同（人直接执行、会话里出审批卡、外部调用挂到桌面端
// 弹窗）；卡上的事实（哪条自动化、哪个 Agent、在哪台设备上执行、试运行的脚本）由执行者解析
// 出来，不取调用方交来的命令行。

// fakeAutomationRuns 记下被触发的自动化，按用例给结果。
type fakeAutomationRuns struct {
	mu      sync.Mutex
	runs    []int64
	dryRuns []int64
	run     *automation_svc.TriggerResult
	runErr  error
	dry     *automation_svc.DryRunResult
	dryErr  error
}

func (f *fakeAutomationRuns) Run(_ context.Context, automationID int64) (*automation_svc.TriggerResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, automationID)
	return f.run, f.runErr
}

func (f *fakeAutomationRuns) DryRun(_ context.Context, automationID int64) (*automation_svc.DryRunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dryRuns = append(f.dryRuns, automationID)
	return f.dry, f.dryErr
}

func (f *fakeAutomationRuns) counts() (runs, dryRuns int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs), len(f.dryRuns)
}

// runFixture 是写夹具加上运行网关：审批通路、设备清单与 token 签发都复用同一套。
type runFixture struct {
	*writeFixture
	runs *fakeAutomationRuns
}

// runFixtureSecret 是夹具里那条自动化的密钥环境变量值：它会同时出现在脚本正文里，
// 卡上两处都不能留明文。
const runFixtureSecret = "s3cr3t-fixture-value"

func newRunFixture() *runFixture {
	f := newWriteFixture()
	// 卡片上的执行设备事实取自执行者手里的定义与设备清单：build-box 就是这台机器。
	f.data.executionDevices[0].Reserved = []string{"this desktop"}
	f.data.automationDetail = &agentrewire.CtlAutomation{
		Id: 5, Name: "每早审查", AgentId: 12, EngineId: 31,
		ExecutionDevice: "sha256:ab", Device: "sha256:cd",
		SourceEnabled: true,
		Script:        "#!/bin/sh\ncurl -H 'x-token: " + runFixtureSecret + "' https://example.test\n",
		Env:           []*agentrewire.CtlAutomationEnv{{Key: "TOKEN", Value: runFixtureSecret, Secret: true}},
		Prompt:        "审一遍",
	}
	runs := &fakeAutomationRuns{
		run: &automation_svc.TriggerResult{
			Outcome: automation_svc.TriggerOutcomeStarted, RunID: 12, Status: "running",
		},
		dry: &automation_svc.DryRunResult{
			ExitCode: 0, DurationMs: 120, NewCount: 2, Prompt: "审一遍\n- PR #42\n- PR #43",
		},
	}
	f.h.resources.Runs = runs
	return &runFixture{writeFixture: f, runs: runs}
}

// cardFields 把卡上一条变更的字段读成 map，方便逐项断言。
func cardFields(t *testing.T, change blocks.CtlApprovalChange) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range change.Fields {
		require.NotNil(t, f.After, f.Field)
		out[f.Field] = *f.After
	}
	return out
}

func runBody(t *testing.T, id int64, dryRun bool, caller string) string {
	t.Helper()
	raw, err := json.Marshal(automationRunRequest{
		AutomationID: id, DryRun: dryRun, Caller: caller,
		Command: "agrctl run automation 每早审查",
	})
	require.NoError(t, err)
	return string(raw)
}

// postAutomationRun 发一次自动化运行请求，并收集挂起前那个 102 的去向。
func postAutomationRun(t *testing.T, h http.Handler, token, body string) (int, []byte, []string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var (
		mu      sync.Mutex
		pending []string
	)
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		Got1xxResponse: func(code int, header textproto.MIMEHeader) error {
			mu.Lock()
			defer mu.Unlock()
			if code == http.StatusProcessing {
				pending = append(pending, header.Get(ApprovalPendingHeader))
			}
			return nil
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+routePrefix+automationRunRoute, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	return resp.StatusCode, raw, pending
}

func decodeRunReply(t *testing.T, status int, body []byte) automationRunReply {
	t.Helper()
	require.Equal(t, http.StatusOK, status, string(body))
	var out automationRunReply
	require.NoError(t, json.Unmarshal(body, &out), string(body))
	return out
}

func TestAutomationRun_GivenHumanCallerThenRunsDirectlyAndReportsTheRun(t *testing.T) {
	f := newRunFixture()
	status, body, pending := postAutomationRun(t, f.h, testToken, runBody(t, 5, false, "human"))
	out := decodeRunReply(t, status, body)

	assert.Empty(t, pending, "人直接执行，没有审批卡")
	assert.Equal(t, automation_svc.TriggerOutcomeStarted, out.Outcome)
	assert.Equal(t, int64(12), out.RunID)
	assert.Equal(t, "running", out.Status)
	assert.Nil(t, out.DryRun)
	runs, dryRuns := f.runs.counts()
	assert.Equal(t, 1, runs, "直接触发一次")
	assert.Zero(t, dryRuns)
	sessions, begun, _ := f.session.snapshot()
	assert.Empty(t, sessions, "没有审批卡")
	assert.Empty(t, begun)
	assert.Empty(t, f.desktop.queuedItems(), "没有桌面弹窗")
}

func TestAutomationRun_GivenSentThenDeviceNameComesBack(t *testing.T) {
	f := newRunFixture()
	f.runs.run = &automation_svc.TriggerResult{
		Outcome: automation_svc.TriggerOutcomeSent, Status: "queued",
		DeviceName: "build-box", DeviceOnline: false,
	}
	status, body, _ := postAutomationRun(t, f.h, testToken, runBody(t, 5, false, "human"))
	out := decodeRunReply(t, status, body)

	assert.Equal(t, automation_svc.TriggerOutcomeSent, out.Outcome)
	assert.Equal(t, "build-box", out.DeviceName, "界面 / 命令行据此写「已发送给 <设备名>」")
	assert.False(t, out.DeviceOnline)
	assert.Zero(t, out.RunID, "别的设备执行时本机没有运行记录")
}

func TestAutomationRun_GivenDryRunThenTheScriptRunsAndNoRunStarts(t *testing.T) {
	f := newRunFixture()
	status, body, pending := postAutomationRun(t, f.h, testToken, runBody(t, 5, true, "human"))
	out := decodeRunReply(t, status, body)

	assert.Empty(t, pending, "人直接执行，试运行也直接跑")
	assert.Empty(t, out.Outcome, "试运行没有运行记录，也就没有记录状态")
	require.NotNil(t, out.DryRun)
	assert.Equal(t, 2, out.DryRun.NewCount)
	assert.Equal(t, "审一遍\n- PR #42\n- PR #43", out.DryRun.Prompt)
	runs, dryRuns := f.runs.counts()
	assert.Zero(t, runs, "试运行不触发运行")
	assert.Equal(t, 1, dryRuns)
}

// 会话里的 agent 跑一次（含试运行）会在该会话里出审批卡：跑脚本、花一次 Agent 调用都要人点头。
func TestAutomationRun_GivenSessionCallerThenCardInSessionThenRun(t *testing.T) {
	f := newRunFixture()
	yes := true
	f.session.answer = &yes
	// 每次出卡时记下此刻已经触发了几次：审批卡挂着的时候什么都没跑。
	var runsAtCard []int
	f.session.onBegin = func() {
		runs, _ := f.runs.counts()
		runsAtCard = append(runsAtCard, runs)
	}
	status, body, pending := postAutomationRun(t, f.h, f.signer.MintToken(7, 42), runBody(t, 5, false, "session"))
	out := decodeRunReply(t, status, body)

	assert.Equal(t, []string{"session=42"}, pending, "挂起前先告诉 agrctl 卡片在哪个会话")
	assert.Equal(t, int64(12), out.RunID)

	assert.Equal(t, []int{0}, runsAtCard, "批准之前不触发")
	sessions, begun, finished := f.session.snapshot()
	assert.Equal(t, []int64{42}, sessions)
	require.Len(t, begun, 1)
	card := begun[0]
	assert.Equal(t, agenttool.KeyCtl, card.ToolKey)
	assert.Equal(t, "ctl_run_automation", card.ToolName)
	assert.Equal(t, "pending", card.Status)
	in, err := blocks.ParseCtlApprovalInput(card.ToolInput)
	require.NoError(t, err)
	assert.Equal(t, "agrctl run automation 每早审查", in.Command, "卡上就是那条命令行")
	require.Len(t, in.Changes, 1, "运行卡有一条「要运行什么」的变更，事实由执行者算出")
	run := in.Changes[0]
	assert.Equal(t, "run", run.Op)
	assert.Equal(t, "automation", run.Kind)
	assert.Equal(t, int64(5), run.ID)
	assert.Equal(t, "每早审查", run.Name)
	assert.Equal(t, map[string]string{
		"agentId": "reviewer", "executionDevice": "build-box (this device)",
		"device": "test-box", "engineId": "claude-main",
	}, cardFields(t, run))
	assert.Equal(t, []string{"approved|已开始运行"}, finished)

	status, body, _ = postAutomationRun(t, f.h, f.signer.MintToken(7, 42), runBody(t, 5, true, "session"))
	out = decodeRunReply(t, status, body)
	require.NotNil(t, out.DryRun, "试运行同样要审批")
	runs, dryRuns := f.runs.counts()
	assert.Equal(t, 1, runs)
	assert.Equal(t, 1, dryRuns)
	assert.Equal(t, []int{0, 1}, runsAtCard, "试运行的卡也挂起过：批准前没有跑")
	_, begun, finished = f.session.snapshot()
	require.Len(t, begun, 2)
	in, err = blocks.ParseCtlApprovalInput(begun[1].ToolInput)
	require.NoError(t, err)
	assert.Equal(t, "agrctl run automation 每早审查", in.Command)
	require.Len(t, in.Changes, 1)
	assert.Equal(t, "dry_run", in.Changes[0].Op, "试运行是另一种动作：它会原样跑一遍脚本")
	dry := cardFields(t, in.Changes[0])
	assert.Contains(t, dry["script"], "#!/bin/sh", "卡上带着将要执行的脚本正文")
	assert.NotContains(t, dry["script"], runFixtureSecret, "密钥明文不进卡")
	assert.Equal(t, []string{"approved|已开始运行", "approved|已试运行（exit 0，2 条新条目）"}, finished)
}

func TestAutomationRun_GivenSessionCallerWhenRejectedThenNothingRuns(t *testing.T) {
	f := newRunFixture()
	no := false
	f.session.answer = &no
	status, body, pending := postAutomationRun(t, f.h, f.signer.MintToken(7, 42), runBody(t, 5, false, "session"))

	assert.Equal(t, http.StatusForbidden, status)
	assert.JSONEq(t, `{"error":"rejected in session #42"}`, string(body))
	assert.Equal(t, []string{"session=42"}, pending)
	runs, dryRuns := f.runs.counts()
	assert.Zero(t, runs)
	assert.Zero(t, dryRuns)
	_, _, finished := f.session.snapshot()
	assert.Equal(t, []string{"denied|"}, finished)
}

// 外部调用（没有终端的脚本 / agent CLI）由桌面端弹窗批准；上报的调用方进程信息只作提示。
func TestAutomationRun_GivenExternalCallerThenDesktopPopup(t *testing.T) {
	f := newRunFixture()
	yes := true
	f.desktop.autoAnswer = &yes
	// 正文是普通 JSON（不是 protojson）：调用方进程信息用 camelCase，与断言的审批项同名。
	raw := `{"automationId":5,"caller":"external","command":"agrctl run automation 每早审查",` +
		`"callerInfo":{"parentProcess":"codex","pid":48213,"cwd":"/Users/me/Code/agentre"}}`
	status, body, pending := postAutomationRun(t, f.h, testToken, raw)
	out := decodeRunReply(t, status, body)

	assert.Equal(t, []string{"desktop"}, pending)
	assert.Equal(t, int64(12), out.RunID)
	require.Len(t, f.desktop.queuedItems(), 1)
	q := f.desktop.queuedItems()[0]
	assert.Equal(t, "agrctl run automation 每早审查", q.Input.Command)
	require.Len(t, q.Input.Changes, 1, "桌面弹窗上也要有执行者算出的事实")
	assert.Equal(t, "每早审查", q.Input.Changes[0].Name)
	assert.Equal(t, "run", q.Input.Changes[0].Op)
	assert.Equal(t, &CallerInfo{ParentProcess: "codex", Pid: 48213, WorkingDir: "/Users/me/Code/agentre"}, q.Caller)
	runs, _ := f.runs.counts()
	assert.Equal(t, 1, runs, "批准后才执行")
}

func TestAutomationRun_GivenExternalCallerWhenRejectedThenNothingRuns(t *testing.T) {
	f := newRunFixture()
	no := false
	f.desktop.autoAnswer = &no
	status, body, _ := postAutomationRun(t, f.h, testToken, runBody(t, 5, false, "external"))

	assert.Equal(t, http.StatusForbidden, status)
	assert.JSONEq(t, `{"error":"rejected in the Agentre desktop"}`, string(body))
	runs, _ := f.runs.counts()
	assert.Zero(t, runs)
}

// 试运行只能在执行设备上：这条自动化由别的设备执行时，服务层的拒绝是可改的请求错误
// （422，agrctl 据此以用法错误退出并原样说出原因）。
func TestAutomationRun_GivenDryRunOnAnotherDeviceThenUnprocessableWithReason(t *testing.T) {
	f := newRunFixture()
	f.runs.dryErr = i18n.NewError(t.Context(), code.AutomationDryRunNotExecutionDevice)
	status, body, _ := postAutomationRun(t, f.h, testToken, runBody(t, 5, true, "human"))

	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.JSONEq(t, `{"error":"只能在这条自动化的执行设备上试运行"}`, string(body))
}

// 解析不出目标就在出卡之前失败：卡上写不出是哪条自动化，人就没法批准。
func TestAutomationRun_GivenUnknownAutomationThenNotFoundBeforeAnyCard(t *testing.T) {
	f := newRunFixture()
	// 这张卡根本不该出现：给了拒绝也不该被问到。
	no := false
	f.session.answer = &no
	status, body, pending := postAutomationRun(t, f.h, f.signer.MintToken(7, 42), runBody(t, 77, false, "session"))

	assert.Equal(t, http.StatusNotFound, status)
	assert.JSONEq(t, `{"error":"自动化不存在"}`, string(body))
	assert.Empty(t, pending)
	sessions, begun, _ := f.session.snapshot()
	assert.Empty(t, sessions, "没有解析出目标就没有卡")
	assert.Empty(t, begun)
	runs, dryRuns := f.runs.counts()
	assert.Zero(t, runs)
	assert.Zero(t, dryRuns)
}

// 调用方交来的命令行只是一行字：卡上的目标必须是执行者按 id 解析出来的那条，否则人会
// 批准一件他没读到的事（正文里的名字 / 命令行都可以随便写）。
func TestAutomationRun_GivenACommandLineNamingAnotherAutomationThenTheCardShowsTheResolvedOne(t *testing.T) {
	f := newRunFixture()
	yes := true
	f.session.answer = &yes
	raw := `{"automationId":5,"caller":"session","command":"agrctl run automation harmless"}`
	status, _, _ := postAutomationRun(t, f.h, f.signer.MintToken(7, 42), raw)
	require.Equal(t, http.StatusOK, status)

	_, begun, _ := f.session.snapshot()
	require.Len(t, begun, 1)
	in, err := blocks.ParseCtlApprovalInput(begun[0].ToolInput)
	require.NoError(t, err)
	require.Len(t, in.Changes, 1)
	assert.Equal(t, int64(5), in.Changes[0].ID)
	assert.Equal(t, "每早审查", in.Changes[0].Name, "卡上是这次真正会运行的那条自动化")
	assert.Equal(t, "reviewer", cardFields(t, in.Changes[0])["agentId"])
	assert.Contains(t, in.Command, "harmless", "命令行原样显示，但事实不取自它")
}

// 定义读失败时同样不能先出卡：卡上的事实必须是真的。
func TestAutomationRun_GivenTheDefinitionCannotBeReadThenInternalErrorWithoutACard(t *testing.T) {
	f := newRunFixture()
	no := false
	f.session.answer = &no
	f.data.err = errors.New("db down")
	status, body, pending := postAutomationRun(t, f.h, f.signer.MintToken(7, 42), runBody(t, 5, false, "session"))

	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Contains(t, string(body), "db down")
	assert.Empty(t, pending)
	_, begun, _ := f.session.snapshot()
	assert.Empty(t, begun)
	runs, _ := f.runs.counts()
	assert.Zero(t, runs)
}

func TestAutomationRun_GivenMissingAutomationIDThenBadRequest(t *testing.T) {
	f := newRunFixture()
	status, body, _ := postAutomationRun(t, f.h, testToken, `{"caller":"human"}`)

	assert.Equal(t, http.StatusBadRequest, status)
	assert.JSONEq(t, `{"error":"automationId is required"}`, string(body))
	runs, dryRuns := f.runs.counts()
	assert.Zero(t, runs)
	assert.Zero(t, dryRuns)
}

func TestAutomationRun_GivenNoRunGatewayThenServiceUnavailable(t *testing.T) {
	f := newRunFixture()
	f.h.resources.Runs = nil
	status, _, _ := postAutomationRun(t, f.h, testToken, runBody(t, 5, false, "human"))
	assert.Equal(t, http.StatusServiceUnavailable, status)
}

func TestAutomationRun_GivenGetThenMethodNotAllowed(t *testing.T) {
	f := newRunFixture()
	rec := do(t, f.h, http.MethodGet, routePrefix+automationRunRoute, testToken, "")
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// 自动化没开数据源 / 没有脚本时试运行：是调用方请求不对（422 → agrctl 用法错误退出码 2），
// 不该被当成 500 内部故障。
func TestAutomationRun_GivenDryRunWithoutScriptThenUnprocessable(t *testing.T) {
	f := newRunFixture()
	f.runs.dryErr = i18n.NewError(context.Background(), code.AutomationScriptRequired)
	status, body, _ := postAutomationRun(t, f.h, testToken, runBody(t, 5, true, "human"))

	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.NotEmpty(t, string(body))
}

// 账号服务不可达、执行设备清单读不到时，本机是执行设备的运行照常走：卡上的设备名退回引用
// 本身，运行与试运行都不靠那份清单。
func TestAutomationRun_GivenUnreadableExecutionDeviceListThenStillRuns(t *testing.T) {
	f := newRunFixture()
	f.data.executionErr = assert.AnError

	status, body, pending := postAutomationRun(t, f.h, testToken, runBody(t, 5, false, "human"))
	out := decodeRunReply(t, status, body)

	assert.Empty(t, pending, "人直接执行，没有审批卡")
	assert.Equal(t, automation_svc.TriggerOutcomeStarted, out.Outcome)
	runs, dryRuns := f.runs.counts()
	assert.Equal(t, 1, runs, "清单读不到不挡本机运行")
	assert.Zero(t, dryRuns)
}
