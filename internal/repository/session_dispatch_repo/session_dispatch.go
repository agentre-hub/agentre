// Package session_dispatch_repo 提供会话派发关系(session_dispatches)的持久化访问。
package session_dispatch_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/session_dispatch_entity"
)

//go:generate mockgen -source session_dispatch.go -destination mock_session_dispatch_repo/mock_session_dispatch.go

// StateChange 是一次状态推进。Finishtime / ReplyMessageID 为 0 时不写(转入运行中只带 Status)。
type StateChange struct {
	Status         string
	Finishtime     int64
	ReplyMessageID int64
}

// UploadClaim 是一条就要上传的记录:New 表示它这才归入账号;两个 Saved 是此刻已知保存在账号里
// 的那一端。
type UploadClaim struct {
	ID              int64
	New             bool
	DispatcherSaved bool
	DispatchedSaved bool
}

// SessionDispatchRepo 是会话派发关系的读写口。
//
// 两个列表口只交回两端会话都在本机、且都没有删除的记录,带出两端的本机主键;其余的留在表里但不
// 出现。删除都是软删,没送到账号的由同步层补推(ListUnsyncedTombstones)。
type SessionDispatchRepo interface {
	// Create 记下本机的一次派发,回填 ID 与同步标识;Createtime 为 0 时取当前时间。
	Create(ctx context.Context, row *session_dispatch_entity.SessionDispatch) error
	// UpdateState 推进一条还没进入终态的记录并交回它;已进入终态(finishtime>0)或已删掉的行不改,
	// 没改到时交回 nil,不算错。
	UpdateState(ctx context.Context, id int64, change StateChange) (*session_dispatch_entity.SessionDispatch, error)
	// FinishUnfinished 把本机派发、还没进入终态(finishtime=0)的记录收成 status,交回改了几行。
	FinishUnfinished(ctx context.Context, status string, finishtime int64) (int64, error)
	// ListByDispatcher 交回本会话派发出去的记录,先派发的在前。
	ListByDispatcher(ctx context.Context, sessionID int64) ([]*session_dispatch_entity.SessionDispatch, error)
	// ListByDispatched 交回派发了本会话的记录,先派发的在前。
	ListByDispatched(ctx context.Context, sessionID int64) ([]*session_dispatch_entity.SessionDispatch, error)
	// DeleteBySession 删掉与本会话有关的全部记录(两个方向)并清掉其中的对话内容,会话被删除时的
	// 清理;会话行可以已经软删。
	DeleteBySession(ctx context.Context, sessionID int64) error

	// SaveFromSync 落地账号里别的设备派发的一条:ID 为 0 时插入,否则更新随账号走的那几列。
	SaveFromSync(ctx context.Context, row *session_dispatch_entity.SessionDispatch) error
	// DeleteBySyncID 按同步标识删掉一条。
	DeleteBySyncID(ctx context.Context, syncID string) error
	// ListPending 列出本机派发的、还有东西要往 accountID 上传的存活记录:不属于它、有没推的变化,
	// 或还有一端没补上。同步之前就有的记录(没有同步标识)不在其中。
	ListPending(ctx context.Context, accountID int64) ([]*session_dispatch_entity.SessionDispatch, error)
	// Claim 记下这些记录就要上传:归属、已保存的两端,并清掉「有变化没推」。
	Claim(ctx context.Context, accountID int64, claims []UploadClaim) error
	// ReleaseUnversioned 把归了 accountID、账号却没有的存活行(没有版本号)退回未归属。
	ReleaseUnversioned(ctx context.Context, accountID int64) error
}

var defaultSessionDispatch SessionDispatchRepo

func SessionDispatch() SessionDispatchRepo             { return defaultSessionDispatch }
func RegisterSessionDispatch(impl SessionDispatchRepo) { defaultSessionDispatch = impl }
func NewSessionDispatch() SessionDispatchRepo          { return &sessionDispatchRepo{} }

type sessionDispatchRepo struct{}

func table(ctx context.Context) *gorm.DB {
	return db.Ctx(ctx).Model(&session_dispatch_entity.SessionDispatch{})
}

func (r *sessionDispatchRepo) Create(ctx context.Context, row *session_dispatch_entity.SessionDispatch) error {
	if row.Createtime == 0 {
		row.Createtime = time.Now().UnixMilli()
	}
	row.RowStatus, row.SyncPending = consts.ACTIVE, true
	row.EnsureSyncID()
	return db.Ctx(ctx).Create(row).Error
}

