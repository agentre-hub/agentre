// Package session_issue_link_entity 存放「会话 ↔ 看板任务」关联的持久化实体。
package session_issue_link_entity

import (
	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
)

// SessionIssueLink 是一条「会话关联了任务」。多对多:一个任务可以关联多个会话,一个会话也
// 可以关联多个任务;存活的行里 (ConversationID, IssueID) 唯一。
//
// 它随账号同步(sync kind = session_issue_link),而会话的本地主键只在本机有意义,所以记的是
// 对话标识。本机没有那条会话时行照样留着,读口按 chat_sessions 联表,会话出现之后它就看得见。
//
// 取消关联是软删:删除要先送到账号。再关联是新的一行、新的同步标识。
// 它独立于 issues.session_id(那一列从未被写入,保持原样,不复用)。
type SessionIssueLink struct {
	ID             int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ConversationID string `gorm:"column:conversation_id;type:text;not null"`
	IssueID        int64  `gorm:"column:issue_id;type:integer;not null"`
	Status         int    `gorm:"column:status;type:int;not null;default:1"`
	Createtime     int64  `gorm:"column:createtime;type:bigint;not null;default:0"`

	syncmeta_entity.SyncMeta `gorm:"embedded"`

	// SessionID 是本机那条会话的主键,由按会话 / 按任务的读口联表带出,不落库。
	SessionID int64 `gorm:"column:session_id;->;-:migration"`
}

func (SessionIssueLink) TableName() string { return "session_issue_links" }

// IsActive 报告这条关联还没被取消。
func (l *SessionIssueLink) IsActive() bool { return l != nil && l.Status == consts.ACTIVE }
