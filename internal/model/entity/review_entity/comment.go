package review_entity

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// Thread 是锚定在 diff 某几行上的对话串。草稿只有发起人自己看得见、可编辑 / 删除；
// 发布之后靠 Resolved 折叠。锚点被后续轮次改掉时由服务层标「已过时」，本行只保留
// 原始片段。
type Thread struct {
	ID       int64 `gorm:"column:id;primaryKey;autoIncrement"`
	ReviewID int64 `gorm:"column:review_id;type:bigint;not null;default:0"`
	// Round 是写这条评论时审阅所处的轮次。
	Round     int    `gorm:"column:round;type:int;not null;default:0"`
	Path      string `gorm:"column:path;type:text;not null;default:''"`
	Side      string `gorm:"column:side;type:text;not null;default:''"`
	StartLine int    `gorm:"column:start_line;type:int;not null;default:0"`
	EndLine   int    `gorm:"column:end_line;type:int;not null;default:0"`
	// Snippet 是被评论的那段原代码（该轮次那一侧的内容）。
	Snippet  string `gorm:"column:snippet;type:text;not null;default:''"`
	Resolved bool   `gorm:"column:resolved;type:boolean;not null;default:0"`
	Draft    bool   `gorm:"column:draft;type:boolean;not null;default:0"`

	Status                   int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Thread) TableName() string { return "review_threads" }

func (t *Thread) IsDraft() bool    { return t != nil && t.Draft }
func (t *Thread) IsResolved() bool { return t != nil && t.Resolved }

// Check 校验锚点：路径非空、两侧之一、行号有序且从 1 起。锚点是评论唯一的位置，
// 校验不了的锚点挂到哪一行都会漂。
func (t *Thread) Check(ctx context.Context) error {
	if t == nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if t.ReviewID < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if strings.TrimSpace(t.Path) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if t.Side != sharedreview.SideBase && t.Side != sharedreview.SideSource {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if t.StartLine < 1 || t.EndLine < t.StartLine {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}

// Comment 是对话串里的一条回复，或者整体意见动态下的一条回复——两者业务上二选一。
// 草稿对话串的首条评论在提交前可编辑正文，因此维护本地 Updatetime 供上行排序与冲突检测。
// 读取 ActorAgentID 时必须经 review_repo.Review().ResolveAgentIDs 与 ResolveAgentID。
type Comment struct {
	ID       int64 `gorm:"column:id;primaryKey;autoIncrement"`
	ReviewID int64 `gorm:"column:review_id;type:bigint;not null;default:0"`
	ThreadID int64 `gorm:"column:thread_id;type:bigint;not null;default:0"`
	// ActivityID 非零表示这条评论回的是某次「整体意见」，没有「已解决」状态。
	ActivityID       int64  `gorm:"column:activity_id;type:bigint;not null;default:0"`
	ActorKind        string `gorm:"column:actor_kind;type:text;not null;default:''"`
	ActorAgentID     int64  `gorm:"column:actor_agent_id;type:bigint;not null;default:0"`
	ActorAgentSyncID string `gorm:"column:actor_agent_sync_id;type:text;not null;default:''"`
	Body             string `gorm:"column:body;type:text;not null;default:''"`

	Status                   int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Comment) TableName() string { return "review_comments" }

// Check 校验正文与「挂在谁下面」二选一，以及操作者枚举。
func (c *Comment) Check(ctx context.Context) error {
	if c == nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if strings.TrimSpace(c.Body) == "" || c.ReviewID < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if c.ActorKind != sharedreview.ActorUser && c.ActorKind != sharedreview.ActorAgent {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	// 二选一：挂在对话串上（可回复、可标记已解决），或者挂在整体意见动态下。
	if (c.ThreadID > 0) == (c.ActivityID > 0) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}
