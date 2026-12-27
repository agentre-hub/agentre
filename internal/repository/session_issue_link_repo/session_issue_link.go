// Package session_issue_link_repo 提供会话 ↔ 看板任务关联(session_issue_links)的持久化访问。
package session_issue_link_repo

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/internal/model/entity/session_issue_link_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
)

//go:generate mockgen -source session_issue_link.go -destination mock_session_issue_link_repo/mock_session_issue_link.go

// SessionIssueLinkRepo 是会话 ↔ 任务关联的读写口。
//
// 三个读口只交回会话在本机、且没有删除的关联,SessionID 是那条会话的主键;会话不在本机的
// 关联留在表里但不出现。删除都是软删,没送到账号的由同步层补推(ListUnsyncedTombstones)。
type SessionIssueLinkRepo interface {
	// Link 关联一对(会话,任务)并交回新写的行;已关联时不重复写,交回 nil(幂等)。
	Link(ctx context.Context, conversationID string, issueID int64) (*session_issue_link_entity.SessionIssueLink, error)
	// Unlink 取消一对关联并交回被取消的行;本来就没有时交回 nil,不报错(幂等)。
	Unlink(ctx context.Context, sessionID, issueID int64) (*session_issue_link_entity.SessionIssueLink, error)
	// ListBySession 交回本会话的全部关联,先关联的在前。
	ListBySession(ctx context.Context, sessionID int64) ([]*session_issue_link_entity.SessionIssueLink, error)
	// ListByIssues 一条查询交回关联了这些任务的全部记录,先关联的在前;没有任务时不查库。
	ListByIssues(ctx context.Context, issueIDs []int64) ([]*session_issue_link_entity.SessionIssueLink, error)
	// CountByIssues 一次分组查询数出每个任务关联的会话数;没有关联的任务不在结果里。
	CountByIssues(ctx context.Context, issueIDs []int64) (map[int64]int64, error)
	// DeleteBySession 清掉本会话的全部关联(会话被删除时;会话行可以已经软删)。
	DeleteBySession(ctx context.Context, sessionID int64) error
	// DeleteByIssue 清掉本任务的全部关联(任务被删除时,含同步下行的删除)。
	DeleteByIssue(ctx context.Context, issueID int64) error

	// UpsertFromSync 落地账号里的一条关联(row.SyncID 是账号里那个标识):本机已经关联着同一对
	// 时让那一行改用它,否则插一行。
	UpsertFromSync(ctx context.Context, row *session_issue_link_entity.SessionIssueLink) error
	// DeleteBySyncID 按同步标识取消一条关联。
	DeleteBySyncID(ctx context.Context, syncID string) error
	// ListUnclaimed 列出还不属于 accountID 的存活关联。
	ListUnclaimed(ctx context.Context, accountID int64) ([]*session_issue_link_entity.SessionIssueLink, error)
	// Claim 把这些行归入 accountID,版本号一并清零(别的账号的版本号在这里不作数)。
	Claim(ctx context.Context, accountID int64, ids []int64) error
	// ReleaseUnversioned 把归了 accountID、账号却没有的存活行(没有版本号)退回未归属。
	ReleaseUnversioned(ctx context.Context, accountID int64) error
}

var defaultSessionIssueLink SessionIssueLinkRepo

func SessionIssueLink() SessionIssueLinkRepo             { return defaultSessionIssueLink }
func RegisterSessionIssueLink(impl SessionIssueLinkRepo) { defaultSessionIssueLink = impl }
func NewSessionIssueLink() SessionIssueLinkRepo          { return &sessionIssueLinkRepo{} }

type sessionIssueLinkRepo struct{}

// ofSession 按本机主键认出会话的对话标识。不看会话的状态:删除会话时行已经软删。
const ofSession = "conversation_id = (SELECT conversation_id FROM chat_sessions WHERE id = ?)"

// claimBatchSize 是一条 UPDATE 带的主键上限(SQLite 的绑定变量数有上限)。
const claimBatchSize = 500

