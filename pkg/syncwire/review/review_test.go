package review_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func userActor() review.Actor { return review.Actor{Kind: review.ActorUser} }
func agentActor() review.Actor {
	return review.Actor{Kind: review.ActorAgent, AgentSyncID: "agent-rev"}
}

func baseReview(status string) review.Review {
	return review.Review{
		SyncID:              "01JABCDEF1234567890",
		ProjectSyncID:       "proj-1",
		Title:               "重构状态机",
		SourceBranch:        "feat/fsm",
		BaseBranch:          "main",
		OriginKind:          review.OriginSession,
		OriginAgentSyncID:   "agent-dev",
		OriginConversation:  "conv-1",
		ReviewerKind:        review.ActorAgent,
		ReviewerAgentSyncID: "agent-rev",
		HostKind:            review.HostMachine,
		Status:              status,
		Round:               1,
		HeadSHA:             "sha-r1",
		Createtime:          1000,
		Updatetime:          1000,
	}
}

func TestCreate(t *testing.T) {
	t.Parallel()

	commits := []review.CommitInfo{{SHA: "sha-r1", Subject: "init fsm"}}
	validIn := func() review.CreateInput {
		return review.CreateInput{
			SyncID:             "01JABCDEF1234567890",
			ProjectSyncID:      "proj-1",
			Title:              "重构状态机",
			Description:        "说明",
			SourceBranch:       "feat/fsm",
			BaseBranch:         "main",
			OriginKind:         review.OriginSession,
			OriginAgentSyncID:  "agent-dev",
			OriginConversation: "conv-1",
			ReviewerKind:       review.ActorUser,
			HostKind:           review.HostMachine,
			Actor:              userActor(),
			HeadSHA:            "sha-r1",
			BaseSHA:            "sha-base",
			Commits:            commits,
		}
	}

	t.Run("Given valid branch with commits, When Create, Then round 1 pending and created activity", func(t *testing.T) {
		t.Parallel()
		snap, acts, err := review.Create(2000, validIn())
		require.NoError(t, err)
		assert.Equal(t, review.StatusPending, snap.Review.Status)
		assert.Equal(t, 1, snap.Review.Round)
		assert.Equal(t, "sha-r1", snap.Review.HeadSHA)
		assert.Equal(t, int64(2000), snap.Review.Createtime)
		assert.Equal(t, int64(2000), snap.Review.Updatetime)

		require.Len(t, acts, 1)
		assert.Equal(t, review.ActivityCreated, acts[0].Kind)
		assert.Equal(t, 1, acts[0].Round)
		assert.Equal(t, "sha-r1", acts[0].HeadSHA)
		assert.Equal(t, "sha-base", acts[0].BaseSHA)
		assert.Equal(t, commits, acts[0].Commits)
	})

	t.Run("Given agent reviewer without agent sync id, When Create, Then invalid_input", func(t *testing.T) {
		t.Parallel()
		in := validIn()
		in.ReviewerKind = review.ActorAgent
		in.ReviewerAgentSyncID = ""
		_, _, err := review.Create(2000, in)
		assertReviewError(t, err, review.ErrInvalidInput)
	})

	cases := []struct {
		name   string
		mutate func(*review.CreateInput)
		want   *review.Error
	}{
		{
			name:   "source equals base branch",
			mutate: func(in *review.CreateInput) { in.SourceBranch = "main" },
			want:   review.ErrNothingToReview,
		},
		{
			name:   "no commits",
			mutate: func(in *review.CreateInput) { in.Commits = nil },
			want:   review.ErrNothingToReview,
		},
		{
			name:   "head equals base sha",
			mutate: func(in *review.CreateInput) { in.HeadSHA = "sha-base" },
			want:   review.ErrNothingToReview,
		},
		{
			name:   "empty head sha",
			mutate: func(in *review.CreateInput) { in.HeadSHA = "" },
			want:   review.ErrNothingToReview,
		},
		{
			name:   "empty title",
			mutate: func(in *review.CreateInput) { in.Title = "   " },
			want:   review.ErrInvalidInput,
		},
		{
			name:   "empty source branch",
			mutate: func(in *review.CreateInput) { in.SourceBranch = "" },
			want:   review.ErrInvalidInput,
		},
		{
			name:   "invalid host kind",
			mutate: func(in *review.CreateInput) { in.HostKind = "unknown" },
			want:   review.ErrInvalidInput,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := validIn()
			tc.mutate(&in)
			_, _, err := review.Create(2000, in)
			assertReviewError(t, err, tc.want)
		})
	}
}

