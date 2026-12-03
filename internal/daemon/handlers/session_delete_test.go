package handlers_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// setupSessionDeleteTest 组装删除 handler:会话行与转录两个写端口都用 mockgen
// 注入,不碰数据库(样例同 session_catchup_test.go)。
func setupSessionDeleteTest(t *testing.T, loggedInAccountID func() string) (
	context.Context,
	*mock_handlers.MockSessionDeletePort,
	*mock_handlers.MockTranscriptPurgePort,
	*handlers.SessionDeleteHandlers,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	sessions := mock_handlers.NewMockSessionDeletePort(ctrl)
	transcriptPurge := mock_handlers.NewMockTranscriptPurgePort(ctrl)
	h := handlers.NewSessionDeleteHandlers(handlers.SessionDeleteDeps{
		Sessions:          sessions,
		Transcript:        transcriptPurge,
		LoggedInAccountID: loggedInAccountID,
	})
	return context.Background(), sessions, transcriptPurge, h
}

// Given 一条属于调用方的会话, When 它被删除, Then 会话行与它的**全部**转录一起
// 消失 —— 只删会话行会留下一段没有主人的转录,而这台机器上的会话 id 是调用方本地自增
// 的、会被复用,那段旧日志下一次就会被当成新会话的历史拉走。
func TestSessionDelete_GivenOwnSession_ThenRemovesTheRowAndItsWholeTranscript(t *testing.T) {
	ctx, sessions, transcriptPurge, h := setupSessionDeleteTest(t, nil)
	sessions.EXPECT().Delete(gomock.Any(), devicefp.Initiator(""), convID(7)).Return(int64(1), nil)
	transcriptPurge.EXPECT().DeleteAll(gomock.Any(), devicefp.Initiator(""), convID(7)).Return(int64(42), nil)

	got, err := h.Delete(ctx, &agentrewire.SessionDeleteRequest{ConversationId: convID(7)})
	require.NoError(t, err)
	assert.True(t, got.Deleted, "删除返回时这一端必须已经没有这条会话")
}

// Given 同一条会话被删了第二次(server 记的待办重放、或用户重试), When 会话行早就
// 不在了, Then 仍然是成功且日志照样清 —— 报错会让 server 那条待办永远重放下去,而
// 「会话行已经没了、日志还剩着」正是上一次删到一半留下的样子,重试必须能收敛。
func TestSessionDelete_GivenAlreadyDeletedSession_ThenSucceedsAndStillPurgesTheTranscript(t *testing.T) {
	ctx, sessions, transcriptPurge, h := setupSessionDeleteTest(t, nil)
	sessions.EXPECT().Delete(gomock.Any(), devicefp.Initiator(""), convID(7)).Return(int64(0), nil)
	transcriptPurge.EXPECT().DeleteAll(gomock.Any(), devicefp.Initiator(""), convID(7)).Return(int64(0), nil)

	got, err := h.Delete(ctx, &agentrewire.SessionDeleteRequest{ConversationId: convID(7)})
	require.NoError(t, err)
	assert.True(t, got.Deleted, "重复删除同样以「这一端没有这条会话了」收尾")
}

// Given 一个只完成了配对的调用方点名了**别人的**对端, When 它请求删除, Then 请求被
// 拒且一行都没动 —— 点名对端是账号级能力(ResolveSessionPeer),配对身份点名任何人
// 都等于替别人删对话。
func TestSessionDelete_GivenNamedOriginWithoutAccount_ThenRejectsWithoutTouchingAnything(t *testing.T) {
	ctx, _, _, h := setupSessionDeleteTest(t, nil)

	_, err := h.Delete(ctx, &agentrewire.SessionDeleteRequest{ConversationId: convID(7), PeerFingerprint: "sha256:someone-else"})
	require.ErrorIs(t, err, rpcerror.ErrUnauthorized)
}

