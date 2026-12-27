package app_svc_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

type memPortForwardRepo struct {
	mu     sync.Mutex
	nextID int64
	rows   map[int64]*port_forward_entity.PortForward
}

func newMemPortForwardRepo() *memPortForwardRepo {
	return &memPortForwardRepo{
		nextID: 1,
		rows:   make(map[int64]*port_forward_entity.PortForward),
	}
}

func (r *memPortForwardRepo) Create(_ context.Context, p *port_forward_entity.PortForward) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.rows {
		if existing.Target == p.Target {
			return portforward.ErrPortTaken
		}
	}
	cp := *p
	cp.ID = r.nextID
	r.nextID++
	r.rows[cp.ID] = &cp
	p.ID = cp.ID
	return nil
}

func (r *memPortForwardRepo) Get(_ context.Context, id int64) (*port_forward_entity.PortForward, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[id]
	if !ok {
		return nil, nil
	}
	cp := *row
	return &cp, nil
}

func (r *memPortForwardRepo) FindByTarget(_ context.Context, target string) (*port_forward_entity.PortForward, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.Target == target {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *memPortForwardRepo) List(_ context.Context) ([]*port_forward_entity.PortForward, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*port_forward_entity.PortForward, 0, len(r.rows))
	for _, row := range r.rows {
		cp := *row
		out = append(out, &cp)
	}
	return out, nil
}

func (r *memPortForwardRepo) SetEnabled(_ context.Context, id int64, enabled bool) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[id]
	if !ok {
		return 0, nil
	}
	row.Enabled = enabled
	return 1, nil
}

func (r *memPortForwardRepo) UpdateTarget(_ context.Context, id int64, port int, target string, enabled bool) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[id]
	if !ok {
		return 0, nil
	}
	for otherID, other := range r.rows {
		if otherID != id && other.Target == target {
			return 0, portforward.ErrPortTaken
		}
	}
	row.Port = port
	row.Target = target
	row.Enabled = enabled
	return 1, nil
}

func (r *memPortForwardRepo) Delete(_ context.Context, id int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.rows[id]; !ok {
		return 0, nil
	}
	delete(r.rows, id)
	return 1, nil
}

var _ port_forward_repo.PortForwardRepo = (*memPortForwardRepo)(nil)

// Defect A: LastPort must be persisted in device_apps so the app reuses its port across desktop restarts,
// and its port-forward mapping ID must remain stable.
func TestDefectA_LastPortPersistedAcrossRestart(t *testing.T) {
	ctx := context.Background()
	devRepo := newMemDeviceAppRepo()
	pfRepo := newMemPortForwardRepo()
	dataDir := t.TempDir()
	appDir := writeHelperProgramAppDir(t, "persist-port", "Persist Port", "serve", false, "")

	svc1 := newTestAppService(t, app_svc.Deps{
		DeviceApps:   devRepo,
		PortForwards: pfRepo,
		DataDir:      dataDir,
	})
	_, err := svc1.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: appDir})
	require.NoError(t, err)
	svc1.SetAppForwarder(&fakeForwarder{})
	open1, err := svc1.OpenApp(ctx, "persist-port", "", app_svc.OpenModeEmbed)
	require.NoError(t, err)
	url1 := appOwnURL(t, svc1, "persist-port")
	require.NotZero(t, open1.MappingID)

	require.NoError(t, svc1.Close(ctx))

	// Restart desktop with the same device_apps & port_forwards repos.
	svc2 := newTestAppService(t, app_svc.Deps{
		DeviceApps:   devRepo,
		PortForwards: pfRepo,
		DataDir:      dataDir,
	})
	_, err = svc2.ControlApp(ctx, "persist-port", "", "start")
	require.NoError(t, err)
	svc2.SetAppForwarder(&fakeForwarder{})
	open2, err := svc2.OpenApp(ctx, "persist-port", "", app_svc.OpenModeEmbed)
	require.NoError(t, err)
	assert.Equal(t, url1, appOwnURL(t, svc2, "persist-port"), "LastPort must be persisted and reused after restart")
	assert.Equal(t, open1.MappingID, open2.MappingID, "mapping ID must stay stable after restart")
}

