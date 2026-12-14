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
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo/mock_session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo/mock_syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo/mock_syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// TestReviewKinds_GivenTheReviewModule_HasAdaptersInReferenceOrder 四个审阅类型都
// 在同步组里、都有适配器，且顺序满足「被引用者在前」：审阅排在它引用的项目 / Agent /
// 任务之后，动态、对话串、评论排在审阅之后。
func TestReviewKinds_GivenTheReviewModule_HasAdaptersInReferenceOrder(t *testing.T) {
	adapters := defaultAdapters(nil)
	for _, kind := range []string{
		syncwire.KindReview, syncwire.KindReviewActivity,
		syncwire.KindReviewThread, syncwire.KindReviewComment,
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
}

func reviewRow() *review_entity.Review {
	return &review_entity.Review{
		ID: 3, ProjectID: 4,
		Title: "审阅标题", Description: "说明", SourceBranch: "feat/x", BaseBranch: "main",
		OriginKind: sharedreview.OriginSession, OriginAgentID: 5,
		OriginConversation: "conv-origin", OriginTitle: "来源会话",
		OriginDeviceFingerprint: "sha256:origin",
		ReviewerKind:            sharedreview.ActorAgent, ReviewerAgentID: 6,
		ReviewerConversation: "conv-reviewer", ReviewerDeviceFingerprint: "sha256:reviewer",
		HostKind: sharedreview.HostMachine, HostDeviceFingerprint: "sha256:host", HostPath: "/work/tree",
		IssueID: 8, ReviewStatus: sharedreview.StatusPending, Round: 2, HeadSHA: "head-2",
		ApprovedHead: "approved-1", HumanVerdictRound: 1, Createtime: 100, Updatetime: 1700,
		Status:   consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
	}
}

// TestReviewAdapter_Load 上行把四个本机引用（项目 / 来源 Agent / 审阅 Agent / 任务）
// 都翻成同步标识；本地编号 #N、自增 ID 与运行态一律不上行。
func TestReviewAdapter_Load(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Review) = *reviewRow()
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
	agents.EXPECT().Find(gomock.Any(), int64(6)).Return(&agent_entity.Agent{
		ID: 6, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-reviewer"},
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
	assert.Equal(t, "agent-reviewer", p.ReviewerAgentSyncID)
	assert.Equal(t, "issue-1", p.IssueSyncID)
	assert.Equal(t, "conv-origin", p.OriginConversation)
	assert.Equal(t, "conv-reviewer", p.ReviewerConversation)
	assert.Equal(t, "sha256:origin", p.OriginDeviceFingerprint)
	assert.Equal(t, "sha256:host", p.HostDeviceFingerprint)
	assert.Equal(t, "sha256:reviewer", p.ReviewerDeviceFingerprint)
	assert.Equal(t, "/work/tree", p.HostPath)
	assert.Equal(t, sharedreview.StatusPending, p.Status)
	assert.Equal(t, 2, p.Round)
	assert.Equal(t, "head-2", p.HeadSHA)
	assert.Equal(t, 1, p.HumanVerdictRound)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(out.Payload, &raw))
	for _, absent := range []string{"id", "number", "project_id", "origin_agent_id",
		"reviewer_agent_id", "issue_id"} {
		assert.NotContains(t, raw, absent, "载荷里不出现本地自增 ID 或本机编号")
	}
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindReview, out.Payload))
}

