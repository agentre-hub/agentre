package plugin_svc

import (
	"context"
	"net/url"
	"path"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ListSources 返回内置官方来源（固定排第一、不可删除）及全部自定义市场来源。
func (s *Service) ListSources(ctx context.Context) ([]MarketSourceView, error) {
	s.catalogMu.RLock()
	officialSt := s.sourceStatuses[OfficialSourceSyncID]
	s.catalogMu.RUnlock()

	out := []MarketSourceView{{
		SyncID:    OfficialSourceSyncID,
		Name:      "Agentre Official",
		URL:       s.officialSourceURL,
		Official:  true,
		FetchedAt: officialSt.fetchedAt,
		Stale:     officialSt.stale,
		Error:     officialSt.errText,
		ErrorCode: officialSt.errCode,
	}}

	if s.sourcesRepo == nil {
		return out, nil
	}
	rows, err := s.sourcesRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	for _, row := range rows {
		if row == nil {
			continue
		}
		st := s.sourceStatuses[row.SyncID]
		out = append(out, MarketSourceView{
			SyncID:    row.SyncID,
			Name:      row.Name,
			URL:       row.URL,
			Ref:       row.Ref,
			Official:  false,
			FetchedAt: st.fetchedAt,
			Stale:     st.stale,
			Error:     st.errText,
			ErrorCode: st.errCode,
		})
	}
	return out, nil
}

// AddSource 添加一条自定义市场来源（git 仓库或以 .json 结尾的 HTTPS 索引），随账号同步。
func (s *Service) AddSource(ctx context.Context, req AddSourceInput) (*MarketSourceView, error) {
	if s.sourcesRepo == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("plugin source repository unavailable")
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("source url is required")
	}
	trimmedRef := strings.TrimSpace(req.Ref)
	if s.store != nil {
		if err := s.store.ValidateCatalogSource(pluginstore.SourceRef{URL: rawURL, Ref: trimmedRef}); err != nil {
			return nil, err
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = deriveSourceName(rawURL)
	}
	row := &plugin_entity.PluginSource{
		Name:   name,
		URL:    rawURL,
		Ref:    trimmedRef,
		Status: consts.ACTIVE,
	}
	if err := row.Check(); err != nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage(err.Error())
	}
	if err := s.sourcesRepo.Create(ctx, row); err != nil {
		return nil, err
	}
	s.syncNotify.NotifyCreate(ctx, syncwire.KindPluginSource, row.ID, row.SyncMeta)
	s.syncNotify.NotifyConfigChanged(syncwire.KindPluginSource)
	s.emitPluginsChanged()

	return &MarketSourceView{
		SyncID:   row.SyncID,
		Name:     row.Name,
		URL:      row.URL,
		Ref:      row.Ref,
		Official: false,
	}, nil
}

// RemoveSource 删除一条自定义市场来源；内置官方来源不可删除。
func (s *Service) RemoveSource(ctx context.Context, syncID string) error {
	syncID = strings.TrimSpace(syncID)
	if syncID == OfficialSourceSyncID {
		return ErrOfficialSourceProtected
	}
	if s.sourcesRepo == nil || syncID == "" {
		return pluginrpc.ErrInvalidParams.WithMessage("source sync_id is required")
	}
	row, err := s.sourcesRepo.FindBySyncID(ctx, syncID)
	if err != nil {
		return err
	}
	if row == nil {
		return ErrPluginNotFound
	}
	if err := s.sourcesRepo.Delete(ctx, row.ID); err != nil {
		return err
	}
	s.syncNotify.NotifyDelete(ctx, syncwire.KindPluginSource, row.ID, row.SyncMeta)
	s.syncNotify.NotifyConfigChanged(syncwire.KindPluginSource)
	s.emitPluginsChanged()
	return nil
}

func deriveSourceName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}
	base := strings.TrimSuffix(path.Base(strings.TrimSuffix(u.Path, "/")), ".git")
	if base != "" && base != "." && base != "/" {
		return base
	}
	return u.Host
}
