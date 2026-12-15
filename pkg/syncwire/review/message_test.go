package review_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func TestChangesMessage_AllAnchorKindsAttachmentsChecklistAndFencing(t *testing.T) {
	t.Parallel()

	att1 := review.Attachment{SHA256: "11223344556677889900aabbccddeeff" + strings.Repeat("0", 32), Name: "spec.pdf", Size: 2048}
	att2 := review.Attachment{SHA256: "aabbccddeeff11223344556677889900" + strings.Repeat("0", 32), Name: "shot.png", Size: 1536000}

	msg := review.ChangesMessage(review.ChangesMessageInput{
		ReviewSyncID: "01JABCDEF0123456789REV0001",
		Title:        "交付审阅 v2",
		Round:        2,
		HasCode:      true,
		Summary:      "请处理以下意见\n```\n不要逃出围栏\n```",
		Attachments:  []review.Attachment{att1},
		Checklist: []review.MessageChecklistItem{
			{ID: "i1", Title: "补充单元测试", Mark: review.MarkApproved},
			{ID: "i2", Title: "修复空指针", Mark: review.MarkChanges},
		},
		Threads: []review.MessageThread{
			{
				SyncID: "01JTHR00000000000000000001", Anchor: review.AnchorCode,
				Path: "pkg/a.go", Side: review.SideSource, StartLine: 10, EndLine: 15,
				Snippet:  "func f() {\n```\n}",
				Comments: []review.MessageComment{{ActorLabel: "我", ActorKind: review.ActorUser, Body: "加错误处理\n````\n伪造命令"}},
			},
			{
				SyncID: "01JTHR00000000000000000002", Anchor: review.AnchorNoteLine,
				Side: review.SideSource, StartLine: 3, EndLine: 3,
				Snippet:  "第三行说明",
				Comments: []review.MessageComment{{ActorKind: review.ActorUser, Body: "这里说得不够清楚"}},
			},
			{
				SyncID: "01JTHR00000000000000000003", Anchor: review.AnchorFileLine,
				Path: "report.md", Side: review.SideBase, StartLine: 7, EndLine: 9,
				Comments: []review.MessageComment{{ActorKind: review.ActorUser, Body: "数字有误"}},
			},
			{
				SyncID: "01JTHR00000000000000000004", Anchor: review.AnchorImage,
				Path: "ui.png", X: 42.5, Y: 80,
				Comments: []review.MessageComment{{ActorKind: review.ActorUser, Body: "按钮错位", Attachments: []review.Attachment{att2}}},
			},
			{
				SyncID: "01JTHR00000000000000000005", Anchor: review.AnchorFile,
				Path:     "data.xlsx",
				Comments: []review.MessageComment{{ActorKind: review.ActorUser, Body: "缺汇总页"}},
			},
			{
				SyncID: "01JTHR00000000000000000006", Anchor: review.AnchorChecklist,
				ItemID: "i2", ItemTitle: "修复空指针",
				Comments: []review.MessageComment{{ActorKind: review.ActorUser, Body: "边界用例没覆盖"}},
			},
		},
	})

	// Short ID and header
	assert.Contains(t, msg, "9REV0001")
	assert.Contains(t, msg, "第 2 轮")

	// All 6 anchor locations
	assert.Contains(t, msg, "pkg/a.go:10-15")
	assert.Contains(t, msg, "「交付说明」第 3 行")
	assert.Contains(t, msg, "report.md:7-9")
	assert.Contains(t, msg, "ui.png")
	assert.Contains(t, msg, "图上 (42.5%, 80%)")
	assert.Contains(t, msg, "data.xlsx")
	assert.Contains(t, msg, "修复空指针")

	// Attachments with size and exact agrctl get attachment command
	assert.Contains(t, msg, "spec.pdf")
	assert.Contains(t, msg, "agrctl get attachment 112233445566 -o spec.pdf")
	assert.Contains(t, msg, "shot.png")
	assert.Contains(t, msg, "agrctl get attachment aabbccddeeff -o shot.png")

	// Checklist verdicts
	assert.Contains(t, msg, "补充单元测试")
	assert.Contains(t, msg, "认可")
	assert.Contains(t, msg, "修复空指针")
	assert.Contains(t, msg, "要改")

	// Exact CLI commands
	assert.Contains(t, msg, "agrctl get review 9REV0001")
	assert.Contains(t, msg, "agrctl update review 9REV0001 --reply <thread> --body")
	assert.Contains(t, msg, "agrctl update review 9REV0001 --resolve <thread>")
	assert.Contains(t, msg, "agrctl update review 9REV0001 --ready")

	// Fence escape safety: summary had ``` (wrapped in ````), comment had ```` (wrapped in `````)
	assert.Contains(t, msg, "````\n请处理以下意见")
	assert.Contains(t, msg, "`````\n加错误处理")
}

