package ctlcmd

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// automation 资源的命令行部分：create 的默认值与必填、环境变量的三种写法（明文 / 密钥 /
// 删除）、从文件读脚本与提示词。设备与时钟的解析分工：设备名交给执行者（它手里有清单），
// 时区默认取这台电脑的。名字 / id 解析、审批与输出格式沿用其它资源那一套。

// interpreterKeys 是数据源解释器的全部取值（与 internal/pkg/scriptexec 的注册表、服务层的校验
// 是同一份）：这里只是帮人少查一次文档，值本身由服务层校验。
const interpreterKeys = "bash | sh | node | python | pwsh | powershell | cmd"

// defaultInterpreter 是打开数据源却没给解释器时的默认值（与界面新建时一致）。
const defaultInterpreter = "bash"

// localTimeZone 是这台电脑的 IANA 时区名（定时按它解释），与界面新建自动化时的默认一致；读不
// 出来交回空串，由服务层退回 Asia/Shanghai。测试里替换它。
var localTimeZone = func() string { return detectTimeZone(time.Now().Location()) }

// detectTimeZone 把一个位置写成能存下来的 IANA 名字：Go 读不到本机时区时把它叫 Local，那不是
// 一个能存的名字；名字不是 IANA 也不存（服务层会用 LoadLocation 校验）。
func detectTimeZone(loc *time.Location) string {
	name := loc.String()
	if name == "" || name == "Local" {
		return ""
	}
	if _, err := time.LoadLocation(name); err != nil {
		return ""
	}
	return name
}

// automationCreateDefaults 是 create 的默认值，与界面新建一条自动化时的初值一致：默认启用
// （没给 --enable / --disable 时照这个来），定时按这台电脑的时区解释。
func automationCreateDefaults(w *writeCtx) error {
	if !w.fieldSet("enabled") {
		w.doc.GetAutomation().Enabled = true
		if err := w.claim("enabled", "enable"); err != nil {
			return err
		}
	}
	if w.fieldSet("timezone") {
		return nil
	}
	// 读不出本机时区就不写这个字段，由服务层退回 Asia/Shanghai——不猜一个可能错的名字。
	zone := localTimeZone()
	if zone == "" {
		return nil
	}
	w.doc.GetAutomation().Timezone = zone
	return w.claim("timezone", "timezone")
}

// automationCreateCheck 在连执行者之前挡住缺提示词的 create：服务层也会拒绝，但命令行的
// 说法更直接（提示词可以来自 --prompt 或 --prompt-file）。
func automationCreateCheck(w *writeCtx) error {
	if !w.fieldSet("prompt") {
		return usageErrorf("create automation: --prompt or --prompt-file is required")
	}
	return nil
}

// initAutomationEnv 准备本次写入的环境变量列表：update 从目标的那份开始（密钥的值是占位，
// 交回去表示保留），然后三个 env flag 各自在它上面增删。
func (w *writeCtx) initAutomationEnv() *agentrewire.CtlAutomation {
	a := w.doc.GetAutomation()
	if !w.envInit {
		w.envInit = true
		for _, e := range w.target.GetAutomation().GetEnv() {
			a.Env = append(a.Env, &agentrewire.CtlAutomationEnv{Key: e.GetKey(), Value: e.GetValue(), Secret: e.GetSecret()})
		}
	}
	return a
}

// setAutomationEnv 写一个环境变量（同名的就地替换，其余键不动）。
func (w *writeCtx) setAutomationEnv(key, value string, secret bool) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return usageErrorf("--env wants KEY=VALUE")
	}
	if err := w.claim("env", "env"); err != nil {
		return err
	}
	a := w.initAutomationEnv()
	for _, e := range a.Env {
		if e.GetKey() == key {
			e.Value, e.Secret = value, secret
			return nil
		}
	}
	a.Env = append(a.Env, &agentrewire.CtlAutomationEnv{Key: key, Value: value, Secret: secret})
	return nil
}

// unsetAutomationEnv 删一个环境变量；目标里没有它时什么也不做（不是用法错误）。
func (w *writeCtx) unsetAutomationEnv(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return usageErrorf("--unset-env wants a variable name")
	}
	if err := w.claim("env", "env"); err != nil {
		return err
	}
	a := w.initAutomationEnv()
	kept := make([]*agentrewire.CtlAutomationEnv, 0, len(a.Env))
	for _, e := range a.Env {
		if e.GetKey() != key {
			kept = append(kept, e)
		}
	}
	a.Env = kept
	return nil
}

// readInput 读 --script-file / --prompt-file 的值；"-" 读 stdin。
func (w *writeCtx) readInput(flagName, path string) ([]byte, error) {
	if path == "-" {
		raw, err := io.ReadAll(w.s.stdin)
		if err != nil {
			return nil, usageErrorf("--%s: read stdin: %v", flagName, err)
		}
		return raw, nil
	}
	raw, err := os.ReadFile(path) //nolint:gosec // 用户显式指定要读的文件。
	if err != nil {
		return nil, usageErrorf("--%s: %v", flagName, err)
	}
	return raw, nil
}

// automationTrigger 是列表 TRIGGER 列的触发摘要：定时（写 cron）、Webhook，都没有就是 manual。
func automationTrigger(a *agentrewire.CtlAutomation) string {
	var parts []string
	if a.GetScheduleEnabled() {
		parts = append(parts, a.GetCron())
	}
	if a.GetWebhookEnabled() {
		parts = append(parts, "webhook")
	}
	if len(parts) == 0 {
		return "manual"
	}
	return strings.Join(parts, " + ")
}

// automationDeviceName 是列表 DEVICE 列：执行设备名；空指纹（未登录时的执行设备就是本机）
// 写 this device，名字取不到时退回指纹。
func automationDeviceName(a *agentrewire.CtlAutomation) string {
	switch {
	case a.GetExecutionDeviceName() != "":
		return a.GetExecutionDeviceName()
	case a.GetExecutionDevice() == "":
		return "this device"
	default:
		return a.GetExecutionDevice()
	}
}

// automationLastRun 是列表 LAST RUN 列：最近一次运行的状态，没跑过是空（表格写成 -）。
func automationLastRun(a *agentrewire.CtlAutomation) string { return a.GetLastRunStatus() }
