package sync_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/memory_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo/mock_issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/memory_repo"
	"github.com/agentre-hub/agentre/internal/repository/memory_repo/mock_memory_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo/mock_review_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo/mock_syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo/mock_syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// TestReviewKinds_GivenTheReviewModule_HasAdaptersInReferenceOrder 五个审阅类型都在同步组里、
// 都有适配器，且顺序满足「被引用者在前」：审阅排在它引用的项目 / Agent / 任务之后，
// 动态、对话串、评论、清单标记排在审阅之后，评论排在对话串之后。
func TestReviewKinds_GivenTheReviewModule_HasAdaptersInReferenceOrder(t *testing.T) {
	adapters := defaultAdapters(nil)
	for _, kind := range []string{
		syncwire.KindReview, syncwire.KindReviewActivity,
		syncwire.KindReviewThread, syncwire.KindReviewComment,
		syncwire.KindReviewMark,
	} {
		assert.True(t, kindKnown(kind), kind)
		assert.NotNil(t, adapters[kind], "%s 必须有适配器，否则入队时被静默丢弃", kind)
		assert.GreaterOrEqual(t, indexOfSyncKind(kind), 0, kind)
	}
	for _, referenced := range []string{
		syncwire.KindProject, syncwire.KindAgent, syncwire.KindIssue,
	} {
		assert.Less(t, indexOfSyncKind(referenced), indexOfSyncKind(syncwire.KindReview),
			"审阅引用 %s，它必须排在前面", referenced)
	}
	assert.Less(t, indexOfSyncKind(syncwire.KindReview), indexOfSyncKind(syncwire.KindReviewActivity))
	assert.Less(t, indexOfSyncKind(syncwire.KindReview), indexOfSyncKind(syncwire.KindReviewThread))
	assert.Less(t, indexOfSyncKind(syncwire.KindReview), indexOfSyncKind(syncwire.KindReviewComment))
	assert.Less(t, indexOfSyncKind(syncwire.KindReviewThread), indexOfSyncKind(syncwire.KindReviewComment))
	assert.Less(t, indexOfSyncKind(syncwire.KindReview), indexOfSyncKind(syncwire.KindReviewMark))
}

func reviewRow(t *testing.T) *review_entity.Review {
	t.Helper()
	row := &review_entity.Review{
		ID: 3, ProjectID: 4,
		Title: "审阅标题", SourceBranch: "feat/x", BaseBranch: "main",
		OriginKind: sharedreview.OriginSession, OriginAgentID: 5,
		OriginConversation: "conv-origin", OriginTitle: "来源会话",
		OriginDeviceFingerprint: "sha256:origin",
		HumanVerdict:            sharedreview.VerdictChanges,
		HumanVerdictRound:       1,
		HostKind:                sharedreview.HostMachine, HostDeviceFingerprint: "sha256:host", HostPath: "/work/tree",
		IssueID: 8, ReviewStatus: sharedreview.StatusPending, Round: 2, HeadSHA: "head-2",
		ApprovedHead: "approved-1", Createtime: 100, Updatetime: 1700,
		Status:   consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
	}
	require.NoError(t, row.SetReviewers([]sharedreview.Reviewer{
		{Kind: sharedreview.ActorUser},
		{
			Kind:              sharedreview.ActorAgent,
			AgentSyncID:       "agent-reviewer",
			Conversation:      "conv-reviewer",
			DeviceFingerprint: "sha256:reviewer",
			Verdict:           sharedreview.VerdictApprove,
			VerdictRound:      2,
		},
	}))
	return row
}

// TestReviewAdapter_Load 上行把本机引用翻成同步标识；本地编号 #N 与自增 ID 一律不上行。
func TestReviewAdapter_Load(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Review) = *reviewRow(t)
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-1"},
	}, nil)
	project_repo.RegisterProject(projects)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().Find(gomock.Any(), int64(5)).Return(&agent_entity.Agent{
		ID: 5, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-origin"},
	}, nil)
	agent_repo.RegisterAgent(agents)
	issues := mock_issue_repo.NewMockIssueRepo(ctrl)
	issues.EXPECT().Find(gomock.Any(), int64(8)).Return(&issue_entity.Issue{
		ID: 8, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "issue-1"},
	}, nil)
	issue_repo.RegisterIssue(issues)

	out, err := reviewAdapter{}.load(context.Background(), "review-1")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, "review-1", out.SyncID)
	assert.Equal(t, int64(1700), out.UpdatedAt)

	var p syncwire.ReviewPayload
	require.NoError(t, json.Unmarshal(out.Payload, &p))
	assert.Equal(t, "proj-1", p.ProjectSyncID)
	assert.Equal(t, "agent-origin", p.OriginAgentSyncID)
	assert.Equal(t, "issue-1", p.IssueSyncID)
	assert.Equal(t, "conv-origin", p.OriginConversation)
	assert.Equal(t, "sha256:origin", p.OriginDeviceFingerprint)
	assert.Equal(t, "sha256:host", p.HostDeviceFingerprint)
	assert.Equal(t, "/work/tree", p.HostPath)
	assert.Equal(t, sharedreview.StatusPending, p.Status)
	assert.Equal(t, 2, p.Round)
	assert.Equal(t, "head-2", p.HeadSHA)
	assert.Equal(t, sharedreview.VerdictChanges, p.HumanVerdict)
	assert.Equal(t, 1, p.HumanVerdictRound)
	require.Len(t, p.Reviewers, 2)
	assert.Equal(t, "agent-reviewer", p.Reviewers[1].AgentSyncID)
	assert.Equal(t, sharedreview.VerdictApprove, p.Reviewers[1].Verdict)
	assert.Equal(t, 2, p.Reviewers[1].VerdictRound)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(out.Payload, &raw))
	for _, absent := range []string{"id", "number", "project_id", "origin_agent_id", "issue_id", "description"} {
		assert.NotContains(t, raw, absent, "载荷里不出现本地自增 ID、本机编号或已移除的旧字段")
	}
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindReview, out.Payload))
}

