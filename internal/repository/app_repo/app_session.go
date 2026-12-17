package app_repo

import (
	"context"
	"strings"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
)

//go:generate mockgen -source app_session.go -destination mock_app_repo/mock_app_session.go

// AppSessionRepo 记录应用或插件与会话之间的发起/通知关联，仅存本机。
type AppSessionRepo interface {
	// Record 幂等记下一次关联；同 (conversation_id, subject_kind, subject_id, kind) 已有则忽略。
	Record(ctx context.Context, s *app_entity.AppSession) error
	// Has 报告某个主体是否发起过或收到过该会话的通知。
	Has(ctx context.Context, conversationID, subjectKind, subjectID string) (bool, error)
	// CountRunningBySubject 用单条关联查询统计指定主体发起且仍处于 running/waiting 的活跃会话数。
	CountRunningBySubject(ctx context.Context, subjectKind, subjectID string) (int64, error)
	ListBySubject(ctx context.Context, subjectKind, subjectID string) ([]*app_entity.AppSession, error)
	ListByConversation(ctx context.Context, conversationID string) ([]*app_entity.AppSession, error)
	// ListStartedByConversations 批量查询指定会话集合中由应用或插件发起的记录（kind=started），
	// 每条会话取最早的一条（按 created_at ASC, id ASC）。
	ListStartedByConversations(ctx context.Context, conversationIDs []string) (map[string]*app_entity.AppSession, error)
	DeleteBySubject(ctx context.Context, subjectKind, subjectID string) error
	DeleteByConversation(ctx context.Context, conversationID string) error
}

var defaultAppSession AppSessionRepo

func AppSession() AppSessionRepo             { return defaultAppSession }
func RegisterAppSession(impl AppSessionRepo) { defaultAppSession = impl }
func NewAppSession() AppSessionRepo          { return &appSessionRepo{} }

type appSessionRepo struct{}

func (r *appSessionRepo) Record(ctx context.Context, s *app_entity.AppSession) error {
	if s.CreatedAt == 0 {
		s.CreatedAt = time.Now().UnixMilli()
	}
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "conversation_id"},
			{Name: "subject_kind"},
			{Name: "subject_id"},
			{Name: "kind"},
		},
		DoNothing: true,
	}).Create(s).Error
}

func (r *appSessionRepo) Has(ctx context.Context, conversationID, subjectKind, subjectID string) (bool, error) {
	if conversationID == "" || subjectKind == "" || subjectID == "" {
		return false, nil
	}
	var count int64
	err := db.Ctx(ctx).Model(&app_entity.AppSession{}).
		Where("conversation_id = ? AND subject_kind = ? AND subject_id = ?", conversationID, subjectKind, subjectID).
		Count(&count).Error
	return count > 0, err
}

func (r *appSessionRepo) CountRunningBySubject(ctx context.Context, subjectKind, subjectID string) (int64, error) {
	if subjectKind == "" || subjectID == "" {
		return 0, nil
	}
	var count int64
	err := db.Ctx(ctx).
		Table("app_sessions").
		Joins("INNER JOIN chat_sessions ON chat_sessions.conversation_id = app_sessions.conversation_id").
		Where(
			"app_sessions.subject_kind = ? AND app_sessions.subject_id = ? AND app_sessions.kind = ? AND chat_sessions.status = ? AND chat_sessions.agent_status IN ?",
			subjectKind, subjectID, app_entity.SessionKindStarted, consts.ACTIVE, []string{"running", "waiting"},
		).
		Count(&count).Error
	return count, err
}

func (r *appSessionRepo) ListBySubject(ctx context.Context, subjectKind, subjectID string) ([]*app_entity.AppSession, error) {
	var rows []*app_entity.AppSession
	err := db.Ctx(ctx).
		Where("subject_kind = ? AND subject_id = ?", subjectKind, subjectID).
		Order("created_at DESC, id DESC").
		Find(&rows).Error
	return rows, err
}

func (r *appSessionRepo) ListByConversation(ctx context.Context, conversationID string) ([]*app_entity.AppSession, error) {
	var rows []*app_entity.AppSession
	err := db.Ctx(ctx).
		Where("conversation_id = ?", conversationID).
		Order("created_at DESC, id DESC").
		Find(&rows).Error
	return rows, err
}

func (r *appSessionRepo) ListStartedByConversations(ctx context.Context, conversationIDs []string) (map[string]*app_entity.AppSession, error) {
	clean := make([]string, 0, len(conversationIDs))
	seen := make(map[string]struct{}, len(conversationIDs))
	for _, cid := range conversationIDs {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			continue
		}
		if _, ok := seen[cid]; ok {
			continue
		}
		seen[cid] = struct{}{}
		clean = append(clean, cid)
	}
	if len(clean) == 0 {
		return nil, nil
	}
	var rows []*app_entity.AppSession
	err := db.Ctx(ctx).
		Where("conversation_id IN ? AND kind = ?", clean, app_entity.SessionKindStarted).
		Order("created_at ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[string]*app_entity.AppSession, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		// 按 created_at ASC, id ASC 排序后，同会话保留最早发起的那一条。
		if _, exists := out[row.ConversationID]; !exists {
			out[row.ConversationID] = row
		}
	}
	return out, nil
}

func (r *appSessionRepo) DeleteBySubject(ctx context.Context, subjectKind, subjectID string) error {
	return db.Ctx(ctx).
		Where("subject_kind = ? AND subject_id = ?", subjectKind, subjectID).
		Delete(&app_entity.AppSession{}).Error
}

func (r *appSessionRepo) DeleteByConversation(ctx context.Context, conversationID string) error {
	return db.Ctx(ctx).
		Where("conversation_id = ?", conversationID).
		Delete(&app_entity.AppSession{}).Error
}
