package review_svc_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
)

func TestReviewSvc_LookupConversationsPendingAskLatestStepAndDegrade(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	mockSess := mock_chat_repo.NewMockSessionRepo(ctrl)
	prevSess := chat_repo.Session()
	chat_repo.RegisterSession(mockSess)
	t.Cleanup(func() { chat_repo.RegisterSession(prevSess) })

	mockMsg := mock_transcript_repo.NewMockMessageRepo(ctrl)
	prevMsg := transcript_repo.Message()
	transcript_repo.RegisterMessage(mockMsg)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsg) })

	svc := review_svc.New(review_svc.Options{})

	msgWithBlocks := func(sessionID int64, bs ...cagoblocks.ContentBlock) *transcript_entity.Message {
		t.Helper()
		m := &transcript_entity.Message{ID: sessionID * 10, SessionID: sessionID, Role: "assistant", Seq: 2}
		require.NoError(t, m.SetBlocks(bs))
		return m
	}

	// 1. waiting + AskUserQuestion（跳过已回答，提取单行问题文本）
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-ask").Return(&chat_entity.Session{
		ID: 101, AgentStatus: "waiting", Updatetime: 1000,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(101), "assistant", math.MaxInt32).Return(
		msgWithBlocks(101,
			&transcriptblocks.UserAskBlock{
				RequestID: "ask-old",
				Answered:  true,
				Questions: []transcriptblocks.AskQuestionDTO{{Question: "Old answered question"}},
			},
			&transcriptblocks.UserAskBlock{
				RequestID: "ask-new",
				Questions: []transcriptblocks.AskQuestionDTO{{
					Header:   "Color",
					Question: "Pick a color\nfor the button?",
				}},
			},
		), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(101), "user", math.MaxInt32).Return(nil, nil)

	// 2. waiting + ToolPermission（工具名 + 短说明；跳过已解决）
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-perm").Return(&chat_entity.Session{
		ID: 102, AgentStatus: "waiting", Updatetime: 2000,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(102), "assistant", math.MaxInt32).Return(
		msgWithBlocks(102,
			&transcriptblocks.ToolPermissionBlock{
				RequestID: "perm-old",
				ToolName:  "Read",
				ToolInput: map[string]any{"file_path": "old.go"},
				Resolved:  true,
				Allowed:   true,
			},
			&transcriptblocks.ToolPermissionBlock{
				RequestID: "perm-new",
				ToolName:  "Bash",
				ToolInput: map[string]any{
					"command":     "go test -race ./internal/app/...",
					"description": "Run review binding tests",
				},
			},
		), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(102), "user", math.MaxInt32).Return(nil, nil)

	// 3. waiting + ToolApproval（pending 审批卡）
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-approval").Return(&chat_entity.Session{
		ID: 103, AgentStatus: "waiting", Updatetime: 2500,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(103), "assistant", math.MaxInt32).Return(
		msgWithBlocks(103,
			&transcriptblocks.ToolApprovalBlock{
				RequestID: "ap-1",
				ToolKey:   "ctl",
				ToolName:  "ctl",
				Status:    "pending",
				ToolInput: map[string]any{"command": "agrctl update review PNBTZM5N --ready"},
			},
		), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(103), "user", math.MaxInt32).Return(nil, nil)

	// 4. waiting + ExecApproval（pending 执行审批）
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-exec").Return(&chat_entity.Session{
		ID: 104, AgentStatus: "waiting", Updatetime: 2600,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(104), "assistant", math.MaxInt32).Return(
		msgWithBlocks(104,
			&transcriptblocks.ExecApprovalBlock{
				ID:          "exec-1",
				Status:      "pending",
				Description: "Deploy staging build",
			},
		), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(104), "user", math.MaxInt32).Return(nil, nil)

	// 5. running + 最近一次工具调用（超长文本折成单行并截断）
	longCmd := "go test -race " + strings.Repeat("./internal/service/review_svc ", 10)
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-run").Return(&chat_entity.Session{
		ID: 105, AgentStatus: "running", Updatetime: 3000,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(105), "assistant", math.MaxInt32).Return(
		msgWithBlocks(105,
			cagoblocks.ToolUseBlock{ID: "tu-1", Name: "Read", Input: map[string]any{"file_path": "internal/app/review.go"}},
			cagoblocks.ToolUseBlock{ID: "tu-2", Name: "Bash", Input: map[string]any{"command": longCmd}},
		), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(105), "user", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 1051, SessionID: 105, Role: "user", Seq: 1, Createtime: 9_000}, nil,
	)

	// 6. idle → 不返回 ask/step，也不查转录
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-idle").Return(&chat_entity.Session{
		ID: 106, AgentStatus: "idle", Updatetime: 4000,
	}, nil)

	// 7. 转录读取失败 → 降级返回该行（无 ask/step），不让整批失败
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-dberr").Return(&chat_entity.Session{
		ID: 107, AgentStatus: "waiting", Updatetime: 4100,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(107), "assistant", math.MaxInt32).Return(
		nil, errors.New("sqlite busy"),
	)

	// 8. 转录 JSON 损坏 → 同样降级返回该行（无 ask/step），不让整批失败
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-badjson").Return(&chat_entity.Session{
		ID: 108, AgentStatus: "running", Updatetime: 4200,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(108), "assistant", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 1080, SessionID: 108, Role: "assistant", Seq: 2, BlocksJSON: "{not-json"}, nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(108), "user", math.MaxInt32).Return(nil, nil)

	// 9. 不存在的会话 + 去重 + 空串
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-gone").Return(nil, nil)

	res, err := svc.LookupConversations(ctx, []string{
		"conv-ask", "conv-perm", "conv-approval", "conv-exec",
		"conv-run", "conv-idle", "conv-dberr", "conv-badjson",
		"conv-gone", "conv-ask", "",
	})
	require.NoError(t, err)
	require.Len(t, res, 9)

	assert.Equal(t, "Pick a color for the button?", res[0].PendingAsk)
	assert.Empty(t, res[0].LatestStep)

	assert.Equal(t, "Bash: Run review binding tests", res[1].PendingAsk)
	assert.Empty(t, res[1].LatestStep)

	assert.Equal(t, "ctl: agrctl update review PNBTZM5N --ready", res[2].PendingAsk)
	assert.Empty(t, res[2].LatestStep)

	assert.Equal(t, "Deploy staging build", res[3].PendingAsk)
	assert.Empty(t, res[3].LatestStep)

	assert.Empty(t, res[4].PendingAsk)
	assert.True(t, strings.HasPrefix(res[4].LatestStep, "Bash: go test -race "))
	assert.True(t, strings.HasSuffix(res[4].LatestStep, "…"))
	assert.NotContains(t, res[4].LatestStep, "\n")
	assert.LessOrEqual(t, utf8.RuneCountInString(res[4].LatestStep), 120)
	// 用户发起的一轮从触发它的 user 消息算起。
	assert.Equal(t, int64(9_000), res[4].ActivitySince)

	assert.Empty(t, res[5].PendingAsk)
	assert.Empty(t, res[5].LatestStep)

	assert.True(t, res[6].Exists)
	assert.Equal(t, int64(107), res[6].SessionID)
	assert.Equal(t, "waiting", res[6].AgentStatus)
	assert.Empty(t, res[6].PendingAsk)
	assert.Empty(t, res[6].LatestStep)

	assert.True(t, res[7].Exists)
	assert.Equal(t, int64(108), res[7].SessionID)
	assert.Equal(t, "running", res[7].AgentStatus)
	assert.Empty(t, res[7].PendingAsk)
	assert.Empty(t, res[7].LatestStep)

	assert.False(t, res[8].Exists)
	assert.Equal(t, int64(0), res[8].SessionID)
}

