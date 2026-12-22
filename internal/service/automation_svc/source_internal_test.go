package automation_svc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
)

// sourceAutomation 是一条开着数据源脚本的自动化（state 已有一次的内容）。
func sourceAutomation() *automation_entity.Automation {
	return &automation_entity.Automation{
		ID: 3, Name: "PR 审查", SourceEnabled: 1, SourceInterpreter: "bash",
		SourceScript:  "printf '{\"items\":[]}'",
		SourceEnvJSON: `[{"key":"REPO","value":"acme/tools"},{"key":"AUTOMATION_ID","value":"ignored"}]`,
		StateJSON:     `{"cursor":1}`, ScheduleTimezone: "Asia/Shanghai",
	}
}

// specRunner 把一次脚本执行的输入交给用例的断言，再交回准备好的结果。
type specRunner func(scriptexec.RunSpec) (*scriptexec.RunResult, error)

func (r specRunner) Run(_ context.Context, spec scriptexec.RunSpec) (*scriptexec.RunResult, error) {
	return r(spec)
}

// sourceEnv 是数据源层的装配：去重仓储是一个内存假实现，脚本执行器由用例给。
type sourceEnv struct {
	ctx  context.Context
	seen *fakeSeenRepo
	svc  *automationSvc
}

func newSourceEnv(t *testing.T, runner ScriptRunner) *sourceEnv {
	t.Helper()
	e := &sourceEnv{ctx: context.Background(), seen: newFakeSeenRepo()}
	automation_repo.RegisterAutomationSeenKey(e.seen)
	t.Cleanup(func() { automation_repo.RegisterAutomationSeenKey(nil) })
	e.svc = New(WithScriptRunner(runner), WithClock(&fakeClock{ms: now})).(*automationSvc)
	return e
}

// 脚本拿到的事件数组、用户 env 与 AUTOMATION_* 覆盖、state 沿用、条目去重，一次说清。
func TestRunSource_GivenScriptOutput_ThenItemsAreDedupedAndStateAdvances(t *testing.T) {
	a := sourceAutomation()
	receivedAt := int64(1796860800123)
	events := []TriggerEvent{{
		ID: "e1", Source: "webhook", ReceivedAt: receivedAt,
		Headers: map[string]string{"X-GitHub-Event": "issues"}, Body: json.RawMessage(`{"n":1}`),
	}}
	e := newSourceEnv(t, specRunner(func(spec scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		// env：用户变量在，AUTOMATION_* 覆盖同名用户变量。
		assert.Equal(t, "acme/tools", spec.Env["REPO"])
		assert.Equal(t, "3", spec.Env["AUTOMATION_ID"])
		assert.Equal(t, "PR 审查", spec.Env["AUTOMATION_NAME"])
		assert.Equal(t, `{"cursor":1}`, spec.Env["AUTOMATION_STATE"])
		assert.Equal(t, automation_entity.TriggerWebhook, spec.Env["AUTOMATION_TRIGGER"])
		// stdin：本次合并的事件数组，字段名就是 spec 里的那四个。
		var raw []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(spec.Stdin, &raw))
		require.Len(t, raw, 1)
		assert.JSONEq(t, `"e1"`, string(raw[0]["id"]))
		assert.JSONEq(t, `"webhook"`, string(raw[0]["source"]))
		assert.Equal(t, "1796860800123", string(raw[0]["receivedAt"]))
		assert.JSONEq(t, `{"X-GitHub-Event":"issues"}`, string(raw[0]["headers"]))
		assert.JSONEq(t, `{"n":1}`, string(raw[0]["body"]))
		return &scriptexec.RunResult{
			ExitCode: 0, Duration: 15 * time.Millisecond,
			Stdout: []byte(`{"items":[
				{"title":"PR #1","dedupeKey":"k1"},
				{"title":"   "},
				{"title":"PR #1 again","dedupeKey":"k1"},
				{"title":"PR #2","dedupeKey":"k2"},
				{"title":"无 key 的条目"}
			],"state":{"cursor":2}}`),
		}, nil
	}))
	require.NoError(t, e.seen.InsertIgnore(e.ctx, 3, []string{"k2"}))

	res, err := e.svc.runSource(e.ctx, a, automation_entity.TriggerWebhook, events)
	require.NoError(t, err)
	require.True(t, res.Ran)
	assert.False(t, res.Failed)
	assert.Equal(t, int64(15), res.DurationMs)
	assert.Equal(t, `{"cursor":2}`, res.State)

	require.Len(t, res.Items, 4, "标题为空的条目要丢掉")
	assert.Equal(t, []string{"PR #1", "PR #1 again", "PR #2", "无 key 的条目"},
		[]string{res.Items[0].Title, res.Items[1].Title, res.Items[2].Title, res.Items[3].Title})
	assert.False(t, res.Items[0].Seen)
	assert.True(t, res.Items[1].Seen, "同一批里重复的 dedupeKey 不算新")
	assert.True(t, res.Items[2].Seen, "之前交给过 Agent 的 key 不算新")
	assert.False(t, res.Items[3].Seen, "不带 key 每次都算新")
	require.Len(t, res.NewItems, 2)
	assert.Equal(t, "PR #1", res.NewItems[0].Title)
	assert.Equal(t, "无 key 的条目", res.NewItems[1].Title)
}