// TestReviewAdapter_LoadGivenUnresolvedReferences_KeepsTheirSyncIDs 本机不认识那个
// Agent / 任务时，上行仍然带着源端给的那两个同步标识——否则一次推送就把账号里的
// 引用擦成了空串。
func TestReviewAdapter_LoadGivenUnresolvedReferences_KeepsTheirSyncIDs(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := reviewRow()
			row.OriginAgentID, row.OriginAgentSyncID = 0, "agent-unresolved"
			row.ReviewerAgentID, row.ReviewerAgentSyncID = 9, "agent-reviewer-raw"
			row.IssueID, row.IssueSyncID = 0, "issue-unresolved"
			*dest.(*review_entity.Review) = *row
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-1"},
	}, nil)
	project_repo.RegisterProject(projects)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().Find(gomock.Any(), int64(9)).Return(nil, nil)
	agent_repo.RegisterAgent(agents)
	// 来源 Agent 的本地 ID 是 0：根本不去问 Agent 仓储，直接用原样保留的标识。

	out, err := reviewAdapter{}.load(context.Background(), "review-1")
	require.NoError(t, err)
	var p syncwire.ReviewPayload
	require.NoError(t, json.Unmarshal(out.Payload, &p))
	assert.Equal(t, "agent-unresolved", p.OriginAgentSyncID, "本机不认识它，也要把它原样带上行")
	assert.Equal(t, "agent-reviewer-raw", p.ReviewerAgentSyncID, "本机那一行已经不在，退回原样保留的标识")
	assert.Equal(t, "issue-unresolved", p.IssueSyncID)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindReview, out.Payload))
}

// TestReviewAdapter_RefsWaitsForTheProjectAndKeepsAgentAndIssueSoft 拉取顺序：项目
// 必须先落地（阻塞引用），审阅引用的 Agent 与任务则是软引用——本机不认识也要把审阅
// 落下来，只把同步标识留在本机。
func TestReviewAdapter_RefsWaitsForTheProjectAndKeepsAgentAndIssueSoft(t *testing.T) {
	refs := reviewAdapter{}.refs(&inbound{Kind: syncwire.KindReview, Payload: []byte(
		`{"project_sync_id":"p","origin_agent_sync_id":"a1","reviewer_agent_sync_id":"a2","issue_sync_id":"i"}`)})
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

// TestReviewAdapter_ApplyThenLoadKeepsAnUnresolvedAgent 拉一条指向本机不认识的 Agent
// 的审阅，再把它推回去：两个同步标识原样保留，一次推送不会把引用擦成空串。
func TestReviewAdapter_ApplyThenLoadKeepsAnUnresolvedAgent(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-remote", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	var created *review_entity.Review
	reviews.EXPECT().CreateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Review) error {
			created = row
			row.SyncID = "review-remote"
			return nil
		})
	review_repo.RegisterReview(reviews)

	require.NoError(t, reviewAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReview, SyncID: "review-remote", Version: 3,
		Payload: []byte(`{"project_sync_id":"proj-1","title":"t","source_branch":"feat/x",` +
			`"base_branch":"main","origin_kind":"agent","origin_agent_sync_id":"agent-remote",` +
			`"reviewer_kind":"user","host_kind":"machine","issue_sync_id":"issue-remote",` +
			`"status":"pending","round":1,"head_sha":"h"}`),
	}, map[string]int64{"project:proj-1": 4}))

	require.NotNil(t, created)
	assert.Equal(t, int64(4), created.ProjectID)
	assert.Zero(t, created.OriginAgentID, "本机不认识那个 Agent：本地 ID 留空")
	assert.Equal(t, "agent-remote", created.OriginAgentSyncID, "同步标识必须留在本机")
	assert.Zero(t, created.IssueID)
	assert.Equal(t, "issue-remote", created.IssueSyncID)
	assert.Equal(t, consts.ACTIVE, created.Status)
	assert.Equal(t, sharedreview.StatusPending, created.ReviewStatus)

	// 把刚落下的那一行推回去：载荷里的两个引用与拉下来时逐字相同。
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReview, "review-remote", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Review) = *created
			return true, nil
		})
	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-1"},
	}, nil).AnyTimes()
	project_repo.RegisterProject(projects)
	agent_repo.RegisterAgent(mock_agent_repo.NewMockAgentRepo(ctrl))
	issue_repo.RegisterIssue(mock_issue_repo.NewMockIssueRepo(ctrl))

	out, err := reviewAdapter{}.load(context.Background(), "review-remote")
	require.NoError(t, err)
	var p syncwire.ReviewPayload
	require.NoError(t, json.Unmarshal(out.Payload, &p))
	assert.Equal(t, "agent-remote", p.OriginAgentSyncID)
	assert.Equal(t, "issue-remote", p.IssueSyncID)
}

