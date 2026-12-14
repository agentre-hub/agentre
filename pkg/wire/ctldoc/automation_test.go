package ctldoc_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// fakeDeviceLabel 是宿主的设备名替身：它收到的可能是名字也可能是指纹，认得的写法写成设备名，
// 其余原样交回。
func fakeDeviceLabel(ref string) string {
	switch ref {
	case "sha256:box", "build-box":
		return "build-box"
	}
	return ref
}

func ptr(s string) *string { return &s }

// 脚本：批准的人要能看到将要在他机器上跑的那段代码，所以 after 是正文（较长时截断），before 是
// 行数——「改了脚本」不能只剩一个行数。
func TestAutomationFieldLabels_GivenScriptThenTheApproverSeesTheCode(t *testing.T) {
	t.Parallel()
	cur := &agentrewire.CtlAutomation{Script: "echo a\necho b"}
	next := &agentrewire.CtlAutomation{Script: "echo a\necho b\necho c"}

	before, after, handled := ctldoc.AutomationFieldLabels("script", cur, next, fakeDeviceLabel)
	assert.True(t, handled)
	assert.Equal(t, ptr("2 lines"), before)
	assert.Equal(t, ptr("echo a\necho b\necho c"), after)

	// create 没有前值；清空脚本是「没有」。
	before, after, handled = ctldoc.AutomationFieldLabels("script", nil, next, fakeDeviceLabel)
	assert.True(t, handled)
	assert.Nil(t, before)
	assert.Equal(t, ptr("echo a\necho b\necho c"), after)
	_, after, _ = ctldoc.AutomationFieldLabels("script", cur, &agentrewire.CtlAutomation{}, fakeDeviceLabel)
	assert.Nil(t, after)
}

// 超过 4 KiB 的脚本：在 rune 边界截断，末尾一行说清总共多少行——截断不能切坏汉字。
func TestAutomationFieldLabels_GivenAHugeScriptThenCappedOnARuneBoundary(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("日", 2000) // 6000 字节，单行
	_, after, handled := ctldoc.AutomationFieldLabels("script", nil, &agentrewire.CtlAutomation{Script: big}, fakeDeviceLabel)
	assert.True(t, handled)
	if after == nil {
		t.Fatal("a huge script must still be shown")
	}
	body, note, ok := strings.Cut(*after, "\n… ")
	if !ok {
		t.Fatalf("no truncation note in the label: %q", *after)
	}
	assert.True(t, utf8.ValidString(*after), "截断要落在 rune 边界上")
	assert.LessOrEqual(t, len(body), 4096)
	assert.Equal(t, 4095, len(body), "3 字节一个字符，4096 不是边界，退到 4095")
	assert.Equal(t, "(1 line in total)", note)
	assert.True(t, strings.HasPrefix(big, body))

	// 多行时那句话说的是总行数，不是截断处的行数。
	lines := strings.Repeat("echo 0123456789\n", 400) // 6400 字节、400 行
	_, after, _ = ctldoc.AutomationFieldLabels("script", nil, &agentrewire.CtlAutomation{Script: lines}, fakeDeviceLabel)
	assert.True(t, strings.HasSuffix(*after, "\n… (400 lines in total)"), "suffix = %q", (*after)[max(0, len(*after)-40):])
}

// 环境变量：before 是当前那份（密钥只有 ***），after 里值真的换了的密钥标 (changed)——否则换了个
// 密钥值在卡上完全看不见；新增的键照写，删掉的只在 before 里。
func TestAutomationFieldLabels_GivenEnvThenAChangedSecretIsVisible(t *testing.T) {
	t.Parallel()
	cur := &agentrewire.CtlAutomation{Env: []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "********", Secret: true},
		{Key: "BRANCH", Value: "main"},
		{Key: "OLD", Value: "x"},
	}}
	next := &agentrewire.CtlAutomation{Env: []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "new-secret-value", Secret: true},
		{Key: "BRANCH", Value: "main"},
		{Key: "EXTRA", Value: "1"},
	}}

	before, after, handled := ctldoc.AutomationFieldLabels("env", cur, next, fakeDeviceLabel)
	assert.True(t, handled)
	assert.Equal(t, ptr("BRANCH=main, OLD=x, TOKEN=***"), before)
	assert.Equal(t, ptr("BRANCH=main, EXTRA=1, TOKEN=*** (changed)"), after)

	// 交回读到的那份（占位）表示保留，不标；换一个真实的值才标。密钥的值读不出来，所以变化按
	// 请求里交来的值判断——这也是服务层 mergeEnv 的规则。
	curSame := &agentrewire.CtlAutomation{Env: []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "********", Secret: true},
	}}
	same := &agentrewire.CtlAutomation{Env: []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "********", Secret: true},
	}}
	_, after, _ = ctldoc.AutomationFieldLabels("env", curSame, same, fakeDeviceLabel)
	assert.Equal(t, ptr("TOKEN=***"), after, "交回占位表示保留，不标 (changed)")

	cleared := &agentrewire.CtlAutomation{Env: []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "", Secret: true},
	}}
	_, after, _ = ctldoc.AutomationFieldLabels("env", curSame, cleared, fakeDeviceLabel)
	assert.Equal(t, ptr("TOKEN= (changed)"), after)

	// 全部删掉 = 没有。
	_, after, _ = ctldoc.AutomationFieldLabels("env", cur, &agentrewire.CtlAutomation{}, fakeDeviceLabel)
	assert.Nil(t, after)
}

