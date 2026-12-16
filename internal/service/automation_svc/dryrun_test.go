package automation_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
)

// dryRunDraft 是编辑中的一份草稿：执行设备本机、开着数据源、提示词模板三个变量都在。
func dryRunDraft() *automation_svc.SaveAutomationRequest {
	return &automation_svc.SaveAutomationRequest{
		Name:                       "每日审查",
		ExecutionDeviceFingerprint: selfFP,
		Schedule:                   automation_svc.AutomationSchedule{Timezone: "Asia/Shanghai"},
		Source: automation_svc.AutomationSource{
			Enabled: true, Interpreter: "bash", Script: "printf '{\"items\":[]}'",
			Env: []automation_svc.EnvVar{{Key: "TOKEN", Value: "********", Secret: true}},
		},
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "共 {{itemCount}} 条 {{date}}\n{{items}}"},
	}
}

// 试运行：占位密钥用已保存的值、state 用已保存的、stdin 是 []、按草稿模板渲染提示词，
// 并且一次写操作都没有（严格 mock 保证）。
func TestDryRun_GivenExecutionDevice_ThenRunsDraftWithStoredSecretsAndWritesNothing(t *testing.T) {
	e := newTestEnv(t)
	e.loggedIn()
	stored := storedAutomation([]automation_entity.EnvVar{{Key: "TOKEN", Value: "s3cret", Secret: true}})
	stored.StateJSON = `{"cursor":1}`
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)

	e.runner.EXPECT().Run(e.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, spec scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		assert.Equal(t, "[]", string(spec.Stdin), "试运行的 stdin 恒为空数组")
		assert.Equal(t, "s3cret", spec.Env["TOKEN"], "占位密钥按已保存的值解析")
		assert.Equal(t, "7", spec.Env["AUTOMATION_ID"])
		assert.Equal(t, `{"cursor":1}`, spec.Env["AUTOMATION_STATE"])
		assert.Equal(t, automation_entity.TriggerManual, spec.Env["AUTOMATION_TRIGGER"])
		return &scriptexec.RunResult{
			ExitCode: 0, Duration: 4200_000_000,
			Stdout: []byte(`{"items":[{"title":"PR #1","dedupeKey":"k1"},{"title":"PR #2"}]}`),
		}, nil
	})
	e.seen.EXPECT().ExistingKeys(e.ctx, int64(7), []string{"k1"}).Return(map[string]struct{}{"k1": {}}, nil)

	res, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{AutomationID: 7, Draft: dryRunDraft()})
	require.NoError(t, err)
	assert.False(t, res.Failed)
	assert.Equal(t, 0, res.ExitCode)
	assert.Equal(t, int64(4200), res.DurationMs)
	require.Len(t, res.Items, 2)
	assert.True(t, res.Items[0].Seen, "已处理过的条目在试运行里要标出来")
	assert.False(t, res.Items[1].Seen)
	assert.Equal(t, 1, res.NewCount)
	// 只有新条目进提示词；日期取触发时刻在自动化时区下的那一天。
	assert.Contains(t, res.Prompt, "共 1 条 2026-12-10")
	assert.Contains(t, res.Prompt, "- PR #2")
	assert.NotContains(t, res.Prompt, "PR #1")
}

// 非执行设备上试运行不可用：报可读错误，脚本一次都不跑，也不读已保存的定义。
func TestDryRun_GivenOtherDevice_ThenRejected(t *testing.T) {
	e := newTestEnv(t)
	e.loggedIn()
	draft := dryRunDraft()
	draft.ExecutionDeviceFingerprint = otherFP

	_, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{Draft: draft})
	assert.Equal(t, code.AutomationDryRunNotExecutionDevice, errCode(t, err))
}

// 还没保存过的草稿也能试运行：没有已保存的定义可读，占位密钥解析成空、state 是 {}。
func TestDryRun_GivenUnsavedDraft_ThenNoStoredReadsAtAll(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.runner.EXPECT().Run(e.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, spec scriptexec.RunSpec) (*scriptexec.RunResult, error) {
		assert.Empty(t, spec.Env["TOKEN"])
		assert.Equal(t, "{}", spec.Env["AUTOMATION_STATE"])
		return &scriptexec.RunResult{Stdout: []byte(`{"items":[{"title":"新条目"}]}`)}, nil
	})

	res, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{Draft: dryRunDraft()})
	require.NoError(t, err)
	assert.Equal(t, 1, res.NewCount)
	require.Len(t, res.Items, 1)
	assert.False(t, res.Items[0].Seen)
}

// 试运行的失败细节要带回来（退出码、stderr），而不是让界面只看到「失败」。
func TestDryRun_GivenScriptFailure_ThenDetailsAreReported(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.runner.EXPECT().Run(e.ctx, gomock.Any()).Return(&scriptexec.RunResult{
		ExitCode: 2, Stderr: []byte("bad things"),
	}, nil)

	res, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{Draft: dryRunDraft()})
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.Equal(t, 2, res.ExitCode)
	assert.Contains(t, res.Stderr, "bad things")
	assert.NotEmpty(t, res.Reason)
	assert.Zero(t, res.NewCount)
	// 失败时也把提示词渲染出来（0 条），界面照旧展示模板效果。
	assert.Contains(t, res.Prompt, "共 0 条")
}

func TestDryRun_GivenNoScript_ThenScriptRequired(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	draft := dryRunDraft()
	draft.Source.Script = "   "

	_, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{Draft: draft})
	assert.Equal(t, code.AutomationScriptRequired, errCode(t, err))
}

// 数据源开关已关闭时，即使库里留着上次的脚本正文，试运行也不得执行它（spec「数据源脚本」：前提开启了数据源）。
func TestDryRun_GivenSourceDisabledWithLeftoverScript_ThenRejected(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	draft := dryRunDraft()
	draft.Source.Enabled = false

	_, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{Draft: draft})
	assert.Equal(t, code.AutomationScriptRequired, errCode(t, err))
}

func TestDryRun_GivenUnknownInterpreter_ThenInterpreterError(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	draft := dryRunDraft()
	draft.Source.Interpreter = "ruby"

	_, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{Draft: draft})
	assert.Equal(t, code.AutomationInvalidInterpreter, errCode(t, err))
}

func TestDryRun_GivenNilDraft_ThenInvalidParameter(t *testing.T) {
	e := newTestEnv(t)
	_, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{})
	assert.Equal(t, code.InvalidParameter, errCode(t, err))
}

func TestDryRun_GivenStoredAutomationDeleted_ThenNotFound(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(nil, nil)

	_, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{AutomationID: 7, Draft: dryRunDraft()})
	assert.Equal(t, code.AutomationNotFound, errCode(t, err))
}

// 读已保存的定义出错时不跑脚本，也不吞掉错误。
func TestDryRun_GivenStoredReadFailure_ThenPropagates(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(nil, errors.New("disk I/O error"))

	_, err := e.svc.DryRun(e.ctx, &automation_svc.DryRunRequest{AutomationID: 7, Draft: dryRunDraft()})
	assert.Error(t, err)
}