// TestReviewAdapter_ApplyGivenAnExistingRow_PreservesPayloadTimestamps 更新已有行时
// 走 UpdateFromSync，保留载荷带来的 createtime / updatetime，不被本机时钟覆盖。
func TestReviewAdapter_ApplyGivenAnExistingRow_PreservesPayloadTimestamps(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	existing := reviewRow()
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
			`"base_branch":"main","origin_kind":"user","reviewer_kind":"user","host_kind":"machine",` +
			`"status":"approved","round":3,"head_sha":"h3","createtime":1700000001000,"updatetime":1700000099000}`),
	}, map[string]int64{"project:proj-1": 4}))

	require.NotNil(t, updated)
	assert.Equal(t, sharedreview.StatusApproved, updated.ReviewStatus)
	assert.Equal(t, 3, updated.Round)
	assert.Equal(t, int64(1700000001000), updated.Createtime)
	assert.Equal(t, int64(1700000099000), updated.Updatetime)
	assert.Equal(t, consts.ACTIVE, updated.Status)
}

// TestReviewAdapter_RemoveSoftDeletesTheReviewAndItsChildren 墓碑到达：审阅连同它的
// 动态、对话串、评论在本机一起软删（仓储的 Delete 负责级联）。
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

// TestReviewAdapter_ChildrenListsEveryChildRow 删审阅时它的三类子行凭各自的同步
// 标识一并落墓碑（R6）。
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

	kids, err := reviewAdapter{}.children(context.Background(), "review-1")
	require.NoError(t, err)
	require.Len(t, kids, 3)
	assert.Equal(t, syncwire.KindReviewActivity, kids[0].Kind)
	assert.Equal(t, "act-1", kids[0].SyncID)
	assert.Equal(t, syncwire.KindReviewThread, kids[1].Kind)
	assert.Equal(t, "thread-1", kids[1].SyncID)
	assert.Equal(t, syncwire.KindReviewComment, kids[2].Kind)
	assert.Equal(t, "comment-1", kids[2].SyncID)
}

// TestReviewActivityAdapter_AppendIsTheOnlyLocalWrite 动态仅追加：落一条外来动态时
// 走同步专用的 UpsertFromSync，本地没有任何改一条动态的入口。
func TestReviewActivityAdapter_LoadAndApply(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewActivity, "act-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := &review_entity.Activity{
				ID: 11, ReviewID: 3, Kind: sharedreview.ActivitySubmitted,
				ActorKind: sharedreview.ActorAgent, ActorAgentID: 5, Round: 2, HeadSHA: "h2",
				Verdict: sharedreview.VerdictChanges, CommentCount: 2, Summary: "总体意见",
				At: 1700, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "act-1", SyncUpdatedAt: 1700},
			}
			row.SetCommits([]sharedreview.CommitInfo{{SHA: "c1", Subject: "一刀"}})
			*dest.(*review_entity.Activity) = *row
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().Find(gomock.Any(), int64(3)).Return(&review_entity.Review{
		ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
	}, nil)
	review_repo.RegisterReview(reviews)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().Find(gomock.Any(), int64(5)).Return(&agent_entity.Agent{
		ID: 5, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-1"},
	}, nil)
	agent_repo.RegisterAgent(agents)

	out, err := reviewActivityAdapter{}.load(context.Background(), "act-1")
	require.NoError(t, err)
	var p syncwire.ReviewActivityPayload
	require.NoError(t, json.Unmarshal(out.Payload, &p))
	assert.Equal(t, "review-1", p.ReviewSyncID)
	assert.Equal(t, "agent-1", p.ActorAgentSyncID)
	assert.Equal(t, sharedreview.VerdictChanges, p.Verdict)
	assert.Equal(t, 2, p.CommentCount)
	require.Len(t, p.Commits, 1)
	assert.Equal(t, "c1", p.Commits[0].SHA)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindReviewActivity, out.Payload))
}