func TestSubmit_TableAllStatusesAndActors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name               string
		setup              func() review.Review
		actor              review.Actor
		verdict            string
		summary            string
		drafts             int
		fixAgent           string
		wantErr            *review.Error
		wantStatus         string
		wantApprovedHead   string
		wantHumanVerdictRd int
	}{
		// ── User in pending ──
		{
			name: "user approves pending (assigned to user)",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.ReviewerKind = review.ActorUser
				r.ReviewerAgentSyncID = ""
				return r
			},
			actor:              userActor(),
			verdict:            review.VerdictApprove,
			wantStatus:         review.StatusApproved,
			wantApprovedHead:   "sha-r1",
			wantHumanVerdictRd: 1,
		},
		{
			name: "user approves pending even when reviewer is agent",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.ReviewerKind = review.ActorAgent
				r.ReviewerAgentSyncID = "agent-rev"
				return r
			},
			actor:              userActor(),
			verdict:            review.VerdictApprove,
			wantStatus:         review.StatusApproved,
			wantApprovedHead:   "sha-r1",
			wantHumanVerdictRd: 1,
		},
		{
			name:               "user requests changes in pending with summary only",
			setup:              func() review.Review { return baseReview(review.StatusPending) },
			actor:              userActor(),
			verdict:            review.VerdictChanges,
			summary:            "请补充单测",
			wantStatus:         review.StatusChanges,
			wantHumanVerdictRd: 1,
		},
		{
			name:               "user requests changes in pending with draft only",
			setup:              func() review.Review { return baseReview(review.StatusPending) },
			actor:              userActor(),
			verdict:            review.VerdictChanges,
			drafts:             2,
			wantStatus:         review.StatusChanges,
			wantHumanVerdictRd: 1,
		},
		{
			name:    "user requests changes without draft or summary",
			setup:   func() review.Review { return baseReview(review.StatusPending) },
			actor:   userActor(),
			verdict: review.VerdictChanges,
			summary: "   ",
			drafts:  0,
			wantErr: review.ErrNeedsContent,
		},
		{
			name: "user requests changes without origin session/agent and without fixAgent",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.OriginKind = review.OriginUser
				r.OriginConversation = ""
				r.OriginAgentSyncID = ""
				return r
			},
			actor:   userActor(),
			verdict: review.VerdictChanges,
			summary: "修一下",
			wantErr: review.ErrNeedsFixer,
		},
		{
			name: "user requests changes without origin session/agent but with fixAgent",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.OriginKind = review.OriginUser
				r.OriginConversation = ""
				r.OriginAgentSyncID = ""
				return r
			},
			actor:              userActor(),
			verdict:            review.VerdictChanges,
			summary:            "修一下",
			fixAgent:           "agent-fix",
			wantStatus:         review.StatusChanges,
			wantHumanVerdictRd: 1,
		},

		// ── User in changes ──
		{
			name:               "user requests additional changes in changes",
			setup:              func() review.Review { return baseReview(review.StatusChanges) },
			actor:              userActor(),
			verdict:            review.VerdictChanges,
			summary:            "再补一条",
			wantStatus:         review.StatusChanges,
			wantHumanVerdictRd: 1,
		},
		{
			name:               "user approves from changes",
			setup:              func() review.Review { return baseReview(review.StatusChanges) },
			actor:              userActor(),
			verdict:            review.VerdictApprove,
			wantStatus:         review.StatusApproved,
			wantApprovedHead:   "sha-r1",
			wantHumanVerdictRd: 1,
		},

		// ── User in approved ──
		{
			name: "user changes mind from approved to changes",
			setup: func() review.Review {
				r := baseReview(review.StatusApproved)
				r.ApprovedHead = "sha-r1"
				return r
			},
			actor:              userActor(),
			verdict:            review.VerdictChanges,
			summary:            "发现漏了个边界",
			wantStatus:         review.StatusChanges,
			wantApprovedHead:   "",
			wantHumanVerdictRd: 1,
		},
		{
			name: "user cannot approve again when already approved",
			setup: func() review.Review {
				r := baseReview(review.StatusApproved)
				r.ApprovedHead = "sha-r1"
				return r
			},
			actor:   userActor(),
			verdict: review.VerdictApprove,
			wantErr: review.ErrWrongStatus,
		},

		// ── User in merged / closed ──
		{
			name:    "user cannot submit in merged",
			setup:   func() review.Review { return baseReview(review.StatusMerged) },
			actor:   userActor(),
			verdict: review.VerdictChanges,
			summary: "too late",
			wantErr: review.ErrNotOpen,
		},
		{
			name:    "user cannot submit in closed",
			setup:   func() review.Review { return baseReview(review.StatusClosed) },
			actor:   userActor(),
			verdict: review.VerdictApprove,
			wantErr: review.ErrNotOpen,
		},

		// ── Agent in pending (no human verdict in this round) ──
		{
			name:             "agent approves pending when user has not given verdict in round",
			setup:            func() review.Review { return baseReview(review.StatusPending) },
			actor:            agentActor(),
			verdict:          review.VerdictApprove,
			wantStatus:       review.StatusApproved,
			wantApprovedHead: "sha-r1",
		},
		{
			name:       "agent requests changes in pending when user has not given verdict in round",
			setup:      func() review.Review { return baseReview(review.StatusPending) },
			actor:      agentActor(),
			verdict:    review.VerdictChanges,
			summary:    "缺少错误处理",
			wantStatus: review.StatusChanges,
		},
		{
			name: "agent requests changes in pending without origin or fixAgent",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.OriginConversation = ""
				r.OriginAgentSyncID = ""
				return r
			},
			actor:   agentActor(),
			verdict: review.VerdictChanges,
			summary: "缺少错误处理",
			wantErr: review.ErrNeedsFixer,
		},

		// ── 只有被指定的审阅 agent 能给结论 ──
		{
			name: "agent that is not the assigned reviewer cannot submit",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.ReviewerAgentSyncID = "agent-other"
				return r
			},
			actor:   agentActor(),
			verdict: review.VerdictApprove,
			wantErr: review.ErrNotReviewer,
		},
		{
			name: "agent cannot submit when the reviewer is the user",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.ReviewerKind = review.ActorUser
				r.ReviewerAgentSyncID = ""
				return r
			},
			actor:   review.Actor{Kind: review.ActorAgent, AgentSyncID: "agent-dev"},
			verdict: review.VerdictApprove,
			wantErr: review.ErrNotReviewer,
		},

		// ── Agent in pending AFTER human verdict in same round ──
		{
			name: "agent approves pending after user gave verdict in same round: recorded without changing status",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.HumanVerdictRound = 1
				return r
			},
			actor:              agentActor(),
			verdict:            review.VerdictApprove,
			wantStatus:         review.StatusPending,
			wantApprovedHead:   "",
			wantHumanVerdictRd: 1,
		},
		{
			name: "agent requests changes in pending after user gave verdict in same round: recorded without changing status",
			setup: func() review.Review {
				r := baseReview(review.StatusPending)
				r.HumanVerdictRound = 1
				return r
			},
			actor:              agentActor(),
			verdict:            review.VerdictChanges,
			summary:            "补充意见",
			wantStatus:         review.StatusPending,
			wantHumanVerdictRd: 1,
		},

		// ── Agent in changes / approved: recorded without changing status ──
		{
			name: "agent approves in changes: recorded without changing status",
			setup: func() review.Review {
				r := baseReview(review.StatusChanges)
				r.HumanVerdictRound = 1
				return r
			},
			actor:              agentActor(),
			verdict:            review.VerdictApprove,
			wantStatus:         review.StatusChanges,
			wantHumanVerdictRd: 1,
		},
		{
			name: "agent requests changes in approved: recorded without changing status or approved_head",
			setup: func() review.Review {
				r := baseReview(review.StatusApproved)
				r.ApprovedHead = "sha-r1"
				r.HumanVerdictRound = 1
				return r
			},
			actor:              agentActor(),
			verdict:            review.VerdictChanges,
			summary:            "小建议",
			wantStatus:         review.StatusApproved,
			wantApprovedHead:   "sha-r1",
			wantHumanVerdictRd: 1,
		},

		// ── Agent in merged / closed ──
		{
			name:    "agent cannot submit in merged",
			setup:   func() review.Review { return baseReview(review.StatusMerged) },
			actor:   agentActor(),
			verdict: review.VerdictApprove,
			wantErr: review.ErrNotOpen,
		},
		{
			name:    "agent cannot submit in closed",
			setup:   func() review.Review { return baseReview(review.StatusClosed) },
			actor:   agentActor(),
			verdict: review.VerdictApprove,
			wantErr: review.ErrNotOpen,
		},

		// ── Invalid verdict ──
		{
			name:    "unknown verdict rejected",
			setup:   func() review.Review { return baseReview(review.StatusPending) },
			actor:   userActor(),
			verdict: "lgtm",
			wantErr: review.ErrInvalidInput,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, act, err := review.Submit(tc.setup(), tc.actor, tc.verdict, tc.summary, tc.drafts, tc.fixAgent, 3000)
			if tc.wantErr != nil {
				assertReviewError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantStatus, got.Status)
			assert.Equal(t, tc.wantApprovedHead, got.ApprovedHead)
			assert.Equal(t, tc.wantHumanVerdictRd, got.HumanVerdictRound)
			assert.Equal(t, int64(3000), got.Updatetime)
			assert.Equal(t, review.ActivitySubmitted, act.Kind)
			assert.Equal(t, tc.verdict, act.Verdict)
			assert.Equal(t, tc.drafts, act.CommentCount)
			assert.Equal(t, tc.summary, act.Summary)
			assert.Equal(t, tc.fixAgent, act.FixAgentSyncID)
		})
	}
}