// 「在等你回答」与「正在修改」的「开始了多久」必须按当前活动算：会话可能是十几小时前
// 建的，但这一轮 / 这次等待是刚刚开始的。
func TestReviewSvc_LookupConversationsActivitySinceFollowsCurrentActivity(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	mockSess := mock_chat_repo.NewMockSessionRepo(ctrl)
	prevSess := chat_repo.Session()
	chat_repo.RegisterSession(mockSess)
	t.Cleanup(func() { chat_repo.RegisterSession(prevSess) })

	mockMsg := mock_transcript_repo.NewMockMessageRepo(ctrl)
	prevMsg := transcript_repo.Message()
	transcript_repo.RegisterMessage(mockMsg)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsg) })

	svc := review_svc.New(review_svc.Options{})

	const now = int64(1_764_900_000_000) // 任意一个「刚刚」的毫秒时间戳
	const longAgo = now - 13*60*60*1000  // 会话建于 13 小时前
	assistantMsg := func(sessionID, createTime int64, trigger string, bs ...cagoblocks.ContentBlock) *transcript_entity.Message {
		t.Helper()
		m := &transcript_entity.Message{
			ID:          sessionID * 10,
			SessionID:   sessionID,
			Role:        "assistant",
			Seq:         2,
			Createtime:  createTime,
			TurnTrigger: trigger,
		}
		require.NoError(t, m.SetBlocks(bs))
		return m
	}

	// 1. waiting：提问在刚刚落库的那条 assistant 消息里 → 从提问那一刻算起，不是会话时间。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-ask").Return(&chat_entity.Session{
		ID: 201, AgentStatus: "waiting", Updatetime: longAgo,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(201), "assistant", math.MaxInt32).Return(
		assistantMsg(201, now-2000, "",
			&transcriptblocks.UserAskBlock{
				RequestID: "ask-now",
				Questions: []transcriptblocks.AskQuestionDTO{{Question: "Which helper name should I use"}},
			},
		), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(201), "user", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 2011, SessionID: 201, Role: "user", Seq: 1, Createtime: longAgo}, nil,
	)

	// 2. running：用户发起的一轮 → 从触发这一轮的那条 user 消息算起（这一轮刚开跑）。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-run").Return(&chat_entity.Session{
		ID: 202, AgentStatus: "running", Updatetime: longAgo,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(202), "assistant", math.MaxInt32).Return(
		assistantMsg(202, now-1000, "",
			cagoblocks.ToolUseBlock{ID: "tu-1", Name: "Read", Input: map[string]any{"file_path": "README.md"}},
		), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(202), "user", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 2021, SessionID: 202, Role: "user", Seq: 1, Createtime: now - 1500}, nil,
	)

	// 3. running + 自主续轮（后台任务）：在上一条 user 消息（seq 1）之后自主跑出（seq 2），从这条 assistant 消息算起。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-auto").Return(&chat_entity.Session{
		ID: 203, AgentStatus: "running", Updatetime: longAgo,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(203), "assistant", math.MaxInt32).Return(
		assistantMsg(203, now-60_000, "background_task",
			cagoblocks.ToolUseBlock{ID: "tu-2", Name: "Bash", Input: map[string]any{"command": "go test ./..."}},
		), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(203), "user", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 2031, SessionID: 203, Role: "user", Seq: 1, Createtime: longAgo}, nil,
	)

	// 4. waiting 但转录里已查不到待回答的块（例如询问已被回答、状态还来不及落库）
	//    → 退到这一轮的开跑时间。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-stale").Return(&chat_entity.Session{
		ID: 204, AgentStatus: "waiting", Updatetime: longAgo,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(204), "assistant", math.MaxInt32).Return(
		assistantMsg(204, now-500, "", cagoblocks.ToolUseBlock{ID: "tu-3", Name: "Glob", Input: map[string]any{"pattern": "*.go"}}), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(204), "user", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 2041, SessionID: 204, Role: "user", Seq: 1, Createtime: now - 900}, nil,
	)

	// 5. running 但读触发轮次的 user 消息失败 → 退回 assistant 消息时间，不整批失败。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-usererr").Return(&chat_entity.Session{
		ID: 205, AgentStatus: "running", Updatetime: longAgo,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(205), "assistant", math.MaxInt32).Return(
		assistantMsg(205, now-700, "", cagoblocks.ToolUseBlock{ID: "tu-4", Name: "Read", Input: map[string]any{"file_path": "main.go"}}), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(205), "user", math.MaxInt32).Return(nil, errors.New("sqlite busy"))

	// 6. running 但转录里还没有 assistant 消息（这一轮刚开跑）→ 仍从 user 消息算起。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-fresh").Return(&chat_entity.Session{
		ID: 206, AgentStatus: "running", Updatetime: longAgo,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(206), "assistant", math.MaxInt32).Return(nil, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(206), "user", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 2061, SessionID: 206, Role: "user", Seq: 1, Createtime: now - 300}, nil,
	)

	// 7. idle 没有活动 → 不查转录，也没有活动起点。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-idle").Return(&chat_entity.Session{
		ID: 207, AgentStatus: "idle", Updatetime: longAgo,
	}, nil)

	res, err := svc.LookupConversations(ctx, []string{
		"conv-ask", "conv-run", "conv-auto", "conv-stale", "conv-usererr", "conv-fresh", "conv-idle",
	})
	require.NoError(t, err)
	require.Len(t, res, 7)

	assert.Equal(t, "Which helper name should I use", res[0].PendingAsk)
	assert.Equal(t, now-2000, res[0].ActivitySince)

	assert.Equal(t, now-1500, res[1].ActivitySince)
	assert.Equal(t, now-60_000, res[2].ActivitySince)
	assert.Equal(t, now-900, res[3].ActivitySince)
	assert.Equal(t, now-700, res[4].ActivitySince)
	assert.Equal(t, now-300, res[5].ActivitySince)
	assert.Equal(t, int64(0), res[6].ActivitySince)
}