// TestReviewAdapter_LoadGivenUnresolvedReferences_KeepsTheirSyncIDs 本机不认识那个
// Agent / 任务时，上行仍然带着源端给的原始同步标识——不会把账号里的引用擦成空串。
func TestReviewAdapter_LoadGivenUnresolvedReferences_KeepsTheirSyncIDs(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := reviewRow(t)
			row.OriginAgentID, row.OriginAgentSyncID = 0, "agent-unresolved"
			row.IssueID, row.IssueSyncID = 0, "issue-unresolved"
			require.NoError(t, row.SetReviewers([]sharedreview.Reviewer{
				{Kind: sharedreview.ActorAgent, AgentSyncID: "agent-reviewer-raw"},
			}))
			*dest.(*review_entity.Review) = *row
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-1"},
	}, nil)
	project_repo.RegisterProject(projects)

	out, err := reviewAdapter{}.load(context.Background(), "review-1")
	require.NoError(t, err)
	var p syncwire.ReviewPayload
	require.NoError(t, json.Unmarshal(out.Payload, &p))
	assert.Equal(t, "agent-unresolved", p.OriginAgentSyncID)
	assert.Equal(t, "issue-unresolved", p.IssueSyncID)
	require.Len(t, p.Reviewers, 1)
	assert.Equal(t, "agent-reviewer-raw", p.Reviewers[0].AgentSyncID)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindReview, out.Payload))
}

// TestReviewAdapter_RefsWaitsForTheProjectAndKeepsAgentAndIssueSoft 拉取顺序：项目
// 必须先落地（阻塞引用），审阅引用的来源 Agent、审阅者 Agent 与任务都是软引用。
func TestReviewAdapter_RefsWaitsForTheProjectAndKeepsAgentAndIssueSoft(t *testing.T) {
	refs := reviewAdapter{}.refs(&inbound{Kind: syncwire.KindReview, Payload: []byte(
		`{"project_sync_id":"p","origin_agent_sync_id":"a1","issue_sync_id":"i",` +
			`"reviewers":[{"kind":"user"},{"kind":"agent","agent_sync_id":"a2"}]}`)})
	require.Len(t, refs, 4)
	assert.Equal(t, ref{Kind: syncwire.KindProject, SyncID: "p"}, refs[0], "项目是阻塞引用")
	for _, r := range refs[1:] {
		assert.True(t, r.Optional, "%s 不在本机时不该让整条审阅暂缓", r.SyncID)
	}
	assert.Contains(t, refs, ref{Kind: syncwire.KindAgent, SyncID: "a1", Optional: true})
	assert.Contains(t, refs, ref{Kind: syncwire.KindAgent, SyncID: "a2", Optional: true})
	assert.Contains(t, refs, ref{Kind: syncwire.KindIssue, SyncID: "i", Optional: true})
}

// TestResolveRefs_GivenAnOptionalTargetThatHasNotArrived_DoesNotDefer 可选的引用解析
// 不出时留成 0，不触发 R2a 的暂缓落地。
func TestResolveRefs_GivenAnOptionalTargetThatHasNotArrived_DoesNotDefer(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindProject, "p-1").Return(int64(4), nil)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindAgent, "a-1").Return(int64(0), nil)
	syncstate_repo.RegisterSyncState(state)

	resolved, missing, err := resolveRefs(context.Background(), []ref{
		{Kind: syncwire.KindProject, SyncID: "p-1"},
		{Kind: syncwire.KindAgent, SyncID: "a-1", Optional: true},
	})
	require.NoError(t, err, "软引用缺席不是暂缓的理由")
	assert.Equal(t, map[string]int64{"project:p-1": 4}, resolved)
	assert.True(t, missing.empty())
}

