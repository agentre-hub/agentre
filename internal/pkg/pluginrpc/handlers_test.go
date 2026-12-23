package pluginrpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// ── Test doubles ─────────────────────────────────────────────────────────────

type memSecretStore struct {
	data   map[string]map[string]string
	setErr error
}

func newMemSecretStore() *memSecretStore {
	return &memSecretStore{data: map[string]map[string]string{}}
}

func (m *memSecretStore) Get(syncID, key string) (string, bool, error) {
	v, ok := m.data[syncID][key]
	return v, ok, nil
}

func (m *memSecretStore) Set(syncID, key, value string) error {
	if m.setErr != nil {
		return m.setErr
	}
	if m.data[syncID] == nil {
		m.data[syncID] = map[string]string{}
	}
	m.data[syncID][key] = value
	return nil
}

func (m *memSecretStore) Delete(syncID, key string) error {
	delete(m.data[syncID], key)
	return nil
}

func (m *memSecretStore) Keys(syncID string) []string {
	keys := make([]string, 0, len(m.data[syncID]))
	for k := range m.data[syncID] {
		keys = append(keys, k)
	}
	return keys
}

type fakePluginDefs struct {
	defs map[string]*pluginrpc.PluginDefinition
}

func (f *fakePluginDefs) LookupPlugin(_ context.Context, syncID string) (*pluginrpc.PluginDefinition, bool, error) {
	d, ok := f.defs[syncID]
	return d, ok, nil
}

type fakePluginHost struct {
	statuses     map[string]pluginhost.Status
	logs         map[string]string
	retried      []string
	oauthURL     string
	oauthState   string
	oauthExp     time.Time
	oauthStartEr error
	oauthFinEr   error
	callResult   *pluginhost.Result
	callErr      error
	callCount    int
	lastTool     string
	lastArgs     json.RawMessage
	readRes      *pluginhost.PageResource
	readResErr   error
	readResCalls int
	lastResURI   string
	delivered    []pluginhost.Event
	deliverErr   error
}

func (f *fakePluginHost) Status(syncID string) pluginhost.Status {
	return f.statuses[syncID]
}

func (f *fakePluginHost) Retry(_ context.Context, syncID string) pluginhost.Status {
	f.retried = append(f.retried, syncID)
	if st, ok := f.statuses[syncID]; ok {
		return st
	}
	return pluginhost.Status{SyncID: syncID, State: pluginhost.StateReady}
}

func (f *fakePluginHost) Log(syncID string) string {
	return f.logs[syncID]
}

func (f *fakePluginHost) OAuthStart(_ context.Context, _, _ string) (string, string, time.Time, error) {
	if f.oauthStartEr != nil {
		return "", "", time.Time{}, f.oauthStartEr
	}
	return f.oauthURL, f.oauthState, f.oauthExp, nil
}

func (f *fakePluginHost) OAuthFinish(_ context.Context, syncID, _, _, _ string) (pluginhost.Status, error) {
	if f.oauthFinEr != nil {
		return pluginhost.Status{}, f.oauthFinEr
	}
	if st, ok := f.statuses[syncID]; ok {
		return st, nil
	}
	return pluginhost.Status{SyncID: syncID, State: pluginhost.StateReady, Account: "user@example.com"}, nil
}

