package app_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
)

//go:generate mockgen -source device_app.go -destination mock_app_repo/mock_device_app.go

// DeviceAppRepo 本机程序应用的仓储接口（仅存本机，硬删，不参与账号同步）。
type DeviceAppRepo interface {
	Create(ctx context.Context, d *app_entity.DeviceApp) error
	Update(ctx context.Context, d *app_entity.DeviceApp) error
	Find(ctx context.Context, id int64) (*app_entity.DeviceApp, error)
	FindByAppID(ctx context.Context, appID string) (*app_entity.DeviceApp, error)
	List(ctx context.Context) ([]*app_entity.DeviceApp, error)
	Delete(ctx context.Context, appID string) error
}

var defaultDeviceApp DeviceAppRepo

func DeviceApp() DeviceAppRepo             { return defaultDeviceApp }
func RegisterDeviceApp(impl DeviceAppRepo) { defaultDeviceApp = impl }
func NewDeviceApp() DeviceAppRepo          { return &deviceAppRepo{} }

type deviceAppRepo struct{}

func (r *deviceAppRepo) Create(ctx context.Context, d *app_entity.DeviceApp) error {
	now := time.Now().UnixMilli()
	if d.Createtime == 0 {
		d.Createtime = now
	}
	d.Updatetime = now
	return db.Ctx(ctx).Create(d).Error
}

func (r *deviceAppRepo) Update(ctx context.Context, d *app_entity.DeviceApp) error {
	d.Updatetime = time.Now().UnixMilli()
	return db.Ctx(ctx).Model(&app_entity.DeviceApp{}).
		Where("id = ?", d.ID).
		Updates(map[string]any{
			"app_id":            d.AppID,
			"name":              d.Name,
			"description":       d.Description,
			"icon":              d.Icon,
			"version":           d.Version,
			"kind":              d.Kind,
			"state":             d.State,
			"reason":            d.Reason,
			"source":            d.Source,
			"source_json":       d.SourceJSON,
			"dir":               d.Dir,
			"managed":           d.Managed,
			"autostart":         d.Autostart,
			"uses_agents":       d.UsesAgents,
			"visitor_aware":     d.VisitorAware,
			"entry":             d.Entry,
			"last_port":         d.LastPort,
			"config_json":       d.ConfigJSON,
			"agent_access_json": d.AgentAccessJSON,
			"updatetime":        d.Updatetime,
		}).Error
}

func (r *deviceAppRepo) Find(ctx context.Context, id int64) (*app_entity.DeviceApp, error) {
	return firstDeviceApp(db.Ctx(ctx).Where("id = ?", id))
}

func (r *deviceAppRepo) FindByAppID(ctx context.Context, appID string) (*app_entity.DeviceApp, error) {
	if appID == "" {
		return nil, nil
	}
	return firstDeviceApp(db.Ctx(ctx).Where("app_id = ?", appID))
}

func (r *deviceAppRepo) List(ctx context.Context) ([]*app_entity.DeviceApp, error) {
	var rows []*app_entity.DeviceApp
	err := db.Ctx(ctx).Order("id ASC").Find(&rows).Error
	return rows, err
}

func (r *deviceAppRepo) Delete(ctx context.Context, appID string) error {
	if appID == "" {
		return nil
	}
	return db.Ctx(ctx).Where("app_id = ?", appID).Delete(&app_entity.DeviceApp{}).Error
}

func firstDeviceApp(q *gorm.DB) (*app_entity.DeviceApp, error) {
	out := &app_entity.DeviceApp{}
	err := q.First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
