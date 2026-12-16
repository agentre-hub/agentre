package app_entity

import "strings"

// AppSession 的主体类型与记录种类。
const (
	SubjectKindApp    = "app"
	SubjectKindPlugin = "plugin"

	SessionKindStarted  = "started"
	SessionKindNotified = "notified"
)

// AppSession 记录哪个本机应用或插件发起过（started）或收到过通知（notified）的会话。
// 用于专用身份的会话可见性校验与应用详情页的会话清单，仅存本机。
type AppSession struct {
	ID             int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ConversationID string `gorm:"column:conversation_id;type:text;not null"`
	SubjectKind    string `gorm:"column:subject_kind;type:text;not null"`
	SubjectID      string `gorm:"column:subject_id;type:text;not null"`
	Kind           string `gorm:"column:kind;type:text;not null"`
	Person         string `gorm:"column:person;type:text;not null;default:''"`
	CreatedAt      int64  `gorm:"column:created_at;type:bigint;not null;default:0"`
}

func (*AppSession) TableName() string { return "app_sessions" }

// Check 校验会话关联记录的必填字段与枚举值。
func (s *AppSession) Check() error {
	if s == nil || strings.TrimSpace(s.ConversationID) == "" {
		return ErrInvalidConversationID
	}
	switch s.SubjectKind {
	case SubjectKindApp, SubjectKindPlugin:
	default:
		return ErrInvalidSubject
	}
	if strings.TrimSpace(s.SubjectID) == "" {
		return ErrInvalidSubject
	}
	switch s.Kind {
	case SessionKindStarted, SessionKindNotified:
	default:
		return ErrInvalidSessionKind
	}
	return nil
}