func TestReady(t *testing.T) {
	t.Parallel()

	commits := []review.CommitInfo{{SHA: "sha-r2", Subject: "address comments"}}
	cases := []struct {
		name    string
		status  string
		actor   review.Actor
		head    string
		wantErr *review.Error
	}{
		{name: "user ready from changes with new head", status: review.StatusChanges, actor: userActor(), head: "sha-r2"},
		{name: "agent ready from changes with new head", status: review.StatusChanges, actor: agentActor(), head: "sha-r2"},
		{name: "user ready from approved with new head", status: review.StatusApproved, actor: userActor(), head: "sha-r2"},
		{name: "agent ready from approved with new head", status: review.StatusApproved, actor: agentActor(), head: "sha-r2"},
		{name: "same head refused", status: review.StatusChanges, actor: agentActor(), head: "sha-r1", wantErr: review.ErrNoNewCommits},
		{name: "pending refused", status: review.StatusPending, actor: agentActor(), head: "sha-r2", wantErr: review.ErrWrongStatus},
		{name: "closed refused", status: review.StatusClosed, actor: userActor(), head: "sha-r2", wantErr: review.ErrNotOpen},
		{name: "merged refused", status: review.StatusMerged, actor: userActor(), head: "sha-r2", wantErr: review.ErrNotOpen},
		{name: "empty head refused", status: review.StatusChanges, actor: userActor(), head: "", wantErr: review.ErrInvalidInput},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := baseReview(tc.status)
			if tc.status == review.StatusApproved {
				r.ApprovedHead = "sha-r1"
			}
			got, act, err := review.Ready(r, tc.actor, tc.head, "sha-base2", commits, 4000)
			if tc.wantErr != nil {
				assertReviewError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, review.StatusPending, got.Status)
			assert.Equal(t, 2, got.Round)
			assert.Equal(t, tc.head, got.HeadSHA)
			assert.Empty(t, got.ApprovedHead)
			assert.Equal(t, int64(4000), got.Updatetime)
			assert.Equal(t, review.ActivityPushed, act.Kind)
			assert.Equal(t, 2, act.Round)
			assert.Equal(t, tc.head, act.HeadSHA)
			assert.Equal(t, "sha-base2", act.BaseSHA)
			assert.Equal(t, commits, act.Commits)
		})
	}
}

