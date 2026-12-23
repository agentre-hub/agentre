package plugin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件是登录账号之后管理带界面插件的那条路：它的来源、版本、清单与启用归 server，桌面端
// 只发请求，再把 server 给出的最终结果落到本机。没有界面的插件、本地目录插件与没有登录的
// 桌面端不走这里。

// AccountPluginsPort 是账号 server 上管理带界面插件的端点。
type AccountPluginsPort = server_svc.PluginUIClient

// AccountSyncPort 是把 server 的结果落到本机要用的同步引擎能力。
type AccountSyncPort interface {
	sync_svc.ServerWriter
	SyncOnce(ctx context.Context) error
}

// uiAccount 决定带界面插件的一次安装、更新或启用归哪个账号；0 表示就在本机完成。读不出登录
// 状态时返回错误：当成没有登录会悄悄装出一个只在本机的插件。
//
// 不看 lastAcct：它为清理密钥而记，凭据被收回时不清，也晚于登录状态落库。
func (s *Service) uiAccount(ctx context.Context, srcType string, hasUI bool) (int64, error) {
	if !hasUI || srcType == plugin_entity.SourceDirectory || s.accountSync == nil {
		return 0, nil
	}
	return s.accountSync.CurrentAccount(ctx)
}

// rowAccount 同 uiAccount，用于一个已经装着的插件；hasUI 是操作之后它有没有界面。账号还不认识的界面
// 插件与别的账号留下的，server 改不了，仍在本机完成。
func (s *Service) rowAccount(ctx context.Context, row *plugin_entity.Plugin, hasUI bool) (int64, error) {
	if row.LocalOnly {
		return 0, nil
	}
	src, _ := row.GetSource()
	accountID, err := s.uiAccount(ctx, src.Type, hasUI)
	if err != nil || row.HasUI() && !row.InAccount(accountID) {
		return 0, err
	}
	return accountID, nil
}

// ── 错误 ────────────────────────────────────────────────────────────────────

// server 上与插件界面无关、但这些端点也会答的业务码（与 agentre-server/internal/pkg/code 一致）。
const (
	serverCodeObjectNotFound  = 30801
	serverCodeObjectDeleted   = 30802
	serverCodePluginKeyExists = 31600
)

// accountError 把 server 与同步引擎的错误换成带稳定原因码的错误；不带 server 的原文。
func accountError(err error) error {
	var refused *server_svc.PluginUIError
	var mismatch *syncwire.VersionMismatchError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refused):
		return refusedError(refused)
	case errors.As(err, &mismatch):
		return ErrAccountVersionMismatch
	case errors.Is(err, sync_svc.ErrAccountChanged),
		errors.Is(err, server_svc.ErrNotLoggedIn),
		server_svc.IsCredentialRejected(err):
		return ErrAccountChanged
	case server_svc.IsUnreachable(err):
		return ErrAccountServerUnreachable
	default:
		return err
	}
}

func refusedError(refused *server_svc.PluginUIError) error {
	switch refused.Code {
	case syncwire.CodePluginSourceRefused:
		return ErrServerSourceRefused
	case syncwire.CodePluginSourceUnavailable:
		return ErrServerSourceUnavailable
	case syncwire.CodePluginSourceTooLarge:
		return ErrServerSourceTooLarge
	case syncwire.CodePluginChecksumMismatch:
		return pluginstore.ErrChecksumMismatch
	case syncwire.CodePluginManifestInvalid:
		detail := "plugin manifest is invalid"
		if p := refused.Problem; p != nil {
			parts := slices.DeleteFunc([]string{p.Path, p.Field, p.Detail}, func(part string) bool { return part == "" })
			if len(parts) > 0 {
				detail = strings.Join(parts, ": ")
			}
		}
		return pluginrpc.ErrAppInvalidManifest.WithMessage(detail)
	case syncwire.CodePluginPreviewStale:
		return ErrPluginPreviewStale
	case syncwire.CodePluginStorageFull:
		return ErrPluginStorageFull
	case serverCodePluginKeyExists:
		return ErrPluginKeyExists
	case serverCodeObjectNotFound, serverCodeObjectDeleted:
		return ErrPluginNotFound
	default:
		return refused
	}
}

