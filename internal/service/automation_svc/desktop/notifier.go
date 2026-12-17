package desktop

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// automationBySyncID 按同步标识定位一行，包含已软删的那一行（删除也要排一条墓碑）。
var automationBySyncID = func(ctx context.Context, syncID string) (*automation_entity.Automation, error) {
	return automation_repo.Automation().FindBySyncIDAnyStatus(ctx, syncID)
}

// ChangeNotifier 把本地定义的变化交给同步层（automation_svc.ChangeNotifier 的桌面端实现）。
// 同步层没装配（单机构建）时 sync_svc.Notify 本身是空操作。
type ChangeNotifier struct{}

// Created 见 automation_svc.ChangeNotifier。
func (ChangeNotifier) Created(ctx context.Context, syncID string) {
	notifyAutomationChange(ctx, sync_svc.OpCreate, syncID)
}

// Updated 见 automation_svc.ChangeNotifier。
func (ChangeNotifier) Updated(ctx context.Context, syncID string) {
	notifyAutomationChange(ctx, sync_svc.OpUpdate, syncID)
}

// Deleted 见 automation_svc.ChangeNotifier。
func (ChangeNotifier) Deleted(ctx context.Context, syncID string) {
	notifyAutomationChange(ctx, sync_svc.OpDelete, syncID)
}

// notifyAutomationChange 按同步标识读出这一行的同步元数据再交给同步层：端口只给标识，
// 同步队列要的是本地主键与元数据。读不出来只记日志——通知失败不能回滚这次写入。
func notifyAutomationChange(ctx context.Context, op, syncID string) {
	if syncID == "" {
		return
	}
	row, err := automationBySyncID(ctx, syncID)
	if err != nil {
		logger.Ctx(ctx).Warn("desktop.ChangeNotifier: read the automation failed",
			zap.String("syncId", syncID), zap.String("op", op), zap.Error(err))
		return
	}
	if row == nil {
		return
	}
	sync_svc.Notify(ctx, sync_svc.LocalChange{
		Kind: syncwire.KindAutomation, LocalID: row.ID, Op: op, Meta: row.SyncMeta,
	})
}
