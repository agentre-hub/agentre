package ctlcmd

import (
	"strings"
	"testing"
)

// Given send 的帮助 When 读出 sendUsage() Then 说明会话里一条 shell 命令只有第一个 send 出
// 子代理卡(所以一条命令只放一个 send),--session 续写没有卡;长任务改用后台 shell 的建议照旧。
func TestSendUsage_OneSendPerShellCommand(t *testing.T) {
	flat := strings.Join(strings.Fields(sendUsage()), " ")
	for _, want := range []string{
		"as a subagent card",
		"only the first send in one shell command gets a card",
		"put one send per shell command",
		"--session continuation gets no card",
		"as a background shell command",
	} {
		if !strings.Contains(flat, want) {
			t.Fatalf("sendUsage() does not contain %q:\n%s", want, sendUsage())
		}
	}
	if strings.Contains(strings.Join(strings.Fields(waitUsage), " "), "one send per shell command") {
		t.Fatalf("waitUsage must not carry the send card note:\n%s", waitUsage)
	}
}