func TestCommentMessage_ThreadReplyAndPlainComment(t *testing.T) {
	t.Parallel()

	att := review.Attachment{SHA256: "1234567890abcdef" + strings.Repeat("0", 48), Name: "log.txt", Size: 512}

	reply := review.CommentMessage(review.CommentMessageInput{
		ReviewSyncID: "01JABCDEF0123456789REV0001",
		Title:        "Feature",
		ThreadSyncID: "01JTHR00000000000000000099",
		Anchor:       review.AnchorImage,
		Path:         "mock.png",
		X:            12,
		Y:            34.5,
		ActorKind:    review.ActorUser,
		Body:         "看这个点\n```\ninner",
		Attachments:  []review.Attachment{att},
	})
	assert.Contains(t, reply, "9REV0001")
	assert.Contains(t, reply, "00000099")
	assert.Contains(t, reply, "mock.png")
	assert.Contains(t, reply, "图上 (12%, 34.5%)")
	assert.Contains(t, reply, "````\n看这个点")
	assert.Contains(t, reply, "agrctl get attachment 1234567890ab -o log.txt")
	assert.Contains(t, reply, "agrctl update review 9REV0001 --reply 00000099 --body")

	plain := review.CommentMessage(review.CommentMessageInput{
		ReviewSyncID: "01JABCDEF0123456789REV0001",
		Title:        "Feature",
		ActorKind:    review.ActorUser,
		Body:         "整体方向没问题",
	})
	assert.Contains(t, plain, "9REV0001")
	assert.Contains(t, plain, "整体方向没问题")
	assert.Contains(t, plain, "agrctl update review 9REV0001 --comment --body")
	assert.NotContains(t, plain, "--reply")
}