// Defect B: Deleting a program app must delete its share in the background (best effort).
func TestDefectB_DeleteProgramAppDeletesShareBestEffort(t *testing.T) {
	ctx := context.Background()
	appDir := writeHelperProgramAppDir(t, "del-share-app", "Del Share", "serve", false, "")
	shareClient := newFakeShareClient()
	svc := newTestAppService(t, app_svc.Deps{
		ShareClient: shareClient,
	})

	_, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: appDir})
	require.NoError(t, err)
	_, err = svc.UpdateAppShare(ctx, "del-share-app", "", app_svc.AppShareUpdateInput{
		Enabled:                 true,
		VisitorRiskAcknowledged: true,
	})
	require.NoError(t, err)

	require.NoError(t, svc.DeleteApp(ctx, "del-share-app", ""))
	require.Eventually(t, func() bool {
		shareClient.mu.Lock()
		defer shareClient.mu.Unlock()
		return len(shareClient.deleted) == 1 && len(shareClient.shares) == 0
	}, 2*time.Second, 10*time.Millisecond, "deleting a program app must delete its share in the background")
}

type failingAccountDevices struct {
	calls atomic.Int32
	delay time.Duration
	err   error
}

func (f *failingAccountDevices) ListDevices(ctx context.Context) ([]app_svc.AccountDeviceSummary, error) {
	f.calls.Add(1)
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, f.err
}

// Defect C: Unreachable account server failure must be cached for the cache TTL and share one in-flight request.
func TestDefectC_AccountDevicesFailureCachedAndSingleFlight(t *testing.T) {
	ctx := context.Background()
	acct := &failingAccountDevices{
		delay: 80 * time.Millisecond,
		err:   errors.New("network unreachable"),
	}
	svc := newTestAppService(t, app_svc.Deps{
		AccountDevices:         acct,
		AccountDevicesCacheTTL: 10 * time.Second,
		AccountDevicesTimeout:  time.Second,
	})

	// Fire 5 concurrent calls on cold cache -> must coalesce into a single in-flight request.
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = svc.ListDevices(ctx)
		}()
	}
	wg.Wait()
	assert.Equal(t, int32(1), acct.calls.Load(), "concurrent calls must share one in-flight request")

	// Subsequent call within cache TTL must return immediately without hitting accountDevices again.
	start := time.Now()
	_, err := svc.ListDevices(ctx)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 40*time.Millisecond)
	assert.Equal(t, int32(1), acct.calls.Load(), "failure must be cached for cache TTL")
}

// Defect F: Saving password on an active non-expired share with the derived expiry must NOT send expiry,
// while an expired share MUST send it.
func TestDefectF_UpdateSharePasswordDoesNotResetExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	webRepo := newMemWebAppRepo()
	shareClient := newFakeShareClient()
	svc := newTestAppService(t, app_svc.Deps{
		WebApps:     webRepo,
		ShareClient: shareClient,
		Now:         func() time.Time { return now },
	})

	created, err := svc.CreateWebApp(ctx, app_svc.CreateWebAppInput{Name: "Calc", HTML: "<h1>v1</h1>"})
	require.NoError(t, err)

	// Open a 30-day share that now has 10 days left (shareExpiryFromServer derives "7d").
	_, err = svc.UpdateAppShare(ctx, created.ID, "", app_svc.AppShareUpdateInput{Enabled: true, Expiry: "30d"})
	require.NoError(t, err)
	shareClient.mu.Lock()
	for id, sh := range shareClient.shares {
		sh.ExpiresAt = now.Add(10 * 24 * time.Hour).UnixMilli()
		shareClient.shares[id] = sh
	}
	shareClient.mu.Unlock()

	view, err := svc.GetAppShare(ctx, created.ID, "")
	require.NoError(t, err)
	require.Equal(t, "7d", view.Expiry)

	// Dialog sends back the derived "7d" along with a new password -> must NOT send Expiry.
	_, err = svc.UpdateAppShare(ctx, created.ID, "", app_svc.AppShareUpdateInput{
		Enabled:  true,
		Expiry:   view.Expiry,
		Password: strPtr("secret123"),
	})
	require.NoError(t, err)
	shareClient.mu.Lock()
	assert.Nil(t, shareClient.lastUpd.Expiry, "must not resend derived expiry on active non-expired share")
	shareClient.mu.Unlock()

	// Now mark share expired -> sending the same expiry MUST send it to renew.
	shareClient.mu.Lock()
	for id, sh := range shareClient.shares {
		sh.ExpiresAt = now.Add(-1 * time.Hour).UnixMilli()
		shareClient.shares[id] = sh
	}
	shareClient.mu.Unlock()

	_, err = svc.UpdateAppShare(ctx, created.ID, "", app_svc.AppShareUpdateInput{
		Enabled: true,
		Expiry:  "1d",
	})
	require.NoError(t, err)
	shareClient.mu.Lock()
	require.NotNil(t, shareClient.lastUpd.Expiry, "expired share must always send expiry")
	assert.Equal(t, "1d", *shareClient.lastUpd.Expiry)
	shareClient.mu.Unlock()
}

