package app_svc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// webAppRevisionSep 用于在原 sync_id 被已软删墓碑行占用时生成下一个空闲 sync_id（<id>~2、~3…）。
// 清单 ID 仅允许 [a-z0-9-]（pluginspec.ValidateKey），因此 ~ 绝不会与合法清单 ID 冲突，
// 同时符合 syncwire.PushItem.SyncID 的字符与 128 字节上限约束。
const webAppRevisionSep = "~"

// CreateWebApp 新建一条单文件网页应用（≤ 1 MiB），未登录时仅落本地 SQLite，已登录时同步到账号。
func (s *Service) CreateWebApp(ctx context.Context, input CreateWebAppInput) (*AppView, error) {
	if s.webAppsRepo == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("web app repository unavailable")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("web app name is required")
	}
	if len(input.HTML) > app_entity.MaxWebAppHTMLBytes {
		return nil, ErrWebAppTooLarge
	}

	s.rowMu.Lock()
	row := &app_entity.WebApp{
		Name:                 name,
		Icon:                 strings.TrimSpace(input.Icon),
		HTML:                 input.HTML,
		OriginConversationID: strings.TrimSpace(input.OriginConversationID),
		Shareable:            true,
		Status:               consts.ACTIVE,
		SyncMeta:             syncmeta_entity.SyncMeta{SyncID: strings.TrimSpace(input.SyncID)},
	}
	if err := row.Check(); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if err := s.webAppsRepo.Create(ctx, row); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	s.rowMu.Unlock()

	if s.syncNotify != nil {
		s.syncNotify.NotifyCreate(ctx, syncwire.KindWebApp, row.ID, row.SyncMeta)
		s.syncNotify.NotifyConfigChanged(syncwire.KindWebApp)
	}
	s.notifyChanged()
	v := s.webAppToView(row)
	return &v, nil
}

// UpdateWebApp 在单行锁保护下读-改-写一条网页应用，并校验 ≤ 1 MiB 上限。
func (s *Service) UpdateWebApp(ctx context.Context, syncID string, input UpdateWebAppInput) (*AppView, error) {
	if s.webAppsRepo == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("web app repository unavailable")
	}
	syncID = strings.TrimSpace(syncID)
	if syncID == "" {
		return nil, ErrAppNotFound
	}

	s.rowMu.Lock()
	row, err := s.webAppsRepo.FindBySyncID(ctx, syncID)
	if err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if row == nil {
		s.rowMu.Unlock()
		return nil, ErrAppNotFound
	}
	if input.Name != nil {
		row.Name = strings.TrimSpace(*input.Name)
	}
	if input.Icon != nil {
		row.Icon = strings.TrimSpace(*input.Icon)
	}
	if input.HTML != nil {
		if len(*input.HTML) > app_entity.MaxWebAppHTMLBytes {
			s.rowMu.Unlock()
			return nil, ErrWebAppTooLarge
		}
		row.HTML = *input.HTML
	}
	if err := row.Check(); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if err := s.webAppsRepo.Update(ctx, row); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	s.rowMu.Unlock()

	if s.syncNotify != nil {
		s.syncNotify.NotifyUpdate(ctx, syncwire.KindWebApp, row.ID, row.SyncMeta)
		s.syncNotify.NotifyConfigChanged(syncwire.KindWebApp)
	}
	s.notifyChanged()
	v := s.webAppToView(row)
	return &v, nil
}

// DeleteWebApp 软删一条网页应用并通知同步；同时清理其已跟踪的分享哈希记录。
func (s *Service) DeleteWebApp(ctx context.Context, syncID string) error {
	if s.webAppsRepo == nil {
		return pluginrpc.ErrInvalidParams.WithMessage("web app repository unavailable")
	}
	syncID = strings.TrimSpace(syncID)
	if syncID == "" {
		return ErrAppNotFound
	}

	s.rowMu.Lock()
	row, err := s.webAppsRepo.FindBySyncID(ctx, syncID)
	if err != nil {
		s.rowMu.Unlock()
		return err
	}
	if row == nil {
		s.rowMu.Unlock()
		return ErrAppNotFound
	}
	if err := s.webAppsRepo.Delete(ctx, row.ID); err != nil {
		s.rowMu.Unlock()
		return err
	}
	s.rowMu.Unlock()

	if s.syncNotify != nil {
		s.syncNotify.NotifyDelete(ctx, syncwire.KindWebApp, row.ID, row.SyncMeta)
		s.syncNotify.NotifyConfigChanged(syncwire.KindWebApp)
	}
	s.notifyChanged()
	return nil
}