func TestMerged(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		status      string
		approved    string
		currentHead string
		actor       review.Actor
		method      string
		mergedSHA   string
		wantErr     *review.Error
	}{
		{name: "user squash merge", status: review.StatusApproved, approved: "sha-r1", currentHead: "sha-r1", actor: userActor(), method: review.MergeSquash, mergedSHA: "sha-m1"},
		{name: "agent merge commit", status: review.StatusApproved, approved: "sha-r1", currentHead: "sha-r1", actor: agentActor(), method: review.MergeCommit, mergedSHA: "sha-m2"},
		{name: "pending not approved", status: review.StatusPending, currentHead: "sha-r1", actor: userActor(), method: review.MergeSquash, mergedSHA: "sha-m1", wantErr: review.ErrNotApproved},
		{name: "changes not approved", status: review.StatusChanges, currentHead: "sha-r1", actor: userActor(), method: review.MergeSquash, mergedSHA: "sha-m1", wantErr: review.ErrNotApproved},
		{name: "closed not approved", status: review.StatusClosed, currentHead: "sha-r1", actor: userActor(), method: review.MergeSquash, mergedSHA: "sha-m1", wantErr: review.ErrNotApproved},
		{name: "merged is final", status: review.StatusMerged, currentHead: "sha-r1", actor: userActor(), method: review.MergeSquash, mergedSHA: "sha-m1", wantErr: review.ErrNotApproved},
		{name: "source moved after approval", status: review.StatusApproved, approved: "sha-r1", currentHead: "sha-r2", actor: userActor(), method: review.MergeSquash, mergedSHA: "sha-m1", wantErr: review.ErrSourceMoved},
		{name: "invalid merge method", status: review.StatusApproved, approved: "sha-r1", currentHead: "sha-r1", actor: userActor(), method: "rebase", mergedSHA: "sha-m1", wantErr: review.ErrInvalidInput},
		{name: "empty merged sha", status: review.StatusApproved, approved: "sha-r1", currentHead: "sha-r1", actor: userActor(), method: review.MergeSquash, mergedSHA: "", wantErr: review.ErrInvalidInput},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := baseReview(tc.status)
			r.ApprovedHead = tc.approved
			got, act, err := review.Merged(r, tc.actor, tc.currentHead, tc.method, tc.mergedSHA, 5000)
			if tc.wantErr != nil {
				assertReviewError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, review.StatusMerged, got.Status)
			assert.Equal(t, tc.mergedSHA, got.MergedSHA)
			assert.Equal(t, tc.method, got.MergeMethod)
			assert.Equal(t, int64(5000), got.Updatetime)
			assert.Equal(t, review.ActivityMerged, act.Kind)
			assert.Equal(t, tc.method, act.MergeMethod)
			assert.Equal(t, tc.mergedSHA, act.MergedSHA)
		})
	}
}

