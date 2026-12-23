package plugin_svc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

type accountPlugin struct {
	version int64
	payload syncwire.PluginPayload
}

// fakeAccount 是账号 server 连同同步引擎的替身：插件以它为准，安装、启用按契约办，落地与拉取
// 写进桌面端的那张插件表。来源用同一个 pluginspec 从仓库里真的读出来。
type fakeAccount struct {
	t       *testing.T
	repo    *memPluginRepo
	fetcher *pluginstore.Store

	// signedIn 是此刻登录的账号键；accountErr 让登录状态读不出来。
	signedIn   int64
	accountErr error
	// down 非 nil 时每一次请求与同步都以它失败；refuse 非 nil 时预览与安装以它失败。
	down   error
	refuse error

	plugins map[string]*accountPlugin
	files   map[string][]byte
	version int64

	previews  []syncwire.PluginPreviewRequest
	installs  []syncwire.PluginInstallRequest
	enables   []syncwire.PluginEnableRequest
	fileReads []string
	syncs     int
	onPreview func()
	// editPreview 改写 server 读出来的样子，如同它看到的内容与本机不同。
	editPreview func(*syncwire.PluginPreview)
}

func newFakeAccount(t *testing.T, repo *memPluginRepo, client *http.Client) *fakeAccount {
	return &fakeAccount{
		t: t, repo: repo, signedIn: 7,
		fetcher: pluginstore.New(filepath.Join(t.TempDir(), "server"),
			pluginstore.WithAllowFileGit(true), pluginstore.WithHTTPClient(client)),
		plugins: map[string]*accountPlugin{}, files: map[string][]byte{},
	}
}

func (a *fakeAccount) requests() int { return len(a.previews) + len(a.installs) + len(a.enables) }

// add 把一个插件直接放进账号，如同在别的设备上装好的。
func (a *fakeAccount) add(syncID string, payload syncwire.PluginPayload) {
	a.version++
	a.plugins[syncID] = &accountPlugin{version: a.version, payload: payload}
}

func (a *fakeAccount) conflictsFor(self string, ui *syncwire.PluginManifestUI) []syncwire.PluginClaimConflict {
	if ui == nil {
		return nil
	}
	var out []syncwire.PluginClaimConflict
	for id, p := range a.plugins {
		if id == self || !p.payload.Enabled || p.payload.Manifest.UI == nil {
			continue
		}
		var shared []syncwire.PluginUIClaim
		for _, c := range ui.Claims {
			if slices.Contains(p.payload.Manifest.UI.Claims, c) {
				shared = append(shared, c)
			}
		}
		if len(shared) > 0 {
			out = append(out, syncwire.PluginClaimConflict{SyncID: id, Name: p.payload.Name, Claims: shared})
		}
	}
	return out
}

func (a *fakeAccount) replace(conflicts []syncwire.PluginClaimConflict, confirmed []string) bool {
	for _, c := range conflicts {
		if !slices.Contains(confirmed, c.SyncID) {
			return false
		}
	}
	for _, c := range conflicts {
		a.version++
		a.plugins[c.SyncID].payload.Enabled = false
		a.plugins[c.SyncID].version = a.version
	}
	return true
}

func (a *fakeAccount) read(source syncwire.PluginSourceRef) (*pluginspec.Plugin, string, error) {
	fetched, err := a.fetcher.Fetch(context.Background(), pluginstore.Source{
		Kind: pluginstore.KindPlugin, Type: source.Type, URL: source.URL, Commit: source.Commit, Path: source.Path,
		Archive: source.Archive, SHA256: source.SHA256,
	})
	if err != nil {
		return nil, "", err
	}
	return fetched.Plugin, fetched.Dir, nil
}

func (a *fakeAccount) PreviewPlugin(_ context.Context, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error) {
	a.previews = append(a.previews, req)
	if a.onPreview != nil {
		a.onPreview()
	}
	if err := cmpErr(a.down, a.refuse); err != nil {
		return nil, err
	}
	plugin, _, err := a.read(req.Source)
	require.NoError(a.t, err)
	manifest := pluginspec.Normalize(plugin)
	out := &syncwire.PluginPreview{
		Key: plugin.Name, Name: manifest.DisplayName, Version: plugin.Version, Source: req.Source, Manifest: manifest,
	}
	installed := a.plugins[req.SyncID]
	if installed != nil {
		out.Changes = pluginspec.Diff(installed.payload.Manifest, manifest)
	}
	if installed == nil || installed.payload.Enabled {
		out.Conflicts = a.conflictsFor(req.SyncID, manifest.UI)
	}
	if a.editPreview != nil {
		a.editPreview(out)
	}
	return out, nil
}