// Defect G: ContentOutdated must come from server's content_sha256, surviving desktop restarts.
func TestDefectG_ContentOutdatedUsesServerContentSHA256AcrossRestarts(t *testing.T) {
	ctx := context.Background()
	webRepo := newMemWebAppRepo()
	shareClient := newFakeShareClient()

	svc1 := newTestAppService(t, app_svc.Deps{
		WebApps:     webRepo,
		ShareClient: shareClient,
	})
	created, err := svc1.CreateWebApp(ctx, app_svc.CreateWebAppInput{Name: "Notes", HTML: "<h1>v1</h1>"})
	require.NoError(t, err)

	_, err = svc1.UpdateAppShare(ctx, created.ID, "", app_svc.AppShareUpdateInput{Enabled: true, Expiry: "never"})
	require.NoError(t, err)

	// Update local web app HTML to v2.
	_, err = svc1.UpdateWebApp(ctx, created.ID, app_svc.UpdateWebAppInput{HTML: strPtr("<h1>v2</h1>")})
	require.NoError(t, err)

	// Fresh Service instance (simulating restart or another desktop) with no in-memory hash cache.
	svc2 := newTestAppService(t, app_svc.Deps{
		WebApps:     webRepo,
		ShareClient: shareClient,
	})
	view, err := svc2.GetAppShare(ctx, created.ID, "")
	require.NoError(t, err)
	assert.True(t, view.ContentOutdated, "fresh desktop must still detect content outdated via server content_sha256")
}

// Defect D: ListApps must query online devices live via AppList RPC (cached ~3s, invalidated on remote actions),
// falling back to stored facts on RPC failure, and using stored facts for offline devices.
func TestDefectD_RemoteAppsLiveFetchCacheAndInvalidation(t *testing.T) {
	ctx := context.Background()
	remoteDir := writeHelperProgramAppDir(t, "live-app", "Live App", "serve", false, "")
	remoteMgr, err := apphost.New(ctx, apphost.Config{
		Records: newInMemHostRecords(),
		Secrets: app_svc.NewKeychainSecretStore(keychain.NewMemory(), t.TempDir()),
		Mapper:  portforward.NewAppMapper(newMemPortForwardRepo()),
		AppsDir: t.TempDir(),
		DataDir: t.TempDir(),
	})
	require.NoError(t, err)
	defer func() { _ = remoteMgr.Close(ctx) }()
	_, err = remoteMgr.Install(ctx, apphost.InstallRequest{Dir: remoteDir, Source: "directory", Managed: false})
	require.NoError(t, err)

	remoteHandlers := &pluginrpc.Handlers{
		DeviceFingerprint: "sha256:remote-live",
		Apps:              remoteMgr,
		Store:             pluginstore.New(t.TempDir()),
	}
	innerDialer := newInProcAppDialer(t, "sha256:remote-live", remoteHandlers)
	var dialCount atomic.Int32
	countingDialer := dialerFunc(func(ctx context.Context, fp string) (pluginrpc.ConnLease, error) {
		dialCount.Add(1)
		return innerDialer.DialDevice(ctx, fp)
	})

	svc := newTestAppService(t, app_svc.Deps{
		Dialer: countingDialer,
		RemoteDevices: stubRemoteDevices{
			selfFP: "sha256:self",
		},
		AccountDevices: stubAccountDevices{
			devices: []app_svc.AccountDeviceSummary{
				{Fingerprint: "sha256:self", Name: "Self", Kind: "desktop", Online: true, IsThisDevice: true},
				{Fingerprint: "sha256:remote-live", Name: "Live Box", Kind: "agentred", Online: true},
				{Fingerprint: "sha256:remote-off", Name: "Offline Box", Kind: "agentred", Online: false},
			},
		},
		DeviceFacts: stubDeviceFacts{
			views: []*device_facts_svc.DeviceFactsView{
				{
					Fingerprint: "sha256:remote-live",
					Name:        "Live Box",
					Kind:        "agentred",
					Facts: &syncwire.DeviceFactsReport{
						// Stale facts say stopped, while live device is running.
						Apps: []syncwire.DeviceApp{
							{ID: "live-app", Name: "Live App", Kind: syncwire.AppKindProgram, State: syncwire.AppStateStopped},
						},
					},
				},
				{
					Fingerprint: "sha256:remote-off",
					Name:        "Offline Box",
					Kind:        "agentred",
					Facts: &syncwire.DeviceFactsReport{
						Apps: []syncwire.DeviceApp{
							{ID: "off-app", Name: "Off App", Kind: syncwire.AppKindProgram, State: syncwire.AppStateStopped},
						},
					},
				},
			},
		},
	})

	// First ListApps must read live state ("running") from online device and facts from offline device.
	list1, err := svc.ListApps(ctx)
	require.NoError(t, err)
	var live1, off1 *app_svc.AppView
	for i := range list1 {
		if list1[i].ID == "live-app" {
			live1 = &list1[i]
		}
		if list1[i].ID == "off-app" {
			off1 = &list1[i]
		}
	}
	require.NotNil(t, live1)
	assert.Equal(t, syncwire.AppStateRunning, live1.State, "online device must show live state, not stale facts")
	require.NotNil(t, off1)
	assert.False(t, off1.DeviceOnline)
	assert.Equal(t, int32(1), dialCount.Load(), "should dial online device once and not dial offline device")

	// Second ListApps within 3s must hit cache without another RPC.
	_, err = svc.ListApps(ctx)
	require.NoError(t, err)
	assert.Equal(t, int32(1), dialCount.Load(), "short cache should avoid repeated AppList RPC")

	// Remote action (stop) invalidates cache so next ListApps reflects stopped immediately.
	_, err = svc.ControlApp(ctx, "live-app", "sha256:remote-live", "stop")
	require.NoError(t, err)
	list2, err := svc.ListApps(ctx)
	require.NoError(t, err)
	for i := range list2 {
		if list2[i].ID == "live-app" {
			assert.Equal(t, syncwire.AppStateStopped, list2[i].State, "remote action must invalidate live cache")
		}
	}
}