func TestUpstreamResult(t *testing.T) {
	t.Parallel()

	t.Run("ok updates upstream state on merged review", func(t *testing.T) {
		t.Parallel()
		r := baseReview(review.StatusMerged)
		r.UpstreamState = review.UpstreamFailed
		r.UpstreamError = "network"
		got, act, err := review.UpstreamResult(r, userActor(), true, "", 6000)
		require.NoError(t, err)
		assert.Equal(t, review.UpstreamOK, got.UpstreamState)
		assert.Empty(t, got.UpstreamError)
		assert.Equal(t, review.ActivityUpstream, act.Kind)
		assert.True(t, act.OK)
	})

	t.Run("failed keeps status merged and records error", func(t *testing.T) {
		t.Parallel()
		r := baseReview(review.StatusMerged)
		got, act, err := review.UpstreamResult(r, userActor(), false, "token expired", 6000)
		require.NoError(t, err)
		assert.Equal(t, review.StatusMerged, got.Status)
		assert.Equal(t, review.UpstreamFailed, got.UpstreamState)
		assert.Equal(t, "token expired", got.UpstreamError)
		assert.False(t, act.OK)
		assert.Equal(t, "token expired", act.Reason)
	})

	t.Run("refused when not merged", func(t *testing.T) {
		t.Parallel()
		for _, st := range []string{review.StatusPending, review.StatusChanges, review.StatusApproved, review.StatusClosed} {
			_, _, err := review.UpstreamResult(baseReview(st), userActor(), true, "", 6000)
			assertReviewError(t, err, review.ErrWrongStatus)
		}
	})
}

