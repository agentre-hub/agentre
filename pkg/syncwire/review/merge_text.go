package review

import "strings"

// MergeMessage 生成合并提交的标题与正文：squash 用审阅标题，merge commit 的标题是
// 「合并审阅：标题」；正文是要合入的提交标题，每行一条。
func MergeMessage(reviewTitle, method string, commits []CommitInfo) (title, body string) {
	subjects := make([]string, 0, len(commits))
	for _, c := range commits {
		if s := strings.TrimSpace(c.Subject); s != "" {
			subjects = append(subjects, s)
		}
	}
	title = reviewTitle
	if method == MergeCommit {
		title = "合并审阅：" + reviewTitle
	}
	return title, strings.Join(subjects, "\n")
}

// UpstreamReason 把上游推送失败的错误码与详情拼成审阅里保存的一条原因（`code: detail`）。
// 审阅只有一个原因字段，错误码放在最前面，界面据此显示对应的说明。
func UpstreamReason(code, detail string) string {
	code, detail = strings.TrimSpace(code), strings.TrimSpace(detail)
	switch {
	case code == "":
		return detail
	case detail == "":
		return code
	default:
		return code + ": " + detail
	}
}
