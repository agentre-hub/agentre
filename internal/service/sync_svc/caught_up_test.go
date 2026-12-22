package sync_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Status.CaughtUp 回答「本机的数据是不是这个账号的全部」。LastSuccessAt 每落一页就更新，
// 首轮拉到一半时已经非零，不能拿来判断「账号里没有某样东西」（规格 2026-12-18 决策 3）。

func caughtUp(t *testing.T, h *harness) bool {
	t.Helper()
	st, err := h.svc.Status(context.Background())
	require.NoError(t, err)
	return st.CaughtUp
}

func TestStatus_GivenTheFirstPullStopsHalfway_ThenItIsNotCaughtUpUntilTheRestArrives(t *testing.T) {
	h := newHarness(t, true)
	assert.False(t, caughtUp(t, h), "还没同步过")

	h.transport.pages = []*syncwire.PullPage{
		{Items: []syncwire.PullItem{projectItem("p-1", "one", 1)}, NextCursor: 1, HasMore: true},
	}
	h.transport.pullErrs = []error{nil, errors.New("connection reset")}
	require.Error(t, h.svc.SyncOnce(context.Background()))
	st, err := h.svc.Status(context.Background())
	require.NoError(t, err)
	require.NotZero(t, st.LastSuccessAt, "前提：第一页已经落地并记了时间")
	assert.False(t, st.CaughtUp)

	h.transport.pullErrs = nil
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}
	require.NoError(t, h.svc.SyncOnce(context.Background()))
	assert.True(t, caughtUp(t, h))
}

func TestStatus_GivenAnotherAccountCaughtUp_ThenThisAccountIsNot(t *testing.T) {
	h := newHarness(t, true)
	h.svc.markCaughtUp(8)
	assert.False(t, caughtUp(t, h), "当前账号是 7")
	h.svc.markCaughtUp(7)
	assert.True(t, caughtUp(t, h))
}

// 未登录与「读不出登录状态」是两回事：报成未登录，启动时的自动添加就会把还没拉完的账号
// 当成空账号，再建一套配置。
func TestStatus_GivenTheSignInStateCannotBeRead_ThenItIsAnErrorNotSignedOut(t *testing.T) {
	h := newHarness(t, true)
	broken := mock_server_state_repo.NewMockServerStateRepo(gomock.NewController(t))
	broken.EXPECT().Get(gomock.Any()).Return(nil, errors.New("database is locked")).AnyTimes()
	server_state_repo.RegisterServerState(broken)

	_, err := h.svc.Status(context.Background())

	assert.ErrorContains(t, err, "database is locked")
}