func TestReviewActivityAdapter_ApplyGivenNewRowAppends(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewActivity, "act-1", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)
	activities := mock_review_repo.NewMockReviewActivityRepo(ctrl)
	var appended *review_entity.Activity
	activities.EXPECT().Append(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Activity) error {
			appended = row
			row.SyncID = "act-1"
			return nil
		})
	review_repo.RegisterReviewActivity(activities)

	require.NoError(t, reviewActivityAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewActivity, SyncID: "act-1",
		Payload: []byte(`{"review_sync_id":"review-1","kind":"pushed","actor_kind":"user",` +
			`"at":1700,"round":2,"head_sha":"h2","commits":[{"sha":"c1","subject":"一刀"}],"ok":true}`),
	}, map[string]int64{"review:review-1": 3}))

	require.NotNil(t, appended)
	assert.Equal(t, int64(3), appended.ReviewID)
	assert.Equal(t, sharedreview.ActivityPushed, appended.Kind)
	assert.True(t, appended.OK)
	assert.Equal(t, []sharedreview.CommitInfo{{SHA: "c1", Subject: "一刀"}}, appended.Commits())
}

// TestReviewThreadAdapter_ChildrenAreItsComments 删对话串（草稿）时它的评论一并落
// 墓碑。
func TestReviewThreadAdapter_ChildrenAreItsComments(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindReviewThread, "thread-1").Return(int64(12), nil)
	syncstate_repo.RegisterSyncState(state)
	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	comments.EXPECT().ListUntombstonedByThread(gomock.Any(), int64(12)).Return([]*review_entity.Comment{
		{ID: 13, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "comment-1", SyncVersion: 6}},
	}, nil)
	review_repo.RegisterReviewComment(comments)

	kids, err := reviewThreadAdapter{}.children(context.Background(), "thread-1")
	require.NoError(t, err)
	require.Len(t, kids, 1)
	assert.Equal(t, syncwire.KindReviewComment, kids[0].Kind)
	assert.Equal(t, "comment-1", kids[0].SyncID)
}

func TestReviewThreadAdapter_ApplyResolvesTheReview(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewThread, "thread-1", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)
	threads := mock_review_repo.NewMockReviewThreadRepo(ctrl)
	var created *review_entity.Thread
	threads.EXPECT().CreateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Thread) error {
			created = row
			row.SyncID = "thread-1"
			return nil
		})
	review_repo.RegisterReviewThread(threads)

	require.NoError(t, reviewThreadAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewThread, SyncID: "thread-1",
		Payload: []byte(`{"review_sync_id":"review-1","round":2,"path":"a.go","side":"source",` +
			`"start_line":3,"end_line":5,"snippet":"原代码","resolved":false,"draft":true}`),
	}, map[string]int64{"review:review-1": 3}))

	require.NotNil(t, created)
	assert.Equal(t, int64(3), created.ReviewID)
	assert.Equal(t, "a.go", created.Path)
	assert.Equal(t, sharedreview.SideSource, created.Side)
	assert.Equal(t, 3, created.StartLine)
	assert.Equal(t, 5, created.EndLine)
	assert.True(t, created.Draft)
}

// TestReviewCommentAdapter_ApplyGivenTheThreadHasNotArrived_Defers 评论要么等它的
// 对话串、要么等它的整体意见动态：父行不在就暂缓落地（R2a），不写悬空引用。
func TestReviewCommentAdapter_ApplyGivenTheThreadHasNotArrived_Defers(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	syncstate_repo.RegisterSyncState(state)
	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	review_repo.RegisterReviewComment(comments)

	err := reviewCommentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewComment, SyncID: "comment-1",
		Payload: []byte(`{"review_sync_id":"review-1","thread_sync_id":"thread-1",` +
			`"actor_kind":"user","body":"这里要改"}`),
	}, map[string]int64{"review:review-1": 3})
	assert.ErrorIs(t, err, errRefMissing)
}