// 「这次 env 写入到底改没改东西」也要能在不看展示值的情况下回答（执行端据此决定这个字段要不
// 要出现在卡上）：顺序不算变化，密钥交回占位算保留。
func TestAutomationEnvChanged_GivenTheSameKeysThenOnlyRealWritesCount(t *testing.T) {
	t.Parallel()
	cur := []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "********", Secret: true},
		{Key: "BRANCH", Value: "main"},
	}
	sameReordered := []*agentrewire.CtlAutomationEnv{
		{Key: "BRANCH", Value: "main"},
		{Key: "TOKEN", Value: "********", Secret: true},
	}
	assert.False(t, ctldoc.AutomationEnvChanged(cur, sameReordered), "顺序不同不是变化")

	assert.True(t, ctldoc.AutomationEnvChanged(cur, []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "a-new-secret", Secret: true},
		{Key: "BRANCH", Value: "main"},
	}), "换了一个密钥的值")
	assert.True(t, ctldoc.AutomationEnvChanged(cur, []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "********", Secret: false},
		{Key: "BRANCH", Value: "main"},
	}), "同一个键从密钥改成明文")
	assert.True(t, ctldoc.AutomationEnvChanged(cur, []*agentrewire.CtlAutomationEnv{
		{Key: "BRANCH", Value: "main"},
	}), "删掉一个键")
	assert.True(t, ctldoc.AutomationEnvChanged(cur, nil), "全部删掉")
	assert.False(t, ctldoc.AutomationEnvChanged(nil, nil))
}

// 两个设备字段：交给宿主的 label 解析（它认得名字也认得指纹），空引用分别是「本机」与「自动」。
func TestAutomationFieldLabels_GivenDeviceFieldsThenTheHostNamesTheRef(t *testing.T) {
	t.Parallel()
	cur := &agentrewire.CtlAutomation{ExecutionDevice: "sha256:box", Device: "sha256:box"}
	next := &agentrewire.CtlAutomation{ExecutionDevice: "build-box", Device: ""}

	before, after, handled := ctldoc.AutomationFieldLabels("executionDevice", cur, next, fakeDeviceLabel)
	assert.True(t, handled)
	assert.Equal(t, ptr("build-box"), before)
	assert.Equal(t, ptr("build-box"), after, "名字与指纹指同一台就写同一个名字")

	before, after, handled = ctldoc.AutomationFieldLabels("device", cur, next, fakeDeviceLabel)
	assert.True(t, handled)
	assert.Equal(t, ptr("build-box"), before)
	assert.Equal(t, ptr("automatic"), after)

	// create 没有前值；空的执行设备写「本机」。
	before, after, handled = ctldoc.AutomationFieldLabels("executionDevice", nil, &agentrewire.CtlAutomation{}, fakeDeviceLabel)
	assert.True(t, handled)
	assert.Nil(t, before)
	assert.Equal(t, ptr("this device"), after)
}

// 别的字段（名字、开关、引用）不是这个函数的事：交回 handled=false，由执行端的通用格式写。
func TestAutomationFieldLabels_GivenAGenericFieldThenNotHandled(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"name", "enabled", "cron", "timezone", "agentId", "projectId", "prompt"} {
		before, after, handled := ctldoc.AutomationFieldLabels(field, nil, &agentrewire.CtlAutomation{Name: "每早审查"}, fakeDeviceLabel)
		assert.False(t, handled, field)
		assert.Nil(t, before, field)
		assert.Nil(t, after, field)
	}
}

// 命令行脱敏：请求里带的密钥环境变量值若出现在命令行里，一律换成 …；非密钥的值与键原样。
func TestRedactAutomationSecrets_GivenSecretEnvValuesThenTheyNeverSurviveInTheCommand(t *testing.T) {
	t.Parallel()
	a := &agentrewire.CtlAutomation{Env: []*agentrewire.CtlAutomationEnv{
		{Key: "TOKEN", Value: "s3cr3t-value", Secret: true},
		{Key: "BRANCH", Value: "main"},
	}}
	got := ctldoc.RedactAutomationSecrets("agrctl update automation daily --env BRANCH=main --secret-env TOKEN", a)
	assert.NotContains(t, got, "s3cr3t-value")
	assert.Contains(t, got, "BRANCH=main")

	cmd := "agrctl update automation daily --secret-env TOKEN=s3cr3t-value"
	assert.Equal(t, "agrctl update automation daily --secret-env TOKEN=…", ctldoc.RedactAutomationSecrets(cmd, a))
	assert.Equal(t, "agrctl list automations", ctldoc.RedactAutomationSecrets("agrctl list automations", nil))
}
