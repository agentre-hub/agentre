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