type dialerFunc func(ctx context.Context, fp string) (pluginrpc.ConnLease, error)

func (f dialerFunc) DialDevice(ctx context.Context, fp string) (pluginrpc.ConnLease, error) {
	return f(ctx, fp)
}

// Defect H: Re-adding a deleted web app must allocate the next free sync_id (<id>~2, ~3, ...)
// while keeping the deleted row intact, and subsequent re-registrations must find and update the active row.
func TestDefectH_ReAddingDeletedWebAppAllocatesNextSyncIDAndFindsItAgain(t *testing.T) {
	ctx := context.Background()
	webRepo := newMemWebAppRepo()
	svc := newTestAppService(t, app_svc.Deps{WebApps: webRepo})

	webDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<h1>v1</h1>"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "app.json"), []byte(`{
		"id": "mini-calc",
		"name": "Mini Calc",
		"version": "1.0.0",
		"kind": "web",
		"html": "index.html"
	}`), 0o600))

	// 1. Register first time -> sync_id = "mini-calc".
	v1, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: webDir})
	require.NoError(t, err)
	assert.Equal(t, "mini-calc", v1.ID)

	// 2. Delete it (soft-deleted row stays in DB).
	require.NoError(t, svc.DeleteApp(ctx, v1.ID, ""))

	// 3. Re-register same directory -> must succeed with "mini-calc~2" while deleted "mini-calc" remains intact.
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<h1>v2</h1>"), 0o600))
	v2, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: webDir})
	require.NoError(t, err)
	assert.Equal(t, "mini-calc~2", v2.ID)
	assert.Equal(t, "<h1>v2</h1>", v2.HTML)

	deletedRow, err := webRepo.FindBySyncIDIncludeDeleted(ctx, "mini-calc")
	require.NoError(t, err)
	require.NotNil(t, deletedRow, "deleted tombstone row must stay intact for sync")

	// 4. Re-register again while active -> must find and update "mini-calc~2" rather than creating ~3.
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<h1>v3</h1>"), 0o600))
	v3, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: webDir})
	require.NoError(t, err)
	assert.Equal(t, "mini-calc~2", v3.ID)
	assert.Equal(t, "<h1>v3</h1>", v3.HTML)

	// 5. Delete ~2 and re-register -> must allocate "mini-calc~3".
	require.NoError(t, svc.DeleteApp(ctx, v3.ID, ""))
	v4, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: webDir})
	require.NoError(t, err)
	assert.Equal(t, "mini-calc~3", v4.ID)
}

// Defect I: Inbound RPC on desktop must:
// (1) clear app_sessions on Control(delete),
// (2) install kind=web directory into web_apps,
// (3) upgrade an already-installed managed market app when AppInstall is called again.
func TestDefectI_InboundRPCDeleteClearsSessionsWebInstallAndMarketUpgrade(t *testing.T) {
	ctx := context.Background()
	webRepo := newMemWebAppRepo()
	sessionsRepo := newMemAppSessionRepo()
	dataDir := t.TempDir()
	svc := newTestAppService(t, app_svc.Deps{
		WebApps:     webRepo,
		AppSessions: sessionsRepo,
		Store:       pluginstore.New(filepath.Join(dataDir, "apps", "store"), pluginstore.WithAllowLoopbackHTTP(true)),
		DataDir:     dataDir,
	})
	port := svc.InboundAppPort()
	require.NotNil(t, port)

	// (1) Install a program app, record an app_session, then delete via inbound AppControl(delete).
	progDir := writeHelperProgramAppDir(t, "inbound-prog", "Inbound Prog", "serve", false, "")
	_, err := port.Install(ctx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{
			Type: pluginstore.SourceTypeDirectory,
			Path: progDir,
		},
	})
	require.NoError(t, err)
	require.NoError(t, sessionsRepo.Record(ctx, &app_entity.AppSession{
		ConversationID: "conv-inbound-1",
		SubjectKind:    app_entity.SubjectKindApp,
		SubjectID:      "inbound-prog",
		Kind:           app_entity.SessionKindStarted,
	}))
	_, err = port.Control(ctx, &agentrewire.AppControlRequest{
		AppId:  "inbound-prog",
		Action: string(apphost.ActionDelete),
	})
	require.NoError(t, err)
	remaining, err := sessionsRepo.ListBySubject(ctx, app_entity.SubjectKindApp, "inbound-prog")
	require.NoError(t, err)
	assert.Empty(t, remaining, "inbound Control(delete) must clear app_sessions")

	// (2) Inbound AppInstall of a kind=web directory must create/update a web app.
	webDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<h1>remote web</h1>"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "app.json"), []byte(`{
		"id": "remote-web",
		"name": "Remote Web",
		"version": "1.0.0",
		"kind": "web",
		"html": "index.html"
	}`), 0o600))
	webResp, err := port.Install(ctx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{
			Type: pluginstore.SourceTypeDirectory,
			Path: webDir,
		},
	})
	require.NoError(t, err)
	require.NotNil(t, webResp.GetApp())
	assert.Equal(t, "remote-web", webResp.GetApp().GetId())
	gotWeb, err := webRepo.FindBySyncID(ctx, "remote-web")
	require.NoError(t, err)
	require.NotNil(t, gotWeb, "kind=web directory installed via inbound RPC must create web_apps row")
	assert.Equal(t, "<h1>remote web</h1>", gotWeb.HTML)

	// (3) Inbound AppInstall of a market app that is already installed (managed) must upgrade it.
	archive1, sha1 := buildProgramAppArchive(t, "mkt-inbound", "Market Inbound", "1.0.0")
	archive2, sha2 := buildProgramAppArchive(t, "mkt-inbound", "Market Inbound", "2.0.0")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.tar.gz":
			_, _ = w.Write(archive1)
		case "/v2.tar.gz":
			_, _ = w.Write(archive2)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	r1, err := port.Install(ctx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{
			Type:    pluginstore.SourceTypeIndex,
			Archive: srv.URL + "/v1.tar.gz",
			Sha256:  sha1,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", r1.GetApp().GetVersion())

	r2, err := port.Install(ctx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{
			Type:    pluginstore.SourceTypeIndex,
			Archive: srv.URL + "/v2.tar.gz",
			Sha256:  sha2,
		},
	})
	require.NoError(t, err, "inbound AppInstall of already-installed market app must upgrade it")
	assert.Equal(t, "2.0.0", r2.GetApp().GetVersion())
}

// Defect J & K: InstallFromMarket must upgrade an installed managed program app (never overwrite a user directory app),
// and remove the temporary apps/store/<id> copy after install/upgrade/web import (also on failure, never for directory sources).
func TestDefectJK_InstallFromMarketUpgradesManagedCleansStoreNeverOverwritesDir(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	svc := newTestAppService(t, app_svc.Deps{
		Store:   pluginstore.New(filepath.Join(dataDir, "apps", "store"), pluginstore.WithAllowLoopbackHTTP(true)),
		DataDir: dataDir,
	})

	archive1, sha1 := buildProgramAppArchive(t, "mkt-up", "Market Up", "1.0.0")
	archive2, sha2 := buildProgramAppArchive(t, "mkt-up", "Market Up", "2.0.0")
	dirArchive, dirSHA := buildProgramAppArchive(t, "user-dir-app", "User Dir App", "2.0.0")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.tar.gz":
			_, _ = w.Write(archive1)
		case "/v2.tar.gz":
			_, _ = w.Write(archive2)
		case "/dir.tar.gz":
			_, _ = w.Write(dirArchive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Install v1 from market.
	v1, err := svc.InstallFromMarket(ctx, app_svc.InstallMarketAppInput{
		AppID: "mkt-up",
		Kind:  syncwire.AppKindProgram,
		Source: pluginstore.Source{
			ID:      "mkt-up",
			Kind:    pluginstore.KindApp,
			Type:    pluginstore.SourceTypeIndex,
			Archive: srv.URL + "/v1.tar.gz",
			SHA256:  sha1,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", v1.Version)
	// Defect K: store copy must be removed after install.
	_, statErr := os.Stat(filepath.Join(dataDir, "apps", "store", "mkt-up"))
	assert.True(t, os.IsNotExist(statErr), "store copy apps/store/mkt-up must be removed after install")

	// 2. Install v2 from market -> must upgrade in place.
	v2, err := svc.InstallFromMarket(ctx, app_svc.InstallMarketAppInput{
		AppID: "mkt-up",
		Kind:  syncwire.AppKindProgram,
		Source: pluginstore.Source{
			ID:      "mkt-up",
			Kind:    pluginstore.KindApp,
			Type:    pluginstore.SourceTypeIndex,
			Archive: srv.URL + "/v2.tar.gz",
			SHA256:  sha2,
		},
	})
	require.NoError(t, err, "InstallFromMarket on installed managed app must upgrade")
	assert.Equal(t, "2.0.0", v2.Version)
	_, statErr = os.Stat(filepath.Join(dataDir, "apps", "store", "mkt-up"))
	assert.True(t, os.IsNotExist(statErr), "store copy apps/store/mkt-up must be removed after upgrade")

	// 3. Register a user directory app, then attempt InstallFromMarket with same ID -> must return app_already_exists AND clean up store copy.
	userDir := writeHelperProgramAppDir(t, "user-dir-app", "User Dir App", "serve", false, "")
	_, err = svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: userDir})
	require.NoError(t, err)

	_, err = svc.InstallFromMarket(ctx, app_svc.InstallMarketAppInput{
		AppID: "user-dir-app",
		Kind:  syncwire.AppKindProgram,
		Source: pluginstore.Source{
			ID:      "user-dir-app",
			Kind:    pluginstore.KindApp,
			Type:    pluginstore.SourceTypeIndex,
			Archive: srv.URL + "/dir.tar.gz",
			SHA256:  dirSHA,
		},
	})
	require.Error(t, err)
	assert.Equal(t, app_svc.ReasonAppAlreadyExists, app_svc.ReasonCodeOf(err))
	_, statErr = os.Stat(filepath.Join(dataDir, "apps", "store", "user-dir-app"))
	assert.True(t, os.IsNotExist(statErr), "store copy must be removed even on failure")
	// User directory itself must still exist.
	_, statErr = os.Stat(userDir)
	assert.NoError(t, statErr, "user directory must never be removed")
}

func buildProgramAppArchive(t *testing.T, id, name, version string) ([]byte, string) {
	t.Helper()
	dir := writeHelperProgramAppDir(t, id, name, "serve", false, "")
	// Overwrite version in app.json.
	manifestPath := filepath.Join(dir, "app.json")
	raw, err := os.ReadFile(manifestPath) //nolint:gosec // G304: test temp dir
	require.NoError(t, err)
	updated := strings.Replace(string(raw), `"1.0.0"`, `"`+version+`"`, 1)
	require.NoError(t, os.WriteFile(manifestPath, []byte(updated), 0o600)) //nolint:gosec // G703: test temp dir

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, filepath.Walk(dir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // G304: test temp dir
		if err != nil {
			return err
		}
		hdr := &tar.Header{
			Name: filepath.ToSlash(rel),
			Mode: int64(info.Mode().Perm()),
			Size: int64(len(data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	}))
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	out := buf.Bytes()
	sum := sha256.Sum256(out)
	return out, hex.EncodeToString(sum[:])
}

func TestRemoteAppConfigFieldsIconOriginAndInbound(t *testing.T) {
	ctx := context.Background()

	// 1. 远端设备安装一个带图标与配置项的市场应用（Source = 仓库 URL）。
	remoteDir := writeHelperProgramAppDir(t, "status-panel", "Status Panel", "serve", true, "")
	require.NoError(t, os.WriteFile(filepath.Join(remoteDir, "icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`), 0o600))
	rawManifest, err := os.ReadFile(filepath.Join(remoteDir, "app.json")) //nolint:gosec // G304: test temp dir
	require.NoError(t, err)
	var manifestMap map[string]any
	require.NoError(t, json.Unmarshal(rawManifest, &manifestMap))
	manifestMap["icon"] = "./icon.svg"
	manifestMap["config"] = map[string]any{
		"TITLE":   map[string]any{"title": "Title", "type": "string", "default": "Status"},
		"API_KEY": map[string]any{"title": "API Key", "type": "string", "secret": true, "required": false},
	}
	patchedManifest, err := json.Marshal(manifestMap)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(remoteDir, "app.json"), patchedManifest, 0o600))

	remoteMgr, err := apphost.New(ctx, apphost.Config{
		Records: newInMemHostRecords(),
		Secrets: app_svc.NewKeychainSecretStore(keychain.NewMemory(), t.TempDir()),
		Mapper:  portforward.NewAppMapper(newMemPortForwardRepo()),
		AppsDir: t.TempDir(),
		DataDir: t.TempDir(),
	})
	require.NoError(t, err)
	defer func() { _ = remoteMgr.Close(ctx) }()
	_, err = remoteMgr.Install(ctx, apphost.InstallRequest{
		Dir:     remoteDir,
		Source:  "https://github.com/agentre-hub/extensions",
		Managed: true,
		Config:  map[string]string{"TITLE": "Remote Panel"},
		Secrets: map[string]string{"API_KEY": "secret-val"},
	})
	require.NoError(t, err)

	remoteHandlers := &pluginrpc.Handlers{
		DeviceFingerprint: "sha256:remote-live",
		Apps:              remoteMgr,
		Store:             pluginstore.New(t.TempDir()),
	}
	dialer := newInProcAppDialer(t, "sha256:remote-live", remoteHandlers)

	svc := newTestAppService(t, app_svc.Deps{
		Dialer: dialer,
		RemoteDevices: stubRemoteDevices{
			selfFP: "sha256:self",
		},
		AccountDevices: stubAccountDevices{
			devices: []app_svc.AccountDeviceSummary{
				{Fingerprint: "sha256:self", Name: "Self", Kind: "desktop", Online: true, IsThisDevice: true},
				{Fingerprint: "sha256:remote-live", Name: "Live Box", Kind: "agentred", Online: true},
				{Fingerprint: "sha256:remote-off", Name: "Offline Box", Kind: "agentred", Online: false},
			},
		},
		DeviceFacts: stubDeviceFacts{
			views: []*device_facts_svc.DeviceFactsView{
				{
					Fingerprint: "sha256:remote-off",
					Name:        "Offline Box",
					Kind:        "agentred",
					Facts: &syncwire.DeviceFactsReport{
						Apps: []syncwire.DeviceApp{
							{ID: "dir-app", Name: "Dir App", Kind: syncwire.AppKindProgram, State: syncwire.AppStateStopped, Source: "directory", Icon: "./icon.svg"},
							{ID: "agent-app", Name: "Agent App", Kind: syncwire.AppKindProgram, State: syncwire.AppStateStopped, Source: "agent"},
						},
					},
				},
			},
		},
	})

	list, err := svc.ListApps(ctx)
	require.NoError(t, err)
	byID := map[string]app_svc.AppView{}
	for _, v := range list {
		byID[v.ID] = v
	}

	// 实时远端应用必须带配置声明、普通配置值、密钥键名、data URI 图标与市场来源链接。
	live := byID["status-panel"]
	assert.True(t, strings.HasPrefix(live.Icon, "data:image/svg+xml;base64,"), "remote live app icon must be data URI")
	require.Len(t, live.ConfigFields, 2, "remote live app must expose config fields")
	assert.Equal(t, map[string]string{"TITLE": "Remote Panel"}, live.Config)
	assert.Equal(t, []string{"API_KEY"}, live.SecretsSet)
	assert.Equal(t, "market", live.Source.Type)
	assert.True(t, live.Source.Managed)
	assert.Equal(t, "https://github.com/agentre-hub/extensions", live.Source.URL)

	// 离线设备目录应用与 agent 应用的来源规则：directory 不得把 "directory" 当作 URL；相对路径图标必须被过滤。
	dirApp := byID["dir-app"]
	assert.Equal(t, "directory", dirApp.Source.Type)
	assert.False(t, dirApp.Source.Managed)
	assert.Empty(t, dirApp.Source.URL, "directory source must not populate URL")
	assert.Empty(t, dirApp.Icon, "relative path icon from stale facts must be omitted")

	agentApp := byID["agent-app"]
	assert.Equal(t, "agent", agentApp.Source.Type)
	assert.False(t, agentApp.Source.Managed)
	assert.Empty(t, agentApp.Source.URL)

	// 2. 桌面端入站 InboundAppPort().List() 也必须填充配置声明、值、密钥键名与图标 data URI。
	port := svc.InboundAppPort()
	require.NotNil(t, port)
	_, err = port.Install(ctx, &agentrewire.AppInstallRequest{
		Source:  &agentrewire.AppInstallSource{Type: pluginstore.SourceTypeDirectory, Path: remoteDir},
		Config:  map[string]string{"TITLE": "Desktop Inbound"},
		Secrets: map[string]string{"API_KEY": "desk-secret"},
	})
	require.NoError(t, err)
	inList, err := port.List(ctx, &agentrewire.AppListRequest{})
	require.NoError(t, err)
	require.Len(t, inList.GetApps(), 1)
	assert.True(t, strings.HasPrefix(inList.GetApps()[0].GetIcon(), "data:image/svg+xml;base64,"))
	require.Len(t, inList.GetApps()[0].GetConfigFields(), 2)
	assert.Equal(t, map[string]string{"TITLE": "Desktop Inbound"}, inList.GetApps()[0].GetConfig())
	assert.Equal(t, []string{"API_KEY"}, inList.GetApps()[0].GetSecretsSet())

	// 3. 网页应用目录安装也应把 ./icon.svg 转为 data URI。
	webDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>ok</html>"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="8" height="8"/></svg>`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "app.json"), []byte(`{"id":"web-icon","name":"Web Icon","version":"1.0.0","icon":"./icon.svg","kind":"web","html":"index.html"}`), 0o600))
	webResp, err := port.Install(ctx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{Type: pluginstore.SourceTypeDirectory, Path: webDir},
	})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(webResp.GetApp().GetIcon(), "data:image/svg+xml;base64,"), "web app icon must be data URI")
}