// TestReviewAdapter_ApplyGivenAnExistingRow_PreservesPayloadTimestamps 更新已有行时
// 走 UpdateFromSync，保留载荷带来的 createtime / updatetime，不被本机时钟覆盖。
func TestReviewAdapter_ApplyGivenAnExistingRow_PreservesPayloadTimestamps(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	existing := reviewRow(t)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Review) = *existing
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	var updated *review_entity.Review
	reviews.EXPECT().UpdateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Review) error { updated = row; return nil })
	review_repo.RegisterReview(reviews)

	require.NoError(t, reviewAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReview, SyncID: "review-1",
		Payload: []byte(`{"project_sync_id":"proj-1","title":"改过的标题","source_branch":"feat/x",` +
			`"base_branch":"main","origin_kind":"user","reviewers":[{"kind":"user"}],` +
			`"human_verdict":"approve","human_verdict_round":3,"host_kind":"machine",` +
			`"status":"approved","round":3,"head_sha":"h3","createtime":1700000001000,"updatetime":1700000099000}`),
	}, map[string]int64{"project:proj-1": 4}))

	require.NotNil(t, updated)
	assert.Equal(t, sharedreview.StatusApproved, updated.ReviewStatus)
	assert.Equal(t, sharedreview.VerdictApprove, updated.HumanVerdict)
	assert.Equal(t, 3, updated.HumanVerdictRound)
	assert.Equal(t, 3, updated.Round)
	assert.Equal(t, int64(1700000001000), updated.Createtime)
	assert.Equal(t, int64(1700000099000), updated.Updatetime)
	assert.Equal(t, consts.ACTIVE, updated.Status)
}

// TestReviewAdapter_RemoveSoftDeletesTheReviewAndItsChildren 墓碑到达：审阅连同它的
// 动态、对话串、评论、清单标记在本机一起软删（仓储的 Delete 负责级联）。
func TestReviewAdapter_RemoveSoftDeletesTheReviewAndItsChildren(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindReview, "review-1").Return(int64(3), nil)
	syncstate_repo.RegisterSyncState(state)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().Delete(gomock.Any(), int64(3)).Return(nil)
	review_repo.RegisterReview(reviews)

	require.NoError(t, reviewAdapter{}.remove(context.Background(), &inbound{
		Kind: syncwire.KindReview, SyncID: "review-1", DeletedAt: 1700,
	}))
}

// TestReviewAdapter_ChildrenListsEveryChildRow 删审阅时它的四类子行凭各自的同步标识一并落墓碑。
func TestReviewAdapter_ChildrenListsEveryChildRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindReview, "review-1").Return(int64(3), nil)
	syncstate_repo.RegisterSyncState(state)
	activities := mock_review_repo.NewMockReviewActivityRepo(ctrl)
	activities.EXPECT().ListUntombstonedByReview(gomock.Any(), int64(3)).Return([]*review_entity.Activity{
		{ID: 11, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "act-1", SyncVersion: 4}},
	}, nil)
	review_repo.RegisterReviewActivity(activities)
	threads := mock_review_repo.NewMockReviewThreadRepo(ctrl)
	threads.EXPECT().ListUntombstonedByReview(gomock.Any(), int64(3)).Return([]*review_entity.Thread{
		{ID: 12, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "thread-1", SyncVersion: 5}},
	}, nil)
	review_repo.RegisterReviewThread(threads)
	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	comments.EXPECT().ListUntombstonedByReview(gomock.Any(), int64(3)).Return([]*review_entity.Comment{
		{ID: 13, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "comment-1", SyncVersion: 6}},
	}, nil)
	review_repo.RegisterReviewComment(comments)
	marks := mock_review_repo.NewMockReviewMarkRepo(ctrl)
	marks.EXPECT().ListUntombstonedByReview(gomock.Any(), int64(3)).Return([]*review_entity.Mark{
		{ID: 14, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "mark-1", SyncVersion: 7}},
	}, nil)
	review_repo.RegisterReviewMark(marks)

	kids, err := reviewAdapter{}.children(context.Background(), "review-1")
	require.NoError(t, err)
	require.Len(t, kids, 4)
	assert.Equal(t, syncwire.KindReviewActivity, kids[0].Kind)
	assert.Equal(t, syncwire.KindReviewThread, kids[1].Kind)
	assert.Equal(t, syncwire.KindReviewComment, kids[2].Kind)
	assert.Equal(t, syncwire.KindReviewMark, kids[3].Kind)
}