func (a *fakeAccount) InstallPlugin(_ context.Context, req syncwire.PluginInstallRequest) (*syncwire.PluginInstallResult, error) {
	a.installs = append(a.installs, req)
	if err := cmpErr(a.down, a.refuse); err != nil {
		return nil, err
	}
	plugin, dir, err := a.read(req.Source)
	require.NoError(a.t, err)
	manifest := pluginspec.Normalize(plugin)
	if !slices.Equal(req.Files, manifest.UI.Files()) {
		return nil, &server_svc.PluginUIError{Code: syncwire.CodePluginPreviewStale}
	}
	id, installed := req.SyncID, a.plugins[req.SyncID]
	payload := syncwire.PluginPayload{Key: req.Key, Enabled: true, Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession}}
	if installed != nil {
		payload = installed.payload
	}
	if req.Placement != nil {
		payload.Placement = *req.Placement
	}
	if payload.Enabled {
		conflicts := a.conflictsFor(id, manifest.UI)
		if !a.replace(conflicts, req.ReplaceSyncIDs) {
			return &syncwire.PluginInstallResult{Conflicts: conflicts}, nil
		}
	}
	payload.Name, payload.Version, payload.Source, payload.Manifest = manifest.DisplayName, plugin.Version, req.Source, manifest
	if id == "" {
		id = fmt.Sprintf("srv-%d", len(a.plugins)+1)
	}
	for _, f := range manifest.UI.Files() {
		body, err := pluginspec.ReadUIFile(dir, f)
		require.NoError(a.t, err)
		a.files[f.SHA256] = body
	}
	a.add(id, payload)
	return &syncwire.PluginInstallResult{SyncID: id, Version: a.version, Payload: &payload}, nil
}

func (a *fakeAccount) EnablePlugin(_ context.Context, req syncwire.PluginEnableRequest) (*syncwire.PluginEnableResult, error) {
	a.enables = append(a.enables, req)
	if a.down != nil {
		return nil, a.down
	}
	p := a.plugins[req.SyncID]
	require.NotNil(a.t, p)
	conflicts := a.conflictsFor(req.SyncID, p.payload.Manifest.UI)
	if !a.replace(conflicts, req.ReplaceSyncIDs) {
		return &syncwire.PluginEnableResult{Conflicts: conflicts}, nil
	}
	a.version++
	p.payload.Enabled, p.version = true, a.version
	return &syncwire.PluginEnableResult{Version: p.version}, nil
}

func (a *fakeAccount) GetPluginFile(_ context.Context, hash string, _ int64) ([]byte, error) {
	a.fileReads = append(a.fileReads, hash)
	if a.down != nil {
		return nil, a.down
	}
	body, ok := a.files[hash]
	if !ok {
		return nil, server_svc.ErrPluginFileNotFound
	}
	return body, nil
}

// ── 同步引擎那一侧 ──────────────────────────────────────────────────────────

func (a *fakeAccount) CurrentAccount(context.Context) (int64, error) { return a.signedIn, a.accountErr }

func (a *fakeAccount) SyncOnce(ctx context.Context) error {
	a.syncs++
	if a.down != nil {
		return a.down
	}
	return a.pull(ctx)
}

func (a *fakeAccount) pull(ctx context.Context) error {
	for id, p := range a.plugins {
		if err := a.land(ctx, id, p.version, p.payload); err != nil {
			return err
		}
	}
	return nil
}

func (a *fakeAccount) LandServerRow(
	ctx context.Context, row sync_svc.ServerRow, lock sync.Locker, also func(ctx context.Context, landed bool) error,
) error {
	if row.AccountID != a.signedIn {
		return sync_svc.ErrAccountChanged
	}
	var payload syncwire.PluginPayload
	require.NoError(a.t, json.Unmarshal(row.Payload, &payload))
	lock.Lock()
	defer lock.Unlock()
	if err := a.land(ctx, row.SyncID, row.Version, payload); err != nil {
		return err
	}
	return also(ctx, true)
}

