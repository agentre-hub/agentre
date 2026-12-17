package blocks

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 运行卡的每一项事实都由执行者从自己手里的定义算出：调用方交来的命令行可以随便写，卡上
// 显示的必须是执行者解析出来的那条自动化（否则人会批准一件他没读到的事）。
func automationDoc() *agentrewire.CtlAutomation {
	return &agentrewire.CtlAutomation{
		Id: 5, Name: "每早审查", AgentId: 12, EngineId: 31,
		ExecutionDevice: "sha256:ab", ExecutionDeviceName: "build-box",
		Device: "sha256:cd", DeviceName: "test-box",
		Script: "#!/bin/sh\ngh pr list\n", Prompt: "审一遍",
	}
}

func runCardFields(t *testing.T, ch CtlApprovalChange) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range ch.Fields {
		require.Nil(t, f.Before, "运行卡只有「将要发生什么」，没有前值：%s", f.Field)
		require.NotNil(t, f.After, f.Field)
		out[f.Field] = *f.After
	}
	return out
}

func TestAutomationRunCard_GivenARunThenTheCardShowsTheExecutorResolvedFacts(t *testing.T) {
	ch := AutomationRunCard(automationDoc(), false, AutomationRunFacts{
		AgentName: "reviewer", EngineName: "claude-main",
		ExecutionDevice: "build-box", ExecutionDeviceIsCurrent: true,
	})

	assert.Equal(t, CtlOpRun, ch.Op)
	assert.Equal(t, "automation", ch.Kind)
	assert.Equal(t, int64(5), ch.ID)
	assert.Equal(t, "每早审查", ch.Name)
	assert.Equal(t, map[string]string{
		"agentId":         "reviewer",
		"executionDevice": "build-box (this device)",
		"device":          "test-box",
		"engineId":        "claude-main",
	}, runCardFields(t, ch))
}

// 在别的设备上执行时，卡上必须写明这次运行要发过去——批准的人得知道自己放行的是另一台
// 机器上的脚本。
func TestAutomationRunCard_GivenAnotherExecutionDeviceThenTheCardSaysTheRunGoesThere(t *testing.T) {
	cases := map[string]struct {
		facts AutomationRunFacts
		// clearDoc 清掉定义里的设备引用：调用方只知道自己不是执行设备。
		clearDoc bool
		want     string
	}{
		"named":    {AutomationRunFacts{ExecutionDevice: "build-box"}, false, "build-box (another device: the run is sent to it)"},
		"from doc": {AutomationRunFacts{}, false, "build-box (another device: the run is sent to it)"},
		"unnamed":  {AutomationRunFacts{}, true, "another device: the run is sent to it"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			doc := automationDoc()
			if c.clearDoc {
				doc.ExecutionDevice, doc.ExecutionDeviceName = "", ""
			}
			ch := AutomationRunCard(doc, false, c.facts)
			assert.Equal(t, c.want, runCardFields(t, ch)["executionDevice"])
		})
	}
}

// 未登录的执行设备（引用为空）就是本机。
func TestAutomationRunCard_GivenNoExecutionDeviceThenTheCardSaysThisDevice(t *testing.T) {
	doc := automationDoc()
	doc.ExecutionDevice, doc.ExecutionDeviceName = "", ""
	ch := AutomationRunCard(doc, false, AutomationRunFacts{ExecutionDeviceIsCurrent: true})
	assert.Equal(t, "this device", runCardFields(t, ch)["executionDevice"])
}

// 会话设备只有指纹时，执行者解析出的名字优先（与写入卡同一个写法）。
func TestAutomationRunCard_GivenAResolvedSessionDeviceNameThenTheCardUsesIt(t *testing.T) {
	doc := automationDoc()
	doc.DeviceName = ""
	ch := AutomationRunCard(doc, false, AutomationRunFacts{SessionDevice: "test-box"})
	assert.Equal(t, "test-box", runCardFields(t, ch)["device"])
}