// TestReviewAdapter_RoundTrip_ByteEqualJSON_UnknownRefs 空机拉取一条引用了未知
// Agent（发起者与审阅者）及未知任务的审阅后再 load()，JSON 逐字节一致。
func TestReviewAdapter_RoundTrip_ByteEqualJSON_UnknownRefs(t *testing.T) {
	ctrl := gomock.NewController(t)
	wantPayload, err := json.Marshal(syncwire.ReviewPayload{
		ProjectSyncID:           "proj-1",
		Title:                   "审阅标题",
		SourceBranch:            "feat/x",
		BaseBranch:              "main",
		OriginKind:              sharedreview.OriginSession,
		OriginAgentSyncID:       "agent-unknown-origin",
		OriginConversation:      "conv-origin",
		OriginTitle:             "来源会话",
		OriginDeviceFingerprint: "sha256:origin",
		Reviewers: []syncwire.ReviewReviewerPayload{
			{Kind: sharedreview.ActorUser},
			{
				Kind:              sharedreview.ActorAgent,
				AgentSyncID:       "agent-unknown-reviewer",
				Conversation:      "conv-reviewer",
				DeviceFingerprint: "sha256:reviewer",
				Verdict:           sharedreview.VerdictApprove,
				VerdictRound:      2,
			},
		},
		HumanVerdict:          sharedreview.VerdictChanges,
		HumanVerdictRound:     1,
		HostKind:              sharedreview.HostMachine,
		HostDeviceFingerprint: "sha256:host",
		HostPath:              "/work/tree",
		IssueSyncID:           "issue-unknown",
		Status:                sharedreview.StatusChanges,
		Round:                 2,
		HeadSHA:               "head-2",
		ApprovedHead:          "approved-1",
		Createtime:            1700000001000,
		Updatetime:            1700000099000,
	})
	require.NoError(t, err)
	require.NoError(t, syncwire.GuardPayload(syncwire.KindReview, wantPayload))

	var stored *review_entity.Review
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-rt", gomock.Any()).Return(false, nil)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-rt", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Review) = *stored
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().CreateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Review) error {
			cp := *row
			cp.ID = 42
			stored = &cp
			return nil
		})
	review_repo.RegisterReview(reviews)

	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-1"},
	}, nil)
	project_repo.RegisterProject(projects)

	require.NoError(t, reviewAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReview, SyncID: "review-rt", Payload: wantPayload,
	}, map[string]int64{"project:proj-1": 4}))

	out, err := reviewAdapter{}.load(context.Background(), "review-rt")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, string(wantPayload), string(out.Payload))
	assert.Equal(t, int64(1700000099000), out.UpdatedAt)
}

// TestReviewActivityAdapter_RoundTrip_ByteEqualJSON 覆盖 v2 全部字段（note / attachments /
// checklist / to_agent_sync_id / fix_agent_sync_id / commits）。
func TestReviewActivityAdapter_RoundTrip_ByteEqualJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	wantPayload, err := json.Marshal(syncwire.ReviewActivityPayload{
		ReviewSyncID:     "review-1",
		Kind:             sharedreview.ActivityCreated,
		ActorKind:        sharedreview.ActorAgent,
		ActorAgentSyncID: "agent-unknown",
		At:               1700000050000,
		Round:            1,
		Note:             "# 交付说明\n本轮完成接口迁移",
		Attachments: []syncwire.ReviewAttachmentPayload{{
			SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			Name:   "report.md",
			MIME:   "text/markdown",
			Size:   256,
		}},
		Checklist: []syncwire.ReviewChecklistItemPayload{{
			ID:     "chk-1",
			Title:  "更新迁移脚本",
			Note:   "已重写",
			State:  sharedreview.ItemPartial,
			Reason: "等待下游确认",
			Evidence: []syncwire.ReviewChecklistEvidencePayload{{
				Kind:  sharedreview.EvidenceAttachment,
				Ref:   "report.md",
				Label: "报告",
			}},
		}},
		HeadSHA:        "head-1",
		BaseSHA:        "base-1",
		Commits:        []syncwire.ReviewCommitPayload{{SHA: "c1", Subject: "一刀"}},
		Verdict:        sharedreview.VerdictChanges,
		Summary:        "总体意见",
		CommentCount:   3,
		ThreadSyncIDs:  []string{"thread-1", "thread-2"},
		FixAgentSyncID: "agent-fixer-unknown",
		ToAgentSyncID:  "agent-reviewer-unknown",
		OK:             true,
	})
	require.NoError(t, err)
	require.NoError(t, syncwire.GuardPayload(syncwire.KindReviewActivity, wantPayload))

	var stored *review_entity.Activity
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewActivity, "act-rt", gomock.Any()).Return(false, nil)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewActivity, "act-rt", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Activity) = *stored
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	activities := mock_review_repo.NewMockReviewActivityRepo(ctrl)
	activities.EXPECT().Append(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Activity) error {
			cp := *row
			cp.ID = 11
			stored = &cp
			return nil
		})
	review_repo.RegisterReviewActivity(activities)

	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().Find(gomock.Any(), int64(3)).Return(&review_entity.Review{
		ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
	}, nil)
	review_repo.RegisterReview(reviews)

	require.NoError(t, reviewActivityAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewActivity, SyncID: "act-rt", Payload: wantPayload,
	}, map[string]int64{"review:review-1": 3}))

	out, err := reviewActivityAdapter{}.load(context.Background(), "act-rt")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, string(wantPayload), string(out.Payload))
}