// Given 清转录这一步失败, When 删除继续走下去, Then 整个调用报错、身份行原地不动
// —— 交出成功会让 server 把待办勾掉,那段转录就永远留在这台机器上了;而身份行是
// 收窄到调用方对端的唯一依据,先删掉它这段转录就再也删不动了。
func TestSessionDelete_GivenTranscriptPurgeFails_ThenReportsFailure(t *testing.T) {
	ctx, _, transcriptPurge, h := setupSessionDeleteTest(t, nil)
	transcriptPurge.EXPECT().DeleteAll(gomock.Any(), devicefp.Initiator(""), convID(7)).Return(int64(0), errors.New("disk is gone"))

	_, err := h.Delete(ctx, &agentrewire.SessionDeleteRequest{ConversationId: convID(7)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk is gone")
}

// Given 一个不成其为对话身份的取值(空、旧的裸数字会话号、畸形 uuid),When 它被拿来
// 删除,Then 在打库之前就以「参数不合法」拒绝 —— 这些取值删不到任何一行,却会让调用方
// 收到「删好了」。判据从"正整数"换成 uuid 格式,是本轮换身份的直接后果。
func TestSessionDelete_GivenSomethingThatIsNotAConversationID_ThenRejects(t *testing.T) {
	for _, bad := range []string{"", "0", "7", "-1", "not-a-uuid", "00000000-0000-0000-0000-000000000000"} {
		t.Run(bad, func(t *testing.T) {
			ctx, _, _, h := setupSessionDeleteTest(t, nil)

			_, err := h.Delete(ctx, &agentrewire.SessionDeleteRequest{ConversationId: bad})
			var rpcErr *rpcerror.Error
			require.ErrorAs(t, err, &rpcErr)
			assert.Equal(t, rpcerror.CodeInvalidParams, rpcErr.Code,
				"非法对话身份要给一个能与「这条对话不在本机」分开的错误码")
		})
	}
}

// sessionReleaseRecorder 是一个认领了会话释放口的 runtime 替身。
type sessionReleaseRecorder struct {
	agentruntime.Runtime
	mu       sync.Mutex
	released []int64
}

func (r *sessionReleaseRecorder) CloseSession(_ context.Context, sessionID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.released = append(r.released, sessionID)
}

func (r *sessionReleaseRecorder) Released() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int64(nil), r.released...)
}

// Given 一条会话在本机还留着跨轮常驻的 CLI 子进程, When 这条会话被删除, Then 那个
// 子进程要跟着放掉。
//
// 删除从前只动库(会话行 + 转录),子进程留在 CLISessionPool 里:它只能等 8 条
// idle 上限把自己挤出去,否则一直活到 daemon 退出 —— 而会话已经不存在了,再也没有
// 任何一轮会用到它。桌面端删会话时是放的(chat_svc.Delete),daemon 这一侧缺了。
func TestSessionDelete_GivenPooledCLISession_WhenDeleted_ThenTheSubprocessIsReleased(t *testing.T) {
	recorder := &sessionReleaseRecorder{}
	defer agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, recorder)()

	ctx, sessions, transcriptPurge, h := setupSessionDeleteTest(t, nil)
	sessions.EXPECT().Delete(gomock.Any(), devicefp.Initiator(""), convID(7)).Return(int64(1), nil)
	transcriptPurge.EXPECT().DeleteAll(gomock.Any(), devicefp.Initiator(""), convID(7)).Return(int64(1), nil)

	_, err := h.Delete(ctx, &agentrewire.SessionDeleteRequest{ConversationId: convID(7)})
	require.NoError(t, err)

	// 释放用的会话键与 runtime.run 交给 backend 的是同一个 —— 由对话身份折算出来的
	// 那个进程内键,而不是随手编的数字。
	assert.Equal(t, []int64{handlers.RuntimeSessionKey(convID(7))}, recorder.Released())
}

// Given 一条对话最近一次的开轮请求(系统提示、会话 token、MCP 的请求头、环境变量)还留在内存里,
// When 它被删除, Then 那份请求一起丢掉;删了 0 行(不是调用方的对话)时不动。
func TestSessionDelete_GivenARecordedTurn_WhenDeleted_ThenItsRequestIsForgotten(t *testing.T) {
	for name, tc := range map[string]struct {
		rows int64
		kept bool
	}{
		"the caller's conversation": {rows: 1, kept: false},
		"someone else's":            {rows: 0, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, sessions, transcriptPurge, h := setupSessionDeleteTest(t, nil)
			conversation := convID(7001 + tc.rows)
			handlers.RecordTurnOriginForTest(conversation, agentruntime.RunRequest{GatewayToken: "session-token"})
			require.True(t, handlers.HasTurnOrigin(conversation))
			sessions.EXPECT().Delete(gomock.Any(), devicefp.Initiator(""), conversation).Return(tc.rows, nil)
			transcriptPurge.EXPECT().DeleteAll(gomock.Any(), devicefp.Initiator(""), conversation).Return(tc.rows, nil)

			_, err := h.Delete(ctx, &agentrewire.SessionDeleteRequest{ConversationId: conversation})
			require.NoError(t, err)

			assert.Equal(t, tc.kept, handlers.HasTurnOrigin(conversation))
		})
	}
}

// pairedConnContext 是一条只完成了配对的连接:有设备指纹("fp-account-wide",沿用
// accountConnContext 的固定值),没有账号。
func pairedConnContext(t *testing.T) context.Context {
	t.Helper()
	return accountConnContext(t, "")
}

