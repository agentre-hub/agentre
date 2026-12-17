package review

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// MessageComment 是投递给 agent 的消息里的一条对话记录。
type MessageComment struct {
	ActorLabel  string
	ActorKind   string
	Body        string
	Attachments []Attachment
}

// MessageThread 是投递给 agent 的消息里的一个对话串（支持全部 6 种锚点）。
type MessageThread struct {
	SyncID    string
	Anchor    string // code | note_line | file_line | image | file | checklist
	Path      string
	Side      string // base | source
	StartLine int
	EndLine   int
	X         float64
	Y         float64
	ItemID    string
	ItemTitle string
	Snippet   string
	Comments  []MessageComment
}

// MessageChecklistItem 是「需修改」消息里展示的单条完成清单结论。
type MessageChecklistItem struct {
	ID    string
	Title string
	Mark  string // approved | changes
}

// ChangesMessageInput 是生成「需修改」消息的输入。
type ChangesMessageInput struct {
	ReviewSyncID string
	Title        string
	Round        int
	HasCode      bool
	Summary      string
	Attachments  []Attachment
	Checklist    []MessageChecklistItem
	Threads      []MessageThread
}

// CommentMessageInput 是生成对话串回复或概览普通评论消息的输入。
type CommentMessageInput struct {
	ReviewSyncID string
	Title        string
	ThreadSyncID string // 空表示概览普通评论
	Anchor       string
	Path         string
	Side         string
	StartLine    int
	EndLine      int
	X            float64
	Y            float64
	ItemID       string
	ItemTitle    string
	ActorLabel   string
	ActorKind    string
	Body         string
	Attachments  []Attachment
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

// ApprovedMessageInput 是生成无代码审阅「已通过」消息的输入。
type ApprovedMessageInput struct {
	ReviewSyncID string
	Title        string
	Round        int
	Summary      string
}

// ReviewerPromptInput 是生成「派发审阅者 agent」首条消息的输入。
type ReviewerPromptInput struct {
	ReviewSyncID string
	Title        string
	Round        int
	SourceBranch string
	BaseBranch   string
	HeadSHA      string
	BaseSHA      string
	Note         string
	Attachments  []Attachment
	Checklist    []ChecklistItem
}

// NextRoundPromptInput 是生成「新一轮已交付」续审消息的输入（发给同一审阅者会话）。
type NextRoundPromptInput struct {
	ReviewSyncID string
	Title        string
	Round        int
	Note         string
	Attachments  []Attachment
}

// MentionPromptInput 是生成「在评论中 @ 邀请审阅者」消息的输入。
type MentionPromptInput struct {
	ReviewSyncID string
	Title        string
	Round        int
	ThreadSyncID string
	Anchor       string
	Path         string
	Side         string
	StartLine    int
	EndLine      int
	X            float64
	Y            float64
	ItemID       string
	ItemTitle    string
	ActorLabel   string
	ActorKind    string
	Body         string
	Attachments  []Attachment
}

// ArrangePromptInput 是生成「整理成审阅」提示词的输入。
type ArrangePromptInput struct {
	HasCode bool
}

// ResumePromptInput 是生成「让它继续」提示词的输入。
type ResumePromptInput struct {
	ReviewSyncID string
	Title        string
	Round        int
	Role         string // fix | review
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
		b.WriteString(fencedBlock(summary))
		b.WriteString("\n")
	}
	writeAttachments(&b, "整体意见附件：", in.Attachments)

	if len(in.Checklist) > 0 {
		b.WriteString("\n完成清单结论：\n")
		for _, item := range in.Checklist {
			label := markLabel(item.Mark)
			if item.ID != "" {
				fmt.Fprintf(&b, "- [%s] %s：%s\n", item.ID, item.Title, label)
			} else {
				fmt.Fprintf(&b, "- %s：%s\n", item.Title, label)
			}
		}
	}

	if len(in.Threads) > 0 {
		b.WriteString("\n本轮对话串：\n")
		for i, th := range in.Threads {
			if i > 0 {
				b.WriteString("\n")
			}
			loc := formatAnchorLocation(th.Anchor, th.Path, th.Side, th.StartLine, th.EndLine, th.X, th.Y, th.ItemID, th.ItemTitle)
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
				writeComment(&b, c)
			}
		}
	}

	b.WriteString("\n处理方式：\n")
	fmt.Fprintf(&b, "- 查看审阅详情：agrctl get review %s [--unresolved]\n", id)
	fmt.Fprintf(&b, "- 回复对话串：agrctl update review %s --reply <thread> --body \"…\"\n", id)
	fmt.Fprintf(&b, "- 标记已解决：agrctl update review %s --resolve <thread>\n", id)
	if in.HasCode {
		fmt.Fprintf(&b, "- 修改并提交代码后请求重审：agrctl update review %s --ready [--note \"…\"] [--checklist <file>] [--attach <file>] [--remove-attach <name>]", id)
	} else {
		fmt.Fprintf(&b, "- 修改后请求重审：agrctl update review %s --ready [--note \"…\"] [--checklist <file>] [--attach <file>] [--remove-attach <name>]", id)
	}

	return b.String()
}

