package review

import (
	"fmt"
	"strconv"
	"strings"
)

// MessageComment 是投递给 agent 的消息里的一条对话记录。
type MessageComment struct {
	ActorLabel string
	ActorKind  string
	Body       string
}

// MessageThread 是投递给 agent 的消息里的一个对话串。
type MessageThread struct {
	SyncID    string
	Path      string
	Side      string // base | source
	StartLine int
	EndLine   int
	Snippet   string
	Comments  []MessageComment
}

// ChangesMessageInput 是生成「需修改」消息的输入。
type ChangesMessageInput struct {
	ReviewSyncID string
	Title        string
	Round        int
	Summary      string
	Threads      []MessageThread
}

// ReplyMessageInput 是生成「新回复」消息的输入。
type ReplyMessageInput struct {
	ReviewSyncID   string
	Title          string
	ThreadSyncID   string
	ActivitySyncID string
	Path           string
	Side           string
	StartLine      int
	EndLine        int
	ActorLabel     string
	ActorKind      string
	Body           string
}

// MergedMessageInput 是生成「已合并」消息的输入。
type MergedMessageInput struct {
	ReviewSyncID string
	Title        string
	SourceBranch string
	BaseBranch   string
	MergeMethod  string
	MergedSHA    string
}

// ReviewerPromptInput 是生成「派发审阅者 agent」首条消息的输入。
type ReviewerPromptInput struct {
	ReviewSyncID string
	Title        string
	Description  string
	SourceBranch string
	BaseBranch   string
	Round        int
	HeadSHA      string
	BaseSHA      string
}

// ChangesMessage 生成「需修改」时发给来源会话或修复 agent 的中文纯文本消息。
func ChangesMessage(in ChangesMessageInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder

	if in.Round > 0 {
		fmt.Fprintf(&b, "审阅 %s（%s，第 %d 轮）需要修改。\n", id, in.Title, in.Round)
	} else {
		fmt.Fprintf(&b, "审阅 %s（%s）需要修改。\n", id, in.Title)
	}

	if summary := strings.TrimSpace(in.Summary); summary != "" {
		b.WriteString("\n整体意见：\n")
		b.WriteString(summary)
		b.WriteString("\n")
	}

	if len(in.Threads) > 0 {
		b.WriteString("\n本轮对话串：\n")
		for i, th := range in.Threads {
			if i > 0 {
				b.WriteString("\n")
			}
			loc := formatLocation(th.Path, th.Side, th.StartLine, th.EndLine)
			if th.SyncID != "" {
				fmt.Fprintf(&b, "- [%s] %s\n", ShortID(th.SyncID), loc)
			} else {
				fmt.Fprintf(&b, "- %s\n", loc)
			}
			if th.Snippet != "" {
				b.WriteString(fencedBlock(th.Snippet))
				b.WriteString("\n")
			}
			for _, c := range th.Comments {
				fmt.Fprintf(&b, "  %s: %s\n", actorDisplay(c.ActorLabel, c.ActorKind), strings.TrimSpace(c.Body))
			}
		}
	}

	b.WriteString("\n处理方式：\n")
	fmt.Fprintf(&b, "- 查看审阅详情：agrctl get review %s\n", id)
	fmt.Fprintf(&b, "- 回复对话串：agrctl update review %s --reply <thread> --body \"…\"\n", id)
	fmt.Fprintf(&b, "- 标记已解决：agrctl update review %s --resolve <thread>\n", id)
	fmt.Fprintf(&b, "- 修改并提交后请求重审：agrctl update review %s --ready", id)

	return b.String()
}

// ReplyMessage 生成单条回复发给来源会话的中文纯文本消息。
func ReplyMessage(in ReplyMessageInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder

	fmt.Fprintf(&b, "审阅 %s（%s）有新回复：\n", id, in.Title)
	if in.ThreadSyncID != "" {
		tid := ShortID(in.ThreadSyncID)
		if in.Path != "" {
			fmt.Fprintf(&b, "对话串 [%s] %s\n", tid, formatLocation(in.Path, in.Side, in.StartLine, in.EndLine))
		} else {
			fmt.Fprintf(&b, "对话串 [%s]\n", tid)
		}
	} else if in.ActivitySyncID != "" {
		fmt.Fprintf(&b, "整体意见 [%s]\n", ShortID(in.ActivitySyncID))
	}

	fmt.Fprintf(&b, "%s: %s\n", actorDisplay(in.ActorLabel, in.ActorKind), strings.TrimSpace(in.Body))
	fmt.Fprintf(&b, "\n查看详情：agrctl get review %s", id)
	if in.ThreadSyncID != "" {
		fmt.Fprintf(&b, "\n回复对话串：agrctl update review %s --reply %s --body \"…\"", id, ShortID(in.ThreadSyncID))
	}
	return b.String()
}