// Given 上一轮结束（含工具调用，甚至可能是自主续轮 TurnTrigger != ""）后用户发了新一轮消息
// （user.Seq > assistant.Seq），且新一条 assistant 消息尚未落库，
// When LookupConversations 查这条 running 会话，
// Then 不借用上一轮的 LatestStep，且 ActivitySince 取新一轮 user 消息的时间而非上一轮。
func TestReviewSvc_LookupConversationsIgnoresPreviousTurnAssistantWhenNewUserTurnStarted(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	mockSess := mock_chat_repo.NewMockSessionRepo(ctrl)
	prevSess := chat_repo.Session()
	chat_repo.RegisterSession(mockSess)
	t.Cleanup(func() { chat_repo.RegisterSession(prevSess) })

	mockMsg := mock_transcript_repo.NewMockMessageRepo(ctrl)
	prevMsg := transcript_repo.Message()
	transcript_repo.RegisterMessage(mockMsg)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsg) })

	svc := review_svc.New(review_svc.Options{})

	const now = int64(1_764_900_000_000)
	prevTurnAssistant := func(sessionID, createTime int64, trigger, cmd string) *transcript_entity.Message {
		t.Helper()
		m := &transcript_entity.Message{
			ID:          sessionID * 10,
			SessionID:   sessionID,
			Role:        "assistant",
			Seq:         2,
			Createtime:  createTime,
			TurnTrigger: trigger,
		}
		require.NoError(t, m.SetBlocks([]cagoblocks.ContentBlock{
			cagoblocks.ToolUseBlock{ID: "tu-old", Name: "Bash", Input: map[string]any{"command": cmd}},
		}))
		return m
	}

	// 1. 普通多轮：seq 2 是上一轮 assistant（含 Bash），seq 3 是刚发的新一轮 user 消息。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-turn2").Return(&chat_entity.Session{
		ID: 301, AgentStatus: "running", Updatetime: now - 300,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(301), "assistant", math.MaxInt32).Return(
		prevTurnAssistant(301, now-60_000, "", "go test ./old"), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(301), "user", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 3013, SessionID: 301, Role: "user", Seq: 3, Createtime: now - 300}, nil,
	)

	// 2. 上一轮是自主续轮（TurnTrigger 非空，1 小时前），随后用户发了新一轮 user 消息（seq 3）。
	mockSess.EXPECT().FindByConversationID(gomock.Any(), "conv-after-auto").Return(&chat_entity.Session{
		ID: 302, AgentStatus: "running", Updatetime: now - 200,
	}, nil)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(302), "assistant", math.MaxInt32).Return(
		prevTurnAssistant(302, now-3_600_000, "background_task", "bg-job"), nil,
	)
	mockMsg.EXPECT().LatestBeforeSeq(gomock.Any(), int64(302), "user", math.MaxInt32).Return(
		&transcript_entity.Message{ID: 3023, SessionID: 302, Role: "user", Seq: 3, Createtime: now - 200}, nil,
	)

	res, err := svc.LookupConversations(ctx, []string{"conv-turn2", "conv-after-auto"})
	require.NoError(t, err)
	require.Len(t, res, 2)

	assert.Empty(t, res[0].LatestStep)
	assert.Equal(t, now-300, res[0].ActivitySince)

	assert.Empty(t, res[1].LatestStep)
	assert.Equal(t, now-200, res[1].ActivitySince)
}