// 定时 / 本机手动触发没有合并的事件：stdin 仍然是 `[]`，state 省略时沿用上次。
func TestRunSource_GivenNoEventsAndNoState_ThenEmptyArrayAndPreviousState(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(spec scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		assert.Equal(t, "[]", string(spec.Stdin))
		assert.Equal(t, automation_entity.TriggerManual, spec.Env["AUTOMATION_TRIGGER"])
		return &scriptexec.RunResult{ExitCode: 0, Stdout: []byte(`{"items":[{"title":"新条目"}]}`)}, nil
	}))

	res, err := e.svc.runSource(e.ctx, sourceAutomation(), automation_entity.TriggerManual, nil)
	require.NoError(t, err)
	assert.Equal(t, `{"cursor":1}`, res.State, "脚本省略 state 时沿用上一次")
	require.Len(t, res.NewItems, 1)
}

func TestRunSource_GivenNonZeroExit_ThenFailsWithExitCodeAndKeepsState(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		return &scriptexec.RunResult{
			ExitCode: 3, Stderr: []byte("boom"), Stdout: []byte(`{"items":[{"title":"不该用"}]}`),
		}, nil
	}))

	res, err := e.svc.runSource(e.ctx, sourceAutomation(), automation_entity.TriggerSchedule, nil)
	require.NoError(t, err, "脚本失败是结果，不是服务错误")
	assert.True(t, res.Failed)
	assert.Equal(t, 3, res.ExitCode)
	assert.Contains(t, res.Reason, "退出码 3", "退出码是整数，文案的占位符要能把它印成数字")
	assert.Equal(t, `{"cursor":1}`, res.State)
	assert.Empty(t, res.NewItems)
	assert.Empty(t, res.Items)
}

func TestRunSource_GivenTimeout_ThenFails(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		return &scriptexec.RunResult{TimedOut: true, ExitCode: -1}, nil
	}))

	res, err := e.svc.runSource(e.ctx, sourceAutomation(), automation_entity.TriggerSchedule, nil)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.True(t, res.TimedOut)
	assert.NotEmpty(t, res.Reason)
	assert.Equal(t, `{"cursor":1}`, res.State)
}

// 输出撞上 256 KB 上限时手里这份是不完整的：即使截断后的片段恰好能解析，也不能派发。
func TestRunSource_GivenTruncatedOutput_ThenFailsWithoutParsing(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		return &scriptexec.RunResult{Stdout: []byte(`{"items":[]}`), StdoutTruncated: true}, nil
	}))

	res, err := e.svc.runSource(e.ctx, sourceAutomation(), automation_entity.TriggerSchedule, nil)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.True(t, res.Truncated)
	assert.Empty(t, res.ParseError)
	assert.Empty(t, res.Items)
	assert.Equal(t, `{"cursor":1}`, res.State)
	assert.NotEmpty(t, res.Reason)
}