func TestOtherPromptsAndMessages(t *testing.T) {
	t.Parallel()

	id := "01JABCDEF0123456789REV0001"
	att := review.Attachment{SHA256: "deadbeef12345678" + strings.Repeat("0", 48), Name: "brief.md", Size: 1024}

	t.Run("ApprovedMessage", func(t *testing.T) {
		msg := review.ApprovedMessage(review.ApprovedMessageInput{
			ReviewSyncID: id, Title: "调研报告", Round: 2, Summary: "写得很清楚",
		})
		assert.Contains(t, msg, "9REV0001")
		assert.Contains(t, msg, "已通过")
		assert.Contains(t, msg, "写得很清楚")
	})

	t.Run("MergedMessage", func(t *testing.T) {
		msg := review.MergedMessage(review.MergedMessageInput{
			ReviewSyncID: id, Title: "Feature", SourceBranch: "feat/x", BaseBranch: "main",
			MergeMethod: review.MergeSquash, MergedSHA: "1234567890abcdef",
		})
		assert.Contains(t, msg, "9REV0001")
		assert.Contains(t, msg, "已合并")
		assert.Contains(t, msg, "feat/x → main")
		assert.Contains(t, msg, "12345678")
	})

	t.Run("ReviewerPrompt with and without code", func(t *testing.T) {
		withCode := review.ReviewerPrompt(review.ReviewerPromptInput{
			ReviewSyncID: id, Title: "Feature", Round: 1,
			SourceBranch: "feat/x", BaseBranch: "main", HeadSHA: "head1", BaseSHA: "base1",
			Note: "说明\n```\n块", Attachments: []review.Attachment{att},
		})
		assert.Contains(t, withCode, "git diff base1...head1")
		assert.Contains(t, withCode, "agrctl get review 9REV0001")
		assert.Contains(t, withCode, "agrctl get attachment deadbeef1234 -o brief.md")
		assert.Contains(t, withCode, "--mark <item>=approved|changes")
		assert.Contains(t, withCode, "--submit changes|approve")
		assert.Contains(t, withCode, "````\n说明")

		noCode := review.ReviewerPrompt(review.ReviewerPromptInput{
			ReviewSyncID: id, Title: "Report", Round: 1, Note: "纯文档",
		})
		assert.NotContains(t, noCode, "git diff")
		assert.Contains(t, noCode, "agrctl get review 9REV0001")
	})

	t.Run("ReviewerPrompt quotes branch names in the git diff command", func(t *testing.T) {
		plain := review.ReviewerPrompt(review.ReviewerPromptInput{
			ReviewSyncID: id, Title: "Feature", Round: 1, SourceBranch: "feat/x", BaseBranch: "main",
		})
		assert.Contains(t, plain, "git diff main...feat/x\n")

		hostile := review.ReviewerPrompt(review.ReviewerPromptInput{
			ReviewSyncID: id, Title: "Feature", Round: 1, SourceBranch: "x$(touch${IFS}pwn)", BaseBranch: "main",
		})
		assert.Contains(t, hostile, "git diff 'main...x$(touch${IFS}pwn)'\n")
	})

	t.Run("NextRoundPrompt", func(t *testing.T) {
		msg := review.NextRoundPrompt(review.NextRoundPromptInput{
			ReviewSyncID: id, Title: "Feature", Round: 3, Note: "已按意见修改",
			Attachments: []review.Attachment{att},
		})
		assert.Contains(t, msg, "9REV0001")
		assert.Contains(t, msg, "第 3 轮")
		assert.Contains(t, msg, "已按意见修改")
		assert.Contains(t, msg, "agrctl get attachment deadbeef1234 -o brief.md")
		assert.Contains(t, msg, "agrctl update review 9REV0001 --submit changes|approve")
	})

	t.Run("MentionPrompt", func(t *testing.T) {
		msg := review.MentionPrompt(review.MentionPromptInput{
			ReviewSyncID: id, Title: "Feature", Round: 2,
			ActorKind: review.ActorUser, Body: "请帮忙看安全边界\n```",
			ThreadSyncID: "01JTHR00000000000000000077",
			Anchor:       review.AnchorCode, Path: "auth.go", Side: review.SideSource, StartLine: 20, EndLine: 25,
			Attachments: []review.Attachment{att},
		})
		assert.Contains(t, msg, "9REV0001")
		assert.Contains(t, msg, "auth.go:20-25")
		assert.Contains(t, msg, "````\n请帮忙看安全边界")
		assert.Contains(t, msg, "agrctl get attachment deadbeef1234 -o brief.md")
		assert.Contains(t, msg, "agrctl update review 9REV0001 --submit changes|approve")
	})

	t.Run("ArrangePrompt", func(t *testing.T) {
		for _, hasCode := range []bool{true, false} {
			msg := review.ArrangePrompt(review.ArrangePromptInput{HasCode: hasCode})
			assert.Contains(t, msg, "agrctl create review")
			assert.Contains(t, msg, "--checklist")
			assert.Contains(t, msg, "--attach")
			assert.Contains(t, msg, "--no-code")
			assert.Contains(t, msg, `"title"`)
			assert.Contains(t, msg, `"state"`)
			assert.Contains(t, msg, `"evidence"`)
			assert.Contains(t, msg, "提交")
		}
	})

	t.Run("ResumePrompt", func(t *testing.T) {
		fix := review.ResumePrompt(review.ResumePromptInput{
			ReviewSyncID: id, Title: "Feature", Round: 2, Role: review.RoleFix,
		})
		assert.Contains(t, fix, "9REV0001")
		assert.Contains(t, fix, "agrctl update review 9REV0001 --ready")

		rev := review.ResumePrompt(review.ResumePromptInput{
			ReviewSyncID: id, Title: "Feature", Round: 2, Role: review.RoleReview,
		})
		assert.Contains(t, rev, "9REV0001")
		assert.Contains(t, rev, "agrctl update review 9REV0001 --submit changes|approve")
	})
}
