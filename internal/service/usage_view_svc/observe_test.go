package usage_view_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
)

// Given 用量页要跟着新用量更新, When 账本写入, Then 落库之后才通知一次;事务里的写入等整笔提交,
// 写不进去、回滚、没有东西可写时都不通知。
func TestObserve_NotifiesOnceTheRowsAreVisible(t *testing.T) {
	ctx := context.Background()
	rows := []*usage_entity.Record{{ConversationID: "c", DedupeID: "d"}}
	repo := mock_usage_repo.NewMockUsageRepo(gomock.NewController(t))
	repo.EXPECT().Atomically(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }).AnyTimes()
	notified := 0
	observed := usage_view_svc.Observe(repo, func() { notified++ })

	repo.EXPECT().Append(gomock.Any(), rows).Return(nil).Times(4)
	require.NoError(t, observed.Append(ctx, rows))
	assert.Equal(t, 1, notified)

	require.NoError(t, observed.Atomically(ctx, func(ctx context.Context) error {
		require.NoError(t, observed.Append(ctx, rows))
		require.NoError(t, observed.Append(ctx, rows))
		assert.Equal(t, 1, notified, "还没提交")
		return nil
	}))
	assert.Equal(t, 2, notified)

	require.Error(t, observed.Atomically(ctx, func(ctx context.Context) error {
		require.NoError(t, observed.Append(ctx, rows))
		return errors.New("rollback")
	}))
	require.NoError(t, observed.Atomically(ctx, func(context.Context) error { return nil }))

	repo.EXPECT().Append(gomock.Any(), rows).Return(errors.New("disk full"))
	require.Error(t, observed.Append(ctx, rows))
	repo.EXPECT().Append(gomock.Any(), gomock.Nil()).Return(nil)
	require.NoError(t, observed.Append(ctx, nil))
	assert.Equal(t, 2, notified)
}