func (f *fakePluginHost) Call(_ context.Context, _, tool string, args json.RawMessage) (*pluginhost.Result, error) {
	f.callCount++
	f.lastTool = tool
	f.lastArgs = slices.Clone(args)
	if f.callErr != nil {
		return nil, f.callErr
	}
	if f.callResult != nil {
		return f.callResult, nil
	}
	return &pluginhost.Result{Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"ok"}`)}}, nil
}

func (f *fakePluginHost) ReadResource(_ context.Context, _, uri string) (*pluginhost.PageResource, error) {
	f.readResCalls++
	f.lastResURI = uri
	if f.readResErr != nil {
		return nil, f.readResErr
	}
	return f.readRes, nil
}

func (f *fakePluginHost) Deliver(_ context.Context, _ string, batch pluginhost.EventBatch) ([]string, error) {
	if f.deliverErr != nil {
		return nil, f.deliverErr
	}
	f.delivered = append(f.delivered, batch.Events...)
	ids := make([]string, 0, len(batch.Events))
	for _, ev := range batch.Events {
		ids = append(ids, ev.ID)
	}
	return ids, nil
}

type fakeAppHost struct {
	mu             sync.RWMutex
	apps           map[string]apphost.App
	logs           map[string]string
	openInfo       apphost.OpenInfo
	openErr        error
	startCalled    bool
	installReq     *apphost.InstallRequest
	installErr     error
	updateErr      error
	onUpdate       func()
	lastUpdateReq  *apphost.UpdateRequest
	setSecretsErr  error
	lastControlAct apphost.Action
}

func (f *fakeAppHost) List() []apphost.App {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]apphost.App, 0, len(f.apps))
	for _, a := range f.apps {
		out = append(out, a)
	}
	return out
}

func (f *fakeAppHost) Get(appID string) (apphost.App, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	a, ok := f.apps[appID]
	if !ok {
		return apphost.App{}, apphost.ErrNotFound
	}
	return a, nil
}

func (f *fakeAppHost) Install(_ context.Context, req apphost.InstallRequest) (apphost.App, error) {
	cp := req
	f.installReq = &cp
	if f.installErr != nil {
		return apphost.App{}, f.installErr
	}
	a := apphost.App{
		ID:      "new-app",
		Name:    "New App",
		Kind:    "program",
		State:   apphost.StateRunning,
		Source:  req.Source,
		Entry:   "/",
		Managed: req.Managed,
	}
	if f.apps == nil {
		f.apps = map[string]apphost.App{}
	}
	f.apps[a.ID] = a
	return a, nil
}

func (f *fakeAppHost) Control(_ context.Context, appID string, action apphost.Action) (apphost.App, error) {
	f.lastControlAct = action
	a, ok := f.apps[appID]
	if !ok {
		return apphost.App{}, apphost.ErrNotFound
	}
	switch action {
	case apphost.ActionStart, apphost.ActionRestart, apphost.ActionRetry:
		f.startCalled = true
		a.State = apphost.StateRunning
	case apphost.ActionStop:
		a.State = apphost.StateStopped
	case apphost.ActionDelete:
		delete(f.apps, appID)
		return apphost.App{}, nil
	default:
		return apphost.App{}, apphost.ErrInvalidAction
	}
	f.apps[appID] = a
	return a, nil
}

func (f *fakeAppHost) Update(_ context.Context, appID string, req apphost.UpdateRequest) (apphost.App, error) {
	if f.onUpdate != nil {
		f.onUpdate()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := req
	f.lastUpdateReq = &cp
	if f.updateErr != nil {
		return apphost.App{}, f.updateErr
	}
	a, ok := f.apps[appID]
	if !ok {
		return apphost.App{}, apphost.ErrNotFound
	}
	if req.Autostart != nil {
		a.Autostart = *req.Autostart
	}
	if req.Config != nil {
		for k := range req.Config {
			for _, field := range a.ConfigSchema {
				if field.Key == k && field.Secret {
					return apphost.App{}, apphost.ErrSecretInConfig
				}
			}
		}
		a.Config = req.Config
	}
	if req.AgentAccess != nil {
		a.AgentAccess = *req.AgentAccess
	}
	f.apps[appID] = a
	return a, nil
}

func (f *fakeAppHost) SetSecrets(_ context.Context, appID string, values map[string]string, remove []string) (apphost.App, error) {
	if f.setSecretsErr != nil {
		return apphost.App{}, f.setSecretsErr
	}
	a, ok := f.apps[appID]
	if !ok {
		return apphost.App{}, apphost.ErrNotFound
	}
	set := map[string]struct{}{}
	for _, k := range a.SecretsSet {
		set[k] = struct{}{}
	}
	for k, v := range values {
		if v == "" {
			delete(set, k)
		} else {
			set[k] = struct{}{}
		}
	}
	for _, k := range remove {
		delete(set, k)
	}
	a.SecretsSet = make([]string, 0, len(set))
	for k := range set {
		a.SecretsSet = append(a.SecretsSet, k)
	}
	f.apps[appID] = a
	return a, nil
}

func (f *fakeAppHost) Log(appID string) (string, error) {
	if _, ok := f.apps[appID]; !ok {
		return "", apphost.ErrNotFound
	}
	return f.logs[appID], nil
}

func (f *fakeAppHost) Open(_ context.Context, appID string) (apphost.OpenInfo, error) {
	a, ok := f.apps[appID]
	if !ok {
		return apphost.OpenInfo{}, apphost.ErrNotFound
	}
	if f.openErr != nil {
		return apphost.OpenInfo{}, f.openErr
	}
	if a.State != apphost.StateRunning {
		return apphost.OpenInfo{}, apphost.ErrNotRunning
	}
	return f.openInfo, nil
}

type fakeStore struct {
	fetched    pluginstore.Fetched
	fetchErr   error
	catalog    *pluginstore.Catalog
	catalogErr error
}

func (f *fakeStore) Fetch(_ context.Context, _ pluginstore.Source) (pluginstore.Fetched, error) {
	return f.fetched, f.fetchErr
}

func (f *fakeStore) Catalog(_ context.Context, _ pluginstore.SourceRef, _ bool) (*pluginstore.Catalog, error) {
	return f.catalog, f.catalogErr
}

type fakeBindPersister struct {
	saved []struct {
		syncID string
		person extidentity.Person
	}
	err error
}

func (f *fakeBindPersister) AddBoundPerson(_ context.Context, pluginSyncID string, person extidentity.Person) error {
	if f.err != nil {
		return f.err
	}
	f.saved = append(f.saved, struct {
		syncID string
		person extidentity.Person
	}{syncID: pluginSyncID, person: person})
	return nil
}

type fakePageGate struct {
	lastReq *pluginrpc.PageCallRequest
	res     *pluginrpc.ToolCallResult
	err     error
}

func (f *fakePageGate) CallFromPage(_ context.Context, req pluginrpc.PageCallRequest) (*pluginrpc.ToolCallResult, error) {
	cp := req
	f.lastReq = &cp
	if f.err != nil {
		return nil, f.err
	}
	return f.res, nil
}

type fakeEventAcceptor struct {
	pluginSyncID string
	events       []pluginhost.Event
	accepted     []string
	err          error
}

func (f *fakeEventAcceptor) Accept(_ context.Context, pluginSyncID string, events []pluginhost.Event) ([]string, error) {
	f.pluginSyncID = pluginSyncID
	f.events = append([]pluginhost.Event(nil), events...)
	if f.err != nil {
		return nil, f.err
	}
	return f.accepted, nil
}

func defaultPluginDef() *pluginrpc.PluginDefinition {
	return &pluginrpc.PluginDefinition{
		SyncID:  "plug-1",
		Key:     "github",
		Enabled: true,
		Placement: syncwire.PluginPlacement{
			Mode:              syncwire.PluginPlacementDevice,
			DeviceFingerprint: "sha256:this-device",
		},
		Manifest: syncwire.PluginManifest{
			Config: []syncwire.PluginConfigItem{
				{Key: "API_TOKEN", Secret: true, Required: true},
				{Key: "WEBHOOK_SECRET", Secret: true},
				{Key: "BASE_URL", Secret: false},
			},
		},
		ToolModes: map[string]string{
			"read_repo":   "allow",
			"create_pr":   "ask",
			"delete_repo": "off",
		},
		AgentSyncIDs: []string{"agent-1"},
	}
}

func newTestHandlers() (*pluginrpc.Handlers, *fakePluginHost, *memSecretStore, *fakePluginDefs, *fakeAppHost, *fakeStore, *extidentity.Bindings, *fakeBindPersister, *extidentity.AccessRequests, *fakePageGate) {
	ph := &fakePluginHost{
		statuses: map[string]pluginhost.Status{
			"plug-1": {SyncID: "plug-1", Key: "github", State: pluginhost.StateReady},
		},
		logs:       map[string]string{"plug-1": "started ok\n"},
		oauthURL:   "https://auth.example.com/authorize",
		oauthState: "st-1",
		oauthExp:   time.UnixMilli(1700000600000),
	}
	secrets := newMemSecretStore()
	defs := &fakePluginDefs{defs: map[string]*pluginrpc.PluginDefinition{"plug-1": defaultPluginDef()}}
	apps := &fakeAppHost{
		apps: map[string]apphost.App{
			"app-1": {
				ID:    "app-1",
				Name:  "Demo App",
				Kind:  "program",
				State: apphost.StateRunning,
				Entry: "/",
				ConfigSchema: []pluginspec.ConfigField{
					{Key: "APP_SECRET", Secret: true},
					{Key: "THEME", Secret: false},
				},
			},
		},
		logs:     map[string]string{"app-1": "listening :8080\n"},
		openInfo: apphost.OpenInfo{MappingID: 99, LocalPort: 8080, Path: "/"},
	}
	store := &fakeStore{
		fetched: pluginstore.Fetched{
			ID:   "new-app",
			Kind: pluginstore.KindApp,
			Dir:  "/tmp/fetched-app",
			App: &pluginspec.App{
				ID:      "new-app",
				Name:    "New App",
				Version: "1.0.0",
				Kind:    pluginspec.AppKindProgram,
				Run:     []string{"node", "server.mjs"},
				Config: []pluginspec.ConfigField{
					{Key: "API_KEY", Secret: true},
					{Key: "PORT_LABEL", Secret: false},
				},
			},
		},
		catalog: &pluginstore.Catalog{
			Source:    pluginstore.SourceRef{URL: "https://example.com/index.json"},
			FetchedAt: 1700000000000,
		},
	}
	bindings := extidentity.NewBindings(nil)
	persister := &fakeBindPersister{}
	access := extidentity.NewAccessRequests(nil, 10*time.Minute)
	pageGate := &fakePageGate{
		res: &pluginrpc.ToolCallResult{ResultJSON: []byte(`{"ok":true}`)},
	}
	h := &pluginrpc.Handlers{
		DeviceFingerprint: "sha256:this-device",
		Plugins:           ph,
		PluginSecrets:     secrets,
		PluginDefs:        defs,
		Apps:              apps,
		Store:             store,
		Bindings:          bindings,
		BindPersister:     persister,
		AccessRequests:    access,
		PageGate:          pageGate,
	}
	return h, ph, secrets, defs, apps, store, bindings, persister, access, pageGate
}

// ── Tests: PLUGIN_SET_SECRETS ────────────────────────────────────────────────

func TestHandlers_SetSecrets_ValidationAndNoSecretLeak(t *testing.T) {
	t.Parallel()

	t.Run("plugin happy path writes secret, excludes _oauth, triggers retry, returns key names only", func(t *testing.T) {
		t.Parallel()
		h, ph, secrets, _, _, _, _, _, _, _ := newTestHandlers()
		require.NoError(t, secrets.Set("plug-1", pluginhost.OAuthSecretKey, "oauth-tok-val"))

		resp, err := h.PluginPort().SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plug-1"},
			Values:  map[string]string{"API_TOKEN": "ghp_super_secret_123"},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"API_TOKEN"}, resp.SecretsSet)
		assert.Contains(t, ph.retried, "plug-1")
		// 响应里不包含明文密钥值。
		raw, _ := json.Marshal(resp)
		assert.NotContains(t, string(raw), "ghp_super_secret_123")
		assert.NotContains(t, string(raw), "oauth-tok-val")
	})

	t.Run("退出插件登录：允许删除内部登录凭据，但不允许写入它", func(t *testing.T) {
		t.Parallel()
		h, _, secrets, _, _, _, _, _, _, _ := newTestHandlers()
		require.NoError(t, secrets.Set("plug-1", pluginhost.OAuthSecretKey, "token-json"))

		_, err := h.PluginSetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plug-1"},
			Remove:  []string{pluginhost.OAuthSecretKey},
		})
		require.NoError(t, err)
		_, ok, err := secrets.Get("plug-1", pluginhost.OAuthSecretKey)
		require.NoError(t, err)
		assert.False(t, ok)

		_, err = h.PluginSetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plug-1"},
			Values:  map[string]string{pluginhost.OAuthSecretKey: "forged"},
		})
		assert.Error(t, err)
	})

	t.Run("rejects undeclared or non-secret key for plugin without mutating store", func(t *testing.T) {
		t.Parallel()
		h, _, secrets, _, _, _, _, _, _, _ := newTestHandlers()

		for _, tc := range []struct {
			name string
			req  *agentrewire.PluginSetSecretsRequest
		}{
			{
				name: "plain config key in values",
				req: &agentrewire.PluginSetSecretsRequest{
					Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plug-1"},
					Values:  map[string]string{"API_TOKEN": "ok", "BASE_URL": "https://x"},
				},
			},
			{
				name: "undeclared key in values",
				req: &agentrewire.PluginSetSecretsRequest{
					Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plug-1"},
					Values:  map[string]string{"UNKNOWN": "val"},
				},
			},
			{
				name: "non-secret key in remove",
				req: &agentrewire.PluginSetSecretsRequest{
					Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plug-1"},
					Remove:  []string{"BASE_URL"},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := h.PluginPort().SetSecrets(context.Background(), tc.req)
				require.Error(t, err)
				assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))
				assert.Equal(t, pluginrpc.ReasonSecretNotDeclared, pluginrpc.ReasonOf(err))
				assert.Empty(t, secrets.Keys("plug-1"))
			})
		}
	})

	t.Run("rejects secret exceeding 64 KiB and allows exact 64 KiB", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, _, _, _, _ := newTestHandlers()

		_, err := h.PluginPort().SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plug-1"},
			Values:  map[string]string{"API_TOKEN": strings.Repeat("s", pluginrpc.MaxSecretBytes)},
		})
		require.NoError(t, err)

		_, err = h.PluginPort().SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plug-1"},
			Values:  map[string]string{"API_TOKEN": strings.Repeat("s", pluginrpc.MaxSecretBytes+1)},
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))
		assert.Equal(t, pluginrpc.ReasonSecretTooLarge, pluginrpc.ReasonOf(err))
	})

	t.Run("unknown subject kind returns invalid params", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, _, _, _, _ := newTestHandlers()

		_, err := h.PluginPort().SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "other", Id: "plug-1"},
			Values:  map[string]string{"API_TOKEN": "v"},
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))
		assert.Equal(t, pluginrpc.ReasonUnknownEnum, pluginrpc.ReasonOf(err))
	})

	t.Run("missing plugin definition returns ErrPluginNotFound", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, _, _, _, _ := newTestHandlers()

		_, err := h.PluginPort().SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "missing"},
			Values:  map[string]string{"API_TOKEN": "v"},
		})
		require.Error(t, err)
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginNotFound))
	})

	t.Run("app subject validates declared secret keys and scrubs secret on storage error", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, apps, _, _, _, _, _ := newTestHandlers()

		_, err := h.PluginPort().SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "app", Id: "app-1"},
			Values:  map[string]string{"THEME": "dark"},
		})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonSecretNotDeclared, pluginrpc.ReasonOf(err))

		apps.setSecretsErr = errors.New("keychain refused super-secret-app-token")
		_, err = h.PluginPort().SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: "app", Id: "app-1"},
			Values:  map[string]string{"APP_SECRET": "super-secret-app-token"},
		})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "super-secret-app-token")
	})
}

// ── Tests: PLUGIN_LOG / RETRY / OAUTH / BIND ─────────────────────────────────

func TestHandlers_PluginLifecycleAndOAuthAndBind(t *testing.T) {
	t.Parallel()

	t.Run("plugin calls require definition on this device", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, _, _, _, _ := newTestHandlers()
		ctx := context.Background()

		_, err := h.PluginPort().Retry(ctx, &agentrewire.PluginRetryRequest{PluginSyncId: "absent"})
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginNotFound))

		_, err = h.PluginPort().Log(ctx, &agentrewire.PluginLogRequest{PluginSyncId: "absent"})
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginNotFound))

		_, err = h.PluginPort().OAuthStart(ctx, &agentrewire.PluginOAuthStartRequest{PluginSyncId: "absent", RedirectUri: "http://127.0.0.1/cb"})
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginNotFound))

		_, err = h.PluginPort().OAuthFinish(ctx, &agentrewire.PluginOAuthFinishRequest{PluginSyncId: "absent", State: "s", Code: "c"})
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginNotFound))

		_, err = h.PluginPort().BindStart(ctx, &agentrewire.PluginBindStartRequest{PluginSyncId: "absent"})
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginNotFound))
	})

	t.Run("plugin log scrubs stored secrets and caps to 1 MiB", func(t *testing.T) {
		t.Parallel()
		h, ph, secrets, _, _, _, _, _, _, _ := newTestHandlers()
		require.NoError(t, secrets.Set("plug-1", "API_TOKEN", "top-secret-xyz"))
		ph.logs["plug-1"] = strings.Repeat("x", pluginrpc.MaxLogBytes+100) + "leaked=top-secret-xyz"

		resp, err := h.PluginPort().Log(context.Background(), &agentrewire.PluginLogRequest{PluginSyncId: "plug-1"})
		require.NoError(t, err)
		assert.LessOrEqual(t, len(resp.Text), pluginrpc.MaxLogBytes)
		assert.NotContains(t, resp.Text, "top-secret-xyz")
	})

	t.Run("plugin log scrubs OAuth JSON token fields and longer overlapping secrets first", func(t *testing.T) {
		t.Parallel()
		h, ph, secrets, _, _, _, _, _, _, _ := newTestHandlers()
		oauthJSON := `{"access_token":"oa_access_999","refresh_token":"oa_refresh_888","client_secret":"oa_client_777","id_token":"oa_id_666"}`
		require.NoError(t, secrets.Set("plug-1", pluginhost.OAuthSecretKey, oauthJSON))
		require.NoError(t, secrets.Set("plug-1", "A_SHORT", "pref_1234"))
		require.NoError(t, secrets.Set("plug-1", "B_LONG", "pref_1234_suffix_5678"))
		ph.logs["plug-1"] = "a=oa_access_999 r=oa_refresh_888 c=oa_client_777 i=oa_id_666 long=pref_1234_suffix_5678"

		resp, err := h.PluginPort().Log(context.Background(), &agentrewire.PluginLogRequest{PluginSyncId: "plug-1"})
		require.NoError(t, err)
		assert.NotContains(t, resp.Text, "oa_access_999")
		assert.NotContains(t, resp.Text, "oa_refresh_888")
		assert.NotContains(t, resp.Text, "oa_client_777")
		assert.NotContains(t, resp.Text, "oa_id_666")
		assert.NotContains(t, resp.Text, "suffix_5678")
	})

	t.Run("oauth finish scrubs auth code on error and maps state invalid", func(t *testing.T) {
		t.Parallel()
		h, ph, _, _, _, _, _, _, _, _ := newTestHandlers()
		ph.oauthFinEr = fmt.Errorf("%w: code=secret-auth-code-999", pluginhost.ErrOAuthStateInvalid)

		_, err := h.PluginPort().OAuthFinish(context.Background(), &agentrewire.PluginOAuthFinishRequest{
			PluginSyncId: "plug-1",
			State:        "bad-state",
			Code:         "secret-auth-code-999",
		})
		require.Error(t, err)
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginOAuthFailed))
		assert.NotContains(t, err.Error(), "secret-auth-code-999")
	})

	t.Run("bind confirm persists person through port; persister failure blocks confirmed state", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, bindings, persister, _, _ := newTestHandlers()
		ctx := context.Background()

		ch, err := h.PluginPort().BindStart(ctx, &agentrewire.PluginBindStartRequest{PluginSyncId: "plug-1"})
		require.NoError(t, err)
		require.Len(t, ch.Code, 6)

		// 尚未兑换时查询为 waiting。
		st, err := h.PluginPort().BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
			PluginSyncId: "plug-1", Code: ch.Code,
		})
		require.NoError(t, err)
		assert.Equal(t, "waiting", st.State)

		// confirm 与 cancel 同时为 true 属于非法参数。
		_, err = h.PluginPort().BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
			PluginSyncId: "plug-1", Code: ch.Code, Confirm: true, Cancel: true,
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))

		// 插件兑换后用户确认，经 BindPersister 落盘。
		require.NoError(t, bindings.Redeem("plug-1", ch.Code, "tg:42", "Bob"))
		confirmed, err := h.PluginPort().BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
			PluginSyncId: "plug-1", Code: ch.Code, Confirm: true,
		})
		require.NoError(t, err)
		assert.Equal(t, "confirmed", confirmed.State)
		assert.Equal(t, "tg:42", confirmed.ExternalId)
		assert.Equal(t, "Bob", confirmed.Name)
		require.Len(t, persister.saved, 1)
		assert.Equal(t, "plug-1", persister.saved[0].syncID)
		assert.Equal(t, "tg:42", persister.saved[0].person.ExternalID)

		// BindPersister 为 nil 时拒绝 confirm 且不消费 claimed 状态；落盘失败时返回错误且不报 confirmed。
		ch2, err := h.PluginPort().BindStart(ctx, &agentrewire.PluginBindStartRequest{PluginSyncId: "plug-1"})
		require.NoError(t, err)
		require.NoError(t, bindings.Redeem("plug-1", ch2.Code, "tg:88", "Dave"))
		h.BindPersister = nil
		_, err = h.PluginPort().BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
			PluginSyncId: "plug-1", Code: ch2.Code, Confirm: true,
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeMethodNotFound, pluginrpc.CodeOf(err))
		assert.Equal(t, extidentity.BindStateClaimed, bindings.Status("plug-1", ch2.Code).State)

		persister.err = errors.New("db write failed")
		h.BindPersister = persister
		_, err = h.PluginPort().BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
			PluginSyncId: "plug-1", Code: ch2.Code, Confirm: true,
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInternal, pluginrpc.CodeOf(err))
	})

	t.Run("bind cancel expires code", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, _, _, _, _ := newTestHandlers()
		ctx := context.Background()

		ch, err := h.PluginPort().BindStart(ctx, &agentrewire.PluginBindStartRequest{PluginSyncId: "plug-1"})
		require.NoError(t, err)

		st, err := h.PluginPort().BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
			PluginSyncId: "plug-1", Code: ch.Code, Cancel: true,
		})
		require.NoError(t, err)
		assert.Equal(t, "expired", st.State)
	})
}

// ── Tests: PLUGIN_CALL_TOOL & PLUGIN_EVENTS & PLUGIN_PAGE_CALL & CATALOG ────

func TestHandlers_CallTool_ReChecksPlacementEnabledGrantAndMode(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("happy path for allowed tool and default ask tool", func(t *testing.T) {
		t.Parallel()
		h, ph, _, defs, _, _, _, _, _, _ := newTestHandlers()

		resp, err := h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId:   "plug-1",
			Tool:           "read_repo",
			ArgumentsJson:  []byte(`{"repo":"agentre"}`),
			ConversationId: "conv-1",
			AgentSyncId:    "agent-1",
		})
		require.NoError(t, err)
		assert.False(t, resp.IsError)
		assert.Equal(t, 1, ph.callCount)

		// 工具未列在 ToolModes 中时默认是 ask，同样允许经固定设备转发执行。
		_, err = h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId:   "plug-1",
			Tool:           "unlisted_tool",
			ArgumentsJson:  []byte(`{}`),
			ConversationId: "conv-1",
			AgentSyncId:    "agent-1",
		})
		require.NoError(t, err)

		// auto_grant=true 时，不在排除列表中的新 agent 允许经固定设备转发执行。
		defs.defs["plug-1"].AutoGrant = true
		defs.defs["plug-1"].AgentSyncIDs = nil
		defs.defs["plug-1"].ExcludedAgentSyncIDs = []string{"agent-blocked"}
		_, err = h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId:   "plug-1",
			Tool:           "read_repo",
			ArgumentsJson:  []byte(`{}`),
			ConversationId: "conv-1",
			AgentSyncId:    "agent-brand-new",
		})
		require.NoError(t, err)
	})

	t.Run("rejects wrong device, session placement, disabled plugin, ungranted agent, and tool off", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name     string
			mutate   func(*pluginrpc.PluginDefinition)
			req      *agentrewire.PluginCallToolRequest
			wantErr  error
			wantCode int32
		}{
			{
				name: "placed on another device",
				mutate: func(d *pluginrpc.PluginDefinition) {
					d.Placement.DeviceFingerprint = "sha256:other-device"
				},
				req:      &agentrewire.PluginCallToolRequest{PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1"},
				wantErr:  pluginrpc.ErrPluginWrongDevice,
				wantCode: pluginrpc.CodePluginWrongDevice,
			},
			{
				name: "session placement instead of device",
				mutate: func(d *pluginrpc.PluginDefinition) {
					d.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession}
				},
				req:      &agentrewire.PluginCallToolRequest{PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1"},
				wantErr:  pluginrpc.ErrPluginWrongDevice,
				wantCode: pluginrpc.CodePluginWrongDevice,
			},
			{
				name:     "plugin disabled",
				mutate:   func(d *pluginrpc.PluginDefinition) { d.Enabled = false },
				req:      &agentrewire.PluginCallToolRequest{PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1"},
				wantErr:  pluginrpc.ErrPluginDisabled,
				wantCode: pluginrpc.CodePluginDisabled,
			},
			{
				name:     "agent not granted",
				mutate:   func(*pluginrpc.PluginDefinition) {},
				req:      &agentrewire.PluginCallToolRequest{PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-other"},
				wantErr:  pluginrpc.ErrPluginAgentNotGranted,
				wantCode: pluginrpc.CodePluginAgentNotGranted,
			},
			{
				name: "agent excluded under auto_grant",
				mutate: func(d *pluginrpc.PluginDefinition) {
					d.AutoGrant = true
					d.AgentSyncIDs = nil
					d.ExcludedAgentSyncIDs = []string{"agent-excluded"}
				},
				req:      &agentrewire.PluginCallToolRequest{PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-excluded"},
				wantErr:  pluginrpc.ErrPluginAgentNotGranted,
				wantCode: pluginrpc.CodePluginAgentNotGranted,
			},
			{
				name:     "tool mode off",
				mutate:   func(*pluginrpc.PluginDefinition) {},
				req:      &agentrewire.PluginCallToolRequest{PluginSyncId: "plug-1", Tool: "delete_repo", AgentSyncId: "agent-1"},
				wantErr:  pluginrpc.ErrPluginToolOff,
				wantCode: pluginrpc.CodePluginToolOff,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				h, ph, _, defs, _, _, _, _, _, _ := newTestHandlers()
				tc.mutate(defs.defs["plug-1"])

				_, err := h.PluginPort().CallTool(ctx, tc.req)
				require.Error(t, err)
				assert.Equal(t, tc.wantCode, pluginrpc.CodeOf(err))
				assert.True(t, errors.Is(pluginrpc.FromRPCError(err), tc.wantErr))
				assert.Zero(t, ph.callCount, "should not execute tool when policy rejects")
			})
		}
	})

	t.Run("rejects oversized arguments, oversized result, and HTML exceeding 1 MiB", func(t *testing.T) {
		t.Parallel()
		h, ph, _, _, _, _, _, _, _, _ := newTestHandlers()

		_, err := h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId:  "plug-1",
			Tool:          "read_repo",
			AgentSyncId:   "agent-1",
			ArgumentsJson: make([]byte, pluginrpc.MaxWireJSONBytes+1),
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))
		assert.Equal(t, pluginrpc.ReasonPayloadTooLarge, pluginrpc.ReasonOf(err))

		// 超大结果。
		huge := `"` + strings.Repeat("a", int(pluginrpc.MaxWireJSONBytes)+1) + `"`
		ph.callResult = &pluginhost.Result{StructuredContent: json.RawMessage(huge)}
		_, err = h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1",
		})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonPayloadTooLarge, pluginrpc.ReasonOf(err))

		// 超 1 MiB HTML。
		bigHTML := fmt.Sprintf(`{"html":%q}`, strings.Repeat("h", pluginrpc.MaxHTMLBytes+1))
		ph.callResult = &pluginhost.Result{StructuredContent: json.RawMessage(bigHTML)}
		_, err = h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1",
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))
		assert.Equal(t, pluginrpc.ReasonHTMLTooLarge, pluginrpc.ReasonOf(err))

		// 未知工具档位枚举与非法 JSON 入参。
		h2, ph2, _, defs2, _, _, _, _, _, _ := newTestHandlers()
		_, err = h2.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1", ArgumentsJson: []byte("{bad"),
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))

		defs2.defs["plug-1"].ToolModes["read_repo"] = "invalid_mode"
		_, err = h2.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1",
		})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonUnknownEnum, pluginrpc.ReasonOf(err))

		defs2.defs["plug-1"].ToolModes["read_repo"] = "allow"
		ph2.callErr = pluginhost.ErrUnavailable
		_, err = h2.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1",
		})
		require.Error(t, err)
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginUnavailable))

		ph2.callErr = pluginhost.ErrToolNotFound
		_, err = h2.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1",
		})
		require.Error(t, err)
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrPluginToolNotFound))
	})
}

func TestHandlers_EventsAndPageCallAndCatalog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("events uses EventAcceptor when present and rejects unknown event kind", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, _, _, _, _ := newTestHandlers()
		acc := &fakeEventAcceptor{accepted: []string{"ev-1"}}
		h.Events = acc

		resp, err := h.PluginPort().Events(ctx, &agentrewire.PluginEventsRequest{
			PluginSyncId: "plug-1",
			Events: []*agentrewire.PluginEvent{
				{Id: "ev-1", Kind: "turn.ended", At: 1700000000000, Json: []byte(`{"id":"ev-1"}`)},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"ev-1"}, resp.AcceptedIds)
		assert.Equal(t, "plug-1", acc.pluginSyncID)

		_, err = h.PluginPort().Events(ctx, &agentrewire.PluginEventsRequest{
			PluginSyncId: "plug-1",
			Events:       []*agentrewire.PluginEvent{{Id: "ev-2", Kind: "bogus.event"}},
		})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))
		assert.Equal(t, pluginrpc.ReasonUnknownEnum, pluginrpc.ReasonOf(err))
	})

	t.Run("events falls back to PluginHost.Deliver when EventAcceptor is nil", func(t *testing.T) {
		t.Parallel()
		h, ph, _, _, _, _, _, _, _, _ := newTestHandlers()

		resp, err := h.PluginPort().Events(ctx, &agentrewire.PluginEventsRequest{
			PluginSyncId: "plug-1",
			Events:       []*agentrewire.PluginEvent{{Id: "ev-9", Kind: "session.waiting", At: 100}},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"ev-9"}, resp.AcceptedIds)
		require.Len(t, ph.delivered, 1)
	})

	t.Run("page call routes through PageGate and enforces html size", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, _, _, _, gate := newTestHandlers()

		resp, err := h.PluginPort().PageCall(ctx, &agentrewire.PluginPageCallRequest{
			ConversationId: "conv-1",
			PluginSyncId:   "plug-1",
			CallId:         "call-1",
			Tool:           "query",
			ArgumentsJson:  []byte(`{"sql":"select 1"}`),
		})
		require.NoError(t, err)
		assert.JSONEq(t, `{"ok":true}`, string(resp.ResultJson))
		require.NotNil(t, gate.lastReq)
		assert.Equal(t, "conv-1", gate.lastReq.ConversationID)

		gate.res = &pluginrpc.ToolCallResult{
			ResultJSON: []byte(`{"ok":true}`),
			HTML:       strings.Repeat("x", pluginrpc.MaxHTMLBytes+1),
		}
		_, err = h.PluginPort().PageCall(ctx, &agentrewire.PluginPageCallRequest{
			ConversationId: "conv-1", PluginSyncId: "plug-1", CallId: "call-1", Tool: "query",
		})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonHTMLTooLarge, pluginrpc.ReasonOf(err))
	})

	t.Run("catalog returns stale cache alongside refresh error", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, store, _, _, _, _ := newTestHandlers()
		store.catalogErr = errors.New("upstream 503")

		resp, err := h.PluginPort().Catalog(ctx, &agentrewire.PluginCatalogRequest{
			Url:     "https://example.com/index.json",
			Refresh: true,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1700000000000), resp.FetchedAt)
		assert.Equal(t, "upstream 503", resp.Error)
		assert.NotEmpty(t, resp.CatalogJson)

		// 无缓存且来源非法时返回 CodeInvalidParams。
		store.catalog = nil
		store.catalogErr = pluginstore.ErrInvalidSource
		_, err = h.PluginPort().Catalog(ctx, &agentrewire.PluginCatalogRequest{Url: "ftp://bad"})
		require.Error(t, err)
		assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))
	})
}

// ── Tests: APP_* ─────────────────────────────────────────────────────────────

func TestHandlers_Apps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("APP_OPEN returns mapping when running, starts nothing and returns ErrAppNotRunning when stopped", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, apps, _, _, _, _, _ := newTestHandlers()

		resp, err := h.AppPort().Open(ctx, &agentrewire.AppOpenRequest{AppId: "app-1"})
		require.NoError(t, err)
		assert.Equal(t, int64(99), resp.MappingId)
		assert.Equal(t, int32(8080), resp.LocalPort)
		assert.Equal(t, "/", resp.Path)

		stopped := apps.apps["app-1"]
		stopped.State = apphost.StateStopped
		apps.apps["app-1"] = stopped

		_, err = h.AppPort().Open(ctx, &agentrewire.AppOpenRequest{AppId: "app-1"})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.CodeAppNotRunning, pluginrpc.CodeOf(err))
		assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrAppNotRunning))
		assert.False(t, apps.startCalled, "APP_OPEN must never start a stopped app")
	})

	t.Run("APP_INSTALL validates source type enum and declared secret keys and size", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, apps, _, _, _, _, _ := newTestHandlers()

		// 未知 source.type。
		_, err := h.AppPort().Install(ctx, &agentrewire.AppInstallRequest{
			Source: &agentrewire.AppInstallSource{Type: "ftp", Url: "ftp://x"},
		})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonUnknownEnum, pluginrpc.ReasonOf(err))

		// 密钥超 64 KiB。
		_, err = h.AppPort().Install(ctx, &agentrewire.AppInstallRequest{
			Source:  &agentrewire.AppInstallSource{Type: "git", Url: "https://example.com/repo.git"},
			Secrets: map[string]string{"API_KEY": strings.Repeat("k", pluginrpc.MaxSecretBytes+1)},
		})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonSecretTooLarge, pluginrpc.ReasonOf(err))

		// 未声明为 secret 的键不能出现在 secrets 中。
		_, err = h.AppPort().Install(ctx, &agentrewire.AppInstallRequest{
			Source:  &agentrewire.AppInstallSource{Type: "git", Url: "https://example.com/repo.git"},
			Secrets: map[string]string{"PORT_LABEL": "x"},
		})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonSecretNotDeclared, pluginrpc.ReasonOf(err))

		// 密钥键不得出现在明文 config 中。
		_, err = h.AppPort().Install(ctx, &agentrewire.AppInstallRequest{
			Source: &agentrewire.AppInstallSource{Type: "git", Url: "https://example.com/repo.git"},
			Config: map[string]string{"API_KEY": "plain-leak"},
		})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonSecretInConfig, pluginrpc.ReasonOf(err))

		// 合法安装：git 来源为受管应用。
		resp, err := h.AppPort().Install(ctx, &agentrewire.AppInstallRequest{
			Source:  &agentrewire.AppInstallSource{Type: "git", Url: "https://example.com/repo.git"},
			Config:  map[string]string{"PORT_LABEL": "main"},
			Secrets: map[string]string{"API_KEY": "secret-123"},
		})
		require.NoError(t, err)
		require.NotNil(t, resp.App)
		assert.Equal(t, "new-app", resp.App.Id)
		require.NotNil(t, apps.installReq)
		assert.True(t, apps.installReq.Managed)

		// directory 来源为非受管应用，且安装报错时遮盖密钥值。
		apps.installErr = errors.New("boom install-secret-val")
		_, err = h.AppPort().Install(ctx, &agentrewire.AppInstallRequest{
			Source:  &agentrewire.AppInstallSource{Type: "directory", Path: "/tmp/my-app"},
			Secrets: map[string]string{"API_KEY": "install-secret-val"},
		})
		require.Error(t, err)
		assert.False(t, apps.installReq.Managed)
		assert.NotContains(t, err.Error(), "install-secret-val")
	})

	t.Run("APP_CONTROL rejects unknown action and returns nil app on delete", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, _, _, _, _, _, _ := newTestHandlers()

		_, err := h.AppPort().Control(ctx, &agentrewire.AppControlRequest{AppId: "app-1", Action: "explode"})
		require.Error(t, err)
		assert.Equal(t, pluginrpc.ReasonUnknownEnum, pluginrpc.ReasonOf(err))

		delResp, err := h.AppPort().Control(ctx, &agentrewire.AppControlRequest{AppId: "app-1", Action: "delete"})
		require.NoError(t, err)
		assert.Nil(t, delResp.App)
	})

	t.Run("APP_UPDATE respects config_set for clearing vs keeping config", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, apps, _, _, _, _, _ := newTestHandlers()
		autostart := true

		_, err := h.AppPort().Update(ctx, &agentrewire.AppUpdateRequest{
			AppId:     "app-1",
			Autostart: &autostart,
			ConfigSet: false,
		})
		require.NoError(t, err)
		assert.Nil(t, apps.lastUpdateReq.Config, "config_set=false must pass nil Config")

		_, err = h.AppPort().Update(ctx, &agentrewire.AppUpdateRequest{
			AppId:     "app-1",
			ConfigSet: true,
		})
		require.NoError(t, err)
		assert.NotNil(t, apps.lastUpdateReq.Config, "config_set=true with empty map must pass non-nil empty map to clear")
	})

	t.Run("APP_AGENT_ANSWER wakes pending waiter and persists decision", func(t *testing.T) {
		t.Parallel()
		h, _, _, _, apps, _, _, _, access, _ := newTestHandlers()

		waitDone := make(chan extidentity.AccessDecision, 1)
		go func() {
			dec, _ := access.Request(ctx, "app-1", 0, nil)
			waitDone <- dec
		}()
		require.Eventually(t, func() bool { return access.Pending("app-1") }, time.Second, 5*time.Millisecond)

		listResp, err := h.AppPort().List(ctx, &agentrewire.AppListRequest{})
		require.NoError(t, err)
		require.Len(t, listResp.Apps, 1)
		assert.True(t, listResp.Apps[0].AgentAccess.Pending)

		ansResp, err := h.AppPort().AgentAnswer(ctx, &agentrewire.AppAgentAnswerRequest{
			AppId:        "app-1",
			Allow:        true,
			AgentSyncIds: []string{"agent-1"},
		})
		require.NoError(t, err)
		assert.True(t, ansResp.App.AgentAccess.Enabled)
		assert.False(t, ansResp.App.AgentAccess.Pending)
		assert.Equal(t, []string{"agent-1"}, apps.apps["app-1"].AgentAccess.AgentSyncIDs)

		dec := <-waitDone
		assert.True(t, dec.Allow)
		assert.Equal(t, []string{"agent-1"}, dec.AgentSyncIDs)

		// 拒绝授权（无等待者）写入 24 小时冷却期。
		fixedNow := time.UnixMilli(1700000000000)
		h.Now = func() time.Time { return fixedNow }
		denyResp, err := h.AppPort().AgentAnswer(ctx, &agentrewire.AppAgentAnswerRequest{
			AppId: "app-1",
			Allow: false,
		})
		require.NoError(t, err)
		assert.False(t, denyResp.App.AgentAccess.Enabled)
		assert.Equal(t, fixedNow.Add(extidentity.AccessDenyCooldown).UnixMilli(), apps.apps["app-1"].AgentAccess.DeniedUntil)
	})
}

// ── Tests: Defense-in-depth executor check on raw protorpc.Conn ─────────────

func TestHandlers_CallTool_RejectsNonExecutorPeerDirectlyOnConn(t *testing.T) {
	t.Parallel()

	h, _, _, _, _, _, _, _, _, _ := newTestHandlers()
	reg := protorpc.NewRegistry()
	// 即使绕过 wireinbound.AuthenticatedExecutor 直接挂到 protorpc，Handlers 自身仍拒绝控制台调用。
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_TOOL),
		func() *agentrewire.PluginCallToolRequest { return &agentrewire.PluginCallToolRequest{} },
		h.PluginPort().CallTool)

	cPipe, sPipe := memPipePair()
	t.Cleanup(func() {
		_ = cPipe.Close()
		_ = sPipe.Close()
	})
	clientConn := protorpc.NewConn(cPipe, protorpc.NewRegistry())
	serverConn := protorpc.NewConn(sPipe, reg)
	serverConn.SetAuth(protorpc.AuthState{Authenticated: true, Kind: "relay_client", DeviceFingerprint: "sha256:browser"})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go clientConn.Serve(ctx)
	go serverConn.Serve(ctx)

	_, err := wirecall.PluginCallTool(ctx, wirecall.On(clientConn), &agentrewire.PluginCallToolRequest{
		PluginSyncId: "plug-1", Tool: "read_repo", AgentSyncId: "agent-1",
	})
	require.Error(t, err)
	assert.Equal(t, rpcerror.CodeScopeDenied, pluginrpc.CodeOf(err))
	assert.True(t, errors.Is(pluginrpc.FromRPCError(err), pluginrpc.ErrExecutorOnly))
}

func TestHandlers_AppAgentAnswer_PersistsBeforeWakingWaiterAndKeepsPendingOnError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("Given waiting caller When AppAgentAnswer succeeds Then waiter observes stored access immediately upon waking", func(t *testing.T) {
		h, _, _, _, apps, _, _, _, accessReq, _ := newTestHandlers()

		prompted := make(chan struct{})
		observed := make(chan apphost.AgentAccess, 1)
		waitErr := make(chan error, 1)
		go func() {
			_, err := accessReq.Request(ctx, "app-1", 0, func() { close(prompted) })
			if err != nil {
				waitErr <- err
				return
			}
			app, gerr := apps.Get("app-1")
			if gerr != nil {
				waitErr <- gerr
				return
			}
			observed <- app.AgentAccess
		}()
		<-prompted

		pendingDuringUpdate := false
		apps.onUpdate = func() {
			pendingDuringUpdate = accessReq.Pending("app-1")
			// 给早醒的等待者留出竞态窗口，确保唤醒发生在持久化之后。
			time.Sleep(15 * time.Millisecond)
		}

		resp, err := h.AppPort().AgentAnswer(ctx, &agentrewire.AppAgentAnswerRequest{
			AppId:        "app-1",
			Allow:        true,
			AgentSyncIds: []string{"agent-1"},
		})
		require.NoError(t, err)
		assert.False(t, resp.App.AgentAccess.Pending)
		assert.True(t, pendingDuringUpdate, "waiter must remain pending until Apps.Update completes")

		select {
		case err := <-waitErr:
			t.Fatalf("waiter failed: %v", err)
		case got := <-observed:
			assert.True(t, got.Enabled, "waiter must observe stored grant immediately on wake")
			assert.Equal(t, []string{"agent-1"}, got.AgentSyncIDs)
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for waiter")
		}
	})

	t.Run("Given waiting caller When Apps.Update fails Then waiter stays pending and RPC returns error", func(t *testing.T) {
		h, _, _, _, apps, _, _, _, accessReq, _ := newTestHandlers()

		prompted := make(chan struct{})
		woke := make(chan struct{})
		reqCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			defer close(woke)
			_, _ = accessReq.Request(reqCtx, "app-1", 0, func() { close(prompted) })
		}()
		<-prompted

		apps.updateErr = errors.New("persist failed")
		_, err := h.AppPort().AgentAnswer(ctx, &agentrewire.AppAgentAnswerRequest{
			AppId:        "app-1",
			Allow:        true,
			AgentSyncIds: []string{"agent-1"},
		})
		require.Error(t, err)
		assert.True(t, accessReq.Pending("app-1"), "waiter must stay pending when Apps.Update fails")
		select {
		case <-woke:
			t.Fatal("waiter must not be woken when Apps.Update fails")
		default:
		}
	})
}

func TestHandlers_PluginBindStatus_ConfirmFailureKeepsCodeRetryable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	h, _, _, _, _, _, bindings, persister, _, _ := newTestHandlers()
	startResp, err := h.PluginPort().BindStart(ctx, &agentrewire.PluginBindStartRequest{PluginSyncId: "plug-1"})
	require.NoError(t, err)
	require.NoError(t, bindings.Redeem("plug-1", startResp.Code, "tg:77", "Carol"))

	persister.err = errors.New("temporary db failure")
	_, err = h.PluginPort().BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
		PluginSyncId: "plug-1",
		Code:         startResp.Code,
		Confirm:      true,
	})
	require.Error(t, err)
	assert.Empty(t, persister.saved)

	// 持久化恢复后用同一个绑定码重试确认，必须成功并写入绑定人员。
	persister.err = nil
	resp, err := h.PluginPort().BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
		PluginSyncId: "plug-1",
		Code:         startResp.Code,
		Confirm:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, string(extidentity.BindStateConfirmed), resp.State)
	assert.Equal(t, "tg:77", resp.ExternalId)
	assert.Equal(t, "Carol", resp.Name)
	require.Len(t, persister.saved, 1)
	assert.Equal(t, "tg:77", persister.saved[0].person.ExternalID)
}

func TestHandlers_PluginCallTool_IncludesPageResourceAndDropsOnErrorOrLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("Given non-error result with _meta.ui.resourceUri When ReadResource succeeds Then response carries page_html and page_domains", func(t *testing.T) {
		h, ph, _, _, _, _, _, _, _, _ := newTestHandlers()
		ph.callResult = &pluginhost.Result{
			Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"chart ready"}`)},
			Meta:    json.RawMessage(`{"ui":{"resourceUri":"ui://demo/chart"}}`),
		}
		ph.readRes = &pluginhost.PageResource{
			URI:        "ui://demo/chart",
			HTML:       "<html><body>chart</body></html>",
			CSPDomains: []string{"https://cdn.example.com"},
		}

		resp, err := h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1",
			Tool:         "read_repo",
			AgentSyncId:  "agent-1",
		})
		require.NoError(t, err)
		assert.Equal(t, 1, ph.readResCalls)
		assert.Equal(t, "ui://demo/chart", ph.lastResURI)
		assert.Equal(t, "<html><body>chart</body></html>", resp.PageHtml)
		assert.Equal(t, []string{"https://cdn.example.com"}, resp.PageDomains)
		assert.NotEmpty(t, resp.ResultJson)
	})

	t.Run("Given error result with resourceUri When CallTool runs Then ReadResource is skipped", func(t *testing.T) {
		h, ph, _, _, _, _, _, _, _, _ := newTestHandlers()
		ph.callResult = &pluginhost.Result{
			Content:     []json.RawMessage{json.RawMessage(`{"type":"text","text":"failed"}`)},
			IsError:     true,
			ResourceURI: "ui://demo/chart",
		}
		ph.readRes = &pluginhost.PageResource{HTML: "<html>err</html>"}

		resp, err := h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1",
			Tool:         "read_repo",
			AgentSyncId:  "agent-1",
		})
		require.NoError(t, err)
		assert.True(t, resp.IsError)
		assert.Equal(t, 0, ph.readResCalls)
		assert.Empty(t, resp.PageHtml)
	})

	t.Run("Given ReadResource fails or returns oversized HTML Then page is dropped and tool result still succeeds", func(t *testing.T) {
		h, ph, _, _, _, _, _, _, _, _ := newTestHandlers()
		ph.callResult = &pluginhost.Result{
			Content:     []json.RawMessage{json.RawMessage(`{"type":"text","text":"ok"}`)},
			ResourceURI: "ui://demo/chart",
		}
		ph.readResErr = pluginhost.ErrResourceInvalid

		resp, err := h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1",
			Tool:         "read_repo",
			AgentSyncId:  "agent-1",
		})
		require.NoError(t, err)
		assert.Empty(t, resp.PageHtml)
		assert.Empty(t, resp.PageDomains)
		assert.NotEmpty(t, resp.ResultJson)

		ph.readResErr = nil
		ph.readRes = &pluginhost.PageResource{
			HTML:       strings.Repeat("a", pluginrpc.MaxHTMLBytes+1),
			CSPDomains: []string{"https://cdn.example.com"},
		}
		resp2, err := h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1",
			Tool:         "read_repo",
			AgentSyncId:  "agent-1",
		})
		require.NoError(t, err)
		assert.Empty(t, resp2.PageHtml)
		assert.Empty(t, resp2.PageDomains)
		assert.NotEmpty(t, resp2.ResultJson)
	})

	t.Run("Given result plus page HTML exceeds wire limit Then page is dropped and tool result still succeeds", func(t *testing.T) {
		h, ph, _, _, _, _, _, _, _, _ := newTestHandlers()
		bigText := strings.Repeat("x", pluginrpc.MaxWireJSONBytes-4096)
		ph.callResult = &pluginhost.Result{
			Content:     []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"type":"text","text":%q}`, bigText))},
			ResourceURI: "ui://demo/chart",
		}
		ph.readRes = &pluginhost.PageResource{
			HTML:       strings.Repeat("h", 8192),
			CSPDomains: []string{"https://cdn.example.com"},
		}

		resp, err := h.PluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
			PluginSyncId: "plug-1",
			Tool:         "read_repo",
			AgentSyncId:  "agent-1",
		})
		require.NoError(t, err)
		assert.Empty(t, resp.PageHtml)
		assert.Empty(t, resp.PageDomains)
		assert.NotEmpty(t, resp.ResultJson)
	})
}
