package review_entity

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// Mark 是某个审阅者在某一轮对单条完成清单项的「认可 / 要改」标记。
// 同一 (round, item, actor) 至多有一条已发布与一条草稿；草稿允许 Mark 为空串表示显式清除。
type Mark struct {
	ID               int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ReviewID         int64  `gorm:"column:review_id;type:bigint;not null;default:0"`
	Round            int    `gorm:"column:round;type:int;not null;default:0"`
	ItemID           string `gorm:"column:item_id;type:text;not null;default:''"`
	ActorKind        string `gorm:"column:actor_kind;type:text;not null;default:''"`
	ActorAgentID     int64  `gorm:"column:actor_agent_id;type:bigint;not null;default:0"`
	ActorAgentSyncID string `gorm:"column:actor_agent_sync_id;type:text;not null;default:''"`
	Mark             string `gorm:"column:mark;type:text;not null;default:''"`
	Draft            bool   `gorm:"column:draft;type:boolean;not null;default:0"`

	Status                   int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Mark) TableName() string { return "review_marks" }

func (m *Mark) IsDraft() bool { return m != nil && m.Draft }

// ToShared 转为共享规则包的 Mark 形态，供 ChecklistView 直接计算跨轮沿用与生效标记。
func (m *Mark) ToShared() sharedreview.Mark {
	if m == nil {
		return sharedreview.Mark{}
	}
	return sharedreview.Mark{
		Round:            m.Round,
		ItemID:           m.ItemID,
		ActorKind:        m.ActorKind,
		ActorAgentSyncID: m.ActorAgentSyncID,
		Mark:             m.Mark,
		Draft:            m.Draft,
	}
}

// Check 校验轮次、清单项 ID、操作者与标记枚举。
func (m *Mark) Check(ctx context.Context) error {
	if m == nil || m.ReviewID < 0 || m.Round < 1 || m.ActorAgentID < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if strings.TrimSpace(m.ItemID) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	switch m.ActorKind {
	case sharedreview.ActorUser:
	case sharedreview.ActorAgent:
		if strings.TrimSpace(m.ActorAgentSyncID) == "" {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	default:
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	switch m.Mark {
	case sharedreview.MarkApproved, sharedreview.MarkChanges:
		return nil
	case sharedreview.MarkNone:
		if !m.Draft {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		return nil
	default:
		return i18n.NewError(ctx, code.InvalidParameter)
	}
}