func (r *sessionDispatchRepo) UpdateState(ctx context.Context, id int64, change StateChange) (*session_dispatch_entity.SessionDispatch, error) {
	updates := map[string]any{"run_status": change.Status, "sync_pending": true}
	if change.Finishtime > 0 {
		updates["finishtime"] = change.Finishtime
	}
	if change.ReplyMessageID > 0 {
		updates["reply_message_id"] = change.ReplyMessageID
	}
	res := table(ctx).Where("id = ? AND finishtime = 0 AND status = ?", id, consts.ACTIVE).Updates(updates)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	row := &session_dispatch_entity.SessionDispatch{}
	err := db.Ctx(ctx).Where("id = ?", id).Take(row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (r *sessionDispatchRepo) FinishUnfinished(ctx context.Context, status string, finishtime int64) (int64, error) {
	res := table(ctx).
		Where("finishtime = 0 AND remote = ? AND status = ?", false, consts.ACTIVE).
		Updates(map[string]any{"run_status": status, "finishtime": finishtime, "sync_pending": true})
	return res.RowsAffected, res.Error
}

func listVisible(ctx context.Context, where string, sessionID int64) ([]*session_dispatch_entity.SessionDispatch, error) {
	var rows []*session_dispatch_entity.SessionDispatch
	if err := table(ctx).
		Select("session_dispatches.*, dispatcher.id AS dispatcher_session_id, dispatched.id AS dispatched_session_id").
		Joins("JOIN chat_sessions AS dispatcher ON dispatcher.conversation_id = session_dispatches.dispatcher_conversation_id AND dispatcher.status = ?", consts.ACTIVE).
		Joins("JOIN chat_sessions AS dispatched ON dispatched.conversation_id = session_dispatches.dispatched_conversation_id AND dispatched.status = ?", consts.ACTIVE).
		Where("session_dispatches.status = ?", consts.ACTIVE).
		Where(where, sessionID).Order("session_dispatches.id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *sessionDispatchRepo) ListByDispatcher(ctx context.Context, sessionID int64) ([]*session_dispatch_entity.SessionDispatch, error) {
	return listVisible(ctx, "dispatcher.id = ?", sessionID)
}

func (r *sessionDispatchRepo) ListByDispatched(ctx context.Context, sessionID int64) ([]*session_dispatch_entity.SessionDispatch, error) {
	return listVisible(ctx, "dispatched.id = ?", sessionID)
}

// softDelete 留下行供同步层送出墓碑,对话内容不留。
func softDelete(ctx context.Context, where string, args ...any) error {
	return table(ctx).Where(where, args...).
		Updates(map[string]any{"status": consts.DELETE, "task": "", "reply_message_id": 0}).Error
}

func (r *sessionDispatchRepo) DeleteBySession(ctx context.Context, sessionID int64) error {
	// 不看会话的状态:删除会话时它的行已经软删。
	const ofSession = "(SELECT conversation_id FROM chat_sessions WHERE id = ?)"
	return softDelete(ctx,
		"(dispatcher_conversation_id = "+ofSession+" OR dispatched_conversation_id = "+ofSession+") AND status = ?",
		sessionID, sessionID, consts.ACTIVE)
}

func (r *sessionDispatchRepo) SaveFromSync(ctx context.Context, row *session_dispatch_entity.SessionDispatch) error {
	if row.ID == 0 {
		row.Remote, row.RowStatus = true, consts.ACTIVE
		return db.Ctx(ctx).Create(row).Error
	}
	return table(ctx).Where("id = ?", row.ID).Updates(map[string]any{
		"dispatcher_conversation_id": row.DispatcherConversationID,
		"dispatched_conversation_id": row.DispatchedConversationID,
		"method":                     row.Method,
		"isolated":                   row.Isolated,
		"run_status":                 row.Status,
		"createtime":                 row.Createtime,
		"finishtime":                 row.Finishtime,
	}).Error
}

func (r *sessionDispatchRepo) DeleteBySyncID(ctx context.Context, syncID string) error {
	if syncID == "" {
		return nil
	}
	// `AND sync_id != ''` 让 SQLite 用得上部分唯一索引,同 syncstate_repo 的 whereSyncID。
	return softDelete(ctx, "sync_id = ? AND sync_id != ''", syncID)
}

func (r *sessionDispatchRepo) ListPending(ctx context.Context, accountID int64) ([]*session_dispatch_entity.SessionDispatch, error) {
	var rows []*session_dispatch_entity.SessionDispatch
	err := db.Ctx(ctx).
		Where("remote = ? AND status = ? AND sync_deleted_at = 0 AND sync_id != ''", false, consts.ACTIVE).
		Where("sync_account_id <> ? OR sync_pending = ? OR dispatcher_saved = ? OR dispatched_saved = ?",
			accountID, true, false, false).
		Order("id ASC").Find(&rows).Error
	return rows, err
}

func (r *sessionDispatchRepo) Claim(ctx context.Context, accountID int64, claims []UploadClaim) error {
	if len(claims) == 0 {
		return nil
	}
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		for _, c := range claims {
			updates := map[string]any{
				"dispatcher_saved": c.DispatcherSaved, "dispatched_saved": c.DispatchedSaved, "sync_pending": false,
			}
			if c.New {
				// 别的账号那套序列里的版本号在这里不作数。
				updates["sync_account_id"], updates["sync_version"] = accountID, 0
			}
			if err := tx.Model(&session_dispatch_entity.SessionDispatch{}).Where("id = ?", c.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *sessionDispatchRepo) ReleaseUnversioned(ctx context.Context, accountID int64) error {
	return table(ctx).
		Where("sync_account_id = ? AND sync_version = 0 AND status = ? AND sync_deleted_at = 0", accountID, consts.ACTIVE).
		Update("sync_account_id", 0).Error
}