// MergedMessage 生成审阅合并成功后发给来源会话的中文纯文本消息。
func MergedMessage(in MergedMessageInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder

	fmt.Fprintf(&b, "审阅 %s（%s）已合并。", id, in.Title)
	if in.SourceBranch != "" && in.BaseBranch != "" {
		fmt.Fprintf(&b, "\n分支：%s → %s", in.SourceBranch, in.BaseBranch)
	}
	if in.MergeMethod != "" || in.MergedSHA != "" {
		parts := make([]string, 0, 2)
		if in.MergeMethod != "" {
			parts = append(parts, "合并方式："+in.MergeMethod)
		}
		if in.MergedSHA != "" {
			parts = append(parts, "提交："+shortSHA(in.MergedSHA))
		}
		b.WriteString("\n")
		b.WriteString(strings.Join(parts, "，"))
	}
	return b.String()
}

// ReviewerPrompt 生成派发审阅者 agent 时的首条中文说明，包含读取 diff 范围、评论与提交结论命令。
func ReviewerPrompt(in ReviewerPromptInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder

	if in.Round > 0 {
		fmt.Fprintf(&b, "请审阅 %s（%s，第 %d 轮）。\n", id, in.Title, in.Round)
	} else {
		fmt.Fprintf(&b, "请审阅 %s（%s）。\n", id, in.Title)
	}

	if in.SourceBranch != "" && in.BaseBranch != "" {
		fmt.Fprintf(&b, "分支：%s → %s\n", in.SourceBranch, in.BaseBranch)
	}

	if desc := strings.TrimSpace(in.Description); desc != "" {
		b.WriteString("\n说明：\n")
		b.WriteString(desc)
		b.WriteString("\n")
	}

	b.WriteString("\n查看改动范围：\n")
	if in.BaseSHA != "" && in.HeadSHA != "" {
		fmt.Fprintf(&b, "- git diff %s...%s\n", in.BaseSHA, in.HeadSHA)
	} else if in.BaseBranch != "" && in.SourceBranch != "" {
		fmt.Fprintf(&b, "- git diff %s...%s\n", in.BaseBranch, in.SourceBranch)
	}
	fmt.Fprintf(&b, "- 查看审阅与已有对话串：agrctl get review %s\n", id)

	b.WriteString("\n审阅操作：\n")
	fmt.Fprintf(&b, "- 发起行评论：agrctl update review %s --comment <path>:<start>[-<end>] [--side base] --body \"…\"\n", id)
	fmt.Fprintf(&b, "- 回复对话串：agrctl update review %s --reply <thread> --body \"…\"\n", id)
	fmt.Fprintf(&b, "- 提交结论：agrctl update review %s --submit changes|approve [--body \"…\"]", id)

	return b.String()
}

func shortSHA(sha string) string {
	return sha[:min(len(sha), 8)]
}

func formatLocation(path, side string, startLine, endLine int) string {
	var b strings.Builder
	b.WriteString(path)
	if startLine > 0 {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(startLine))
		if endLine > startLine {
			b.WriteByte('-')
			b.WriteString(strconv.Itoa(endLine))
		}
	}
	if side == SideBase {
		b.WriteString("（基线侧）")
	}
	return b.String()
}

func actorDisplay(label, kind string) string {
	if s := strings.TrimSpace(label); s != "" {
		return s
	}
	if kind == ActorAgent {
		return "Agent"
	}
	return "用户"
}

// fencedBlock 用比正文中最长连续反引号多 1 个（且至少 3 个）的反引号围栏包裹代码片段，
// 防止片段本身包含 Markdown 代码块时截断外层围栏。
func fencedBlock(snippet string) string {
	maxRun := 0
	curRun := 0
	for i := 0; i < len(snippet); i++ {
		if snippet[i] == '`' {
			curRun++
			if curRun > maxRun {
				maxRun = curRun
			}
		} else {
			curRun = 0
		}
	}
	fenceLen := 3
	if maxRun >= fenceLen {
		fenceLen = maxRun + 1
	}
	fence := strings.Repeat("`", fenceLen)
	if strings.HasSuffix(snippet, "\n") {
		return fence + "\n" + snippet + fence
	}
	return fence + "\n" + snippet + "\n" + fence
}

// ThreadState 是挑选「需修改」消息内容所需的对话串状态（提交前的草稿标记）。
type ThreadState struct {
	SyncID     string
	Round      int
	Draft      bool
	Resolved   bool
	Createtime int64
}

// SelectMessageThreads 挑出这次「需修改」要发给修改者的对话串，保持传入顺序：
//   - 正随这次提交发布的草稿，不论写在哪一轮（跨轮留下的草稿也是这次才第一次发出）；
//   - 本轮在上一次发送之后出现、还没解决的已发布对话串（例如审阅 agent 写的）。
//
// lastSentAt 是本轮上一次把意见发给修改者的时间，没发过传 0。已经发过的不重复发，
// 否则修改者分不清哪些是新意见。
func SelectMessageThreads(threads []ThreadState, round int, lastSentAt int64) []string {
	var out []string
	for _, th := range threads {
		if th.Draft || (th.Round == round && !th.Resolved && th.Createtime > lastSentAt) {
			out = append(out, th.SyncID)
		}
	}
	return out
}