// Given 一台仅局域网配对、未登录账号的 agentred 与一台已登录账号的 agentred，
// When  ListApps 生成远端应用视图，
// Then  未登录 agentred 上的应用标明 DeviceUnauthenticated=true 且不显示为已授权/等待中，
//
//	已登录 agentred 上的应用保持 DeviceUnauthenticated=false。
func TestRemoteAgentred_GivenUnauthenticatedDevice_ThenMarksDeviceUnauthenticated(t *testing.T) {
	ctx := context.Background()
	const (
		unauthFP = "sha256:lan-agentred"
		authedFP = "sha256:acct-agentred"
	)

	svc := newTestAppService(t, app_svc.Deps{
		RemoteDevices: stubRemoteDevices{
			selfFP: "sha256:self-desktop",
			devices: []*app_svc.RemoteDeviceSummary{
				{ID: 1, Name: "LAN Box", DaemonFingerprint: unauthFP, Online: false},
				{ID: 2, Name: "Cloud Box", DaemonFingerprint: authedFP, Online: false},
			},
		},
		AccountDevices: stubAccountDevices{
			devices: []app_svc.AccountDeviceSummary{
				{Fingerprint: authedFP, Name: "Cloud Box", Kind: "agentred", Online: false},
			},
		},
		DeviceFacts: stubDeviceFacts{
			views: []*device_facts_svc.DeviceFactsView{
				{
					Fingerprint: unauthFP,
					Name:        "LAN Box",
					Kind:        "agentred",
					InAccount:   false,
					Facts: &syncwire.DeviceFactsReport{
						Apps: []syncwire.DeviceApp{
							{
								ID:         "lan-panel",
								Name:       "LAN Panel",
								Kind:       syncwire.AppKindProgram,
								State:      syncwire.AppStateRunning,
								UsesAgents: true,
								AgentAccess: &syncwire.DeviceAppAgentAccess{
									Enabled: true,
									Pending: true,
								},
							},
						},
					},
				},
				{
					Fingerprint: authedFP,
					Name:        "Cloud Box",
					Kind:        "agentred",
					InAccount:   true,
					Facts: &syncwire.DeviceFactsReport{
						Apps: []syncwire.DeviceApp{
							{
								ID:         "cloud-panel",
								Name:       "Cloud Panel",
								Kind:       syncwire.AppKindProgram,
								State:      syncwire.AppStateRunning,
								UsesAgents: true,
								AgentAccess: &syncwire.DeviceAppAgentAccess{
									Enabled:      true,
									AgentSyncIDs: []string{"ag-1"},
								},
							},
						},
					},
				},
			},
		},
	})

	list, err := svc.ListApps(ctx)
	require.NoError(t, err)
	byID := map[string]app_svc.AppView{}
	for _, v := range list {
		byID[v.ID] = v
	}

	lanApp := byID["lan-panel"]
	require.NotNil(t, lanApp.AgentAccess)
	assert.True(t, lanApp.AgentAccess.DeviceUnauthenticated, "未登录账号的 agentred 必须标明 DeviceUnauthenticated=true")
	assert.False(t, lanApp.AgentAccess.Enabled, "未登录账号的 agentred 上应用不能启用 agent 授权")
	assert.False(t, lanApp.AgentAccess.Pending)

	cloudApp := byID["cloud-panel"]
	require.NotNil(t, cloudApp.AgentAccess)
	assert.False(t, cloudApp.AgentAccess.DeviceUnauthenticated)
	assert.True(t, cloudApp.AgentAccess.Enabled)
	assert.Equal(t, []string{"ag-1"}, cloudApp.AgentAccess.AgentSyncIDs)
}
