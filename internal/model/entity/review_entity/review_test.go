package review_entity_test

import (
	"context"
	"math"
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

func TestReviewHasCode(t *testing.T) {
	assert.True(t, (&review_entity.Review{SourceBranch: "feat/x", BaseBranch: "main"}).HasCode())
	assert.False(t, (&review_entity.Review{SourceBranch: "", BaseBranch: ""}).HasCode())
	assert.False(t, (&review_entity.Review{SourceBranch: "  "}).HasCode())
	assert.False(t, (*review_entity.Review)(nil).HasCode())
}

// TestReviewReviewers 审阅者列表按 JSON 存在 reviewers_json，坏 JSON 在边界报错。
func TestReviewReviewers(t *testing.T) {
	r := &review_entity.Review{}
	in := []sharedreview.Reviewer{
		{Kind: sharedreview.ActorUser},
		{
			Kind:              sharedreview.ActorAgent,
			AgentSyncID:       "agent-r1",
			Conversation:      "conv-r1",
			DeviceFingerprint: "sha256:dev-1",
			Verdict:           sharedreview.VerdictApprove,
			VerdictRound:      2,
		},
	}
	require.NoError(t, r.SetReviewers(in))
	require.NotEmpty(t, r.ReviewersJSON)

	got, err := r.Reviewers()
	require.NoError(t, err)
	assert.Equal(t, in, got)

	require.NoError(t, r.SetReviewers(nil))
	assert.Empty(t, r.ReviewersJSON, "空列表写空串，不写 JSON null")
	got, err = r.Reviewers()
	require.NoError(t, err)
	assert.Empty(t, got)

	bad := &review_entity.Review{ReviewersJSON: "{bad"}
	_, err = bad.Reviewers()
	assert.Error(t, err, "坏 JSON 必须报错，不能静默返回空切片")
}

// TestReviewCheck 校验必填字段、带/不带代码的分支与宿主配对、审阅者列表与用户结论。
func TestReviewCheck(t *testing.T) {
	validCode := func() *review_entity.Review {
		r := &review_entity.Review{
			Title:        "审阅标题",
			SourceBranch: "feat/x",
			BaseBranch:   "main",
			OriginKind:   sharedreview.OriginUser,
			HostKind:     sharedreview.HostMachine,
			ReviewStatus: sharedreview.StatusPending,
			Round:        1,
		}
		require.NoError(t, r.SetReviewers([]sharedreview.Reviewer{{Kind: sharedreview.ActorUser}}))
		return r
	}
	validNoCode := func() *review_entity.Review {
		r := &review_entity.Review{
			Title:        "调研报告",
			OriginKind:   sharedreview.OriginSession,
			HostKind:     sharedreview.HostNone,
			ReviewStatus: sharedreview.StatusPending,
			Round:        1,
		}
		require.NoError(t, r.SetReviewers([]sharedreview.Reviewer{
			{Kind: sharedreview.ActorUser},
			{Kind: sharedreview.ActorAgent, AgentSyncID: "agent-1"},
		}))
		return r
	}

	t.Run("带代码合法行", func(t *testing.T) {
		require.NoError(t, validCode().Check(context.Background()))
	})
	t.Run("无代码合法行", func(t *testing.T) {
		require.NoError(t, validNoCode().Check(context.Background()))
	})
	t.Run("空指针", func(t *testing.T) {
		var row *review_entity.Review
		assert.Error(t, row.Check(context.Background()))
	})

	for name, mutate := range map[string]func(*review_entity.Review){
		"标题为空":      func(r *review_entity.Review) { r.Title = " " },
		"只填源分支未填基线": func(r *review_entity.Review) { r.BaseBranch = "" },
		"只填基线未填源分支": func(r *review_entity.Review) { r.SourceBranch = "" },
		"带代码却无宿主":   func(r *review_entity.Review) { r.HostKind = sharedreview.HostNone },
		"无代码却填宿主": func(r *review_entity.Review) {
			r.SourceBranch = ""
			r.BaseBranch = ""
			r.HostKind = sharedreview.HostServer
		},
		"状态不认识":    func(r *review_entity.Review) { r.ReviewStatus = "done" },
		"轮次为 0":    func(r *review_entity.Review) { r.Round = 0 },
		"来源不认识":    func(r *review_entity.Review) { r.OriginKind = "webhook" },
		"宿主不认识":    func(r *review_entity.Review) { r.HostKind = "cloud" },
		"用户结论不认识":  func(r *review_entity.Review) { r.HumanVerdict = "lgtm" },
		"审阅者为空":    func(r *review_entity.Review) { r.ReviewersJSON = "" },
		"审阅者坏JSON": func(r *review_entity.Review) { r.ReviewersJSON = "[" },
		"审阅者重复用户": func(r *review_entity.Review) {
			_ = r.SetReviewers([]sharedreview.Reviewer{
				{Kind: sharedreview.ActorUser},
				{Kind: sharedreview.ActorUser},
			})
		},
		"审阅者重复Agent": func(r *review_entity.Review) {
			_ = r.SetReviewers([]sharedreview.Reviewer{
				{Kind: sharedreview.ActorAgent, AgentSyncID: "a-1"},
				{Kind: sharedreview.ActorAgent, AgentSyncID: "a-1"},
			})
		},
		"Agent审阅者缺标识": func(r *review_entity.Review) {
			_ = r.SetReviewers([]sharedreview.Reviewer{{Kind: sharedreview.ActorAgent}})
		},
		"审阅者结论不认识": func(r *review_entity.Review) {
			_ = r.SetReviewers([]sharedreview.Reviewer{{Kind: sharedreview.ActorAgent, AgentSyncID: "a-1", Verdict: "ok"}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			row := validCode()
			mutate(row)
			assert.Error(t, row.Check(context.Background()))
		})
	}
}

// TestActivityJSONAccessors 验证提交、附件、清单与整轮内容解码，坏 JSON 在边界报错。
func TestActivityJSONAccessors(t *testing.T) {
	a := &review_entity.Activity{
		Kind:    sharedreview.ActivityCreated,
		Round:   1,
		Note:    "首轮交付说明",
		HeadSHA: "head-1",
		BaseSHA: "base-1",
	}
	commits := []sharedreview.CommitInfo{{SHA: "a1", Subject: "第一刀"}, {SHA: "b2", Subject: "第二刀"}}
	atts := []sharedreview.Attachment{{
		SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		Name:   "report.md",
		MIME:   "text/markdown",
		Size:   120,
	}}
	checklist := []sharedreview.ChecklistItem{{
		ID:    "chk-1",
		Title: "补齐单测",
		Note:  "覆盖边界",
		State: sharedreview.ItemDone,
		Evidence: []sharedreview.Evidence{
			{Kind: sharedreview.EvidenceAttachment, Ref: "report.md", Label: "报告"},
		},
	}}

	require.NoError(t, a.SetCommits(commits))
	require.NoError(t, a.SetAttachments(atts))
	require.NoError(t, a.SetChecklist(checklist))
	assert.True(t, a.IsRound())

	rc, err := a.RoundContent()
	require.NoError(t, err)
	assert.Equal(t, "首轮交付说明", rc.Note)
	assert.Equal(t, "head-1", rc.HeadSHA)
	assert.Equal(t, "base-1", rc.BaseSHA)
	assert.Equal(t, commits, rc.Commits)
	assert.Equal(t, atts, rc.Attachments)
	assert.Equal(t, checklist, rc.Checklist)

	require.NoError(t, a.SetCommits(nil))
	require.NoError(t, a.SetAttachments(nil))
	require.NoError(t, a.SetChecklist(nil))
	assert.Empty(t, a.CommitsJSON)
	assert.Empty(t, a.AttachmentsJSON)
	assert.Empty(t, a.ChecklistJSON)

	t.Run("坏 JSON 报错", func(t *testing.T) {
		_, err := (&review_entity.Activity{CommitsJSON: "{"}).Commits()
		assert.Error(t, err)
		_, err = (&review_entity.Activity{AttachmentsJSON: "{"}).Attachments()
		assert.Error(t, err)
		_, err = (&review_entity.Activity{ChecklistJSON: "{"}).Checklist()
		assert.Error(t, err)
		_, err = (&review_entity.Activity{ChecklistJSON: "{"}).RoundContent()
		assert.Error(t, err)
	})
}

// TestThreadChecks 覆盖 6 类锚点（code / note_line / file_line / image / file / checklist）。
func TestThreadChecks(t *testing.T) {
	validCases := map[string]*review_entity.Thread{
		"code":      {Anchor: sharedreview.AnchorCode, Path: "a.go", Side: sharedreview.SideSource, StartLine: 3, EndLine: 5},
		"note_line": {Anchor: sharedreview.AnchorNoteLine, Side: sharedreview.SideSource, StartLine: 1, EndLine: 2},
		"file_line": {Anchor: sharedreview.AnchorFileLine, Path: "doc.md", Side: sharedreview.SideBase, StartLine: 4, EndLine: 4},
		"image":     {Anchor: sharedreview.AnchorImage, Path: "shot.png", X: 25.5, Y: 75.0},
		"file":      {Anchor: sharedreview.AnchorFile, Path: "spec.pdf"},
		"checklist": {Anchor: sharedreview.AnchorChecklist, ItemID: "chk-1"},
	}
	for name, row := range validCases {
		t.Run("合法_"+name, func(t *testing.T) {
			require.NoError(t, row.Check(context.Background()))
		})
	}

	invalidCases := map[string]*review_entity.Thread{
		"空指针":        nil,
		"未知锚点":       {Anchor: "unknown", Path: "a.go"},
		"code缺路径":    {Anchor: sharedreview.AnchorCode, Side: sharedreview.SideSource, StartLine: 1, EndLine: 1},
		"code行号倒序":   {Anchor: sharedreview.AnchorCode, Path: "a.go", Side: sharedreview.SideBase, StartLine: 5, EndLine: 3},
		"note侧面非法":   {Anchor: sharedreview.AnchorNoteLine, Side: "both", StartLine: 1, EndLine: 1},
		"image缺路径":   {Anchor: sharedreview.AnchorImage, X: 10, Y: 10},
		"image越界":    {Anchor: sharedreview.AnchorImage, Path: "a.png", X: 101, Y: 10},
		"image_NaN":  {Anchor: sharedreview.AnchorImage, Path: "a.png", X: math.NaN(), Y: 10},
		"file缺路径":    {Anchor: sharedreview.AnchorFile},
		"清单缺item_id": {Anchor: sharedreview.AnchorChecklist},
	}
	for name, row := range invalidCases {
		t.Run("非法_"+name, func(t *testing.T) {
			assert.Error(t, row.Check(context.Background()))
		})
	}

	assert.True(t, (&review_entity.Thread{Draft: true}).IsDraft())
	assert.True(t, (&review_entity.Thread{Resolved: true}).IsResolved())
}

// TestCommentCheck 覆盖对话串回复、概览普通评论、仅附件评论与 JSON 解码报错。
func TestCommentCheck(t *testing.T) {
	t.Run("对话串回复", func(t *testing.T) {
		c := &review_entity.Comment{ThreadID: 3, ActorKind: sharedreview.ActorUser, Body: "这里要改"}
		assert.False(t, c.IsPlain())
		require.NoError(t, c.Check(context.Background()))
	})

	t.Run("概览普通评论与@与附件", func(t *testing.T) {
		c := &review_entity.Comment{ThreadID: 0, ActorKind: sharedreview.ActorUser}
		require.NoError(t, c.SetAttachments([]sharedreview.Attachment{{
			SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			Name:   "pic.png",
			Size:   10,
		}}))
		require.NoError(t, c.SetToAgentSyncIDs([]string{"agent-a", "agent-b"}))
		assert.True(t, c.IsPlain())
		require.NoError(t, c.Check(context.Background()))

		atts, err := c.Attachments()
		require.NoError(t, err)
		assert.Len(t, atts, 1)
		toAgents, err := c.ToAgentSyncIDs()
		require.NoError(t, err)
		assert.Equal(t, []string{"agent-a", "agent-b"}, toAgents)
	})

	for name, row := range map[string]*review_entity.Comment{
		"正文与附件皆空":  {ThreadID: 0, ActorKind: sharedreview.ActorUser, Body: "  "},
		"操作者不认识":   {ThreadID: 3, ActorKind: "system", Body: "x"},
		"附件坏JSON":  {ThreadID: 0, ActorKind: sharedreview.ActorUser, Body: "x", AttachmentsJSON: "{"},
		"@列表坏JSON": {ThreadID: 0, ActorKind: sharedreview.ActorUser, Body: "x", ToAgentsJSON: "{"},
	} {
		t.Run("非法_"+name, func(t *testing.T) {
			assert.Error(t, row.Check(context.Background()))
		})
	}
}

// TestMarkCheck 覆盖草稿（允许空串显式清除）与已发布（只能 approved / changes）。
func TestMarkCheck(t *testing.T) {
	validCases := map[string]*review_entity.Mark{
		"用户已发布认可": {ReviewID: 1, Round: 1, ItemID: "chk-1", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkApproved, Draft: false},
		"用户草稿清除":  {ReviewID: 1, Round: 1, ItemID: "chk-1", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkNone, Draft: true},
		"Agent要改": {ReviewID: 1, Round: 2, ItemID: "chk-2", ActorKind: sharedreview.ActorAgent, ActorAgentSyncID: "agent-1", Mark: sharedreview.MarkChanges, Draft: false},
	}
	for name, row := range validCases {
		t.Run("合法_"+name, func(t *testing.T) {
			require.NoError(t, row.Check(context.Background()))
		})
	}

	invalidCases := map[string]*review_entity.Mark{
		"空指针":        nil,
		"轮次为0":       {ReviewID: 1, Round: 0, ItemID: "chk-1", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkApproved},
		"清单项为空":      {ReviewID: 1, Round: 1, ItemID: " ", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkApproved},
		"已发布空标记":     {ReviewID: 1, Round: 1, ItemID: "chk-1", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkNone, Draft: false},
		"未知标记":       {ReviewID: 1, Round: 1, ItemID: "chk-1", ActorKind: sharedreview.ActorUser, Mark: "ok", Draft: true},
		"Agent缺同步ID": {ReviewID: 1, Round: 1, ItemID: "chk-1", ActorKind: sharedreview.ActorAgent, Mark: sharedreview.MarkApproved},
	}
	for name, row := range invalidCases {
		t.Run("非法_"+name, func(t *testing.T) {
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
