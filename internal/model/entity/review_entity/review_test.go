package review_entity_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// TestReviewIsOpen 报告的是「这件事还没结束」：待审 / 需修改 / 已通过都在进行中，
// 已合并与已关闭才算结束。列表页的页签分桶与「待我处理」都读它。
func TestReviewIsOpen(t *testing.T) {
	for status, want := range map[string]bool{
		sharedreview.StatusPending:  true,
		sharedreview.StatusChanges:  true,
		sharedreview.StatusApproved: true,
		sharedreview.StatusMerged:   false,
		sharedreview.StatusClosed:   false,
	} {
		r := &review_entity.Review{ReviewStatus: status}
		assert.Equal(t, want, r.IsOpen(), status)
	}
	assert.False(t, (*review_entity.Review)(nil).IsOpen())
}

func TestReviewIsActive(t *testing.T) {
	assert.True(t, (&review_entity.Review{Status: consts.ACTIVE}).IsActive())
	assert.False(t, (&review_entity.Review{Status: consts.DELETE}).IsActive())
	assert.False(t, (*review_entity.Review)(nil).IsActive())
}

// TestReviewCheck 校验必填字段与枚举：标题、两条分支、状态、轮次。
func TestReviewCheck(t *testing.T) {
	valid := func() *review_entity.Review {
		return &review_entity.Review{
			Title: "审阅标题", SourceBranch: "feat/x", BaseBranch: "main",
			OriginKind: sharedreview.OriginUser, ReviewerKind: sharedreview.ActorUser,
			HostKind: sharedreview.HostMachine, ReviewStatus: sharedreview.StatusPending, Round: 1,
		}
	}
	for name, mutate := range map[string]func(*review_entity.Review){
		"标题为空":   func(r *review_entity.Review) { r.Title = " " },
		"源分支为空":  func(r *review_entity.Review) { r.SourceBranch = "" },
		"基线分支为空": func(r *review_entity.Review) { r.BaseBranch = "" },
		"状态不认识":  func(r *review_entity.Review) { r.ReviewStatus = "done" },
		"轮次为 0":  func(r *review_entity.Review) { r.Round = 0 },
		"来源不认识":  func(r *review_entity.Review) { r.OriginKind = "webhook" },
		"审阅者不认识": func(r *review_entity.Review) { r.ReviewerKind = "robot" },
		"宿主不认识":  func(r *review_entity.Review) { r.HostKind = "cloud" },
	} {
		t.Run(name, func(t *testing.T) {
			row := valid()
			mutate(row)
			assert.Error(t, row.Check(context.Background()))
		})
	}
	t.Run("合法的行", func(t *testing.T) {
		require.NoError(t, valid().Check(context.Background()))
	})
	t.Run("空指针", func(t *testing.T) {
		var row *review_entity.Review
		assert.Error(t, row.Check(context.Background()))
	})
}

// TestActivityCommits 提交列表按 JSON 存在动态行上：空列表写成空串，读回来是 nil。
func TestActivityCommits(t *testing.T) {
	a := &review_entity.Activity{}
	a.SetCommits([]sharedreview.CommitInfo{{SHA: "a1", Subject: "第一刀"}, {SHA: "b2", Subject: "第二刀"}})
	require.NotEmpty(t, a.CommitsJSON)
	assert.Equal(t, []sharedreview.CommitInfo{{SHA: "a1", Subject: "第一刀"}, {SHA: "b2", Subject: "第二刀"}}, a.Commits())

	a.SetCommits(nil)
	assert.Empty(t, a.CommitsJSON, "没有提交时写空串，不写 JSON null")
	assert.Empty(t, a.Commits())
}

func TestActivityCommitsGivenGarbageIsNil(t *testing.T) {
	a := &review_entity.Activity{CommitsJSON: "{"}
	assert.Empty(t, a.Commits())
	assert.Empty(t, (&review_entity.Activity{}).Commits())
}

// TestThreadChecks 对话串的锚点是非空路径与两侧之一；草稿与已解决是两个独立的位。
func TestThreadChecks(t *testing.T) {
	valid := &review_entity.Thread{Path: "a.go", Side: sharedreview.SideSource, StartLine: 3, EndLine: 5}
	require.NoError(t, valid.Check(context.Background()))

	for name, row := range map[string]*review_entity.Thread{
		"路径为空":     {Path: "", Side: sharedreview.SideSource, StartLine: 1, EndLine: 1},
		"侧面不认识":    {Path: "a.go", Side: "both", StartLine: 1, EndLine: 1},
		"行号倒序":     {Path: "a.go", Side: sharedreview.SideBase, StartLine: 5, EndLine: 3},
		"起始行 <= 0": {Path: "a.go", Side: sharedreview.SideBase, StartLine: 0, EndLine: 1},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, row.Check(context.Background()))
		})
	}

	assert.True(t, (&review_entity.Thread{Draft: true}).IsDraft())
	assert.True(t, (&review_entity.Thread{Resolved: true}).IsResolved())
}

// TestCommentCheck 一条评论要么挂在对话串上、要么挂在整体意见动态上，正好一个；正文非空。
func TestCommentCheck(t *testing.T) {
	require.NoError(t, (&review_entity.Comment{
		ThreadID: 3, ActorKind: sharedreview.ActorUser, Body: "这里要改",
	}).Check(context.Background()))

	for name, row := range map[string]*review_entity.Comment{
		"两端都挂":   {ThreadID: 3, ActivityID: 4, ActorKind: sharedreview.ActorUser, Body: "x"},
		"两端都没挂":  {ActorKind: sharedreview.ActorUser, Body: "x"},
		"正文为空":   {ThreadID: 3, ActorKind: sharedreview.ActorUser, Body: "  "},
		"操作者不认识": {ThreadID: 3, ActorKind: "system", Body: "x"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, row.Check(context.Background()))
		})
	}
}

func TestResolveAgentID(t *testing.T) {
	resolved := map[string]int64{"agent-late": 9}
	assert.Equal(t, int64(5), review_entity.ResolveAgentID(5, "agent-late", resolved), "已有本地 ID 直接用")
	assert.Equal(t, int64(9), review_entity.ResolveAgentID(0, "agent-late", resolved), "本地 ID 为 0 时从批量表回查")
	assert.Equal(t, int64(0), review_entity.ResolveAgentID(0, "agent-missing", resolved), "查不到仍返回 0")
	assert.Equal(t, int64(0), review_entity.ResolveAgentID(0, "", resolved), "空同步标识返回 0")
}