// ── 预览 ────────────────────────────────────────────────────────────────────

const maxAccountPreviews = 16

// accountPreviews 记着最近几次 server 预览。来源已经钉到提交或校验值，同一份请求的结果不变；
// 确认时直接用它，不让 server 为同一个版本再取一遍。
type accountPreviews struct {
	mu    sync.Mutex
	order []string
	byKey map[string]*syncwire.PluginPreview
}

// accountPreviewKey 带上已装的那一行的账号版本：差异是相对它算的，它变了就要重新预览。
func accountPreviewKey(accountID, installedVersion int64, req syncwire.PluginPreviewRequest) string {
	return fmt.Sprintf("%d|%d|%s|%s|%s", accountID, installedVersion, req.SyncID, req.Key, pluginSourceKey(req.Source))
}

func (p *accountPreviews) get(key string) *syncwire.PluginPreview {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byKey[key]
}

func (p *accountPreviews) put(key string, preview *syncwire.PluginPreview) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byKey == nil {
		p.byKey = map[string]*syncwire.PluginPreview{}
	}
	if _, known := p.byKey[key]; !known {
		p.order = append(p.order, key)
	}
	p.byKey[key] = preview
	if len(p.order) > maxAccountPreviews {
		delete(p.byKey, p.order[0])
		p.order = p.order[1:]
	}
}

// previewOnServer 请 server 预览一个钉死的来源。
func (s *Service) previewOnServer(
	ctx context.Context, accountID, installedVersion int64, req syncwire.PluginPreviewRequest,
) (*syncwire.PluginPreview, error) {
	preview, err := s.accountPlugins.PreviewPlugin(ctx, req)
	if err != nil {
		return nil, accountError(err)
	}
	s.accountPreviews.put(accountPreviewKey(accountID, installedVersion, req), preview)
	return preview, nil
}

// previewedOnServer 交回确认前看过的那份预览；没有（从市场安装、重启之后）就现取一次。
func (s *Service) previewedOnServer(
	ctx context.Context, accountID, installedVersion int64, req syncwire.PluginPreviewRequest,
) (*syncwire.PluginPreview, error) {
	if seen := s.accountPreviews.get(accountPreviewKey(accountID, installedVersion, req)); seen != nil {
		return seen, nil
	}
	return s.previewOnServer(ctx, accountID, installedVersion, req)
}

// previewConflicts 是安装或更新前要列出的占用者：账号里的由 server 给出，本地目录插件只有这台
// 设备知道。
func (s *Service) previewConflicts(
	ctx context.Context, syncID, key string, fromServer []syncwire.PluginClaimConflict, directoryUI *syncwire.PluginManifestUI,
) ([]PluginClaimConflictView, error) {
	known, occupants, err := s.findClaimConflicts(ctx, syncID, key, directoryUI)
	if err != nil {
		return nil, err
	}
	out := conflictsFromWire(fromServer)
	for i, occ := range occupants {
		if isDirectoryPlugin(occ) {
			out = append(out, known[i])
		}
	}
	return out, nil
}

func conflictsFromWire(in []syncwire.PluginClaimConflict) []PluginClaimConflictView {
	out := make([]PluginClaimConflictView, 0, len(in))
	for _, c := range in {
		claims := make([]PluginUIClaimView, 0, len(c.Claims))
		for _, claim := range c.Claims {
			claims = append(claims, PluginUIClaimView{Placement: claim.Placement, Name: claim.Name})
		}
		out = append(out, PluginClaimConflictView{SyncID: c.SyncID, Name: c.Name, Claims: claims})
	}
	return out
}

// ── 安装与更新 ──────────────────────────────────────────────────────────────