func TestReviewCommentAdapter_ApplyOnAnActivity(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewComment, "comment-1", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)
	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	var created *review_entity.Comment
	comments.EXPECT().CreateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Comment) error {
			created = row
			row.SyncID = "comment-1"
			return nil
		})
	review_repo.RegisterReviewComment(comments)

	require.NoError(t, reviewCommentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewComment, SyncID: "comment-1",
		Payload: []byte(`{"review_sync_id":"review-1","activity_sync_id":"act-1",` +
			`"actor_kind":"agent","actor_agent_sync_id":"agent-1","body":"同意","createtime":1700}`),
	}, map[string]int64{"review:review-1": 3, "review_activity:act-1": 11, "agent:agent-1": 5}))

	require.NotNil(t, created)
	assert.Equal(t, int64(11), created.ActivityID)
	assert.Zero(t, created.ThreadID)
	assert.Equal(t, int64(5), created.ActorAgentID)
}

// TestReviewLocalCascade_GivenAProjectDelete_SoftDeletesItsReviews 删项目时本机这一
// 侧的连带清理：名下审阅一起软删（它们的墓碑由 children 一并入队）。
func TestReviewLocalCascade_GivenAProjectDelete_SoftDeletesItsReviews(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindProject, "proj-1").Return(int64(4), nil)
	syncstate_repo.RegisterSyncState(state)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().DeleteByProject(gomock.Any(), int64(4)).Return(nil)
	review_repo.RegisterReview(reviews)

	_, err := projectAdapter{}.cascadeLocal(context.Background(), "proj-1")
	require.NoError(t, err)
}

// TestProjectAdapterChildren_DeletingAProjectTakesItsReviewsAndTheirChildren 删项目
// 时入队的子行不只是路径与成员：名下每篇审阅、以及它们的动态 / 对话串 / 评论也要落
// 墓碑，否则 server 与别的机器上会留下一批指向已删项目的活审阅。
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

	kids, err := projectAdapter{}.children(context.Background(), "proj-1")
	require.NoError(t, err)
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReview, LocalID: 3, SyncID: "review-1", Version: 2})
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReviewActivity, LocalID: 11, SyncID: "act-1", Version: 4})
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReviewThread, LocalID: 12, SyncID: "thread-1", Version: 5})
	assert.Contains(t, kids, relatedRow{Kind: syncwire.KindReviewComment, LocalID: 13, SyncID: "comment-1", Version: 6})
}

// TestProjectAdapterDependentsOnClaim_ResendsItsReviews 项目在本机拿到同步标识之前
// 发起过的审阅，载荷里的 project_sync_id 只能是空串（server 上成了孤儿）。认领是它们
// 唯一能被重发的机会。
func TestProjectAdapterDependentsOnClaim_ResendsItsReviews(t *testing.T) {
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
	children := mock_project_repo.NewMockProjectRepo(ctrl)
	children.EXPECT().ListByParent(gomock.Any(), int64(4)).Return(nil, nil)
	project_repo.RegisterProject(children)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().ListUntombstonedByProject(gomock.Any(), int64(4)).Return([]*review_entity.Review{
		{ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1", SyncVersion: 2}},
	}, nil)
	review_repo.RegisterReview(reviews)

	rows, err := projectAdapter{}.dependentsOnClaim(context.Background(), "proj-1")
	require.NoError(t, err)
	assert.Contains(t, rows, relatedRow{Kind: syncwire.KindReview, LocalID: 3, SyncID: "review-1", Version: 2})
}

// TestIssueAdapterLocalCascade_GivenAnIssueDelete_ClearsTheReviewLink 删任务只清掉
// 审阅上的关联，审阅本身留着，并把受影响的审阅返回给同步层以 OpUpdate 入队。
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

// TestReviewThreadLocalCascade_GivenAThreadDelete_SoftDeletesItsComments 删草稿对话串
// 时它的评论在本机一起软删。
func TestReviewThreadLocalCascade_GivenAThreadDelete_SoftDeletesItsComments(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindReviewThread, "thread-1").Return(int64(12), nil)
	syncstate_repo.RegisterSyncState(state)
	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	comments.EXPECT().DeleteByThread(gomock.Any(), int64(12)).Return(nil)
	review_repo.RegisterReviewComment(comments)

	_, err := reviewThreadAdapter{}.cascadeLocal(context.Background(), "thread-1")
	require.NoError(t, err)
}