func TestCloseAndReopen(t *testing.T) {
	t.Parallel()

	for _, actor := range []review.Actor{userActor(), agentActor()} {
		for _, st := range []string{review.StatusPending, review.StatusChanges, review.StatusApproved} {
			t.Run("close "+st+" by "+actor.Kind, func(t *testing.T) {
				t.Parallel()
				got, act, err := review.Close(baseReview(st), actor, 7000)
				require.NoError(t, err)
				assert.Equal(t, review.StatusClosed, got.Status)
				assert.Equal(t, review.ActivityClosed, act.Kind)
			})
		}
		for _, st := range []string{review.StatusMerged, review.StatusClosed} {
			t.Run("close "+st+" refused for "+actor.Kind, func(t *testing.T) {
				t.Parallel()
				_, _, err := review.Close(baseReview(st), actor, 7000)
				assertReviewError(t, err, review.ErrNotOpen)
			})
		}

		t.Run("reopen closed goes back to pending for "+actor.Kind, func(t *testing.T) {
			t.Parallel()
			r := baseReview(review.StatusClosed)
			r.ApprovedHead = "sha-r1"
			got, act, err := review.Reopen(r, actor, 8000)
			require.NoError(t, err)
			assert.Equal(t, review.StatusPending, got.Status)
			assert.Empty(t, got.ApprovedHead)
			assert.Equal(t, review.ActivityReopened, act.Kind)
		})

		for _, st := range []string{review.StatusPending, review.StatusChanges, review.StatusApproved, review.StatusMerged} {
			t.Run("reopen "+st+" refused for "+actor.Kind, func(t *testing.T) {
				t.Parallel()
				_, _, err := review.Reopen(baseReview(st), actor, 8000)
				assertReviewError(t, err, review.ErrWrongStatus)
			})
		}
	}
}

