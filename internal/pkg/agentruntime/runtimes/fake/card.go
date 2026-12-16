package fake

import (
	"fmt"
	"strings"
)

// CardDirectivePrefix 触发「流式输出可交互对话卡片」接缝:e2e-card:<title>。
// 按生产约定的原始 <card> 语法输出含算式、滑块与提交按钮的卡片(不包代码围栏),
// 让端到端测试验证渲染、实时重算、提交发消息以及刷新后定格。
const CardDirectivePrefix = "e2e-card:"

var cardAttrEscaper = strings.NewReplacer(
	"&", "&amp;",
	`"`, "&quot;",
	"<", "&lt;",
	">", "&gt;",
)

func buildCardReply(title string) string {
	safeTitle := cardAttrEscaper.Replace(title)
	return fmt.Sprintf(
		"%s%s\n\n<card title=\"%s\">\n"+
			"<calc name=\"total\" value=\"{qty * 25}\" />\n"+
			"<slider name=\"qty\" label=\"Units\" min=\"1\" max=\"10\" step=\"1\" default=\"2\" unit=\"units\" />\n"+
			"<stat label=\"Total Cost\" value=\"{total}\" unit=\"credits\" />\n"+
			"<button primary submit action=\"confirm_plan\">Confirm Plan</button>\n"+
			"</card>",
		ReplyPrefix,
		title,
		safeTitle,
	)
}