// localCascadeFake 是「本机删除时连带清理」那条窄口子的最小实现：只记下被通知到的
// 同步标识，并可返回需要以 OpUpdate 重新推回账号的关联行。
type localCascadeFake struct {
	baseAdapter
	kindName string
	cascaded []string
	updated  []relatedRow
	err      error
}

func (f *localCascadeFake) kind() string { return f.kindName }
func (f *localCascadeFake) load(context.Context, string) (*outbound, error) {
	return nil, nil
}
func (f *localCascadeFake) refs(*inbound) []ref { return nil }
func (f *localCascadeFake) apply(context.Context, *inbound, map[string]int64) error {
	return nil
}
func (f *localCascadeFake) remove(context.Context, *inbound) error { return nil }
func (f *localCascadeFake) cascadeLocal(_ context.Context, syncID string) ([]relatedRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.cascaded = append(f.cascaded, syncID)
	return f.updated, nil
}

// TestNotifyLocalChange_GivenADelete_RunsTheLocalCascadeEvenWhenLoggedOut 本机删除的
// 连带清理不属于同步：未登录时也要把审阅软删，否则界面上留着指向已删项目的审阅。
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

// TestReviewAdapter_RoundTrip_ByteEqualJSON_UnknownRefs 空机拉取一条引用了未知
// Agent 与未知任务的审阅后再 load() 出来，JSON 逐字节一致（时间戳、软引用不丢）。
func TestReviewAdapter_RoundTrip_ByteEqualJSON_UnknownRefs(t *testing.T) {
	ctrl := gomock.NewController(t)
	wantPayload, err := json.Marshal(syncwire.ReviewPayload{
		ProjectSyncID:             "proj-1",
		Title:                     "审阅标题",
		Description:               "说明",
		SourceBranch:              "feat/x",
		BaseBranch:                "main",
		OriginKind:                sharedreview.OriginSession,
		OriginAgentSyncID:         "agent-unknown-origin",
		OriginConversation:        "conv-origin",
		OriginTitle:               "来源会话",
		OriginDeviceFingerprint:   "sha256:origin",
		ReviewerKind:              sharedreview.ActorAgent,
		ReviewerAgentSyncID:       "agent-unknown-reviewer",
		ReviewerConversation:      "conv-reviewer",
		ReviewerDeviceFingerprint: "sha256:reviewer",
		HostKind:                  sharedreview.HostMachine,
		HostDeviceFingerprint:     "sha256:host",
		HostPath:                  "/work/tree",
		IssueSyncID:               "issue-unknown",
		Status:                    sharedreview.StatusChanges,
		Round:                     2,
		HeadSHA:                   "head-2",
		ApprovedHead:              "approved-1",
		HumanVerdictRound:         1,
		Createtime:                1700000001000,
		Updatetime:                1700000099000,
	})
	require.NoError(t, err)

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

// TestProjectAdapter_Remove_DeletesReviewsAndChildrenIdempotently 远端项目墓碑到达时，
// 本机同时软删该项目名下的审阅与子行（与审阅各自墓碑幂等）。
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

// TestReviewActivityAdapter_RoundTrip_ByteEqualJSON 空机拉取一条动态再 load()，
// JSON 逐字节一致（含未知 Agent 软引用与提交列表）。
func TestReviewActivityAdapter_RoundTrip_ByteEqualJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	wantPayload, err := json.Marshal(syncwire.ReviewActivityPayload{
		ReviewSyncID:     "review-1",
		Kind:             sharedreview.ActivitySubmitted,
		ActorKind:        sharedreview.ActorAgent,
		ActorAgentSyncID: "agent-unknown",
		At:               1700000050000,
		Round:            2,
		HeadSHA:          "head-2",
		BaseSHA:          "base-1",
		Commits:          []syncwire.ReviewCommitPayload{{SHA: "c1", Subject: "一刀"}},
		Verdict:          sharedreview.VerdictChanges,
		CommentCount:     3,
		Summary:          "请改一下",
		FixAgentSyncID:   "agent-fixer-unknown",
		OK:               true,
	})
	require.NoError(t, err)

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

// TestReviewThreadAdapter_RoundTrip_ByteEqualJSON 空机拉取一条对话串再 load()，
// JSON 逐字节一致（含 createtime / updatetime）。
func TestReviewThreadAdapter_RoundTrip_ByteEqualJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	wantPayload, err := json.Marshal(syncwire.ReviewThreadPayload{
		ReviewSyncID: "review-1",
		Round:        2,
		Path:         "a.go",
		Side:         sharedreview.SideSource,
		StartLine:    3,
		EndLine:      5,
		Snippet:      "原代码",
		Resolved:     false,
		Draft:        true,
		Createtime:   1700000001000,
		Updatetime:   1700000088000,
	})
	require.NoError(t, err)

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
	assert.Equal(t, int64(1700000088000), out.UpdatedAt)
}