// upsertWebAppFromDirectory 把 app.json（kind=web）的目录创建或更新为一条同步网页应用。
func (s *Service) upsertWebAppFromDirectory(ctx context.Context, dir string, manifest *pluginspec.App) (*AppView, error) {
	if s.webAppsRepo == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("web app repository unavailable")
	}
	htmlPath := filepath.Join(dir, manifest.HTML)
	rawHTML, err := os.ReadFile(htmlPath) //nolint:gosec // G304: htmlPath 已由 pluginspec.ParseApp 校验位于目录边界内
	if err != nil {
		return nil, err
	}
	if len(rawHTML) > app_entity.MaxWebAppHTMLBytes {
		return nil, ErrWebAppTooLarge
	}

	iconURI := ""
	if manifest.Icon != "" {
		if pluginspec.IsValidIconDataURI(manifest.Icon) {
			iconURI = manifest.Icon
		} else if loaded, lerr := pluginspec.LoadIconDataURI(dir, manifest.Icon); lerr == nil {
			iconURI = loaded
		}
	}

	s.rowMu.Lock()
	existing, err := s.findActiveWebAppByManifestID(ctx, manifest.ID)
	if err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if existing != nil {
		existing.Name = manifest.Name
		existing.Icon = iconURI
		existing.HTML = string(rawHTML)
		existing.Shareable = manifest.Shareable
		if err := existing.SetPanel(manifest.Panel); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
		if err := existing.Check(); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
		if err := s.webAppsRepo.Update(ctx, existing); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
		s.rowMu.Unlock()

		if s.syncNotify != nil {
			s.syncNotify.NotifyUpdate(ctx, syncwire.KindWebApp, existing.ID, existing.SyncMeta)
			s.syncNotify.NotifyConfigChanged(syncwire.KindWebApp)
		}
		s.notifyChanged()
		v := s.webAppToView(existing)
		return &v, nil
	}

	nextSyncID, err := s.nextFreeWebAppSyncID(ctx, manifest.ID)
	if err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	row := &app_entity.WebApp{
		Name:      manifest.Name,
		Icon:      iconURI,
		HTML:      string(rawHTML),
		Shareable: manifest.Shareable,
		Status:    consts.ACTIVE,
		SyncMeta:  syncmeta_entity.SyncMeta{SyncID: nextSyncID},
	}
	if err := row.SetPanel(manifest.Panel); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if err := row.Check(); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if err := s.webAppsRepo.Create(ctx, row); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	s.rowMu.Unlock()

	if s.syncNotify != nil {
		s.syncNotify.NotifyCreate(ctx, syncwire.KindWebApp, row.ID, row.SyncMeta)
		s.syncNotify.NotifyConfigChanged(syncwire.KindWebApp)
	}
	s.notifyChanged()
	v := s.webAppToView(row)
	return &v, nil
}

func (s *Service) findActiveWebAppByManifestID(ctx context.Context, manifestID string) (*app_entity.WebApp, error) {
	if row, err := s.webAppsRepo.FindBySyncID(ctx, manifestID); err != nil || row != nil {
		return row, err
	}
	rows, err := s.webAppsRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	prefix := manifestID + webAppRevisionSep
	for _, r := range rows {
		if r == nil || !strings.HasPrefix(r.SyncID, prefix) {
			continue
		}
		suffix := strings.TrimPrefix(r.SyncID, prefix)
		if n, convErr := strconv.Atoi(suffix); convErr == nil && n >= 2 {
			return r, nil
		}
	}
	return nil, nil
}

func (s *Service) nextFreeWebAppSyncID(ctx context.Context, baseID string) (string, error) {
	taken, err := s.webAppsRepo.FindBySyncIDIncludeDeleted(ctx, baseID)
	if err != nil {
		return "", err
	}
	if taken == nil {
		return baseID, nil
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s%s%d", baseID, webAppRevisionSep, n)
		row, err := s.webAppsRepo.FindBySyncIDIncludeDeleted(ctx, candidate)
		if err != nil {
			return "", err
		}
		if row == nil {
			return candidate, nil
		}
	}
}

func (s *Service) webAppToView(row *app_entity.WebApp) AppView {
	srcType := "file"
	if row.OriginConversationID != "" {
		srcType = "agent"
	}
	panel, err := row.GetPanel()
	if err != nil {
		panel = syncwire.DefaultAppPanel()
	}
	return AppView{
		ID:           row.SyncID,
		Name:         row.Name,
		Icon:         row.Icon,
		Kind:         syncwire.AppKindWeb,
		State:        syncwire.AppStateRunning,
		DeviceOnline: true,
		Source: AppOriginView{
			Type:                 srcType,
			OriginConversationID: row.OriginConversationID,
		},
		HTML:      row.HTML,
		Panel:     AppPanelView(panel),
		Shareable: row.Shareable,
		UpdatedAt: row.Updatetime,
	}
}