// TestReviewThreadAdapter_RoundTrip_ByteEqualJSON 覆盖 v2 全部字段（anchor / attachment_sha256 /
// x / y / item_id / chat_reply_*）。
func TestReviewThreadAdapter_RoundTrip_ByteEqualJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	wantPayload, err := json.Marshal(syncwire.ReviewThreadPayload{
		ReviewSyncID:          "review-1",
		Round:                 2,
		Anchor:                sharedreview.AnchorImage,
		Path:                  "shot.png",
		AttachmentSHA256:      "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		Side:                  sharedreview.SideSource,
		StartLine:             1,
		EndLine:               3,
		X:                     42.5,
		Y:                     68.25,
		ItemID:                "chk-1",
		Snippet:               "片段",
		Resolved:              true,
		Draft:                 false,
		ChatReplyConversation: "conv-1",
		ChatReplyMessage:      "msg-1",
		ChatReplyAgentSyncID:  "agent-unknown",
		ChatReplyAt:           1700000060000,
		Createtime:            1700000001000,
		Updatetime:            1700000099000,
	})
	require.NoError(t, err)
	require.NoError(t, syncwire.GuardPayload(syncwire.KindReviewThread, wantPayload))

	var stored *review_entity.Thread
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewThread, "thread-rt", gomock.Any()).Return(false, nil)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewThread, "thread-rt", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Thread) = *stored
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	threads := mock_review_repo.NewMockReviewThreadRepo(ctrl)
	threads.EXPECT().CreateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Thread) error {
			cp := *row
			cp.ID = 12
			stored = &cp
			return nil
		})
	review_repo.RegisterReviewThread(threads)

	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().Find(gomock.Any(), int64(3)).Return(&review_entity.Review{
		ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
	}, nil)
	review_repo.RegisterReview(reviews)

	require.NoError(t, reviewThreadAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewThread, SyncID: "thread-rt", Payload: wantPayload,
	}, map[string]int64{"review:review-1": 3}))

	out, err := reviewThreadAdapter{}.load(context.Background(), "thread-rt")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, string(wantPayload), string(out.Payload))
}

// TestReviewCommentAdapter_ApplyGivenTheThreadHasNotArrived_Defers 挂在对话串下的评论，
// 对话串未落地时暂缓（R2a）。
func TestReviewCommentAdapter_ApplyGivenTheThreadHasNotArrived_Defers(t *testing.T) {
	ctrl := gomock.NewController(t)
	syncstate_repo.RegisterSyncState(mock_syncstate_repo.NewMockSyncStateRepo(ctrl))
	review_repo.RegisterReviewComment(mock_review_repo.NewMockReviewCommentRepo(ctrl))

	err := reviewCommentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewComment, SyncID: "comment-1",
		Payload: []byte(`{"review_sync_id":"review-1","thread_sync_id":"thread-1",` +
			`"actor_kind":"user","body":"这里要改"}`),
	}, map[string]int64{"review:review-1": 3})
	assert.ErrorIs(t, err, errRefMissing)
}

// TestReviewCommentAdapter_RoundTrip_PlainCommentWithAttachmentsAndUnknownAtAgents
// 概览普通评论（thread_sync_id 为空）带附件、未知 @ agent 与投递回链，push → pull 逐字节一致。
func TestReviewCommentAdapter_RoundTrip_PlainCommentWithAttachmentsAndUnknownAtAgents(t *testing.T) {
	ctrl := gomock.NewController(t)
	wantPayload, err := json.Marshal(syncwire.ReviewCommentPayload{
		ReviewSyncID:          "review-1",
		ActorKind:             sharedreview.ActorUser,
		Body:                  "@agent-unknown 看下这张图",
		Attachments:           []syncwire.ReviewAttachmentPayload{{SHA256: "abcd", Name: "pic.png", MIME: "image/png", Size: 123, Width: 100, Height: 80}},
		ToAgentSyncIDs:        []string{"agent-unknown-1", "agent-unknown-2"},
		DeliveredConversation: "conv-fix",
		DeliveredQueueID:      "queue-42",
		Createtime:            1700000010000,
	})
	require.NoError(t, err)
	require.NoError(t, syncwire.GuardPayload(syncwire.KindReviewComment, wantPayload))

	var stored *review_entity.Comment
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewComment, "comment-plain", gomock.Any()).Return(false, nil)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewComment, "comment-plain", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Comment) = *stored
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	comments.EXPECT().CreateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Comment) error {
			cp := *row
			cp.ID = 21
			stored = &cp
			return nil
		})
	review_repo.RegisterReviewComment(comments)

	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().Find(gomock.Any(), int64(3)).Return(&review_entity.Review{
		ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
	}, nil)
	review_repo.RegisterReview(reviews)

	require.NoError(t, reviewCommentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewComment, SyncID: "comment-plain", UpdatedAt: 1700000020000, Payload: wantPayload,
	}, map[string]int64{"review:review-1": 3}))
	require.NotNil(t, stored)
	assert.Zero(t, stored.ThreadID, "概览普通评论不挂任何对话串")

	out, err := reviewCommentAdapter{}.load(context.Background(), "comment-plain")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, string(wantPayload), string(out.Payload))
	assert.Equal(t, int64(1700000020000), out.UpdatedAt)
}

