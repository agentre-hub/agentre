package ctldoc

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 自动化（automation）资源在两个 ctl 执行端（桌面端 / server）共用的那几处写法：变更清单里
// 脚本、环境变量与设备字段的展示值，以及「Webhook 不在 ctl 里管」这条只读规则。桌面端的
// 可写字段表、字段合并与写网关仍是两边各一份，这里只收会漂移的那部分文案。

// FieldWebhookEnabled 是自动化文档里只读的 Webhook 开关：它在界面（桌面端 / 网页控制台）
// 管理，两个执行端对写它的请求必须同一句话拒绝。
const FieldWebhookEnabled = "webhookEnabled"

// WebhookManagedNote 是写入 webhookEnabled 时的拒绝理由：说清它在哪里管理，而不是只说
// 「这个字段不能写」。
const WebhookManagedNote = "webhookEnabled is managed in the automation editor (Agentre desktop or the web console), not by agrctl"

// AutomationScriptLimit 是变更清单上脚本正文的上限（字节）：批准的人要能读到将要在他机器上
// 跑的那段代码，但一张卡不能把几万字的脚本整段铺出来。
const AutomationScriptLimit = 4 << 10

// DeviceLabel 把设备引用（名字、完整指纹、local）写成展示名。宿主不认识时原样交回——调用方
// 随后会用同一条规则拒绝它，卡片上写什么不影响写入。
type DeviceLabel func(ref string) string

// AutomationFieldLabels 把自动化里需要专门写法的字段写成变更清单的前后值：脚本的正文、环境变量
// 里的密钥标记、两个设备字段的设备名。handled 为 false 时该字段交回执行端的通用格式。
//
// 它同时给出 before 与 after，因为「变了没有」必须由调用方按原始值判断（见执行端的 fieldChanges）：
// 展示值会丢信息——脚本只剩行数、密钥只剩 ***——拿展示值比会把真正的改动藏起来。cur 为 nil
// 表示 create，没有前值。
func AutomationFieldLabels(field string, cur, next *agentrewire.CtlAutomation, device DeviceLabel) (before, after *string, handled bool) {
	switch field {
	case "script":
		return scriptLineLabel(cur), nonEmpty(AutomationScriptText(next.GetScript())), true
	case "env":
		return nonEmpty(AutomationEnvLabel(cur.GetEnv())),
			nonEmpty(AutomationEnvChangedLabel(cur.GetEnv(), next.GetEnv())), true
	case "executionDevice":
		return deviceLabelOf(cur, "executionDevice", device), deviceLabelOf(next, "executionDevice", device), true
	case "device":
		return deviceLabelOf(cur, "device", device), deviceLabelOf(next, "device", device), true
	}
	return nil, nil, false
}

// scriptLineLabel 是脚本的前值：行数。
func scriptLineLabel(a *agentrewire.CtlAutomation) *string {
	if a == nil {
		return nil
	}
	return nonEmpty(AutomationScriptLabel(a.GetScript()))
}

// deviceLabelOf 是一个设备字段的展示值：空引用分别是「本机」与「按派发规则自动」，否则交给宿主的
// 设备名解析（它认得名字也认得指纹）。
func deviceLabelOf(a *agentrewire.CtlAutomation, field string, device DeviceLabel) *string {
	if a == nil {
		return nil
	}
	ref, unset := a.GetExecutionDevice(), "this device"
	if field == "device" {
		ref, unset = a.GetDevice(), "automatic"
	}
	if ref == "" {
		return nonEmpty(unset)
	}
	if device != nil {
		if name := strings.TrimSpace(device(ref)); name != "" {
			return &name
		}
	}
	return nonEmpty(ref)
}

// AutomationScriptText 是卡片上给人读的脚本：完整正文；超过 AutomationScriptLimit 时在 rune
// 边界截断，并在末尾写一行总行数——截断不能切坏一个汉字。
func AutomationScriptText(script string) string {
	if len(script) <= AutomationScriptLimit {
		return script
	}
	cut := AutomationScriptLimit
	for cut > 0 && !utf8.RuneStart(script[cut]) {
		cut--
	}
	return script[:cut] + fmt.Sprintf("\n… (%s in total)", AutomationScriptLabel(script))
}

