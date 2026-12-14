package review_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func TestChangesMessage(t *testing.T) {
	t.Parallel()

	msg := review.ChangesMessage(review.ChangesMessageInput{
		ReviewSyncID: "01JABCDEF1AAAAAAAAK7Q2M9XT",
		Title:        "重构审阅状态机",
		Round:        2,
		Summary:      "整体结构清晰，但有两处需要修改。",
		Threads: []review.MessageThread{
			{
				SyncID:    "01JABCDEF1AAAAAAAATHREAD11",
				Path:      "pkg/fsm.go",
				Side:      review.SideSource,
				StartLine: 42,
				EndLine:   42,
				Snippet:   "return nil",
				Comments: []review.MessageComment{
					{ActorKind: review.ActorUser, Body: "这里应该返回错误"},
				},
			},
			{
				SyncID:    "01JABCDEF1AAAAAAAATHREAD22",
				Path:      "docs/example.md",
				Side:      review.SideBase,
				StartLine: 10,
				EndLine:   15,
				Snippet:   "```go\nfmt.Println(\"hi\")\n```",
				Comments: []review.MessageComment{
					{ActorKind: review.ActorUser, Body: "基线里的示例别删"},
					{ActorKind: review.ActorAgent, ActorLabel: "Reviewer", Body: "同意保留"},
				},
			},
		},
	})

	// 标题、短标识与整体意见
	assert.Contains(t, msg, "K7Q2M9XT")
	assert.Contains(t, msg, "重构审阅状态机")
	assert.Contains(t, msg, "整体结构清晰，但有两处需要修改。")

	// 对话串位置（单行、多行 + 基线侧）与内容
	assert.Contains(t, msg, "pkg/fsm.go:42")
	assert.Contains(t, msg, "THREAD11")
	assert.Contains(t, msg, "docs/example.md:10-15")
	assert.Contains(t, msg, "基线侧")
	assert.Contains(t, msg, "这里应该返回错误")
	assert.Contains(t, msg, "Reviewer: 同意保留")

	// 含反引号的代码片段必须使用更长的围栏包裹（至少 4 个反引号）
	assert.Contains(t, msg, "````\n```go\nfmt.Println(\"hi\")\n```\n````")

	// 精确的 agrctl 命令
	assert.Contains(t, msg, `agrctl get review K7Q2M9XT`)
	assert.Contains(t, msg, `agrctl update review K7Q2M9XT --reply <thread> --body "…"`)
	assert.Contains(t, msg, `agrctl update review K7Q2M9XT --resolve <thread>`)
	assert.Contains(t, msg, `agrctl update review K7Q2M9XT --ready`)
}

func TestReplyMessage(t *testing.T) {
	t.Parallel()

	msg := review.ReplyMessage(review.ReplyMessageInput{
		ReviewSyncID: "01JABCDEF1AAAAAAAAK7Q2M9XT",
		Title:        "重构审阅状态机",
		ThreadSyncID: "01JABCDEF1AAAAAAAATHREAD11",
		Path:         "pkg/fsm.go",
		Side:         review.SideSource,
		StartLine:    42,
		EndLine:      42,
		ActorKind:    review.ActorUser,
		Body:         "好的，按这个方案改",
	})
	assert.Contains(t, msg, "K7Q2M9XT")
	assert.Contains(t, msg, "重构审阅状态机")
	assert.Contains(t, msg, "pkg/fsm.go:42")
	assert.Contains(t, msg, "好的，按这个方案改")
	assert.Contains(t, msg, `agrctl get review K7Q2M9XT`)
	assert.Contains(t, msg, `agrctl update review K7Q2M9XT --reply THREAD11 --body "…"`)

	// 回复整体意见动态（无对话串）
	actMsg := review.ReplyMessage(review.ReplyMessageInput{
		ReviewSyncID:   "01JABCDEF1AAAAAAAAK7Q2M9XT",
		Title:          "重构审阅状态机",
		ActivitySyncID: "01JABCDEF1AAAAAAAAACTIVE11",
		ActorKind:      review.ActorAgent,
		ActorLabel:     "Coder",
		Body:           "已按整体意见调整",
	})
	assert.Contains(t, actMsg, "整体意见 [ACTIVE11]")
	assert.Contains(t, actMsg, "Coder: 已按整体意见调整")
	assert.NotContains(t, actMsg, "--reply")
}

func TestMergedMessage(t *testing.T) {
	t.Parallel()

	msg := review.MergedMessage(review.MergedMessageInput{
		ReviewSyncID: "01JABCDEF1AAAAAAAAK7Q2M9XT",
		Title:        "重构审阅状态机",
		SourceBranch: "feat/fsm",
		BaseBranch:   "main",
		MergeMethod:  review.MergeSquash,
		MergedSHA:    "abcdef1234567890",
	})
	assert.Contains(t, msg, "K7Q2M9XT")
	assert.Contains(t, msg, "重构审阅状态机")
	assert.Contains(t, msg, "已合并")
	assert.Contains(t, msg, "feat/fsm")
	assert.Contains(t, msg, "main")
	assert.Contains(t, msg, "abcdef12")
}

func TestReviewerPrompt(t *testing.T) {
	t.Parallel()

	msg := review.ReviewerPrompt(review.ReviewerPromptInput{
		ReviewSyncID: "01JABCDEF1AAAAAAAAK7Q2M9XT",
		Title:        "重构审阅状态机",
		Description:  "把纯状态规则抽进 syncwire",
		SourceBranch: "feat/fsm",
		BaseBranch:   "main",
		Round:        1,
		HeadSHA:      "aaaa1111",
		BaseSHA:      "00001111",
	})
	assert.Contains(t, msg, "K7Q2M9XT")
	assert.Contains(t, msg, "重构审阅状态机")
	assert.Contains(t, msg, "把纯状态规则抽进 syncwire")
	assert.Contains(t, msg, "git diff 00001111...aaaa1111")
	assert.Contains(t, msg, `agrctl get review K7Q2M9XT`)
	assert.Contains(t, msg, `agrctl update review K7Q2M9XT --comment <path>:<start>[-<end>] [--side base] --body "…"`)
	assert.Contains(t, msg, `agrctl update review K7Q2M9XT --submit changes|approve [--body "…"]`)
	assert.False(t, strings.HasSuffix(msg, "\n\n\n"))
}

// 给修改者的消息只带这一次要处理的对话串：上次已经发过的不重复发，跨轮留下的草稿不能漏。
func TestSelectMessageThreads(t *testing.T) {
	t.Parallel()

	threads := []review.ThreadState{
		{SyncID: "draft-old-round", Round: 1, Draft: true, Createtime: 10},
		{SyncID: "sent-before", Round: 2, Createtime: 20},
		{SyncID: "agent-after-last-send", Round: 2, Createtime: 40},
		{SyncID: "resolved", Round: 2, Resolved: true, Createtime: 41},
		{SyncID: "published-old-round", Round: 1, Createtime: 42},
		{SyncID: "draft-now", Round: 2, Draft: true, Createtime: 43},
	}

	assert.Equal(t, []string{"draft-old-round", "agent-after-last-send", "draft-now"},
		review.SelectMessageThreads(threads, 2, 30))
	// 这一轮还没发过：本轮未解决的全部带上。
	assert.Equal(t, []string{"draft-old-round", "sent-before", "agent-after-last-send", "draft-now"},
		review.SelectMessageThreads(threads, 2, 0))
	assert.Empty(t, review.SelectMessageThreads(nil, 1, 0))
}
