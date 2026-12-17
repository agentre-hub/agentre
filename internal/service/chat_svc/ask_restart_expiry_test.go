package chat_svc_test

import (
	"context"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

func assistantMsgWithAsks(t *testing.T, id, sessionID int64, seq int, asks ...*blocks.UserAskBlock) *chat_entity.Message {
	t.Helper()
	m := &chat_entity.Message{
		ID:        id,
		SessionID: sessionID,
		Role:      "assistant",
		Seq:       seq,
	}
	bs := make([]cagoblocks.ContentBlock, 0, len(asks))
	for _, a := range asks {
		bs = append(bs, a)
	}
	require.NoError(t, m.SetBlocks(bs))
	return m
}

func fillAskMessage(src *chat_entity.Message) func(context.Context, []*chat_entity.Message) error {
	return func(_ context.Context, batch []*chat_entity.Message) error {
		for _, m := range batch {
			if m.ID == src.ID {
				m.BlocksJSON = src.BlocksJSON
			}
		}
		return nil
	}
}

// Given 桌面端重启后会话回到 error、运行时里已没有等待中的提问 waiter,
// When 打开会话 LoadSession 读回库里未收尾的 AskUserQuestion 块,
// Then 返回给前端的提问卡必须标 expired(不再可回答),与 agrctl pending 一致。
func TestLoadSession_AskUserQuestionExpiresWhenWaiterGoneAfterRestart(t *testing.T) {
	m := setupChatTest(t)
	ctx := context.Background()

	fake := &fakeWaiterRunner{snapshot: agentruntime.WaiterSnapshot{}}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, fake))

	askMsg := assistantMsgWithAsks(t, 101, 50, 2, &blocks.UserAskBlock{
		RequestID: "req-lost",
		Questions: []blocks.AskQuestionDTO{{ID: "q1", Question: "keep or drop?"}},
	})
	meta := []*chat_entity.Message{{ID: 101, SessionID: 50, Role: "assistant", Seq: 2}}

	m.session.EXPECT().Find(ctx, int64(50)).Return(&chat_entity.Session{
		ID: 50, AgentID: 7, AgentStatus: "error", Status: consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(ctx, int64(7)).Return(&agent_entity.Agent{
		ID: 7, EngineProfileID: 12, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.engine.EXPECT().Find(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.message.EXPECT().ListMeta(ctx, int64(50)).Return(meta, nil)
	m.message.EXPECT().FillBlocks(ctx, gomock.Any()).DoAndReturn(fillAskMessage(askMsg))

	resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: 50})
	require.NoError(t, err)
	require.Len(t, resp.Messages, 1)
	require.Len(t, resp.Messages[0].Blocks, 1)

	blk := resp.Messages[0].Blocks[0]
	require.NotNil(t, blk.AskUserQuestion)
	assert.True(t, blk.AskUserQuestion.Expired, "waiter 丢失后提问卡必须标 expired")
	require.NotNil(t, blk.Canonical)
	require.NotNil(t, blk.Canonical.UserAsk)
	assert.True(t, blk.Canonical.UserAsk.Expired, "canonical.userAsk.expired 必须同步置 true")
}

// Given 运行时里仍然挂着对应 requestID 的 waiter(会话仍在等回答),
// When 重载会话 LoadSession,
// Then 提问卡保持未失效,仍可回答。
func TestLoadSession_AskUserQuestionStaysAnswerableWhenWaiterPresent(t *testing.T) {
	m := setupChatTest(t)
	ctx := context.Background()

	fake := &fakeWaiterRunner{snapshot: agentruntime.WaiterSnapshot{
		AskUserQuestions: []agentruntime.PendingAskUserQuestion{{
			RequestID: "req-live",
			Questions: []agentruntime.AskQuestion{{ID: "q1", Question: "alpha or beta?"}},
		}},
	}}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, fake))

	askMsg := assistantMsgWithAsks(t, 102, 51, 2,
		&blocks.UserAskBlock{
			RequestID: "req-gone",
			Questions: []blocks.AskQuestionDTO{{ID: "q0", Question: "old?"}},
		},
		&blocks.UserAskBlock{
			RequestID: "req-live",
			Questions: []blocks.AskQuestionDTO{{ID: "q1", Question: "alpha or beta?"}},
		},
	)
	meta := []*chat_entity.Message{{ID: 102, SessionID: 51, Role: "assistant", Seq: 2}}

	m.session.EXPECT().Find(ctx, int64(51)).Return(&chat_entity.Session{
		ID: 51, AgentID: 7, AgentStatus: "waiting", Status: consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(ctx, int64(7)).Return(&agent_entity.Agent{
		ID: 7, EngineProfileID: 12, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.engine.EXPECT().Find(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.message.EXPECT().ListMeta(ctx, int64(51)).Return(meta, nil)
	m.message.EXPECT().FillBlocks(ctx, gomock.Any()).DoAndReturn(fillAskMessage(askMsg))

	resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: 51})
	require.NoError(t, err)
	require.Len(t, resp.Messages, 1)
	require.Len(t, resp.Messages[0].Blocks, 2)

	gone := resp.Messages[0].Blocks[0]
	assert.True(t, gone.AskUserQuestion.Expired, "不在 waiter 里的旧提问应标 expired")
	assert.True(t, gone.Canonical.UserAsk.Expired)

	live := resp.Messages[0].Blocks[1]
	assert.False(t, live.AskUserQuestion.Expired, "waiter 仍在的提问必须保持可回答")
	assert.False(t, live.Canonical.UserAsk.Expired)
}

// Given 不实现 WaiterLister 的本机后端(如 hermes),重启后没有任何活跃轮次,
// When LoadSession 读回未答的提问卡,
// Then 同样标 expired。
func TestLoadSession_AskUserQuestionExpiresWithoutWaiterListerWhenNoActiveTurn(t *testing.T) {
	m := setupChatTest(t)
	ctx := context.Background()

	// fakeAskRunner 只实现 Runtime + AskAnswerSink,不实现 WaiterLister。
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeHermes, &fakeAskRunner{}))

	askMsg := assistantMsgWithAsks(t, 103, 52, 2, &blocks.UserAskBlock{
		RequestID: "req-hermes",
		Questions: []blocks.AskQuestionDTO{{ID: "q1", Question: "clarify?"}},
	})
	meta := []*chat_entity.Message{{ID: 103, SessionID: 52, Role: "assistant", Seq: 2}}

	m.session.EXPECT().Find(ctx, int64(52)).Return(&chat_entity.Session{
		ID: 52, AgentID: 7, AgentStatus: "error", Status: consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(ctx, int64(7)).Return(&agent_entity.Agent{
		ID: 7, EngineProfileID: 12, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.engine.EXPECT().Find(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeHermes), Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.message.EXPECT().ListMeta(ctx, int64(52)).Return(meta, nil)
	m.message.EXPECT().FillBlocks(ctx, gomock.Any()).DoAndReturn(fillAskMessage(askMsg))

	resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: 52})
	require.NoError(t, err)
	require.Len(t, resp.Messages, 1)
	require.Len(t, resp.Messages[0].Blocks, 1)

	blk := resp.Messages[0].Blocks[0]
	assert.True(t, blk.AskUserQuestion.Expired)
	assert.True(t, blk.Canonical.UserAsk.Expired)
}

// Given 更早历史窗口里留着未答的提问卡、且对应 waiter 已不在,
// When 前端向上滚动调 LoadMessageBlocks,
// Then 这张旧提问卡同样标 expired。
func TestLoadMessageBlocks_AskUserQuestionExpiresWhenWaiterGone(t *testing.T) {
	m := setupChatTest(t)
	ctx := context.Background()

	fake := &fakeWaiterRunner{snapshot: agentruntime.WaiterSnapshot{}}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, fake))

	askMsg := assistantMsgWithAsks(t, 104, 53, 2, &blocks.UserAskBlock{
		RequestID: "req-old-window",
		Questions: []blocks.AskQuestionDTO{{ID: "q1", Question: "old?"}},
	})
	meta := []*chat_entity.Message{{ID: 104, SessionID: 53, Role: "assistant", Seq: 2}}

	m.message.EXPECT().ListMetaBefore(ctx, int64(53), 10, chat_svc.TranscriptBlockWindow+1).Return(meta, nil)
	m.message.EXPECT().FillBlocks(ctx, gomock.Any()).DoAndReturn(fillAskMessage(askMsg))
	m.session.EXPECT().Find(ctx, int64(53)).Return(&chat_entity.Session{
		ID: 53, AgentID: 7, AgentStatus: "error", Status: consts.ACTIVE,
	}, nil)
	m.agent.EXPECT().Find(ctx, int64(7)).Return(&agent_entity.Agent{
		ID: 7, EngineProfileID: 12, Status: consts.ACTIVE,
	}, nil)
	m.engine.EXPECT().Find(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}, nil)

	resp, err := m.svc.LoadMessageBlocks(ctx, &chat_svc.LoadMessageBlocksRequest{
		SessionID: 53,
		BeforeSeq: 10,
	})
	require.NoError(t, err)
	require.Len(t, resp.Messages, 1)
	require.Len(t, resp.Messages[0].Blocks, 1)

	blk := resp.Messages[0].Blocks[0]
	assert.True(t, blk.AskUserQuestion.Expired)
	assert.True(t, blk.Canonical.UserAsk.Expired)
}