// Given 账号鉴权的调用方(server)删除时没点名发起端, When 这条对话是另一台桌面发起
// 的, Then 按对话找到它的主人,转录与会话行都对那个对端删掉 —— 按调用方自己的指纹收窄
// 会删 0 行却报成功,server 就把这台机器记成「已删除」(决策 16 / 问题 7)。
func TestSessionDelete_GivenAccountCallerWithoutInitiator_ThenDeletesTheOwnersConversation(t *testing.T) {
	_, sessions, transcriptPurge, h := setupSessionDeleteTest(t, func() string { return "acct-1" })
	sessions.EXPECT().OwnerOf(gomock.Any(), convID(7)).Return(devicefp.Initiator("fp-desktop"), true, nil)
	gomock.InOrder(
		transcriptPurge.EXPECT().DeleteAll(gomock.Any(), devicefp.Initiator("fp-desktop"), convID(7)).Return(int64(12), nil),
		sessions.EXPECT().Delete(gomock.Any(), devicefp.Initiator("fp-desktop"), convID(7)).Return(int64(1), nil),
	)

	got, err := h.Delete(accountConnContext(t, "acct-1"), &agentrewire.SessionDeleteRequest{ConversationId: convID(7)})
	require.NoError(t, err)
	assert.True(t, got.Deleted)
}

// Given 账号鉴权的调用方没点名发起端, When 这台机器上已经没有这条对话(补删待办重放),
// Then 照样报成功、不去删任何东西 —— 报错会让 server 那条待办永远重放下去。
func TestSessionDelete_GivenAccountCallerAndMissingConversation_ThenSucceeds(t *testing.T) {
	_, sessions, _, h := setupSessionDeleteTest(t, func() string { return "acct-1" })
	sessions.EXPECT().OwnerOf(gomock.Any(), convID(7)).Return(devicefp.Initiator(""), false, nil)

	got, err := h.Delete(accountConnContext(t, "acct-1"), &agentrewire.SessionDeleteRequest{ConversationId: convID(7)})
	require.NoError(t, err)
	assert.True(t, got.Deleted)
}

// Given 账号鉴权的调用方, When 找对话主人这一步失败, Then 整个调用报错 —— 交出成功
// 会让 server 勾掉待办,这条对话就永远留在这台机器上了。
func TestSessionDelete_GivenAccountCallerAndOwnerLookupFails_ThenReportsFailure(t *testing.T) {
	_, sessions, _, h := setupSessionDeleteTest(t, func() string { return "acct-1" })
	sessions.EXPECT().OwnerOf(gomock.Any(), convID(7)).Return(devicefp.Initiator(""), false, errors.New("disk is gone"))

	_, err := h.Delete(accountConnContext(t, "acct-1"), &agentrewire.SessionDeleteRequest{ConversationId: convID(7)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk is gone")
}

// Given 账号鉴权的调用方点名了发起端, When 删除, Then 照旧对点名的那个对端删,不另去
// 找主人(点名是账号级能力,见 ResolveSessionPeer)。
func TestSessionDelete_GivenAccountCallerNamingAnInitiator_ThenDeletesForThatPeer(t *testing.T) {
	_, sessions, transcriptPurge, h := setupSessionDeleteTest(t, func() string { return "acct-1" })
	transcriptPurge.EXPECT().DeleteAll(gomock.Any(), devicefp.Initiator("fp-named"), convID(7)).Return(int64(3), nil)
	sessions.EXPECT().Delete(gomock.Any(), devicefp.Initiator("fp-named"), convID(7)).Return(int64(1), nil)

	got, err := h.Delete(accountConnContext(t, "acct-1"),
		&agentrewire.SessionDeleteRequest{ConversationId: convID(7), PeerFingerprint: "fp-named"})
	require.NoError(t, err)
	assert.True(t, got.Deleted)
}

// Given 局域网配对的桌面(没有账号)删除时没点名发起端, When 这条对话是别的对端发起的,
// Then 删除仍按它自己的指纹收窄、不去找主人 —— 配对身份只能删自己发起的对话(决策 16);
// 那条对话主人的常驻子进程(以及 pi 此刻在飞的那一轮)也原样不动:释放广播只按对话号
// 折算的进程内键走、不分对端,删 0 行时照发就等于让配对身份打断别人的会话。
func TestSessionDelete_GivenPairedCallerWithoutInitiator_ThenStaysScopedToItsOwnPeer(t *testing.T) {
	recorder := &sessionReleaseRecorder{}
	defer agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, recorder)()

	_, sessions, transcriptPurge, h := setupSessionDeleteTest(t, func() string { return "acct-1" })
	// OwnerOf 没有期望:严格 mock 上调用到即失败。
	transcriptPurge.EXPECT().DeleteAll(gomock.Any(), devicefp.Initiator("fp-account-wide"), convID(7)).Return(int64(0), nil)
	sessions.EXPECT().Delete(gomock.Any(), devicefp.Initiator("fp-account-wide"), convID(7)).Return(int64(0), nil)

	got, err := h.Delete(pairedConnContext(t), &agentrewire.SessionDeleteRequest{ConversationId: convID(7)})
	require.NoError(t, err)
	assert.True(t, got.Deleted)
	assert.Empty(t, recorder.Released(), "删 0 行的那条对话不是调用方的,它的子进程不归调用方放")
}