func TestStageFor(t *testing.T) {
	t.Parallel()

	cases := []struct {
		event string
		stage string
		move  bool
	}{
		{"created", "review", true},
		{"ready", "review", true},
		{"pushed", "review", true},
		{"changes", "doing", true},
		{"merged", "done", true},
		{"approve", "", false},
		{"approved", "", false},
		{"closed", "", false},
		{"reopened", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		stage, move := review.StageFor(tc.event)
		assert.Equal(t, tc.stage, stage, tc.event)
		assert.Equal(t, tc.move, move, tc.event)
	}
}

func TestNeedsMe(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		status        string
		originKind    string
		reviewerKind  string
		iParticipated bool
		want          bool
	}{
		{"pending assigned to me", review.StatusPending, review.OriginSession, review.ActorUser, false, true},
		{"pending assigned to agent", review.StatusPending, review.OriginUser, review.ActorAgent, true, false},
		{"approved authored by me", review.StatusApproved, review.OriginUser, review.ActorAgent, false, true},
		{"approved reviewed by me", review.StatusApproved, review.OriginSession, review.ActorUser, false, true},
		{"approved where i participated", review.StatusApproved, review.OriginSession, review.ActorAgent, true, true},
		{"approved agent to agent without me", review.StatusApproved, review.OriginSession, review.ActorAgent, false, false},
		{"changes", review.StatusChanges, review.OriginUser, review.ActorUser, true, false},
		{"merged", review.StatusMerged, review.OriginUser, review.ActorUser, true, false},
		{"closed", review.StatusClosed, review.OriginUser, review.ActorUser, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := baseReview(tc.status)
			r.OriginKind = tc.originKind
			r.ReviewerKind = tc.reviewerKind
			assert.Equal(t, tc.want, review.NeedsMe(r, tc.iParticipated))
		})
	}
}

func TestShortIDAndMatchID(t *testing.T) {
	t.Parallel()

	// 同步标识是 ULID：前 10 位是毫秒时间戳，同一秒内创建的几条前缀相同，区分它们的是尾部随机段。
	ids := []string{
		"01JABCDEF1AAAAAAAAK7Q2M9XT",
		"01JABCDEF1AAAAAAAAW3R8N5ZB",
		"01JABCDEG2BBBBBBBBW3R8N5ZB",
	}
	assert.Equal(t, "K7Q2M9XT", review.ShortID(ids[0]))
	assert.NotEqual(t, review.ShortID(ids[0]), review.ShortID(ids[1]))
	assert.Equal(t, "short", review.ShortID("short"))

	for _, ref := range []string{"K7Q2M9XT", "k7q2m9xt", " K7Q2M9XT ", ids[0], strings.ToLower(ids[0])} {
		got, err := review.MatchID(ids, ref)
		require.NoError(t, err, ref)
		assert.Equal(t, ids[0], got, ref)
	}

	got, err := review.MatchID(ids, "1AAAAAAAAW3R8N5ZB")
	require.NoError(t, err)
	assert.Equal(t, ids[1], got)

	_, err = review.MatchID(ids, "W3R8N5ZB")
	assertReviewError(t, err, review.ErrAmbiguousID)
	for _, ref := range []string{"M9XT", "01JABCDE", "99999999", ""} {
		_, err = review.MatchID(ids, ref)
		assertReviewError(t, err, review.ErrNotFound)
	}
}

func TestValidateThreadAndCommentTarget(t *testing.T) {
	t.Parallel()

	require.NoError(t, review.ValidateThread("pkg/a.go", review.SideSource, 1, 1))
	require.NoError(t, review.ValidateThread("pkg/a.go", review.SideBase, 5, 10))
	assertReviewError(t, review.ValidateThread("", review.SideSource, 1, 1), review.ErrInvalidInput)
	assertReviewError(t, review.ValidateThread("pkg/a.go", "other", 1, 1), review.ErrInvalidInput)
	assertReviewError(t, review.ValidateThread("pkg/a.go", review.SideSource, 0, 1), review.ErrInvalidInput)
	assertReviewError(t, review.ValidateThread("pkg/a.go", review.SideSource, 5, 4), review.ErrInvalidInput)

	require.NoError(t, review.ValidateCommentTarget("thr-1", ""))
	require.NoError(t, review.ValidateCommentTarget("", "act-1"))
	assertReviewError(t, review.ValidateCommentTarget("", ""), review.ErrInvalidInput)
	assertReviewError(t, review.ValidateCommentTarget("thr-1", "act-1"), review.ErrInvalidInput)
}

func assertReviewError(t *testing.T, err error, want *review.Error) {
	t.Helper()
	require.Error(t, err)
	assert.ErrorIs(t, err, want)
	var re *review.Error
	require.True(t, errors.As(err, &re))
	assert.Equal(t, want.Code, re.Code)
}
