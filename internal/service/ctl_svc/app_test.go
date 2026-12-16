package ctl_svc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

type fakeAppGateway struct {
	mu         sync.Mutex
	apps       map[string]apphost.App
	order      []string
	installed  []apphost.InstallRequest
	controls   []string
	updated    []apphost.UpdateRequest
	deleted    []string
	installErr error
	controlErr error
	updateErr  error
	deleteErr  error
}

func newFakeAppGateway(apps ...apphost.App) *fakeAppGateway {
	f := &fakeAppGateway{apps: map[string]apphost.App{}}
	for _, a := range apps {
		f.apps[a.ID] = a
		f.order = append(f.order, a.ID)
	}
	return f
}

func (f *fakeAppGateway) List() []apphost.App {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]apphost.App, 0, len(f.order))
	for _, id := range f.order {
		if a, ok := f.apps[id]; ok {
			out = append(out, a)
		}
	}
	return out
}

func (f *fakeAppGateway) Get(appID string) (apphost.App, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.apps[appID]
	if !ok {
		return apphost.App{}, apphost.ErrNotFound
	}
	return a, nil
}

func (f *fakeAppGateway) Install(_ context.Context, req apphost.InstallRequest) (apphost.App, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = append(f.installed, req)
	if f.installErr != nil {
		return apphost.App{}, f.installErr
	}
	app := apphost.App{
		ID:          "demo-app",
		Name:        "Demo App",
		Description: "Local demo",
		Kind:        "program",
		State:       apphost.StateRunning,
		Dir:         req.Dir,
		Autostart:   true,
	}
	f.apps[app.ID] = app
	f.order = append(f.order, app.ID)
	return app, nil
}

func (f *fakeAppGateway) Control(_ context.Context, appID string, action apphost.Action) (apphost.App, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.controls = append(f.controls, appID+":"+string(action))
	if f.controlErr != nil {
		return apphost.App{}, f.controlErr
	}
	a, ok := f.apps[appID]
	if !ok {
		return apphost.App{}, apphost.ErrNotFound
	}
	switch action {
	case apphost.ActionStop:
		a.State = apphost.StateStopped
	case apphost.ActionStart, apphost.ActionRestart:
		a.State = apphost.StateRunning
	}
	f.apps[appID] = a
	return a, nil
}

func (f *fakeAppGateway) Update(_ context.Context, appID string, req apphost.UpdateRequest) (apphost.App, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updated = append(f.updated, req)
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
	f.apps[appID] = a
	return a, nil
}

func (f *fakeAppGateway) Delete(_ context.Context, appID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, appID)
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.apps[appID]; !ok {
		return apphost.ErrNotFound
	}
	delete(f.apps, appID)
	return nil
}