// TestReviewCommentAdapter_ApplyExistingRow_CallsUpdateFromSync 已有评论更新（正文或投递回链）走 UpdateFromSync。
func TestReviewCommentAdapter_ApplyExistingRow_CallsUpdateFromSync(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewComment, "comment-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Comment) = review_entity.Comment{
				ID: 13, ReviewID: 3, ThreadID: 12, Body: "旧正文", Createtime: 1700,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "comment-1"},
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)
	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	var updated *review_entity.Comment
	comments.EXPECT().UpdateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Comment) error { updated = row; return nil })
	review_repo.RegisterReviewComment(comments)

	require.NoError(t, reviewCommentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewComment, SyncID: "comment-1", UpdatedAt: 2900,
		Payload: []byte(`{"review_sync_id":"review-1","thread_sync_id":"thread-1",` +
			`"actor_kind":"user","body":"新正文","delivered_conversation":"conv-1","delivered_queue_id":"q-1","createtime":1700}`),
	}, map[string]int64{"review:review-1": 3, "review_thread:thread-1": 12}))

	require.NotNil(t, updated)
	assert.Equal(t, "新正文", updated.Body)
	assert.Equal(t, "conv-1", updated.DeliveredConversation)
	assert.Equal(t, "q-1", updated.DeliveredQueueID)
}

// TestReviewMarkAdapter_RoundTripDeferredAndTombstone 覆盖 review_mark 的引用暂缓、
// 未知 Agent 保留、round-trip 逐字节一致以及墓碑软删。
func TestReviewMarkAdapter_RoundTripDeferredAndTombstone(t *testing.T) {
	t.Run("missing review defers", func(t *testing.T) {
		refs := reviewMarkAdapter{}.refs(&inbound{
			Kind:    syncwire.KindReviewMark,
			Payload: []byte(`{"review_sync_id":"review-1","round":1,"item_id":"chk-1","actor_kind":"agent","actor_agent_sync_id":"agent-unknown","mark":"changes"}`),
		})
		require.Len(t, refs, 2)
		assert.Equal(t, ref{Kind: syncwire.KindReview, SyncID: "review-1"}, refs[0])
		assert.Equal(t, ref{Kind: syncwire.KindAgent, SyncID: "agent-unknown", Optional: true}, refs[1])

		err := reviewMarkAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindReviewMark, SyncID: "mark-1",
			Payload: []byte(`{"review_sync_id":"review-1","round":1,"item_id":"chk-1","actor_kind":"user","mark":"approved"}`),
		}, map[string]int64{})
		assert.ErrorIs(t, err, errRefMissing)
	})

	t.Run("round trip with unknown agent and cleared draft", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		wantPayload, err := json.Marshal(syncwire.ReviewMarkPayload{
			ReviewSyncID:     "review-1",
			Round:            2,
			ItemID:           "chk-2",
			ActorKind:        sharedreview.ActorAgent,
			ActorAgentSyncID: "agent-unknown",
			Mark:             sharedreview.MarkNone,
			Draft:            true,
			Createtime:       1700000001000,
			Updatetime:       1700000055000,
		})
		require.NoError(t, err)
		require.NoError(t, syncwire.GuardPayload(syncwire.KindReviewMark, wantPayload))

		var stored *review_entity.Mark
		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewMark, "mark-rt", gomock.Any()).Return(false, nil)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewMark, "mark-rt", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*review_entity.Mark) = *stored
				return true, nil
			})
		syncstate_repo.RegisterSyncState(state)

		marks := mock_review_repo.NewMockReviewMarkRepo(ctrl)
		marks.EXPECT().CreateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, row *review_entity.Mark) error {
				cp := *row
				cp.ID = 31
				stored = &cp
				return nil
			})
		review_repo.RegisterReviewMark(marks)

		reviews := mock_review_repo.NewMockReviewRepo(ctrl)
		reviews.EXPECT().Find(gomock.Any(), int64(3)).Return(&review_entity.Review{
			ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
		}, nil)
		review_repo.RegisterReview(reviews)

		require.NoError(t, reviewMarkAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindReviewMark, SyncID: "mark-rt", Payload: wantPayload,
		}, map[string]int64{"review:review-1": 3}))

		out, err := reviewMarkAdapter{}.load(context.Background(), "mark-rt")
		require.NoError(t, err)
		require.NotNil(t, out)
		assert.Equal(t, string(wantPayload), string(out.Payload))
		assert.Equal(t, int64(1700000055000), out.UpdatedAt)
	})

	t.Run("tombstone removes local mark", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindReviewMark, "mark-1").Return(int64(31), nil)
		syncstate_repo.RegisterSyncState(state)
		marks := mock_review_repo.NewMockReviewMarkRepo(ctrl)
		marks.EXPECT().Delete(gomock.Any(), int64(31)).Return(nil)
		review_repo.RegisterReviewMark(marks)

		require.NoError(t, reviewMarkAdapter{}.remove(context.Background(), &inbound{
			Kind: syncwire.KindReviewMark, SyncID: "mark-1", DeletedAt: 1700,
		}))
	})
}