// AutomationScriptLabel 是脚本的行数：空脚本为「没有」。
func AutomationScriptLabel(script string) string {
	trimmed := strings.TrimRight(script, "\n")
	if strings.TrimSpace(trimmed) == "" {
		return ""
	}
	lines := strings.Count(trimmed, "\n") + 1
	if lines == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", lines)
}

// AutomationEnvLabel 是当前那份环境变量的写法：键按字典序，非密钥照写值，密钥一律写 ***。
func AutomationEnvLabel(env []*agentrewire.CtlAutomationEnv) string {
	parts := make([]string, 0, len(env))
	for _, e := range env {
		value := e.GetValue()
		if e.GetSecret() {
			value = "***"
		}
		parts = append(parts, e.GetKey()+"="+value)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// AutomationEnvChangedLabel 是写之后的环境变量：非密钥照写值，密钥写 ***（没有值就写空），值真的
// 换了的密钥再标 (changed)——不然「只换了一个密钥」在卡上完全看不出来。
func AutomationEnvChangedLabel(cur, next []*agentrewire.CtlAutomationEnv) string {
	previous := make(map[string]*agentrewire.CtlAutomationEnv, len(cur))
	for _, e := range cur {
		previous[e.GetKey()] = e
	}
	parts := make([]string, 0, len(next))
	for _, e := range next {
		value := e.GetValue()
		if e.GetSecret() {
			value = "***"
			if e.GetValue() == "" {
				value = ""
			}
			old, ok := previous[e.GetKey()]
			if !ok || !old.GetSecret() || old.GetValue() != e.GetValue() {
				value += " (changed)"
			}
		}
		parts = append(parts, e.GetKey()+"="+value)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// AutomationEnvChanged 报告这次交来的 env 会不会真的改动存着的那份：顺序不同不算，密钥交回
// 占位（与 cur 里读到的一样）算保留，换值、清空、改密钥标记、增删键都算。密钥的值读不出来，
// 所以变化只能按交来的值判断——这也是服务层 mergeEnv 的规则，两处要一致。
func AutomationEnvChanged(cur, next []*agentrewire.CtlAutomationEnv) bool {
	if len(cur) != len(next) {
		return true
	}
	previous := make(map[string]*agentrewire.CtlAutomationEnv, len(cur))
	for _, e := range cur {
		previous[e.GetKey()] = e
	}
	for _, e := range next {
		old, ok := previous[e.GetKey()]
		if !ok {
			return true
		}
		delete(previous, e.GetKey())
		if old.GetSecret() != e.GetSecret() || old.GetValue() != e.GetValue() {
			return true
		}
	}
	return len(previous) > 0
}

// RedactAutomationChange 抹掉一条变更的展示值里出现的密钥环境变量值：脚本正文与提示词可能
// 内嵌同一个 token，卡与日志里都不留。两个执行端共用。
func RedactAutomationChange(c *agentrewire.CtlChange, a *agentrewire.CtlAutomation) {
	if c == nil {
		return
	}
	for _, f := range c.GetFields() {
		if f.Before != nil {
			before := RedactAutomationSecrets(f.GetBefore(), a)
			f.Before = &before
		}
		if f.After != nil {
			after := RedactAutomationSecrets(f.GetAfter(), a)
			f.After = &after
		}
	}
}

// RedactAutomationSecrets 把文本里出现的密钥环境变量值换成 …：命令行来自调用方，脚本与提示词
// 里也可能内嵌同一个值，三者都不能把密钥带出去。
func RedactAutomationSecrets(text string, a *agentrewire.CtlAutomation) string {
	for _, e := range a.GetEnv() {
		value := e.GetValue()
		if !e.GetSecret() || value == "" {
			continue
		}
		text = strings.ReplaceAll(text, value, "…")
	}
	return text
}

// nonEmpty 把空串写成「没有」（nil）。
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