func TestRunSource_GivenInvalidJSON_ThenFailsWithParseError(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		return &scriptexec.RunResult{Stdout: []byte("not json")}, nil
	}))

	res, err := e.svc.runSource(e.ctx, sourceAutomation(), automation_entity.TriggerSchedule, nil)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.NotEmpty(t, res.ParseError)
	assert.NotEmpty(t, res.Reason)
}

// 解释器起不来（没装 / 路径不对）也是脚本失败，不能把错误直接抛给调用方。
func TestRunSource_GivenRunnerError_ThenFailsWithReason(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		return nil, errors.New("interpreter not installed")
	}))

	res, err := e.svc.runSource(e.ctx, sourceAutomation(), automation_entity.TriggerSchedule, nil)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.Contains(t, res.Reason, "interpreter not installed")
}

// 没有数据源时：远程 / Webhook 的每个事件都是一条条目，标题与去重键按规格推导。
func TestRunSource_GivenNoDataSource_ThenEventsBecomeItems(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		t.Fatal("没有数据源时不该跑脚本")
		return nil, nil
	}))
	require.NoError(t, e.seen.InsertIgnore(e.ctx, 3, []string{"e2"}))
	a := sourceAutomation()
	a.SourceEnabled = 0
	receivedAt := time.Date(2026, 12, 10, 9, 30, 15, 0, time.UTC).UnixMilli()
	events := []TriggerEvent{
		{ID: "e1", Source: "webhook", ReceivedAt: receivedAt,
			Headers: map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "d1"},
			Body:    json.RawMessage(`{"action":"opened"}`)},
		{ID: "e2", Source: "webhook", ReceivedAt: receivedAt,
			Headers: map[string]string{"X-GitHub-Event": "pull_request"}},
		{ID: "e3", Source: "webhook", ReceivedAt: receivedAt},
	}

	res, err := e.svc.runSource(e.ctx, a, automation_entity.TriggerWebhook, events)
	require.NoError(t, err)
	assert.False(t, res.Ran, "没有数据源就不跑脚本")
	assert.False(t, res.Failed)
	assert.Equal(t, a.StateJSON, res.State)

	require.Len(t, res.Items, 3)
	assert.Equal(t, "Webhook issues", res.Items[0].Title)
	assert.Equal(t, "d1", res.Items[0].DedupeKey)
	assert.JSONEq(t, `{"headers":{"X-GitHub-Event":"issues","X-GitHub-Delivery":"d1"},"body":{"action":"opened"}}`,
		string(res.Items[0].Payload))
	assert.Equal(t, "Webhook pull_request", res.Items[1].Title)
	assert.Equal(t, "e2", res.Items[1].DedupeKey, "没有 X-GitHub-Delivery 时用事件 id")
	// 事件里没有类型：标题退成接收时刻（自动化时区）的 HH:mm:ss，即 17:30:15。
	assert.Equal(t, "Webhook 17:30:15", res.Items[2].Title)
	assert.True(t, res.Items[1].Seen)
	require.Len(t, res.NewItems, 2)
}

// 事件体不是合法 JSON（server 按字符串存过）时按字符串交给脚本，也不丢事件。
func TestRunSource_GivenNonJSONBody_ThenEventIsPassedAsString(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		t.Fatal("没有数据源时不该跑脚本")
		return nil, nil
	}))
	a := sourceAutomation()
	a.SourceEnabled = 0
	events := []TriggerEvent{
		{ID: "e1", Source: "webhook", ReceivedAt: now, Headers: map[string]string{"X-GitHub-Event": "push"}, Body: json.RawMessage(`plain text`)},
	}

	res, err := e.svc.runSource(e.ctx, a, automation_entity.TriggerWebhook, events)
	require.NoError(t, err)
	require.Len(t, res.NewItems, 1)
	var payload struct {
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
	}
	require.NoError(t, json.Unmarshal(res.NewItems[0].Payload, &payload))
	assert.JSONEq(t, `"plain text"`, string(payload.Body))
}