// TestReviewCommentAdapter_RoundTrip_ByteEqualJSON 空机拉取一条评论再 load()，
// JSON 逐字节一致（含 createtime 与未知 Agent 软引用）。
func TestReviewCommentAdapter_RoundTrip_ByteEqualJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	wantPayload, err := json.Marshal(syncwire.ReviewCommentPayload{
		ReviewSyncID:     "review-1",
		ThreadSyncID:     "thread-1",
		ActorKind:        sharedreview.ActorAgent,
		ActorAgentSyncID: "agent-unknown",
		Body:             "初稿正文",
		Createtime:       1700000012000,
	})
	require.NoError(t, err)

	var stored *review_entity.Comment
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewComment, "comment-rt", gomock.Any()).Return(false, nil)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewComment, "comment-rt", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Comment) = *stored
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	comments := mock_review_repo.NewMockReviewCommentRepo(ctrl)
	comments.EXPECT().CreateFromSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *review_entity.Comment) error {
			cp := *row
			cp.ID = 13
			stored = &cp
			return nil
		})
	review_repo.RegisterReviewComment(comments)

	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().Find(gomock.Any(), int64(3)).Return(&review_entity.Review{
		ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
	}, nil)
	review_repo.RegisterReview(reviews)
	threads := mock_review_repo.NewMockReviewThreadRepo(ctrl)
	threads.EXPECT().Find(gomock.Any(), int64(12)).Return(&review_entity.Thread{
		ID: 12, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "thread-1"},
	}, nil)
	review_repo.RegisterReviewThread(threads)

	require.NoError(t, reviewCommentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindReviewComment, SyncID: "comment-rt", Payload: wantPayload,
	}, map[string]int64{"review:review-1": 3, "review_thread:thread-1": 12}))

	out, err := reviewCommentAdapter{}.load(context.Background(), "comment-rt")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, string(wantPayload), string(out.Payload))
	assert.Equal(t, int64(1700000012000), out.UpdatedAt)
}

// TestReviewCommentAdapter_ApplyExistingRow_UpdatesChangedBodyAndIgnoresReplay
// 草稿对话串的首条评论可编辑正文：正文有变时落库更新，同版本重放（正文相同）无副作用。
func TestReviewCommentAdapter_ApplyExistingRow_UpdatesChangedBodyAndIgnoresReplay(t *testing.T) {
	t.Run("changed body calls UpdateBody", func(t *testing.T) {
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
		comments.EXPECT().UpdateBody(gomock.Any(), int64(13), "新正文").Return(nil)
		review_repo.RegisterReviewComment(comments)

		require.NoError(t, reviewCommentAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindReviewComment, SyncID: "comment-1",
			Payload: []byte(`{"review_sync_id":"review-1","thread_sync_id":"thread-1",` +
				`"actor_kind":"user","body":"新正文","createtime":1700}`),
		}, map[string]int64{"review:review-1": 3, "review_thread:thread-1": 12}))
	})

	t.Run("same body replay is a no-op", func(t *testing.T) {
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
		review_repo.RegisterReviewComment(comments)

		require.NoError(t, reviewCommentAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindReviewComment, SyncID: "comment-1",
			Payload: []byte(`{"review_sync_id":"review-1","thread_sync_id":"thread-1",` +
				`"actor_kind":"user","body":"旧正文","createtime":1700}`),
		}, map[string]int64{"review:review-1": 3, "review_thread:thread-1": 12}))
	})
}

