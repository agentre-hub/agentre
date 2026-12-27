// Package session_dispatch_entity 存放会话派发关系的持久化实体。
package session_dispatch_entity

import (
	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 派发方式(session_dispatches.method)。
const (
	MethodAgrctlSend = syncwire.DispatchMethodAgrctlSend
	MethodAgentCall  = syncwire.DispatchMethodAgentCall
)

// 派发状态(session_dispatches.run_status);终态取值与子代理卡 SubagentStateBlock.Status 的词表
// 一致,queued 是已登记、起轮尚未成功的「等待」。
const (
	StatusQueued    = syncwire.DispatchStatusQueued
	StatusRunning   = syncwire.DispatchStatusRunning
	StatusCompleted = syncwire.DispatchStatusCompleted
	StatusFailed    = syncwire.DispatchStatusFailed
	StatusCanceled  = syncwire.DispatchStatusCanceled
)

// SessionDispatch 是一次「会话 A 把任务派给会话 B」的记录(agrctl send 带不带 --wait、
// 隔离与否,以及 agent 派发)。自引入起记录,不回填历史。
//
// Finishtime 为 0 表示尚未进入终态;耗时 = Finishtime - Createtime(未终态时按现在算)。
// ReplyMessageID 是被派发方终轮最后那条 assistant 消息,隔离子会话的「最后回复」据它读出。
//
// 它随账号同步(sync kind = session_dispatch),两端至少一端保存到账号才上传,而且只由派发它的
// 那台桌面端写。Task 与 ReplyMessageID 只在本机。同步标识为空的是同步之前就有的记录,永远不
// 上传。会话的本机主键在别的机器上没有意义,所以两端记的是对话标识。
type SessionDispatch struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// 两端的对话标识。空串只出现在别的设备派发的记录上:那一端没有保存到账号。
	DispatcherConversationID string `gorm:"column:dispatcher_conversation_id;type:text;not null;default:''"`
	DispatchedConversationID string `gorm:"column:dispatched_conversation_id;type:text;not null;default:''"`
	Method                   string `gorm:"column:method;type:text;not null"`
	Task                     string `gorm:"column:task;type:text;not null;default:''"`
	Isolated                 bool   `gorm:"column:isolated;type:integer;not null;default:0"`
	// Status 是派发状态,列名 run_status:status 列在本仓是软删标记(见 RowStatus)。
	Status         string `gorm:"column:run_status;type:text;not null;default:'queued'"`
	ReplyMessageID int64  `gorm:"column:reply_message_id;type:integer;not null;default:0"`
	Createtime     int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Finishtime     int64  `gorm:"column:finishtime;type:bigint;not null;default:0"`

	// Remote 为 true 是账号里别的设备派发的:本机不推进它,也不上传它。
	Remote bool `gorm:"column:remote;type:integer;not null;default:0"`
	// DispatcherSaved / DispatchedSaved 是已知保存在当前账号里的那一端,上传只带这些标识。
	DispatcherSaved bool `gorm:"column:dispatcher_saved;type:integer;not null;default:0"`
	DispatchedSaved bool `gorm:"column:dispatched_saved;type:integer;not null;default:0"`
	// SyncPending 为 true 是有变化还没排去上传。它与变化同一条语句写下,登出期间、同步还没装配
	// (启动时)发生的变化因此也不会漏。
	SyncPending bool `gorm:"column:sync_pending;type:integer;not null;default:0"`
	// RowStatus 是软删标记:删除要先送到账号。
	RowStatus int `gorm:"column:status;type:int;not null;default:1"`

	syncmeta_entity.SyncMeta `gorm:"embedded"`

	// 两端会话的本机主键,由按会话的读口联表带出,不落库。
	DispatcherSessionID int64 `gorm:"column:dispatcher_session_id;->;-:migration"`
	DispatchedSessionID int64 `gorm:"column:dispatched_session_id;->;-:migration"`
}

func (SessionDispatch) TableName() string { return "session_dispatches" }

// IsActive 报告这条记录还没被删除。
func (d *SessionDispatch) IsActive() bool { return d != nil && d.RowStatus == consts.ACTIVE }
