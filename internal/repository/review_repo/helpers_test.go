package review_repo_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
)

// testutilsDatabase 是 testutils.Database 的薄包装：本包的几个仓储共用同一套
// sqlmock 上下文，直接在这里收一次返回值的形状。
func testutilsDatabase(t *testing.T) (context.Context, any, sqlmock.Sqlmock) {
	t.Helper()
	ctx, gormDB, mock := testutils.Database(t)
	return ctx, gormDB, mock
}

func setupThreadRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, review_repo.ReviewThreadRepo) {
	t.Helper()
	ctx, _, mock := testutilsDatabase(t)
	return ctx, mock, review_repo.NewReviewThread()
}

func setupCommentRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, review_repo.ReviewCommentRepo) {
	t.Helper()
	ctx, _, mock := testutilsDatabase(t)
	return ctx, mock, review_repo.NewReviewComment()
}

func setupMarkRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, review_repo.ReviewMarkRepo) {
	t.Helper()
	ctx, _, mock := testutilsDatabase(t)
	return ctx, mock, review_repo.NewReviewMark()
}

// syncmetaFor 造一份只有同步标识的元数据：落地一条外来行时本机只需要它自己的标识。
func syncmetaFor(syncID string) syncmeta_entity.SyncMeta {
	return syncmeta_entity.SyncMeta{SyncID: syncID}
}