// CommentMessage 生成单条对话串回复或概览普通评论发给会话的中文纯文本消息。
func CommentMessage(in CommentMessageInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder

	if in.ThreadSyncID != "" {
		tid := ShortID(in.ThreadSyncID)
		loc := formatAnchorLocation(in.Anchor, in.Path, in.Side, in.StartLine, in.EndLine, in.X, in.Y, in.ItemID, in.ItemTitle)
		fmt.Fprintf(&b, "审阅 %s（%s）对话串 [%s] 有新回复：\n", id, in.Title, tid)
		if loc != "" {
			fmt.Fprintf(&b, "位置：%s\n", loc)
		}
	} else {
		fmt.Fprintf(&b, "审阅 %s（%s）有新评论：\n", id, in.Title)
	}

	writeComment(&b, MessageComment{
		ActorLabel:  in.ActorLabel,
		ActorKind:   in.ActorKind,
		Body:        in.Body,
		Attachments: in.Attachments,
	})

	fmt.Fprintf(&b, "\n查看详情：agrctl get review %s", id)
	if in.ThreadSyncID != "" {
		fmt.Fprintf(&b, "\n回复对话串：agrctl update review %s --reply %s --body \"…\"", id, ShortID(in.ThreadSyncID))
	} else {
		fmt.Fprintf(&b, "\n回复评论：agrctl update review %s --comment --body \"…\"", id)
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

// ApprovedMessage 生成无代码审阅通过后发给来源会话的中文纯文本消息。
func ApprovedMessage(in ApprovedMessageInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder

	if in.Round > 0 {
		fmt.Fprintf(&b, "审阅 %s（%s，第 %d 轮）已通过。", id, in.Title, in.Round)
	} else {
		fmt.Fprintf(&b, "审阅 %s（%s）已通过。", id, in.Title)
	}
	if summary := strings.TrimSpace(in.Summary); summary != "" {
		b.WriteString("\n\n审阅意见：\n")
		b.WriteString(fencedBlock(summary))
	}
	return b.String()
}

// ReviewerPrompt 生成派发审阅者 agent 时的首条中文说明。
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

	if note := strings.TrimSpace(in.Note); note != "" {
		b.WriteString("\n交付说明：\n")
		b.WriteString(fencedBlock(note))
		b.WriteString("\n")
	}
	writeAttachments(&b, "本轮附件：", in.Attachments)

	if len(in.Checklist) > 0 {
		b.WriteString("\n完成清单：\n")
		for _, item := range in.Checklist {
			if item.ID != "" {
				fmt.Fprintf(&b, "- [%s] %s（%s）\n", item.ID, item.Title, item.State)
			} else {
				fmt.Fprintf(&b, "- %s（%s）\n", item.Title, item.State)
			}
		}
	}

	b.WriteString("\n查看内容：\n")
	if in.BaseSHA != "" && in.HeadSHA != "" {
		fmt.Fprintf(&b, "- git diff %s...%s\n", in.BaseSHA, in.HeadSHA)
	} else if in.BaseBranch != "" && in.SourceBranch != "" {
		// 分支名可以合法地带 $ ( ) ; 等 shell 字符，agent 会照抄执行：不是纯名字就整体加引号。
		fmt.Fprintf(&b, "- git diff %s\n", shellRefRange(in.BaseBranch, in.SourceBranch))
	}
	fmt.Fprintf(&b, "- 查看审阅与已有对话串：agrctl get review %s [--unresolved]\n", id)

	writeReviewerActions(&b, id)
	return b.String()
}

// NextRoundPrompt 生成新一轮交付后发给同一审阅者会话的续审消息。
func NextRoundPrompt(in NextRoundPromptInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder

	fmt.Fprintf(&b, "审阅 %s（%s）已交付第 %d 轮，请继续审阅。\n", id, in.Title, in.Round)
	if note := strings.TrimSpace(in.Note); note != "" {
		b.WriteString("\n本轮交付说明：\n")
		b.WriteString(fencedBlock(note))
		b.WriteString("\n")
	}
	writeAttachments(&b, "本轮附件：", in.Attachments)

	fmt.Fprintf(&b, "\n查看详情：agrctl get review %s [--unresolved]\n", id)
	writeReviewerActions(&b, id)
	return b.String()
}

// MentionPrompt 生成在评论中 @ 邀请某位 agent 参与审阅时的首条消息。
func MentionPrompt(in MentionPromptInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder

	if in.Round > 0 {
		fmt.Fprintf(&b, "%s 在审阅 %s（%s，第 %d 轮）中提到了你，请你参与审阅：\n", actorDisplay(in.ActorLabel, in.ActorKind), id, in.Title, in.Round)
	} else {
		fmt.Fprintf(&b, "%s 在审阅 %s（%s）中提到了你，请你参与审阅：\n", actorDisplay(in.ActorLabel, in.ActorKind), id, in.Title)
	}
	if in.ThreadSyncID != "" {
		loc := formatAnchorLocation(in.Anchor, in.Path, in.Side, in.StartLine, in.EndLine, in.X, in.Y, in.ItemID, in.ItemTitle)
		fmt.Fprintf(&b, "对话串 [%s] %s\n", ShortID(in.ThreadSyncID), loc)
	}
	writeComment(&b, MessageComment{
		ActorLabel:  in.ActorLabel,
		ActorKind:   in.ActorKind,
		Body:        in.Body,
		Attachments: in.Attachments,
	})

	fmt.Fprintf(&b, "\n查看详情：agrctl get review %s [--unresolved]\n", id)
	writeReviewerActions(&b, id)
	return b.String()
}

// ArrangePrompt 生成「整理成审阅」按钮发给普通会话的提示词。
func ArrangePrompt(in ArrangePromptInput) string {
	var b strings.Builder
	b.WriteString("请把当前工作整理并提交为一份审阅：\n")
	if in.HasCode {
		b.WriteString("1. 如有代码改动，请先在当前分支完成 git 提交。\n")
	} else {
		b.WriteString("1. 如有代码改动，请先完成 git 提交；若本次交付不含代码改动，发起时加上 --no-code。\n")
	}
	b.WriteString("2. 使用以下命令发起审阅：\n")
	b.WriteString("   agrctl create review --title \"<标题>\" --note \"<交付说明>\" [--no-code] [--checklist <file>] [--attach <file>]…\n")
	b.WriteString("3. 完成清单 JSON 格式：\n")
	b.WriteString(`   [{"title":"条目名","note":"说明","state":"done|partial|skipped","reason":"未完全完成时必填","evidence":[{"kind":"attachment|file|commit","ref":"引用"}]}]`)
	return b.String()
}

// ResumePrompt 生成「让它继续」发给停下的修复或审阅会话的提示词。
func ResumePrompt(in ResumePromptInput) string {
	id := ShortID(in.ReviewSyncID)
	var b strings.Builder
	if in.Role == RoleReview {
		if in.Round > 0 {
			fmt.Fprintf(&b, "请继续完成审阅 %s（%s，第 %d 轮）。\n", id, in.Title, in.Round)
		} else {
			fmt.Fprintf(&b, "请继续完成审阅 %s（%s）。\n", id, in.Title)
		}
		fmt.Fprintf(&b, "- 查看审阅：agrctl get review %s [--unresolved]\n", id)
		fmt.Fprintf(&b, "- 提交结论：agrctl update review %s --submit changes|approve [--body \"…\"]", id)
		return b.String()
	}
	if in.Round > 0 {
		fmt.Fprintf(&b, "请继续处理审阅 %s（%s，第 %d 轮）的修改意见。\n", id, in.Title, in.Round)
	} else {
		fmt.Fprintf(&b, "请继续处理审阅 %s（%s）的修改意见。\n", id, in.Title)
	}
	fmt.Fprintf(&b, "- 查看未解决意见：agrctl get review %s --unresolved\n", id)
	fmt.Fprintf(&b, "- 修改完成后请求重审：agrctl update review %s --ready [--note \"…\"] [--checklist <file>] [--attach <file>]", id)
	return b.String()
}

// ── 内部格式化辅助 ──────────────────────────────────────────────────────────

func writeReviewerActions(b *strings.Builder, id string) {
	b.WriteString("\n审阅操作：\n")
	fmt.Fprintf(b, "- 发起评论：agrctl update review %s --comment [PATH:START[-END]] --body \"…\"\n", id)
	fmt.Fprintf(b, "- 回复对话串：agrctl update review %s --reply <thread> --body \"…\"\n", id)
	fmt.Fprintf(b, "- 标记完成清单：agrctl update review %s --mark <item>=approved|changes\n", id)
	fmt.Fprintf(b, "- 提交结论：agrctl update review %s --submit changes|approve [--body \"…\"]", id)
}

func writeComment(b *strings.Builder, c MessageComment) {
	fmt.Fprintf(b, "%s：\n", actorDisplay(c.ActorLabel, c.ActorKind))
	if body := strings.TrimSpace(c.Body); body != "" {
		b.WriteString(fencedBlock(body))
		b.WriteString("\n")
	}
	writeAttachments(b, "附件：", c.Attachments)
}

func writeAttachments(b *strings.Builder, heading string, atts []Attachment) {
	if len(atts) == 0 {
		return
	}
	b.WriteString("\n")
	b.WriteString(heading)
	b.WriteString("\n")
	for _, a := range atts {
		fmt.Fprintf(b, "- %s（%s）：agrctl get attachment %s -o %s\n", a.Name, formatBytes(a.Size), AttachmentID(a.SHA256), shellArg(a.Name))
	}
}

// shellArg 把附件名变成命令里的一个普通参数：agent 会原样执行这条命令，名字里的空格、引号和
// `$( )` 只能是文字。
// shellRefRange 把 base...head 写成可直接粘进 shell 的一个参数：两个分支名都只含字母、数字与
// ._-/ 时原样输出，否则整体加单引号。
func shellRefRange(base, head string) string {
	r := base + "..." + head
	plain := strings.IndexFunc(r, func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune("._-/", c)
	}) < 0
	if plain {
		return r
	}
	return "'" + strings.ReplaceAll(r, "'", `'\''`) + "'"
}