// Given 远端会话(钉在另一台设备)上残留未答的提问卡、桌面端尚未连上那台 daemon:
//   - 会话仍为 waiting 时,不能在重连前误标 expired;
//   - 会话已经收成 error(确认失联/已结束)时,标 expired。
func TestLoadSession_RemoteAskUserQuestionExpiryRespectsConnectionAndStatus(t *testing.T) {
	cases := []struct {
		name        string
		agentStatus string
		wantExpired bool
	}{
		{name: "waiting 且未连上 daemon 不误标 expired", agentStatus: "waiting", wantExpired: false},
		{name: "error 且无活连接时标 expired", agentStatus: "error", wantExpired: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := setupChatTest(t)
			ctx := context.Background()

			askMsg := assistantMsgWithAsks(t, 105, 54, 2, &blocks.UserAskBlock{
				RequestID: "req-remote",
				Questions: []blocks.AskQuestionDTO{{ID: "q1", Question: "remote?"}},
			})
			meta := []*chat_entity.Message{{ID: 105, SessionID: 54, Role: "assistant", Seq: 2}}

			m.session.EXPECT().Find(ctx, int64(54)).Return(&chat_entity.Session{
				ID: 54, AgentID: 7, AgentStatus: tc.agentStatus, Status: consts.ACTIVE,
				EngineProfileID: 12, ExecDeviceID: 9, ExecDeviceFingerprint: "sha256:remote-box",
			}, nil)
			m.agent.EXPECT().Find(ctx, int64(7)).Return(&agent_entity.Agent{
				ID: 7, EngineProfileID: 12, Status: consts.ACTIVE,
			}, nil).AnyTimes()
			m.engine.EXPECT().FindAnyStatus(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
				ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
			}, nil).AnyTimes()
			m.message.EXPECT().ListMeta(ctx, int64(54)).Return(meta, nil)
			m.message.EXPECT().FillBlocks(ctx, gomock.Any()).DoAndReturn(fillAskMessage(askMsg))

			resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: 54})
			require.NoError(t, err)
			require.Len(t, resp.Messages, 1)
			require.Len(t, resp.Messages[0].Blocks, 1)

			blk := resp.Messages[0].Blocks[0]
			assert.Equal(t, tc.wantExpired, blk.AskUserQuestion.Expired)
			assert.Equal(t, tc.wantExpired, blk.Canonical.UserAsk.Expired)
		})
	}
}