// TestReviewCommentAdapter_LoadUsesLocalUpdatetime 编辑草稿首条评论后，outbound.UpdatedAt
// 取本地 updatetime（而非只用 createtime）。
func TestReviewCommentAdapter_LoadUsesLocalUpdatetime(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindReviewComment, "comment-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*review_entity.Comment) = review_entity.Comment{
				ID: 13, ReviewID: 3, ThreadID: 12, ActorKind: sharedreview.ActorUser,
				Body: "改后的正文", Createtime: 1700, Updatetime: 2900,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "comment-1"},
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().Find(gomock.Any(), int64(3)).Return(&review_entity.Review{
		ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1"},
	}, nil)
	review_repo.RegisterReview(reviews)
	threads := mock_review_repo.NewMockReviewThreadRepo(ctrl)
	threads.EXPECT().Find(gomock.Any(), int64(12)).Return(&review_entity.Thread{
		ID: 12, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "thread-1"},
	}, nil)
	review_repo.RegisterReviewThread(threads)

	out, err := reviewCommentAdapter{}.load(context.Background(), "comment-1")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, int64(2900), out.UpdatedAt)
}

// TestNotifyLocalChange_GivenALocalIssueDelete_QueuesAffectedReviewsForUpdate 本机删任务
// 清掉审阅的 issue_sync_id 后，受影响的审阅必须以 OpUpdate 入队推上账号；远端任务墓碑
// 到达只清本机，不入队。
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
	var foundIssueDel, foundReviewUpd bool
	for _, item := range h.outbound.rows {
		if item.EntityType == syncwire.KindIssue && item.EntitySyncID == "issue-1" && item.Op == OpDelete {
			foundIssueDel = true
		}
		if item.EntityType == syncwire.KindReview && item.EntitySyncID == "review-1" &&
			item.Op == OpUpdate && item.BaseVersion == 5 {
			foundReviewUpd = true
		}
	}
	assert.True(t, foundIssueDel, "任务本身必须以 OpDelete 入队")
	assert.True(t, foundReviewUpd, "受影响的审阅必须以 OpUpdate 入队，避免账号副本继续指向已删任务")
}

// TestIssueAdapter_Remove_ClearsReviewLinkWithoutQueueing 远端任务墓碑到达时只清本机
// 关联，不向出站队列写任何更新（避免多端互相回推）。
func TestIssueAdapter_Remove_ClearsReviewLinkWithoutQueueing(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindIssue, "issue-1").Return(int64(8), nil)
	syncstate_repo.RegisterSyncState(state)
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().ClearIssueLink(gomock.Any(), int64(8), "issue-1").Return([]*review_entity.Review{
		{ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "review-1", SyncVersion: 5}},
	}, nil)
	review_repo.RegisterReview(reviews)
	issues := mock_issue_repo.NewMockIssueRepo(ctrl)
	issues.EXPECT().Delete(gomock.Any(), int64(8)).Return(nil)
	issue_repo.RegisterIssue(issues)
	// 注册严格无调用预期的出站队列 mock：若 remove 误入队会立即失败。
	queue := mock_syncqueue_repo.NewMockOutboundQueueRepo(ctrl)
	syncqueue_repo.RegisterOutboundQueue(queue)
	links := mock_session_issue_link_repo.NewMockSessionIssueLinkRepo(ctrl)
	links.EXPECT().DeleteByIssue(gomock.Any(), int64(8)).Return(nil)
	session_issue_link_repo.RegisterSessionIssueLink(links)

	require.NoError(t, issueAdapter{}.remove(context.Background(), &inbound{
		Kind: syncwire.KindIssue, SyncID: "issue-1", DeletedAt: 1700,
	}))
}
