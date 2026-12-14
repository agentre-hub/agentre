package blocks

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// 自动化运行卡与它的结果行：`agrctl run automation` 有两种动作——立即运行一次、试运行。
// 运行不改任何定义，但会跑用户的脚本、花掉一次 Agent 调用；卡上要写「这次要跑什么」，
// 而且这些事实只能由执行者从自己手里的定义算出。调用方交来的正文（含命令行）可以被随便
// 写，拿它当卡的内容就是让人批准一件他没读到的事。

const (
	// CtlOpRun 是「立即运行一次」。
	CtlOpRun = "run"
	// CtlOpDryRun 是「试运行」：原样跑一遍数据源脚本，不写运行记录、不调用 Agent。
	CtlOpDryRun = "dry_run"
)

// AutomationRunFacts 是运行卡上由执行者解析出来的事实：谁的 Agent、哪台设备、哪个引擎
// 配置。名字解析不出来时调用方退回 #id（与写入卡的引用写法一致）。
type AutomationRunFacts struct {
	// AgentName 是自动化绑定的 Agent 的名字。
	AgentName string
	// EngineName 是会话显式指定的引擎配置的名字；定义里 engine_id 为 0 时不看。
	EngineName string
	// SessionDevice 是会话设备的显示名；定义里 device 为空（按派发规则自动）时不看。
	SessionDevice string
	// ExecutionDevice 是执行设备的显示名；空 = 执行端自己就是那台机器（未登录的桌面端）
	// 或者它只知道「不是本机」。
	ExecutionDevice string
	// ExecutionDeviceIsCurrent 报告执行设备就是这台机器；false 时卡上写明这次运行要发到
	// 别的设备上去，批准的人得知道自己放行的是另一台机器上的脚本。
	ExecutionDeviceIsCurrent bool
}

// AutomationRunCard 把一条自动化写成审批卡上的一条变更：run 只写这次要跑什么，dry_run
// 另外带上将要原样执行的脚本（截断与脱敏沿用更新卡的那两个写法）。
func AutomationRunCard(a *agentrewire.CtlAutomation, dryRun bool, facts AutomationRunFacts) CtlApprovalChange {
	ch := CtlApprovalChange{
		Op:   CtlOpRun,
		Kind: CtlKindNames[agentrewire.CtlKind_CTL_KIND_AUTOMATION],
	}
	if dryRun {
		ch.Op = CtlOpDryRun
	}
	if a == nil {
		return ch
	}
	ch.ID, ch.Name = a.GetId(), a.GetName()
	add := func(field, value string) {
		if value = strings.TrimSpace(value); value != "" {
			ch.Fields = append(ch.Fields, CtlApprovalField{Field: field, After: &value})
		}
	}
	add("agentId", facts.AgentName)
	add("executionDevice", executionDeviceCardLabel(a, facts))
	// 会话设备与引擎配置只在定义里显式指定时写：空 = 按派发规则自动 / 跟随 Agent。
	if a.GetDevice() != "" || a.GetDeviceName() != "" {
		add("device", cmp.Or(facts.SessionDevice, a.GetDeviceName(), a.GetDevice(), "automatic"))
	}
	if a.GetEngineId() != 0 {
		add("engineId", facts.EngineName)
	}
	if dryRun {
		add("script", ctldoc.AutomationScriptText(ctldoc.RedactAutomationSecrets(a.GetScript(), a)))
	}
	return ch
}

// executionDeviceCardLabel 把执行设备写成一句人话：名字 + 是不是这台机器。
func executionDeviceCardLabel(a *agentrewire.CtlAutomation, facts AutomationRunFacts) string {
	name := cmp.Or(strings.TrimSpace(facts.ExecutionDevice),
		strings.TrimSpace(a.GetExecutionDeviceName()), a.GetExecutionDevice())
	if facts.ExecutionDeviceIsCurrent {
		if name == "" {
			return "this device"
		}
		return name + " (this device)"
	}
	if name == "" {
		return "another device: the run is sent to it"
	}
	return name + " (another device: the run is sent to it)"
}

// AutomationRunResultText 是批准并触发之后卡上的结果行：outcome 写成词，不把枚举值端给
// 人看。桌面端执行者与 agentred 的 ctl 代理共用这一份——措辞各写一份就会漂移。
func AutomationRunResultText(outcome, reason, deviceName string, deviceOnline bool) string {
	switch outcome {
	case "started":
		return "已开始运行"
	case "queued":
		return "已排队"
	case "merged":
		return "已并入排队中的运行"
	case "no_items":
		return "没有新条目"
	case "skipped":
		return automationRunSentence("已跳过", reason)
	case "script_failed":
		return automationRunSentence("脚本失败", reason)
	case "dispatch_failed":
		return automationRunSentence("派发失败", reason)
	case "sent":
		device := cmp.Or(strings.TrimSpace(deviceName), "执行设备")
		if deviceOnline {
			return "已发送给 " + device
		}
		return "已发送给 " + device + "（设备离线，上线后执行）"
	}
	if strings.TrimSpace(reason) != "" {
		return outcome + "：" + reason
	}
	return "已提交运行"
}

// automationRunSentence 把结论词与原因连成一行；没给原因就只写结论。
func automationRunSentence(prefix, reason string) string {
	if strings.TrimSpace(reason) == "" {
		return prefix
	}
	return prefix + "：" + reason
}

// AutomationDryRunResultText 是试运行之后卡上的结果行：退出码与新条目数就是这次试运行
// 的全部结果（它不产生运行记录）。
func AutomationDryRunResultText(failed bool, exitCode, newCount int, reason string) string {
	if failed {
		return automationRunSentence("试运行失败", reason)
	}
	return fmt.Sprintf("已试运行（exit %d，%d 条新条目）", exitCode, newCount)
}
