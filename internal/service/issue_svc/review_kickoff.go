package issue_svc

import (
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
)

// ReviewKickoffInstruction 返回从看板任务发起会话时附带的开工说明，要求 agent
// 完成工作后通过 agrctl create review 提交一份带完成清单的审阅（关联任务会自动带上；
// 有代码改动并已提交时带上对应分支）。任务为空时返回空串。
func ReviewKickoffInstruction(issue *issue_entity.Issue) string {
	if issue == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## 看板任务交付要求（任务 #%d", issue.ID)
	if title := strings.TrimSpace(issue.Title); title != "" {
		fmt.Fprintf(&b, "：%s", title)
	}
	b.WriteString("）\n")
	b.WriteString("完成本任务后，请运行 `agrctl create review` 提交一份审阅，并用 `--checklist` 附上逐条完成清单（未完成或部分完成的条目需写明原因）；本会话已关联该任务，发起审阅时会自动带上关联任务。\n")
	b.WriteString("如果本次工作包含代码改动，请先将改动提交到当前分支，再发起带代码分支的审阅；若不含代码改动，使用 `--no-code` 并附上交付说明、完成清单或附件。")
	return b.String()
}