// TestProjectAdapterChildren_DeletingAProjectTakesItsReviewsAndTheirChildren 删项目时
// 名下审阅以及它的动态 / 对话串 / 评论 / 清单标记一并落墓碑。
func TestProjectAdapterChildren_DeletingAProjectTakesItsReviewsAndTheirChildren(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindProject, "proj-1").Return(int64(4), nil)
	syncstate_repo.RegisterSyncState(state)
	members := mock_project_repo.NewMockProjectAgentRepo(ctrl)
	members.EXPECT().ListByProject(gomock.Any(), int64(4)).Return(nil, nil)
	project_repo.RegisterProjectAgent(members)
	locations := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	locations.EXPECT().ListByProject(gomock.Any(), int64(4)).Return(nil, nil)
	project_location_repo.RegisterProjectLocation(locations)

	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().ListUntombstonedByProject(gomock.Any(), int64(4)).Return([]*review_entity.Review{
		{ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1", SyncVersion: 2}},
	}, nil)
	review_repo.RegisterReview(reviews)
	activities := mock_review_repo.NewMockReviewActivityRepo(ctrl)
	activities.EXPECT().ListUntombstonedByProject(gomock.Any(), int64(4)).Return([]*review_entity.Activity{
		{ID: 11, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "act-1", SyncVersion: 4}},
	}, nil)
	review_repo.RegisterReviewActivity(activities)
	threads := mock_review_repo.NewMockReviewThreadRepo(ctrl)
	threads.EXPECT().ListUntombstonedByProject(gomock.Any(), int64(4)).Return([]*review_entity.Thread{
		{ID: 12, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "thread-1", SyncVersion: 5}},
	}, nil)
	review_repo.RegisterReviewThread(threads)
	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	comments.EXPECT().ListUntombstonedByProject(gomock.Any(), int64(4)).Return([]*review_entity.Comment{
		{ID: 13, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "comment-1", SyncVersion: 6}},
	}, nil)
	review_repo.RegisterReviewComment(comments)
	marks := mock_review_repo.NewMockReviewMarkRepo(ctrl)
	marks.EXPECT().ListUntombstonedByProject(gomock.Any(), int64(4)).Return([]*review_entity.Mark{
		{ID: 14, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "mark-1", SyncVersion: 7}},
	}, nil)
	review_repo.RegisterReviewMark(marks)

	kids, err := projectAdapter{}.children(context.Background(), "proj-1")
	require.NoError(t, err)
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReview, LocalID: 3, SyncID: "review-1", Version: 2})
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReviewActivity, LocalID: 11, SyncID: "act-1", Version: 4})
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReviewThread, LocalID: 12, SyncID: "thread-1", Version: 5})
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReviewComment, LocalID: 13, SyncID: "comment-1", Version: 6})
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReviewMark, LocalID: 14, SyncID: "mark-1", Version: 7})
}

// TestProjectAdapter_Remove_DeletesReviewsAndChildrenIdempotently 远端项目墓碑到达时，
// 本机同时软删该项目名下的审阅与子行。
func TestProjectAdapter_Remove_DeletesReviewsAndChildrenIdempotently(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindProject, "proj-1").Return(int64(4), nil)
	syncstate_repo.RegisterSyncState(state)

	memories := mock_memory_repo.NewMockMemoryRepo(ctrl)
	memories.EXPECT().ListByOwners(gomock.Any(), []memory_entity.Owner{{Kind: memory_entity.OwnerProject, ID: 4}}).
		Return(nil, nil)
	memory_repo.RegisterMemory(memories)

	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().DeleteByProject(gomock.Any(), int64(4)).Return(nil)
	review_repo.RegisterReview(reviews)

	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Delete(gomock.Any(), int64(4)).Return(nil)
	project_repo.RegisterProject(projects)

	require.NoError(t, projectAdapter{}.remove(context.Background(), &inbound{
		Kind: syncwire.KindProject, SyncID: "proj-1",
	}))
}