// 排队合并进来的事件可能来自不同来源：条目按事件自己的来源推导标题，不看这次运行的
// 整体触发（否则排队的手动运行会把 Webhook 事件丢掉或标错）。
func TestRunSource_GivenNoDataSourceAndMixedEventSources_ThenEachEventKeepsItsOwnKind(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		t.Fatal("没有数据源时不该跑脚本")
		return nil, nil
	}))
	a := sourceAutomation()
	a.SourceEnabled = 0
	events := []TriggerEvent{
		{ID: "w1", Source: "webhook", ReceivedAt: now, Headers: map[string]string{"X-GitHub-Event": "issues"}},
		{ID: "r1", Source: "remote", ReceivedAt: now},
	}

	res, err := e.svc.runSource(e.ctx, a, automation_entity.TriggerManual, events)
	require.NoError(t, err)
	require.Len(t, res.Items, 2, "每个事件都是一条条目，与整体触发无关")
	assert.Equal(t, "Webhook issues", res.Items[0].Title)
	assert.Equal(t, "w1", res.Items[0].DedupeKey)
	assert.Equal(t, "远程运行", res.Items[1].Title)
	assert.Equal(t, "r1", res.Items[1].DedupeKey)
}

// 没有任何事件（定时 / 本机手动）就没有条目——哪怕这次运行的触发是 Webhook。
func TestRunSource_GivenNoDataSourceAndWebhookTriggerWithoutEvents_ThenNoItems(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		t.Fatal("没有数据源时不该跑脚本")
		return nil, nil
	}))
	a := sourceAutomation()
	a.SourceEnabled = 0

	res, err := e.svc.runSource(e.ctx, a, automation_entity.TriggerWebhook, nil)
	require.NoError(t, err)
	assert.Empty(t, res.Items)
	assert.Empty(t, res.NewItems)
}

// 远程触发没有事件类型时，标题是「远程运行」。
func TestRunSource_GivenNoDataSourceAndRemoteTrigger_ThenTitleIsRemote(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		t.Fatal("没有数据源时不该跑脚本")
		return nil, nil
	}))
	a := sourceAutomation()
	a.SourceEnabled = 0
	events := []TriggerEvent{{ID: "r1", Source: "remote", ReceivedAt: now}}

	res, err := e.svc.runSource(e.ctx, a, automation_entity.TriggerRemote, events)
	require.NoError(t, err)
	require.Len(t, res.NewItems, 1)
	assert.Equal(t, "远程运行", res.NewItems[0].Title)
	assert.Equal(t, "r1", res.NewItems[0].DedupeKey)
}

// 定时 / 本机手动且没有数据源：没有任何条目，不查去重、不跑脚本。
func TestRunSource_GivenNoDataSourceAndScheduleTrigger_ThenNoItems(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		t.Fatal("没有数据源时不该跑脚本")
		return nil, nil
	}))
	a := sourceAutomation()
	a.SourceEnabled = 0

	res, err := e.svc.runSource(e.ctx, a, automation_entity.TriggerSchedule, nil)
	require.NoError(t, err)
	assert.Empty(t, res.Items)
	assert.Empty(t, res.NewItems)
	assert.False(t, res.Ran)
}

// state 不是对象（比如脚本写了个数组）违反 stdout 契约：当解析失败，不写 any state。
func TestRunSource_GivenNonObjectState_ThenParseFailure(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		return &scriptexec.RunResult{Stdout: []byte(`{"items":[],"state":[1,2]}`)}, nil
	}))

	res, err := e.svc.runSource(e.ctx, sourceAutomation(), automation_entity.TriggerSchedule, nil)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.NotEmpty(t, res.ParseError)
	assert.Equal(t, `{"cursor":1}`, res.State)
}

// 失败原因走 i18n 码，界面上是能读的一句话而不是英文常量名。
func TestRunSource_FailureReasonIsLocalized(t *testing.T) {
	e := newSourceEnv(t, specRunner(func(scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		return &scriptexec.RunResult{Stdout: []byte(`{}`), StdoutTruncated: true}, nil
	}))

	res, err := e.svc.runSource(e.ctx, sourceAutomation(), automation_entity.TriggerSchedule, nil)
	require.NoError(t, err)
	assert.NotContains(t, res.Reason, "AutomationOutputTruncated")
	assert.Contains(t, res.Reason, "256", "原因里说清撞的是哪个上限")
	assert.Equal(t, i18n.T(e.ctx, code.AutomationOutputTruncated), res.Reason)
}
