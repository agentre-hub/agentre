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

// Given 整份文件的 --comment 只可能落到同名附件、代码文件必须带行号 When 读 `help review`
// Then 说明里按实际行为分开写两件事：PATH:START[-END] 先找代码文件、该文件不在时回退同名附件，
// attachment: 前缀强制附件；不带行号的位置是整份评论，落在本轮的同名附件上，代码文件只能按行评论。
func TestReviewHelpText_CommentLocationPrecedence(t *testing.T) {
	flat := strings.Join(strings.Fields(reviewHelpText), " ")
	for _, want := range []string{
		"A line comment PATH:START[-END] targets the code file",
		"falls back to an attachment of the same name",
		"attachment:NAME[:START[-END]] always targets the attachment",
		"A whole-file comment (a location without a line) targets the attachment of that name in the current round",
		"code files only take PATH:START[-END]",
	} {
		if !strings.Contains(flat, want) {
			t.Fatalf("reviewHelpText does not contain %q:\n%s", want, reviewHelpText)
		}
	}
	// 旧说法与现在的行为相反（无行号时同名附件优先），不能再留着。
	if strings.Contains(flat, "A code path wins over an attachment") {
		t.Fatalf("reviewHelpText still claims a code path wins over a same-named attachment:\n%s", reviewHelpText)
	}
}