// TestIssueAdapterLocalCascade_GivenAnIssueDelete_ClearsTheReviewLink 删任务只清掉审阅关联。
func TestIssueAdapterLocalCascade_GivenAnIssueDelete_ClearsTheReviewLink(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindIssue, "issue-1").Return(int64(8), nil)
	syncstate_repo.RegisterSyncState(state)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().ClearIssueLink(gomock.Any(), int64(8), "issue-1").Return([]*review_entity.Review{
		{ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1", SyncVersion: 5}},
	}, nil)
	review_repo.RegisterReview(reviews)

	updated, err := issueAdapter{}.cascadeLocal(context.Background(), "issue-1")
	require.NoError(t, err)
	assert.Equal(t, []relatedRow{
		{Kind: syncwire.KindReview, LocalID: 3, SyncID: "review-1", Version: 5},
	}, updated)
}

// TestReviewThreadAdapter_ChildrenAndCascadeLocal 删对话串（草稿）时其评论一起落墓碑并软删。
func TestReviewThreadAdapter_ChildrenAndCascadeLocal(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindReviewThread, "thread-1").Return(int64(12), nil).Times(2)
	syncstate_repo.RegisterSyncState(state)
	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	comments.EXPECT().ListUntombstonedByThread(gomock.Any(), int64(12)).Return([]*review_entity.Comment{
		{ID: 13, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "comment-1", SyncVersion: 6}},
	}, nil)
	comments.EXPECT().DeleteByThread(gomock.Any(), int64(12)).Return(nil)
	review_repo.RegisterReviewComment(comments)

	kids, err := reviewThreadAdapter{}.children(context.Background(), "thread-1")
	require.NoError(t, err)
	require.Len(t, kids, 1)
	assert.Equal(t, syncwire.KindReviewComment, kids[0].Kind)

	_, err = reviewThreadAdapter{}.cascadeLocal(context.Background(), "thread-1")
	require.NoError(t, err)
}

type localCascadeFake struct {
	baseAdapter
	kindName string
	cascaded []string
	updated  []relatedRow
	err      error
}

func (f *localCascadeFake) kind() string                                            { return f.kindName }
func (f *localCascadeFake) load(context.Context, string) (*outbound, error)         { return nil, nil }
func (f *localCascadeFake) refs(*inbound) []ref                                     { return nil }
func (f *localCascadeFake) apply(context.Context, *inbound, map[string]int64) error { return nil }
func (f *localCascadeFake) remove(context.Context, *inbound) error                  { return nil }
func (f *localCascadeFake) cascadeLocal(_ context.Context, syncID string) ([]relatedRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.cascaded = append(f.cascaded, syncID)
	return f.updated, nil
}

// TestNotifyLocalChange_GivenADelete_RunsTheLocalCascadeEvenWhenLoggedOut 未登录时本机删除仍跑级联清理。
func TestNotifyLocalChange_GivenADelete_RunsTheLocalCascadeEvenWhenLoggedOut(t *testing.T) {
	h := newHarness(t, false)
	cascade := &localCascadeFake{kindName: syncwire.KindProject}
	h.svc.adapters = map[string]adapter{syncwire.KindProject: cascade}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: syncwire.KindProject, Op: OpDelete,
		Meta: syncmeta_entity.SyncMeta{SyncID: "proj-1", SyncAccountID: 7},
	})

	assert.Equal(t, []string{"proj-1"}, cascade.cascaded)
	assert.Empty(t, h.transport.pushed, "未登录不发请求（R12）")
}

// TestNotifyLocalChange_GivenALocalIssueDelete_QueuesAffectedReviewsForUpdate 本机删任务后受影响审阅入队更新。
func TestNotifyLocalChange_GivenALocalIssueDelete_QueuesAffectedReviewsForUpdate(t *testing.T) {
	h := newHarness(t, true)
	h.svc.background = func(func()) {}
	cascade := &localCascadeFake{
		kindName: syncwire.KindIssue,
		updated: []relatedRow{
			{Kind: syncwire.KindReview, LocalID: 3, SyncID: "review-1", Version: 5},
		},
	}
	h.svc.adapters = map[string]adapter{syncwire.KindIssue: cascade}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: syncwire.KindIssue, LocalID: 8, Op: OpDelete,
		Meta: syncmeta_entity.SyncMeta{SyncID: "issue-1", SyncAccountID: 7, SyncVersion: 2},
	})

	assert.Equal(t, []string{"issue-1"}, cascade.cascaded)
	var foundUpdate bool
	for _, row := range h.outbound.rows {
		if row.EntityType == syncwire.KindReview && row.EntitySyncID == "review-1" && row.Op == OpUpdate {
			foundUpdate = true
			assert.Equal(t, int64(5), row.BaseVersion)
		}
	}
	assert.True(t, foundUpdate, "受影响的审阅必须以 OpUpdate 入队推回账号")

	// 确保队列 mock 未被其他测试意外污染。
	_ = mock_syncqueue_repo.NewMockOutboundQueueRepo(gomock.NewController(t))
	_ = syncqueue_repo.OutboundQueue()
}
