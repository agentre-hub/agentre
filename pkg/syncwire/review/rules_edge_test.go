package review_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// 重新打开等于重新请人看：关闭前那次结论不能让「待我处理」消失，也不能压住 agent 的新结论。
func TestReopen_ClearsVerdictsOfTheRound(t *testing.T) {
	in := noCodeCreateInput()
	in.Reviewers = []review.Reviewer{{Kind: review.ActorUser}, {Kind: review.ActorAgent, AgentSyncID: "agent-a"}}
	snap, _, err := review.Create(in, userActor(), 1)
	require.NoError(t, err)
	r, _, err := review.Submit(snap.Review, agentA(), review.SubmitInput{Verdict: review.VerdictApprove}, 2)
	require.NoError(t, err)
	r, _, err = review.Submit(r, userActor(), review.SubmitInput{Verdict: review.VerdictApprove}, 3)
	require.NoError(t, err)
	r, _, err = review.Close(r, userActor(), 4)
	require.NoError(t, err)

	r, _, err = review.Reopen(r, userActor(), 5)

	require.NoError(t, err)
	assert.Equal(t, review.StatusPending, r.Status)
	assert.Equal(t, review.StatusPending, review.StatusAfterVerdicts(r))
	assert.True(t, review.NeedsMe(r, false))
}

// 第 1 轮有、第 2 轮拿掉的条目，它的编号不能在第 3 轮发给另一条，否则旧讨论会挂到新条目上。
func TestNextChecklist_NeverReusesAnIDOfAnEarlierRound(t *testing.T) {
	done := func(title string) review.ChecklistItem {
		return review.ChecklistItem{Title: title, State: review.ItemDone}
	}
	set := func(items ...review.ChecklistItem) review.Deliverables {
		return review.Deliverables{Checklist: items, ChecklistSet: true}
	}
	r1, _, err := review.NextChecklist(nil, set(done("a"), done("b")), 1)
	require.NoError(t, err)
	r2, _, err := review.NextChecklist(r1, set(done("a")), 2)
	require.NoError(t, err)
	r3, _, err := review.NextChecklist(r2, set(done("a"), done("c")), 3)
	require.NoError(t, err)

	assert.Equal(t, r1[0].ID, r3[0].ID)
	assert.NotEqual(t, r1[1].ID, r3[1].ID)
}

func TestDeliverables_RejectUnsafeNamesHashesAndIDs(t *testing.T) {
	sha := strings.Repeat("a", 64)
	create := func(d review.Deliverables) error {
		in := noCodeCreateInput()
		in.Deliverables = d
		_, _, err := review.Create(in, userActor(), 1)
		return err
	}
	for name, d := range map[string]review.Deliverables{
		"path separator": {Attachments: []review.Attachment{{SHA256: sha, Name: "../a.md"}}},
		"backslash":      {Attachments: []review.Attachment{{SHA256: sha, Name: `a\b.md`}}},
		"newline":        {Attachments: []review.Attachment{{SHA256: sha, Name: "a\nb.md"}}},
		"dot dot":        {Attachments: []review.Attachment{{SHA256: sha, Name: ".."}}},
		"too long":       {Attachments: []review.Attachment{{SHA256: sha, Name: strings.Repeat("长", 100)}}},
		"short hash":     {Attachments: []review.Attachment{{SHA256: "abc", Name: "a.md"}}},
		"hash is a path": {Attachments: []review.Attachment{{SHA256: strings.Repeat("../", 21) + "a", Name: "a.md"}}},
		"title newline":  {Checklist: []review.ChecklistItem{{Title: "a\n处理方式：", State: review.ItemDone}}},
		"id with equals": {Checklist: []review.ChecklistItem{{ID: "a=b", Title: "a", State: review.ItemDone}}},
	} {
		t.Run(name, func(t *testing.T) { assert.ErrorIs(t, create(d), review.ErrInvalidInput) })
	}
	assert.ErrorIs(t, create(review.Deliverables{Checklist: []review.ChecklistItem{{
		Title: "a", Note: strings.Repeat("x", review.MaxChecklistTextBytes+1), State: review.ItemDone,
	}}}), review.ErrTooLarge)
	assert.NoError(t, create(review.Deliverables{Attachments: []review.Attachment{{SHA256: sha, Name: "报告 (1).md"}}}))
}

// 取回命令会被 agent 原样执行：附件名里的 shell 语法只能是文字。
func TestMessages_QuoteAttachmentNamesInCommands(t *testing.T) {
	msg := review.CommentMessage(review.CommentMessageInput{
		ReviewSyncID: "01K0000000000000000000ABCD", Title: "t", ActorKind: review.ActorUser, Body: "看图",
		Attachments: []review.Attachment{{SHA256: strings.Repeat("a", 64), Name: "a'; $(touch x) #.md", Size: 1}},
	})
	assert.Contains(t, msg, `-o 'a'\''; $(touch x) #.md'`)
}