// addOnServer 经 server 新装一个插件。row 是本机从同一个来源读出来的样子，只用它的标识、来源、
// 清单与运行位置；落库的是 server 的结果。accept 在安装之前看 server 读出来的清单，可以拒绝；nil 表示用户看过的就是这份预览。
func (s *Service) addOnServer(
	ctx context.Context, accountID int64, row *plugin_entity.Plugin, replaceSyncIDs []string,
	accept func(syncwire.PluginManifest) error,
) (*PluginView, error) {
	// 本机已有同标识的插件时先拦下：账号里那一份装好了也落不进来。
	existing, err := s.pluginsRepo.FindByKey(ctx, row.Key)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, ErrPluginKeyExists
	}
	source, _ := row.GetSource()
	manifest, _ := row.GetManifest()
	placement, _ := row.GetPlacement()
	preview, err := s.previewedOnServer(ctx, accountID, 0, syncwire.PluginPreviewRequest{Key: row.Key, Source: source})
	if err != nil {
		return nil, err
	}
	if accept != nil {
		if err := accept(preview.Manifest); err != nil {
			return nil, err
		}
	}
	syncID, err := s.installOnServer(ctx, accountID, preview, syncwire.PluginInstallRequest{
		Placement: &placement, ReplaceSyncIDs: replaceSyncIDs,
	}, manifest.UI)
	if err != nil {
		return nil, err
	}
	_ = s.ApplyFromRepo(ctx)
	s.emitPluginsChanged()
	landed, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		return nil, err
	}
	return s.buildPluginView(ctx, landed), nil
}

// updateOnServer 经 server 把插件更新到 fetched 那个版本。
func (s *Service) updateOnServer(
	ctx context.Context, accountID int64, syncID string, fetched *pluginstore.Fetched, confirmToken string, replaceSyncIDs []string,
) (*PluginView, error) {
	// 先同步一次：本机还没送出的设置改动先到账号里，不被接下来落地的结果盖掉；要更新的也是
	// 账号里现在的那一版。
	if err := s.accountSync.SyncOnce(ctx); err != nil {
		return nil, accountError(err)
	}
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		return nil, err
	}
	manifest, _ := row.GetManifest()
	source := pinnedToFetched(row, fetched)
	preview, err := s.previewedOnServer(ctx, accountID, row.SyncVersion, syncwire.PluginPreviewRequest{SyncID: syncID, Key: row.Key, Source: source})
	if err != nil {
		return nil, err
	}
	update := newCachedUpdate(syncID, fetched, preview.Changes)
	// 令牌里有版本与提交：带来的不是这一个，说明用户看过的是别的版本，没有新增能力也要重新确认。
	if token := strings.TrimSpace(confirmToken); token != update.confirmToken && (token != "" || len(update.changes) > 0) {
		s.updatesMu.Lock()
		s.updates[syncID] = update
		s.updatesMu.Unlock()
		s.emitPluginsChanged()
		return nil, &UpdateConfirmRequiredError{
			Version: update.version, Commit: update.commit, ConfirmToken: update.confirmToken, Changes: update.changes,
		}
	}

	req := syncwire.PluginInstallRequest{SyncID: syncID, ReplaceSyncIDs: replaceSyncIDs}
	if req.Placement, err = s.placementForUpdate(row, preview.Manifest); err != nil {
		return nil, err
	}
	var directoryUI *syncwire.PluginManifestUI
	if row.Enabled {
		directoryUI = addedUIClaimsForUpdate(manifest.UI, preview.Manifest.UI)
	}
	if _, err := s.installOnServer(ctx, accountID, preview, req, directoryUI); err != nil {
		return nil, err
	}
	if row, err = s.requirePlugin(ctx, syncID); err != nil {
		return nil, err
	}
	return s.settleUpdate(ctx, row, fetched), nil
}

// placementForUpdate 只在新版本开始要求固定设备、而现在没有固定时给出本机；其余保持原样。
func (s *Service) placementForUpdate(row *plugin_entity.Plugin, manifest syncwire.PluginManifest) (*plugin_entity.Placement, error) {
	current, _ := row.GetPlacement()
	if !manifestRequiresDevicePlacement(manifest) ||
		(current.Mode == syncwire.PluginPlacementDevice && strings.TrimSpace(current.DeviceFingerprint) != "") {
		return nil, nil
	}
	fp := s.localFingerprint()
	if fp == "" {
		return nil, ErrDevicePlacementRequired
	}
	return &plugin_entity.Placement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: fp}, nil
}