func (r *sessionIssueLinkRepo) Link(ctx context.Context, conversationID string, issueID int64) (*session_issue_link_entity.SessionIssueLink, error) {
	row := &session_issue_link_entity.SessionIssueLink{
		ConversationID: conversationID, IssueID: issueID, Status: consts.ACTIVE,
		Createtime: time.Now().UnixMilli(),
		SyncMeta:   syncmeta_entity.SyncMeta{SyncID: syncmeta_entity.NewSyncID()},
	}
	res := db.Ctx(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	return row, nil
}

func (r *sessionIssueLinkRepo) Unlink(ctx context.Context, sessionID, issueID int64) (*session_issue_link_entity.SessionIssueLink, error) {
	row := &session_issue_link_entity.SessionIssueLink{}
	err := db.Ctx(ctx).Where(ofSession+" AND issue_id = ? AND status = ?", sessionID, issueID, consts.ACTIVE).Take(row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := softDelete(ctx, "id = ?", row.ID); err != nil {
		return nil, err
	}
	return row, nil
}

func softDelete(ctx context.Context, where string, args ...any) error {
	return db.Ctx(ctx).Model(&session_issue_link_entity.SessionIssueLink{}).
		Where(where, args...).Update("status", consts.DELETE).Error
}

// visible 是会话在本机、且没有删除的存活关联。
func visible(ctx context.Context) *gorm.DB {
	return db.Ctx(ctx).Model(&session_issue_link_entity.SessionIssueLink{}).
		Joins("JOIN chat_sessions ON chat_sessions.conversation_id = session_issue_links.conversation_id AND chat_sessions.status = ?", consts.ACTIVE).
		Where("session_issue_links.status = ?", consts.ACTIVE)
}

func listVisible(ctx context.Context, where string, arg any) ([]*session_issue_link_entity.SessionIssueLink, error) {
	var rows []*session_issue_link_entity.SessionIssueLink
	if err := visible(ctx).Select("session_issue_links.*, chat_sessions.id AS session_id").
		Where(where, arg).Order("session_issue_links.id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *sessionIssueLinkRepo) ListBySession(ctx context.Context, sessionID int64) ([]*session_issue_link_entity.SessionIssueLink, error) {
	return listVisible(ctx, "chat_sessions.id = ?", sessionID)
}

func (r *sessionIssueLinkRepo) ListByIssues(ctx context.Context, issueIDs []int64) ([]*session_issue_link_entity.SessionIssueLink, error) {
	if len(issueIDs) == 0 {
		return nil, nil
	}
	return listVisible(ctx, "session_issue_links.issue_id IN ?", issueIDs)
}

func (r *sessionIssueLinkRepo) CountByIssues(ctx context.Context, issueIDs []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	if len(issueIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		IssueID int64 `gorm:"column:issue_id"`
		N       int64 `gorm:"column:n"`
	}
	if err := visible(ctx).
		Select("issue_id, COUNT(*) AS n").
		Where("session_issue_links.issue_id IN ?", issueIDs).
		Group("issue_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.IssueID] = row.N
	}
	return out, nil
}

func (r *sessionIssueLinkRepo) DeleteBySession(ctx context.Context, sessionID int64) error {
	return softDelete(ctx, ofSession+" AND status = ?", sessionID, consts.ACTIVE)
}

func (r *sessionIssueLinkRepo) DeleteByIssue(ctx context.Context, issueID int64) error {
	return softDelete(ctx, "issue_id = ? AND status = ?", issueID, consts.ACTIVE)
}

func (r *sessionIssueLinkRepo) UpsertFromSync(ctx context.Context, row *session_issue_link_entity.SessionIssueLink) error {
	res := db.Ctx(ctx).Model(&session_issue_link_entity.SessionIssueLink{}).
		Where("conversation_id = ? AND issue_id = ? AND status = ?", row.ConversationID, row.IssueID, consts.ACTIVE).
		Update("sync_id", row.SyncID)
	if res.Error != nil || res.RowsAffected > 0 {
		return res.Error
	}
	row.Status = consts.ACTIVE
	return db.Ctx(ctx).Create(row).Error
}

func (r *sessionIssueLinkRepo) DeleteBySyncID(ctx context.Context, syncID string) error {
	if syncID == "" {
		return nil
	}
	// `AND sync_id != ''` 让 SQLite 用得上部分唯一索引,同 syncstate_repo 的 whereSyncID。
	return softDelete(ctx, "sync_id = ? AND sync_id != ''", syncID)
}

func (r *sessionIssueLinkRepo) ListUnclaimed(ctx context.Context, accountID int64) ([]*session_issue_link_entity.SessionIssueLink, error) {
	var rows []*session_issue_link_entity.SessionIssueLink
	err := db.Ctx(ctx).
		Where("sync_account_id <> ? AND status = ? AND sync_deleted_at = 0", accountID, consts.ACTIVE).
		Order("id ASC").Find(&rows).Error
	return rows, err
}

func (r *sessionIssueLinkRepo) Claim(ctx context.Context, accountID int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		for chunk := range slices.Chunk(ids, claimBatchSize) {
			if err := tx.Model(&session_issue_link_entity.SessionIssueLink{}).Where("id IN ?", chunk).
				Updates(map[string]any{"sync_account_id": accountID, "sync_version": 0}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *sessionIssueLinkRepo) ReleaseUnversioned(ctx context.Context, accountID int64) error {
	return db.Ctx(ctx).Model(&session_issue_link_entity.SessionIssueLink{}).
		Where("sync_account_id = ? AND sync_version = 0 AND status = ? AND sync_deleted_at = 0", accountID, consts.ACTIVE).
		Update("sync_account_id", 0).Error
}
