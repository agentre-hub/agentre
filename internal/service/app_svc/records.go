package app_svc

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// deviceAppRecords 将 apphost.Records 适配到 app_repo.DeviceAppRepo，
// 并通过互斥锁串行化单行的读-改-写，避免并发更新覆盖字段。
type deviceAppRecords struct {
	repo app_repo.DeviceAppRepo
	mu   sync.Mutex
}

var _ apphost.Records = (*deviceAppRecords)(nil)

func newDeviceAppRecords(repo app_repo.DeviceAppRepo) *deviceAppRecords {
	return &deviceAppRecords{repo: repo}
}

func (r *deviceAppRecords) List(ctx context.Context) ([]apphost.Record, error) {
	if r == nil || r.repo == nil {
		return nil, nil
	}
	rows, err := r.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]apphost.Record, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.AppID == "" {
			continue
		}
		cfg, _ := row.GetConfig()
		access, _ := row.GetAgentAccess()
		out = append(out, apphost.Record{
			ID:          row.AppID,
			Source:      row.Source,
			Dir:         row.Dir,
			Managed:     row.Managed,
			Name:        row.Name,
			Description: row.Description,
			Icon:        row.Icon,
			Version:     row.Version,
			Autostart:   row.Autostart,
			LastPort:    row.LastPort,
			Config:      cfg,
			AgentAccess: apphost.AgentAccess{
				Enabled:      access.Enabled,
				AgentSyncIDs: slices.Clone(access.AgentSyncIDs),
				DeniedUntil:  access.DeniedUntil,
				Decided:      access.Decided,
			},
			CreatedAt: row.Createtime,
		})
	}
	return out, nil
}

func (r *deviceAppRecords) Save(ctx context.Context, rec apphost.Record) error {
	if r == nil || r.repo == nil {
		return errors.New("app_svc: device app repository unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	existing, err := r.repo.FindByAppID(ctx, rec.ID)
	if err != nil {
		return err
	}
	row := existing
	isNew := row == nil
	if isNew {
		row = &app_entity.DeviceApp{
			AppID:      rec.ID,
			Kind:       syncwire.AppKindProgram,
			State:      string(apphost.StateStopped),
			Entry:      "/",
			Createtime: rec.CreatedAt,
		}
	}
	row.Name = rec.Name
	row.Description = rec.Description
	row.Icon = rec.Icon
	row.Version = rec.Version
	row.Source = rec.Source
	row.Dir = rec.Dir
	row.Managed = rec.Managed
	row.Autostart = rec.Autostart
	row.LastPort = rec.LastPort
	if err := row.SetConfig(rec.Config); err != nil {
		return err
	}
	if err := row.SetAgentAccess(app_entity.DeviceAppAgentAccess{
		Enabled:      rec.AgentAccess.Enabled,
		AgentSyncIDs: slices.Clone(rec.AgentAccess.AgentSyncIDs),
		Decided:      rec.AgentAccess.Decided,
		DeniedUntil:  rec.AgentAccess.DeniedUntil,
	}); err != nil {
		return err
	}
	if isNew {
		return r.repo.Create(ctx, row)
	}
	return r.repo.Update(ctx, row)
}

func (r *deviceAppRecords) Delete(ctx context.Context, appID string) error {
	if r == nil || r.repo == nil || appID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.repo.Delete(ctx, appID)
}