// installOnServer 把预览过的来源与文件交给 server 安装，并把结果落到本机；返回同步标识。
// req.ReplaceSyncIDs 是用户同意替换的全部占用者，directoryUI 是要与本地目录插件核对的接管内容。
func (s *Service) installOnServer(
	ctx context.Context, accountID int64, preview *syncwire.PluginPreview, req syncwire.PluginInstallRequest,
	directoryUI *syncwire.PluginManifestUI,
) (string, error) {
	confirmed := req.ReplaceSyncIDs
	if err := s.requireDirectoriesConfirmed(ctx, req.SyncID, preview.Key, directoryUI, confirmed); err != nil {
		return "", err
	}
	var err error
	if req.ReplaceSyncIDs, err = s.withoutDirectories(ctx, confirmed); err != nil {
		return "", err
	}
	req.Key, req.Source, req.Files = preview.Key, preview.Source, preview.Manifest.UI.Files()
	res, err := s.accountPlugins.InstallPlugin(ctx, req)
	if err != nil {
		return "", accountError(err)
	}
	if len(res.Conflicts) > 0 {
		return "", s.serverConflict(ctx, req.SyncID, preview.Key, res.Conflicts, directoryUI)
	}
	if res.SyncID == "" || res.Payload == nil {
		return "", errors.New("account server returned an incomplete install result")
	}
	payload, err := json.Marshal(res.Payload)
	if err != nil {
		return "", err
	}

	var replaced []*plugin_entity.Plugin
	err = s.accountSync.LandServerRow(ctx, sync_svc.ServerRow{
		AccountID: accountID, Kind: syncwire.KindPlugin, SyncID: res.SyncID, Version: res.Version, Payload: payload,
	}, &s.rowMu, func(ctx context.Context, landed bool) error {
		// 没有落地说明一次同步已经带回了同一版或更新的，被停用的占用者也随它到了。
		if landed {
			replaced, err = s.disableConfirmed(ctx, res.SyncID, preview.Key, res.Payload.Manifest.UI, confirmed, false)
			if err != nil {
				return err
			}
		}
		directories, err := s.disableConfirmed(ctx, res.SyncID, preview.Key, directoryUI, confirmed, true)
		replaced = append(replaced, directories...)
		return err
	})
	if err != nil {
		logger.Ctx(ctx).Warn("plugin_svc.installOnServer: installed in the account but not landed here",
			zap.String("pluginSyncId", res.SyncID), zap.String("pluginKey", preview.Key),
			zap.Int64("version", res.Version), zap.Error(err))
		return "", accountError(err)
	}
	for _, row := range replaced {
		s.notifyPluginReadyOrChanged(row.SyncID, false)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
	logger.Ctx(ctx).Info("plugin_svc.installOnServer: plugin installed through the account",
		zap.String("pluginSyncId", res.SyncID), zap.String("pluginKey", preview.Key),
		zap.String("version", preview.Version), zap.Int("replaced", len(replaced)))
	return res.SyncID, nil
}

// ── 启用 ────────────────────────────────────────────────────────────────────

// enableOnServer 经 server 启用一个插件。应答只有版本号，定义由随后的拉取带回。
func (s *Service) enableOnServer(
	ctx context.Context, accountID int64, row *plugin_entity.Plugin, replaceSyncIDs []string,
) (*plugin_entity.Plugin, error) {
	manifest, _ := row.GetManifest()
	if err := s.requireDirectoriesConfirmed(ctx, row.SyncID, row.Key, manifest.UI, replaceSyncIDs); err != nil {
		return nil, err
	}
	accountIDs, err := s.withoutDirectories(ctx, replaceSyncIDs)
	if err != nil {
		return nil, err
	}
	if err := s.accountSync.SyncAround(ctx, accountID, func(ctx context.Context) error {
		res, err := s.accountPlugins.EnablePlugin(ctx, syncwire.PluginEnableRequest{
			SyncID: row.SyncID, ReplaceSyncIDs: accountIDs,
		})
		if err != nil {
			return err
		}
		if len(res.Conflicts) > 0 {
			return s.serverConflict(ctx, row.SyncID, row.Key, res.Conflicts, manifest.UI)
		}
		return nil
	}); err != nil {
		return nil, accountError(err)
	}

	s.rowMu.Lock()
	directories, err := s.disableConfirmed(ctx, row.SyncID, row.Key, manifest.UI, replaceSyncIDs, true)
	s.rowMu.Unlock()
	if err != nil {
		return nil, err
	}
	for _, dir := range directories {
		s.notifyPluginReadyOrChanged(dir.SyncID, false)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
	_ = s.ApplyFromRepo(ctx)
	if row, err = s.requirePlugin(ctx, row.SyncID); err != nil {
		return nil, err
	}
	s.notifyPluginReadyOrChanged(row.SyncID, row.Enabled)
	s.emitPluginsChanged()
	return row, nil
}

// ── 占用者 ──────────────────────────────────────────────────────────────────

// requireDirectoriesConfirmed 在动账号之前先确认这台设备上的本地目录插件：server 不知道它们，
// 等 server 改完再问就晚了。有一个没有同意时列出本机知道的全部占用者。
func (s *Service) requireDirectoriesConfirmed(
	ctx context.Context, syncID, key string, ui *syncwire.PluginManifestUI, confirmed []string,
) error {
	conflicts, occupants, err := s.findClaimConflicts(ctx, syncID, key, ui)
	if err != nil {
		return err
	}
	for _, occ := range occupants {
		if isDirectoryPlugin(occ) && !slices.Contains(confirmed, occ.SyncID) {
			return &ClaimConflictError{Conflicts: conflicts}
		}
	}
	return nil
}

// serverConflict 是 server 答回占用者时的错误。连同本地目录插件一起列出：界面下一次只带回列出
// 来的那些，漏掉就会两边轮流问下去。
func (s *Service) serverConflict(
	ctx context.Context, syncID, key string, fromServer []syncwire.PluginClaimConflict, directoryUI *syncwire.PluginManifestUI,
) error {
	conflicts, err := s.previewConflicts(ctx, syncID, key, fromServer, directoryUI)
	if err != nil {
		return err
	}
	return &ClaimConflictError{Conflicts: conflicts}
}

// withoutDirectories 去掉本地目录插件的标识：它们只在这台设备上，不发给 server。
func (s *Service) withoutDirectories(ctx context.Context, syncIDs []string) ([]string, error) {
	var out []string
	for _, id := range syncIDs {
		row, err := s.pluginsRepo.FindBySyncID(ctx, id)
		if err != nil {
			return nil, err
		}
		if !isDirectoryPlugin(row) {
			out = append(out, id)
		}
	}
	return out, nil
}

// disableConfirmed 停用已同意替换的占用者：directories 选本地目录插件，否则选账号里的。账号里的
// 由 server 停用，这里只是不等下一次同步，不再上行。
func (s *Service) disableConfirmed(
	ctx context.Context, syncID, key string, ui *syncwire.PluginManifestUI, confirmed []string, directories bool,
) ([]*plugin_entity.Plugin, error) {
	_, occupants, err := s.findClaimConflicts(ctx, syncID, key, ui)
	if err != nil {
		return nil, err
	}
	var out []*plugin_entity.Plugin
	for _, occ := range occupants {
		if isDirectoryPlugin(occ) != directories || !slices.Contains(confirmed, occ.SyncID) {
			continue
		}
		occ.Enabled = false
		if err := s.pluginsRepo.Update(ctx, occ); err != nil {
			return nil, err
		}
		out = append(out, occ)
	}
	return out, nil
}

// pinnedToFetched 是插件的来源钉到 fetched 那个版本后的样子。
func pinnedToFetched(row *plugin_entity.Plugin, fetched *pluginstore.Fetched) plugin_entity.Source {
	src, _ := row.GetSource()
	if fetched.Commit != "" {
		src.Commit = fetched.Commit
	}
	if fetched.Archive != "" {
		src.Archive = fetched.Archive
	}
	// 附带的版本以内容哈希标识；换到来源里的提交之后它不再成立，不能留着。
	src.SHA256 = fetched.SHA256
	return src
}

// newCachedUpdate 记下一个可用的新版本与确认它用的令牌。
func newCachedUpdate(syncID string, fetched *pluginstore.Fetched, changes []syncwire.PluginChange) *cachedUpdate {
	return &cachedUpdate{
		version:      fetched.Plugin.Version,
		commit:       fetched.Commit,
		archive:      fetched.Archive,
		sha256:       fetched.SHA256,
		confirmToken: computeDiffConfirmToken(syncID, fetched.Plugin.Version, fetched.Commit, fetched.SHA256, changes),
		changes:      convertDiffChanges(changes),
	}
}