func writeValidAppManifest(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	raw := `{"id":"demo-app","name":"Demo App","description":"Local demo","version":"0.1.0","kind":"program","run":["node","server.mjs"],"autostart":true}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.json"), []byte(raw), 0o600))
	return dir
}

func postResourcesOverHTTP(t *testing.T, srv *httptest.Server, token string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/ctl/v1/resources", bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, raw
}

func TestCtlApp_ListCreateUpdateDeleteAndApprovals(t *testing.T) {
	signer := agenttool.NewTokenSigner()
	sessionTok := signer.MintToken(7, 42)
	apps := newFakeAppGateway(apphost.App{
		ID:          "status-panel",
		Name:        "状态面板",
		Description: "监控面板",
		Kind:        "program",
		State:       apphost.StateRunning,
		Dir:         "/apps/status-panel",
		Autostart:   true,
	})
	allow := true
	sessApprovals := &fakeSessionApprovals{answer: &allow}
	res := fakeResources()
	res.Apps = apps
	h := &ctlHandler{
		token:     testToken,
		sessions:  signer,
		resources: res,
		approvals: sessApprovals,
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	t.Run("list apps returns CtlApp items", func(t *testing.T) {
		rec := postResources(t, h, testToken, `{"list":{"kind":"CTL_KIND_APP"}}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp agentrewire.CtlResponse
		require.NoError(t, protojson.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.GetList().GetItems(), 1)
		a := resp.GetList().GetItems()[0].GetApp()
		assert.Equal(t, "status-panel", a.GetId())
		assert.Equal(t, "状态面板", a.GetName())
		assert.Equal(t, "running", a.GetState())
	})

	t.Run("create app by human executes directly without approval", func(t *testing.T) {
		dir := writeValidAppManifest(t)
		body, err := protojson.Marshal(&agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
				Op:       agentrewire.CtlOp_CTL_OP_CREATE,
				Kind:     agentrewire.CtlKind_CTL_KIND_APP,
				Caller:   agentrewire.CtlCaller_CTL_CALLER_HUMAN,
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Dir: dir}}},
				Fields:   []string{"dir"},
			}},
		})
		require.NoError(t, err)
		rec := postResources(t, h, testToken, string(body))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, apps.installed, 1)
		assert.Equal(t, dir, apps.installed[0].Dir)
		assert.Equal(t, "directory", apps.installed[0].Source)
		assert.False(t, apps.installed[0].Managed)
		assert.Empty(t, sessApprovals.begun)
	})

	t.Run("create app by in-session agent goes through session approval", func(t *testing.T) {
		dir := writeValidAppManifest(t)
		body, err := protojson.Marshal(&agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
				Op:       agentrewire.CtlOp_CTL_OP_CREATE,
				Kind:     agentrewire.CtlKind_CTL_KIND_APP,
				Caller:   agentrewire.CtlCaller_CTL_CALLER_SESSION,
				Command:  "agrctl create app --dir " + dir,
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Dir: dir}}},
				Fields:   []string{"dir"},
			}},
		})
		require.NoError(t, err)
		status, raw := postResourcesOverHTTP(t, srv, sessionTok, body)
		require.Equal(t, http.StatusOK, status, string(raw))
		require.Len(t, sessApprovals.begun, 1)
		assert.Equal(t, "ctl_create_app", sessApprovals.begun[0].ToolName)
		// 登记后会在本机运行这条命令：审批的人必须看得到它，而不只是一个目录。
		shown, err := json.Marshal(sessApprovals.begun[0].ToolInput)
		require.NoError(t, err)
		assert.Contains(t, string(shown), `"run"`)
		assert.Contains(t, string(shown), "node")
	})

	t.Run("create app rejects invalid manifest before approval", func(t *testing.T) {
		emptyDir := t.TempDir()
		before := len(sessApprovals.begun)
		body, err := protojson.Marshal(&agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
				Op:       agentrewire.CtlOp_CTL_OP_CREATE,
				Kind:     agentrewire.CtlKind_CTL_KIND_APP,
				Caller:   agentrewire.CtlCaller_CTL_CALLER_SESSION,
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Dir: emptyDir}}},
				Fields:   []string{"dir"},
			}},
		})
		require.NoError(t, err)
		rec := postResources(t, h, sessionTok, string(body))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, before, len(sessApprovals.begun))
	})

	t.Run("update app supports autostart and start/stop/restart", func(t *testing.T) {
		body, err := protojson.Marshal(&agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
				Op:       agentrewire.CtlOp_CTL_OP_UPDATE,
				Kind:     agentrewire.CtlKind_CTL_KIND_APP,
				Caller:   agentrewire.CtlCaller_CTL_CALLER_HUMAN,
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Id: "status-panel", State: "restart"}}},
				Fields:   []string{"autostart=false", "action"},
			}},
		})
		require.NoError(t, err)
		rec := postResources(t, h, testToken, string(body))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, apps.updated, 1)
		require.NotNil(t, apps.updated[0].Autostart)
		assert.False(t, *apps.updated[0].Autostart)
		assert.Equal(t, []string{"status-panel:restart"}, apps.controls)
	})

	t.Run("delete app removes app and requires session approval for in-session agent", func(t *testing.T) {
		before := len(sessApprovals.begun)
		body, err := protojson.Marshal(&agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
				Op:       agentrewire.CtlOp_CTL_OP_DELETE,
				Kind:     agentrewire.CtlKind_CTL_KIND_APP,
				Caller:   agentrewire.CtlCaller_CTL_CALLER_SESSION,
				Command:  "agrctl delete app status-panel",
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Id: "status-panel"}}},
			}},
		})
		require.NoError(t, err)
		status, raw := postResourcesOverHTTP(t, srv, sessionTok, body)
		require.Equal(t, http.StatusOK, status, string(raw))
		assert.Equal(t, before+1, len(sessApprovals.begun))
		assert.Equal(t, []string{"status-panel"}, apps.deleted)
	})

	t.Run("create app by external caller goes through desktop approval", func(t *testing.T) {
		dir := writeValidAppManifest(t)
		extQ := NewDesktopApprovalQueue(DesktopApprovalEmitterFunc(func([]DesktopApprovalItem) {}))
		h.external = extQ
		body, err := protojson.Marshal(&agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
				Op:       agentrewire.CtlOp_CTL_OP_CREATE,
				Kind:     agentrewire.CtlKind_CTL_KIND_APP,
				Caller:   agentrewire.CtlCaller_CTL_CALLER_EXTERNAL,
				Command:  "agrctl create app --dir " + dir,
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Dir: dir}}},
				Fields:   []string{"dir"},
			}},
		})
		require.NoError(t, err)
		done := make(chan int, 1)
		go func() {
			status, _ := postResourcesOverHTTP(t, srv, testToken, body)
			done <- status
		}()
		var pending []DesktopApprovalItem
		require.Eventually(t, func() bool {
			pending = extQ.Pending()
			return len(pending) == 1
		}, 2_000_000_000, 5_000_000)
		require.NoError(t, extQ.Answer(pending[0].RequestID, true))
		assert.Equal(t, http.StatusOK, <-done)
	})

	t.Run("update web app is rejected during planning without asking for approval", func(t *testing.T) {
		apps.mu.Lock()
		apps.apps["web-demo"] = apphost.App{
			ID:    "web-demo",
			Name:  "Web Demo",
			Kind:  "web",
			State: apphost.StateRunning,
		}
		apps.order = append(apps.order, "web-demo")
		apps.mu.Unlock()

		before := len(sessApprovals.begun)
		body, err := protojson.Marshal(&agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
				Op:      agentrewire.CtlOp_CTL_OP_UPDATE,
				Kind:    agentrewire.CtlKind_CTL_KIND_APP,
				Caller:  agentrewire.CtlCaller_CTL_CALLER_SESSION,
				Command: "agrctl update app web-demo --restart",
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{
					Id:    "web-demo",
					State: "restart",
				}}},
				Fields: []string{"action"},
			}},
		})
		require.NoError(t, err)
		status, raw := postResourcesOverHTTP(t, srv, sessionTok, body)
		assert.Equal(t, http.StatusBadRequest, status, string(raw))
		assert.Equal(t, before, len(sessApprovals.begun), "网页应用不支持 update，不应弹出审批卡")
	})
}
