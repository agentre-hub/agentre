package chat_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// Given Pi 重新生成的新两行已经替换生效（替换标记已确认，不会再撤回），When 清理旧行失败、这一轮
// 因此没跑，Then 它与其它落库之后失败的一轮一样：失败原因写在新的 assistant 行上、会话为出错、
// 恰好一条应用级终态带着用户消息与原因；调用方拿到的是这一轮，不是另一份错误。
func TestPiRestart_GivenTheReplacementStaysButTheTurnCannotRun_ThenItEndsLikeAnyOtherSavedFailure(t *testing.T) {
	m := setupChatTest(t)
	expectNoPiTranscriptRecovery(m, 100)
	originalUser := &chat_entity.Message{
		ID: 1000, SessionID: 100, Role: "user", Seq: 1, BlocksJSON: encodeText("original"), ForkAnchor: "pi-user-entry",
	}
	originalAssistant := &chat_entity.Message{
		ID: 1001, SessionID: 100, Role: "assistant", Seq: 2, BlocksJSON: encodeText("answer"),
	}
	sess := &chat_entity.Session{
		ID: 100, AgentID: 7, ProviderSessionID: "pi-session-old", AgentStatus: "idle", Status: consts.ACTIVE,
	}
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil)
	m.message.EXPECT().Find(gomock.Any(), int64(1001)).Return(originalAssistant, nil)
	expectTranscriptReads(m, 100, []*chat_entity.Message{originalUser, originalAssistant})
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, Name: "Pi", EngineProfileID: 12, Status: consts.ACTIVE, PromptJSON: `[]`,
	}, nil)
	m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypePiAgent), Status: consts.ACTIVE,
	}, nil)

	recoverySessionID, err := chat_repo.ReplacementRecoverySessionID(100)
	require.NoError(t, err)
	m.dbMock.ExpectBegin()
	expectPiRecoveryNamespaceClaim(m, recoverySessionID)
	expectPiRecoveryMarkerSave(m)
	m.dbMock.ExpectExec("UPDATE `chat_messages` SET `session_id`=\\? WHERE session_id = \\? AND seq >= \\?").
		WithArgs(recoverySessionID, int64(100), 1).
		WillReturnResult(sqlmock.NewResult(0, 2))
	expectPiRecoveryMarkerSave(m)
	m.dbMock.ExpectCommit()
	m.dbMock.ExpectBegin()
	expectPiRecoveryMarkerLookup(m, chat_repo.ReplacementRecoveryPending, 1, 2000, 2001)
	expectPiRecoveryMarkerSave(m)
	m.dbMock.ExpectCommit()
	m.dbMock.ExpectBegin()
	m.dbMock.ExpectExec("DELETE FROM `chat_message_blocks`").WillReturnError(errors.New("cleanup write failed"))
	m.dbMock.ExpectRollback()

	nextID := int64(2000)
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message) error {
			msg.ID = nextID
			nextID++
			return nil
		}).Times(2)
	savedErrors := map[int64]string{}
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message, _ any, _ int) error {
			savedErrors[msg.ID] = msg.ErrorText
			return nil
		}).AnyTimes()
	var statuses []string
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *chat_entity.Session) error {
			statuses = append(statuses, row.AgentStatus)
			return nil
		}).AnyTimes()
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypePiAgent,
		&preparedAcknowledgedRunner{providerSessionID: "pi-session-new"}))

	resp, sendErr := m.svc.Regenerate(m.ctx, &chat_svc.RegenerateRequest{SessionID: 100, MessageID: 1001})

	ends := turnEnds(t, m)
	require.Len(t, ends, 1, "已经落库的一轮没跑成，已打开的会话与列表都要知道")
	assert.Equal(t, "error", ends[0]["kind"])
	assert.EqualValues(t, 2001, ends[0]["launchMessageId"])
	assert.Contains(t, ends[0]["error"], "cleanup write failed")
	users, _ := ends[0]["userMessages"].([]any)
	require.Len(t, users, 1)
	assert.EqualValues(t, 2000, users[0].(map[string]any)["id"])

	require.NoError(t, sendErr)
	require.NotNil(t, resp)
	assert.Equal(t, []int64{2000, 2001}, []int64{resp.UserMessageID, resp.AssistantMessageID})
	assert.Contains(t, savedErrors[2001], "cleanup write failed")
	assert.Equal(t, []string{"running", "error"}, statuses)
	lock, ok := m.svc.(interface{ TurnLockFreeForTest(int64) bool })
	require.True(t, ok)
	assert.True(t, lock.TurnLockFreeForTest(100), "收口之后要放开轮次锁，否则会话一直显示正忙")
	assert.NoError(t, m.dbMock.ExpectationsWereMet())
}

// turnEnds 是这条用例里发出去的应用级终态（chat:turn-end），按前端收到的 JSON 解开。
func turnEnds(t *testing.T, m *chatMocks) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, ev := range m.events {
		if ev.Name != "chat:turn-end" {
			continue
		}
		raw, err := json.Marshal(ev.Payload)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		out = append(out, body)
	}
	return out
}
