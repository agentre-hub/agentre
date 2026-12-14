package attachment_repo_test

import (
	"context"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/repository/attachment_repo"
)

func setupAttachmentRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, attachment_repo.AttachmentRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, attachment_repo.NewAttachment()
}

func TestAttachmentRepo_CRUDAndQueries(t *testing.T) {
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	Convey("AttachmentRepo 基本读写与前缀解析", t, func() {
		Convey("FindBySHA256 命中时返回行，未命中返回 (nil, nil)", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			rows := sqlmock.NewRows([]string{
				"id", "sha256", "size", "mime", "state", "upload_error",
				"attempts", "next_retry_at", "last_referenced_at", "createtime", "updatetime",
			}).AddRow(1, hash, 42, "image/png", attachment_repo.StateLocal, "", 0, 0, 1000, 1000, 1000)

			mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `review_attachments` WHERE sha256 = ? ORDER BY `review_attachments`.`id` LIMIT ?")).
				WithArgs(hash, 1).
				WillReturnRows(rows)

			got, err := repo.FindBySHA256(ctx, hash)
			So(err, ShouldBeNil)
			So(got, ShouldNotBeNil)
			So(got.SHA256, ShouldEqual, hash)
			So(got.Size, ShouldEqual, int64(42))
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("FindBySHA256 查无记录时返回 nil, nil", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `review_attachments` WHERE sha256 = ? ORDER BY `review_attachments`.`id` LIMIT ?")).
				WithArgs(hash, 1).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))

			got, err := repo.FindBySHA256(ctx, hash)
			So(err, ShouldBeNil)
			So(got, ShouldBeNil)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("Create 插入新行并回填自增 ID", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO `review_attachments`").
				WillReturnResult(sqlmock.NewResult(7, 1))
			mock.ExpectCommit()

			row := &attachment_repo.Attachment{
				SHA256:           hash,
				Size:             128,
				MIME:             "text/plain",
				State:            attachment_repo.StateLocal,
				LastReferencedAt: 1000,
				Createtime:       1000,
				Updatetime:       1000,
			}
			So(repo.Create(ctx, row), ShouldBeNil)
			So(row.ID, ShouldEqual, int64(7))
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("ListByPrefix 按前缀匹配并受 limit 限制", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			rows := sqlmock.NewRows([]string{"id", "sha256", "size", "mime", "state"}).
				AddRow(1, hash, 10, "text/plain", attachment_repo.StateUploaded)
			mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `review_attachments` WHERE sha256 LIKE ? ORDER BY id ASC LIMIT ?")).
				WithArgs("aaaaaaaa%", 2).
				WillReturnRows(rows)

			got, err := repo.ListByPrefix(ctx, "aaaaaaaa", 2)
			So(err, ShouldBeNil)
			So(len(got), ShouldEqual, 1)
			So(got[0].SHA256, ShouldEqual, hash)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("DeleteBySHA256 按内容哈希删除行", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `review_attachments` WHERE sha256 = ?")).
				WithArgs(hash).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			So(repo.DeleteBySHA256(ctx, hash), ShouldBeNil)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	})
}

func TestAttachmentRepo_UploadQueueAndSweepQueries(t *testing.T) {
	hash := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	Convey("AttachmentRepo 上传队列与清理查询", t, func() {
		Convey("MarkPending 仅把 local 行推进为 pending", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `review_attachments` SET").
				WithArgs(int64(0), attachment_repo.StatePending, int64(5000), hash, attachment_repo.StateLocal).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			So(repo.MarkPending(ctx, []string{hash}, 5000), ShouldBeNil)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("ListPendingUploads 按重试时刻列出全部 pending 行", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			rows := sqlmock.NewRows([]string{"id", "sha256", "state", "next_retry_at"}).
				AddRow(2, hash, attachment_repo.StatePending, 4000)
			mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `review_attachments` WHERE state = ? ORDER BY next_retry_at ASC, id ASC")).
				WithArgs(attachment_repo.StatePending).
				WillReturnRows(rows)

			got, err := repo.ListPendingUploads(ctx)
			So(err, ShouldBeNil)
			So(len(got), ShouldEqual, 1)
			So(got[0].SHA256, ShouldEqual, hash)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("ResetStuckUploading 把上次崩溃遗留的 uploading 行恢复为 pending", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `review_attachments` SET").
				WithArgs(int64(0), attachment_repo.StatePending, int64(6000), attachment_repo.StateUploading).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			So(repo.ResetStuckUploading(ctx, 6000), ShouldBeNil)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("ResetQuotaRetries 把 quota 行复位为 pending 并清零重试计数", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `review_attachments` SET").
				WithArgs(0, int64(0), attachment_repo.StatePending, int64(7000), "", attachment_repo.StateQuota).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			So(repo.ResetQuotaRetries(ctx, 7000), ShouldBeNil)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("ListUnreferencedBefore 排除 uploading 行并按 cutoff 过滤", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			rows := sqlmock.NewRows([]string{"id", "sha256", "state", "last_referenced_at", "createtime"}).
				AddRow(3, hash, attachment_repo.StateUploaded, 100, 100)
			mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `review_attachments` WHERE last_referenced_at < ? AND createtime < ? AND state != ? ORDER BY id ASC")).
				WithArgs(int64(9000), int64(9000), attachment_repo.StateUploading).
				WillReturnRows(rows)

			got, err := repo.ListUnreferencedBefore(ctx, 9000)
			So(err, ShouldBeNil)
			So(len(got), ShouldEqual, 1)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("SyncableAttachmentHashes 仅汇总属于指定账号或未认领审阅的存活附件", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			actJSON := `[{"sha256":"` + hash + `","name":"a.png","mime":"image/png","size":10}]`
			mock.ExpectQuery("SELECT `review_activities`\\.`attachments_json` FROM `review_activities`").
				WithArgs(consts.ACTIVE, consts.ACTIVE, int64(7), int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"attachments_json"}).AddRow(actJSON))
			mock.ExpectQuery("SELECT `review_comments`\\.`attachments_json` FROM `review_comments`").
				WithArgs(consts.ACTIVE, consts.ACTIVE, int64(7), int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"attachments_json"}))

			got, err := repo.SyncableAttachmentHashes(ctx, 7)
			So(err, ShouldBeNil)
			_, ok := got[hash]
			So(ok, ShouldBeTrue)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("TouchReferenced 批量刷新引用时间", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `review_attachments` SET").
				WithArgs(int64(8000), int64(8000), hash).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			So(repo.TouchReferenced(ctx, []string{hash}, 8000), ShouldBeNil)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		Convey("FindOriginDevice 优先从动态表取来源设备指纹", func() {
			ctx, mock, repo := setupAttachmentRepo(t)
			mock.ExpectQuery("SELECT `sync_origin_fingerprint` FROM `review_activities`").
				WithArgs(consts.ACTIVE, `%"`+hash+`"%`, 1).
				WillReturnRows(sqlmock.NewRows([]string{"sync_origin_fingerprint"}).AddRow("sha256:dev-a"))

			origin, err := repo.FindOriginDevice(ctx, hash)
			So(err, ShouldBeNil)
			So(origin, ShouldEqual, "sha256:dev-a")
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	})
}