func (a *fakeAccount) SyncAround(ctx context.Context, accountID int64, call func(ctx context.Context) error) error {
	if err := a.SyncOnce(ctx); err != nil {
		return err
	}
	if accountID != a.signedIn {
		return sync_svc.ErrAccountChanged
	}
	if err := call(ctx); err != nil {
		return err
	}
	return a.pull(ctx)
}

func (a *fakeAccount) land(ctx context.Context, syncID string, version int64, p syncwire.PluginPayload) error {
	row, err := a.repo.FindBySyncID(ctx, syncID)
	if err != nil {
		return err
	}
	fresh := row == nil
	if fresh {
		row = &plugin_entity.Plugin{Status: 1}
	}
	if !fresh && row.SyncVersion >= version {
		return nil
	}
	row.SyncID, row.SyncVersion, row.SyncAccountID = syncID, version, a.signedIn
	row.Key, row.Name, row.Version, row.Enabled, row.AutoGrant = p.Key, p.Name, p.Version, p.Enabled, p.AutoGrant
	require.NoError(a.t, row.SetSource(p.Source))
	require.NoError(a.t, row.SetManifest(p.Manifest))
	require.NoError(a.t, row.SetConfig(p.Config))
	require.NoError(a.t, row.SetPlacement(p.Placement))
	require.NoError(a.t, row.SetLink(p.Link))
	if fresh {
		return a.repo.Create(ctx, row)
	}
	return a.repo.Update(ctx, row)
}

func cmpErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// accountHarness 是登录着账号的桌面端插件服务。
type accountHarness struct {
	svc     *plugin_svc.Service
	account *fakeAccount
	repo    *memPluginRepo
	notify  *spySyncNotifier
	dataDir string
}

func newAccountHarness(t *testing.T, market ...testMarket) *accountHarness {
	t.Helper()
	repo := newMemPluginRepo()
	official := testMarket{client: http.DefaultClient}
	if len(market) > 0 {
		official = market[0]
	}
	account := newFakeAccount(t, repo, official.client)
	notify := &spySyncNotifier{}
	dataDir := t.TempDir()
	svc := newTestPluginSvc(plugin_svc.Deps{
		OfficialSourceURL: official.url,
		Plugins:           repo,
		Keychain:          keychain.NewMemory(),
		DataDir:           dataDir,
		SyncNotify:        notify,
		RemoteDevices:     stubRemoteDevices{self: "sha256:self"},
		AccountPlugins:    account,
		AccountSync:       account,
		Store: pluginstore.New(filepath.Join(dataDir, "plugins", "store"),
			pluginstore.WithAllowFileGit(true), pluginstore.WithHTTPClient(official.client)),
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	return &accountHarness{svc: svc, account: account, repo: repo, notify: notify, dataDir: dataDir}
}

// quillSpec 是接管 <quill> 的一个只有界面的插件。
func quillSpec(name, version string) uiPluginSpec {
	return uiPluginSpec{
		Name: name, DisplayName: strings.ToUpper(name[:1]) + name[1:], Version: version,
		EntryHTML: "<html>" + name + " " + version + "</html>",
		Claims:    []map[string]any{{"placement": "tag", "name": "quill"}},
	}
}

func commitUIPlugin(t *testing.T, repoDir string, spec uiPluginSpec) string {
	t.Helper()
	writeUIPluginDir(t, repoDir, spec)
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", spec.Version)
	return runGit(t, repoDir, "rev-parse", "HEAD")
}

func gitInput(repoDir string) plugin_svc.AddPluginInput {
	return plugin_svc.AddPluginInput{Type: syncwire.PluginSourceGit, URL: "file://" + repoDir}
}

// install 走完预览与确认，返回装好的插件。
func (h *accountHarness) install(t *testing.T, repoDir string, replace ...string) *plugin_svc.PluginView {
	t.Helper()
	in := gitInput(repoDir)
	in.ReplaceSyncIDs = replace
	view, err := h.svc.AddPlugin(context.Background(), in)
	require.NoError(t, err)
	return view
}