func shellArg(s string) string {
	plain := strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-", r)
	}) < 0
	if plain && !strings.HasPrefix(s, "-") {
		return s
	}
	if strings.HasPrefix(s, "-") {
		s = "./" + s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func formatAnchorLocation(anchor, path, side string, startLine, endLine int, x, y float64, itemID, itemTitle string) string {
	switch anchor {
	case AnchorNoteLine:
		loc := "「交付说明」" + formatChineseLineRange(startLine, endLine)
		if side == SideBase {
			loc += "（上一版）"
		}
		return loc
	case AnchorFileLine:
		loc := formatPathLineRange(path, startLine, endLine)
		if side == SideBase {
			loc += "（上一版）"
		}
		return loc
	case AnchorImage:
		return fmt.Sprintf("%s 图上 (%g%%, %g%%)", path, x, y)
	case AnchorFile:
		return path
	case AnchorChecklist:
		if strings.TrimSpace(itemTitle) != "" {
			return fmt.Sprintf("清单项「%s」", itemTitle)
		}
		return fmt.Sprintf("清单项 %s", itemID)
	default:
		// AnchorCode 或未显式传 anchor 时的兼容格式
		loc := formatPathLineRange(path, startLine, endLine)
		if side == SideBase {
			loc += "（基线侧）"
		}
		return loc
	}
}

func formatPathLineRange(path string, startLine, endLine int) string {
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
	return b.String()
}

func formatChineseLineRange(startLine, endLine int) string {
	if startLine <= 0 {
		return ""
	}
	if endLine > startLine {
		return fmt.Sprintf("第 %d-%d 行", startLine, endLine)
	}
	return fmt.Sprintf("第 %d 行", startLine)
}

func formatBytes(size int64) string {
	const (
		kib = 1024
		mib = 1024 * 1024
	)
	switch {
	case size >= mib:
		return fmt.Sprintf("%.1f MiB", float64(size)/float64(mib))
	case size >= kib:
		return fmt.Sprintf("%.1f KiB", float64(size)/float64(kib))
	default:
		return fmt.Sprintf("%d B", size)
	}
}

func markLabel(mark string) string {
	switch mark {
	case MarkApproved:
		return "认可"
	case MarkChanges:
		return "要改"
	default:
		return "未标记"
	}
}

func shortSHA(sha string) string {
	return sha[:min(len(sha), 8)]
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

// fencedBlock 用比正文中最长连续反引号多 1 个（且至少 3 个）的反引号围栏包裹正文或代码片段，
// 防止评论、说明或代码片段本身包含 Markdown 代码块时截断外层围栏。
func fencedBlock(text string) string {
	maxRun := 0
	curRun := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '`' {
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
	if strings.HasSuffix(text, "\n") {
		return fence + "\n" + text + fence
	}
	return fence + "\n" + text + "\n" + fence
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