func TestAutomationRunCard_GivenNoSessionDeviceOrEngineThenThoseFieldsAreOmitted(t *testing.T) {
	doc := automationDoc()
	doc.Device, doc.DeviceName, doc.EngineId = "", "", 0
	ch := AutomationRunCard(doc, false, AutomationRunFacts{
		AgentName: "reviewer", ExecutionDevice: "build-box", ExecutionDeviceIsCurrent: true,
	})
	assert.Equal(t, map[string]string{
		"agentId":         "reviewer",
		"executionDevice": "build-box (this device)",
	}, runCardFields(t, ch))
}

// 试运行会把脚本原样跑一遍：卡上就要有那段脚本（与更新卡同一个截断与脱敏写法）。
func TestAutomationRunCard_GivenADryRunThenTheScriptIsCappedAndSecretsRedacted(t *testing.T) {
	secret := "hunter2-token-value"
	doc := automationDoc()
	doc.Env = []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: secret, Secret: true},
		{Key: "BRANCH", Value: "main"},
	}
	doc.Script = "#!/bin/sh\necho " + secret + "\n" + strings.Repeat("echo scan\n", 600)

	ch := AutomationRunCard(doc, true, AutomationRunFacts{AgentName: "reviewer", ExecutionDeviceIsCurrent: true})
	assert.Equal(t, CtlOpDryRun, ch.Op)
	script := runCardFields(t, ch)["script"]
	require.NotEmpty(t, script)
	assert.NotContains(t, script, secret, "密钥明文不进卡")
	assert.Contains(t, script, "echo …", "命令行里出现的密钥值换成 …")
	assert.Contains(t, script, "in total", "超长的脚本在 rune 边界截断并写明总行数")
	assert.Less(t, len(script), len(doc.Script))
	assert.Contains(t, script, "\n", "脚本的换行留着")
}

func TestAutomationRunCard_GivenARunThenThereIsNoScript(t *testing.T) {
	ch := AutomationRunCard(automationDoc(), false, AutomationRunFacts{AgentName: "reviewer"})
	assert.NotContains(t, runCardFields(t, ch), "script", "运行不改脚本，卡上不铺定义")
}

// 批准之后的结果行：outcome 一律写成词，不把枚举值端给人看。
func TestAutomationRunResultText(t *testing.T) {
	cases := []struct {
		name         string
		outcome      string
		reason       string
		device       string
		deviceOnline bool
		want         string
	}{
		{"started", "started", "", "", false, "已开始运行"},
		{"queued", "queued", "", "", false, "已排队"},
		{"merged", "merged", "", "", false, "已并入排队中的运行"},
		{"no_items", "no_items", "", "", false, "没有新条目"},
		{"skipped", "skipped", "同一内容已在跑", "", false, "已跳过：同一内容已在跑"},
		{"script_failed", "script_failed", "exit 1", "", false, "脚本失败：exit 1"},
		{"dispatch_failed", "dispatch_failed", "no device", "", false, "派发失败：no device"},
		{"sent online", "sent", "", "build-box", true, "已发送给 build-box"},
		{"sent offline", "sent", "", "build-box", false, "已发送给 build-box（设备离线，上线后执行）"},
		{"sent unnamed", "sent", "", "", true, "已发送给 执行设备"},
		{"unknown with reason", "whatever", "why", "", false, "whatever：why"},
		{"unknown", "whatever", "", "", false, "已提交运行"},
		{"empty", "", "", "", false, "已提交运行"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, AutomationRunResultText(c.outcome, c.reason, c.device, c.deviceOnline))
		})
	}
}

func TestAutomationDryRunResultText(t *testing.T) {
	assert.Equal(t, "已试运行（exit 0，2 条新条目）", AutomationDryRunResultText(false, 0, 2, ""))
	assert.Equal(t, "试运行失败：exit 2", AutomationDryRunResultText(true, 2, 0, "exit 2"))
	assert.Equal(t, "试运行失败", AutomationDryRunResultText(true, 2, 0, ""))
}
