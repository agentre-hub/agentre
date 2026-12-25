package daemon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	daemonmigrations "github.com/agentre-hub/agentre/internal/daemon/migrations"
	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

const daemonAppHelperEnv = "DAEMON_APP_TEST_HELPER"

// TestHelperDaemonAppProcess 由测试二进制自派生，扮演被 apphost 托管的 HTTP 或崩溃子进程。
func TestHelperDaemonAppProcess(t *testing.T) {
	mode := os.Getenv(daemonAppHelperEnv)
	if mode == "" {
		return
	}
	switch mode {
	case "crash":
		_, _ = fmt.Fprintln(os.Stderr, "simulated app crash")
		os.Exit(1)
	case "http":
		port := os.Getenv("PORT")
		if port == "" {
			os.Exit(2)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "listen failed: %v\n", err)
			os.Exit(3)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/access", func(w http.ResponseWriter, r *http.Request) {
			got := r.Header.Values("X-Agentre-App-Access")
			_, _ = fmt.Fprintf(w, "%d %t", len(got), len(got) == 1 && got[0] != "" && got[0] == os.Getenv("AGENTRE_APP_ACCESS_KEY"))
		})
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"port":   port,
				"secret": os.Getenv("APP_TOKEN"),
				"ctl":    os.Getenv("AGENTRE_CTL_TOKEN"),
				"ver":    os.Getenv("APP_TEST_VERSION"),
			})
		})
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		_ = srv.Serve(ln)
		os.Exit(0)
	}
}

func testDaemonDB(t *testing.T) (*gorm.DB, context.Context) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "agentred.db")
	g, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := g.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, daemonmigrations.RunMigrations(g))
	return g, dbpkg.WithContextDB(context.Background(), g)
}

func makeAppTarGz(t *testing.T, manifest map[string]any) ([]byte, string) {
	t.Helper()
	rawManifest, err := json.Marshal(manifest)
	require.NoError(t, err)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name: "app.json",
		Mode: 0o644,
		Size: int64(len(rawManifest)),
	}))
	_, err = tw.Write(rawManifest)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func helperHTTPManifest(id, version string, autostart bool) map[string]any {
	return map[string]any{
		"id":          id,
		"name":        "Demo " + version,
		"description": "Test program app",
		"version":     version,
		"kind":        "program",
		"run":         []string{os.Args[0], "-test.run=^TestHelperDaemonAppProcess$"},
		"entry":       "/",
		"autostart":   autostart,
		"usesAgents":  true,
		"config": map[string]any{
			daemonAppHelperEnv: map[string]any{"title": "Helper", "type": "string", "default": "http"},
			"APP_TEST_VERSION": map[string]any{"title": "Ver", "type": "string", "default": version},
			"APP_TOKEN":        map[string]any{"title": "Token", "type": "string", "secret": true, "required": false},
		},
	}
}

func TestDaemonApps_InstallUpgradePortForwardStoreCleanupAndRejectWeb(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
	require.NoError(t, st.Save())
	g, dbCtx := testDaemonDB(t)

	archiveV1, shaV1 := makeAppTarGz(t, helperHTTPManifest("demo-app", "1.0.0", true))
	archiveV2, shaV2 := makeAppTarGz(t, helperHTTPManifest("demo-app", "2.0.0", true))
	var currentArchive []byte
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.tar.gz":
			_, _ = w.Write(archiveV1)
		case "/v2.tar.gz":
			_, _ = w.Write(archiveV2)
		default:
			_, _ = w.Write(currentArchive)
		}
	}))
	t.Cleanup(srv.Close)

	pfRepo := port_forward_repo.NewPortForward()
	pfHandlers := portforward.NewHandlers(portforward.Options{Repo: pfRepo})
	issuer := extidentity.NewIssuer()

	da, err := newDaemonApps(dbCtx, daemonAppsOptions{
		DataDir:      dir,
		State:        st,
		DB:           g,
		Issuer:       issuer,
		PortForwards: pfRepo,
		GatewayURL:   func() string { return "http://127.0.0.1:19999" },
		StoreOpts:    []pluginstore.Option{pluginstore.WithHTTPClient(srv.Client())},
		StartTimeout: 5 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = da.Close(context.Background()) })

	// 1. 市场安装（archive）启动应用、持久化 LastPort，并删除 apps/store 下的下载副本
	installResp, err := da.AppPort().Install(dbCtx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{
			Type:    pluginstore.SourceTypeIndex,
			Archive: srv.URL + "/v1.tar.gz",
			Sha256:  shaV1,
		},
		Secrets: map[string]string{"APP_TOKEN": "sec-v1"},
	})
	require.NoError(t, err)
	require.Equal(t, syncwire.AppStateRunning, installResp.GetApp().GetState())
	assert.Equal(t, "1.0.0", installResp.GetApp().GetVersion())

	// 下载副本已清理
	storeEntries, err := os.ReadDir(filepath.Join(dir, "apps", "store"))
	if err == nil {
		assert.Empty(t, storeEntries, "downloaded copy in apps/store must be removed after apphost copy")
	}

	// LastPort 已持久化到 state.json
	records := st.AppsList()
	require.Len(t, records, 1)
	firstPort := records[0].LastPort
	assert.Greater(t, firstPort, 0)

	// 2. APP_OPEN 创建稳定端口转发映射，对普通端口转发列表隐藏
	openResp, err := da.AppPort().Open(dbCtx, &agentrewire.AppOpenRequest{AppId: "demo-app"})
	require.NoError(t, err)
	assert.Greater(t, openResp.GetMappingId(), int64(0))
	assert.Equal(t, int32(firstPort), openResp.GetLocalPort())
	pfList, err := pfHandlers.List(dbCtx, &agentrewire.PortForwardListRequest{})
	require.NoError(t, err)
	assert.Empty(t, pfList.GetMappings(), "app-owned port-forward mapping must stay hidden from manual list")

	// 3. 停止后泊位、再启动复用 LastPort 且 mapping_id 不变
	stopResp, err := da.AppPort().Control(dbCtx, &agentrewire.AppControlRequest{AppId: "demo-app", Action: string(apphost.ActionStop)})
	require.NoError(t, err)
	assert.Equal(t, syncwire.AppStateStopped, stopResp.GetApp().GetState())

	startResp, err := da.AppPort().Control(dbCtx, &agentrewire.AppControlRequest{AppId: "demo-app", Action: string(apphost.ActionStart)})
	require.NoError(t, err)
	assert.Equal(t, syncwire.AppStateRunning, startResp.GetApp().GetState())

	openAgain, err := da.AppPort().Open(dbCtx, &agentrewire.AppOpenRequest{AppId: "demo-app"})
	require.NoError(t, err)
	assert.Equal(t, openResp.GetMappingId(), openAgain.GetMappingId())
	assert.Equal(t, int32(firstPort), openAgain.GetLocalPort())

	// 4. 对已安装市场应用再次 AppInstall 原地升级到 2.0.0
	upgradeResp, err := da.AppPort().Install(dbCtx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{
			Type:    pluginstore.SourceTypeIndex,
			Archive: srv.URL + "/v2.tar.gz",
			Sha256:  shaV2,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", upgradeResp.GetApp().GetVersion())
	assert.Equal(t, syncwire.AppStateRunning, upgradeResp.GetApp().GetState())

	// 5. PLUGIN_SET_SECRETS (subject.kind="app") 写入 state.json appSecrets
	secResp, err := da.SetSecrets(dbCtx, &agentrewire.PluginSetSecretsRequest{
		Subject: &agentrewire.SecretSubject{Kind: string(extidentity.KindApp), Id: "demo-app"},
		Values:  map[string]string{"APP_TOKEN": "sec-v2"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"APP_TOKEN"}, secResp.GetSecretsSet())
	gotSec, ok := st.AppSecret("demo-app", "APP_TOKEN")
	assert.True(t, ok)
	assert.Equal(t, "sec-v2", gotSec)

	// 6. agentred 拒绝安装 kind=web 目录并返回类型化错误
	webDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<h1>hi</h1>"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "app.json"), []byte(`{"id":"web-only","name":"Web","kind":"web","html":"index.html"}`), 0o600))
	_, err = da.AppPort().Install(dbCtx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{
			Type: pluginstore.SourceTypeDirectory,
			Path: webDir,
		},
	})
	require.Error(t, err)
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, pluginrpc.ErrAppInvalidManifest.Code, rpcErr.Code)
}

func TestDaemonApps_AutostartAndLogoutKeepsAppRunningWhileClearingGrants(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
	require.NoError(t, st.Save())
	g, dbCtx := testDaemonDB(t)

	appDir := t.TempDir()
	rawManifest, err := json.Marshal(helperHTTPManifest("auto-app", "1.0.0", true))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "app.json"), rawManifest, 0o600))

	pfRepo := port_forward_repo.NewPortForward()
	da1, err := newDaemonApps(dbCtx, daemonAppsOptions{
		DataDir:      dir,
		State:        st,
		DB:           g,
		Issuer:       extidentity.NewIssuer(),
		PortForwards: pfRepo,
		StartTimeout: 5 * time.Second,
	})
	require.NoError(t, err)
	_, err = da1.AppPort().Install(dbCtx, &agentrewire.AppInstallRequest{
		Source:  &agentrewire.AppInstallSource{Type: pluginstore.SourceTypeDirectory, Path: appDir},
		Secrets: map[string]string{"APP_TOKEN": "keep-secret"},
	})
	require.NoError(t, err)
	_, err = da1.AppPort().Update(dbCtx, &agentrewire.AppUpdateRequest{
		AppId:  "auto-app",
		Access: &agentrewire.AppAgentAccess{Enabled: true, AgentSyncIds: []string{"ag-1"}},
	})
	require.NoError(t, err)
	require.NoError(t, da1.Close(context.Background()))

	// 重启后 Start(ctx) 自动启动 autostart=true 的应用
	da2, err := newDaemonApps(dbCtx, daemonAppsOptions{
		DataDir:      dir,
		State:        st,
		DB:           g,
		Issuer:       extidentity.NewIssuer(),
		PortForwards: pfRepo,
		StartTimeout: 5 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = da2.Close(context.Background()) })
	da2.Start(dbCtx)
	require.Eventually(t, func() bool {
		a, gerr := da2.Manager().Get("auto-app")
		return gerr == nil && a.State == apphost.StateRunning
	}, 5*time.Second, 20*time.Millisecond)

	// Logout：应用保持运行、appSecrets 保留、agent 授权清空且未登录时拒绝授权
	st.Logout()
	da2.OnAccountChanged()

	a, err := da2.Manager().Get("auto-app")
	require.NoError(t, err)
	assert.Equal(t, apphost.StateRunning, a.State, "apps belong to the device and keep running after logout")
	assert.False(t, a.AgentAccess.Enabled)
	assert.Empty(t, a.AgentAccess.AgentSyncIDs)
	sec, ok := st.AppSecret("auto-app", "APP_TOKEN")
	assert.True(t, ok)
	assert.Equal(t, "keep-secret", sec)
	_, ok = da2.AppGrant("auto-app")
	assert.False(t, ok, "agent access must be refused while logged out")
	assert.ErrorIs(t, da2.RequestAppAccess(context.Background(), "auto-app"), extidentity.ErrNotGranted)
}

func TestDaemonApps_AgentAccessPendingVisibleInFactsAndListAndAnsweredByRPC(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
	require.NoError(t, st.Save())
	g, dbCtx := testDaemonDB(t)

	appDir := t.TempDir()
	rawManifest, err := json.Marshal(helperHTTPManifest("ask-app", "1.0.0", false))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "app.json"), rawManifest, 0o600))

	var factsNotified sync.WaitGroup
	factsNotified.Add(1)
	var notifyOnce sync.Once
	da, err := newDaemonApps(dbCtx, daemonAppsOptions{
		DataDir:      dir,
		State:        st,
		DB:           g,
		Issuer:       extidentity.NewIssuer(),
		PortForwards: port_forward_repo.NewPortForward(),
		StartTimeout: 5 * time.Second,
		OnFactsChanged: func() {
			notifyOnce.Do(func() { factsNotified.Done() })
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = da.Close(context.Background()) })

	_, err = da.AppPort().Install(dbCtx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{Type: pluginstore.SourceTypeDirectory, Path: appDir},
	})
	require.NoError(t, err)

	reqDone := make(chan error, 1)
	go func() {
		reqDone <- da.RequestAppAccess(context.Background(), "ask-app")
	}()

	// pending 在 APP_LIST 与 device facts 中均可见
	require.Eventually(t, func() bool {
		facts := da.DeviceFactsApps()
		return len(facts) == 1 && facts[0].AgentAccess.Pending
	}, 2*time.Second, 10*time.Millisecond)

	listResp, err := da.AppPort().List(dbCtx, &agentrewire.AppListRequest{})
	require.NoError(t, err)
	require.Len(t, listResp.GetApps(), 1)
	assert.True(t, listResp.GetApps()[0].GetAgentAccess().GetPending())

	// APP_AGENT_ANSWER 批准后唤醒等待者并持久化授权
	ansResp, err := da.AppPort().AgentAnswer(dbCtx, &agentrewire.AppAgentAnswerRequest{
		AppId:        "ask-app",
		Allow:        true,
		AgentSyncIds: []string{"ag-allow"},
	})
	require.NoError(t, err)
	assert.True(t, ansResp.GetApp().GetAgentAccess().GetEnabled())
	assert.False(t, ansResp.GetApp().GetAgentAccess().GetPending())

	select {
	case rerr := <-reqDone:
		require.NoError(t, rerr)
	case <-time.After(2 * time.Second):
		t.Fatal("RequestAppAccess did not unblock after APP_AGENT_ANSWER")
	}
	grant, ok := da.AppGrant("ask-app")
	assert.True(t, ok)
	assert.True(t, grant.Enabled)
	assert.Equal(t, []string{"ag-allow"}, grant.AgentSyncIDs)
}

func TestDaemonApps_GaveUpPublishesAppStoppedEventAndFactsSanitization(t *testing.T) {
	var published []pluginevents.Event
	var mu sync.Mutex
	da := &daemonApps{
		publishEvent: func(ev pluginevents.Event) {
			mu.Lock()
			published = append(published, ev)
			mu.Unlock()
		},
	}
	da.onAppGaveUp(apphost.App{
		ID:     "crash-app",
		Name:   "Crashy",
		Reason: apphost.ReasonGaveUp,
		Detail: "exited 4 times in 10m",
	})
	mu.Lock()
	require.Len(t, published, 1)
	assert.Equal(t, pluginevents.KindAppStopped, published[0].Kind)
	require.NotNil(t, published[0].App)
	assert.Equal(t, "crash-app", published[0].App.ID)
	assert.Equal(t, "Crashy", published[0].App.Name)
	assert.Contains(t, published[0].Error, "exited 4 times")
	mu.Unlock()

	// 验证 DeviceFactsApps 截断规则（name ≤ 256, reason ≤ 1024, icon > 8KiB 丢弃）
	longName := strings.Repeat("名", 200)
	longReason := strings.Repeat("r", 1500)
	bigIcon := strings.Repeat("a", 9000)
	sanitized := sanitizeDeviceAppFacts([]apphost.App{{
		ID:          "big-app",
		Name:        longName,
		Description: strings.Repeat("d", 3000),
		Icon:        bigIcon,
		Kind:        syncwire.AppKindProgram,
		State:       apphost.StateFailed,
		Reason:      apphost.Reason(longReason),
	}}, func(string) bool { return true })
	require.Len(t, sanitized, 1)
	assert.LessOrEqual(t, len(sanitized[0].Name), maxFactNameBytes)
	assert.LessOrEqual(t, len(sanitized[0].Description), maxFactAppDescBytes)
	assert.LessOrEqual(t, len(sanitized[0].Reason), maxFactReasonBytes)
	assert.Empty(t, sanitized[0].Icon, "icon > 8 KiB must be omitted")
	assert.True(t, sanitized[0].AgentAccess.Pending)

	// 相对路径（非 data URI）也必须在设备情况里清空，绝不发给控制台。
	rawPathSanitized := sanitizeDeviceAppFacts([]apphost.App{{
		ID:    "path-app",
		Name:  "Path App",
		Icon:  "./icon.svg",
		Kind:  syncwire.AppKindProgram,
		State: apphost.StateRunning,
	}}, nil)
	require.Len(t, rawPathSanitized, 1)
	assert.Empty(t, rawPathSanitized[0].Icon, "relative path icon must be omitted in facts")
}

func TestDaemonApps_AppListConfigFieldsAndIconLimits(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	g, dbCtx := testDaemonDB(t)

	// 构造 > 8 KiB 但 ≤ 64 KiB 的合法 SVG 图标，验证 APP_LIST 保留而 DeviceFactsApps 省略。
	largeSVG := `<svg xmlns="http://www.w3.org/2000/svg"><!--` + strings.Repeat("x", 9000) + `--></svg>`
	appDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "icon.svg"), []byte(largeSVG), 0o644))
	manifest := helperHTTPManifest("status-panel", "1.0.0", true)
	manifest["icon"] = "./icon.svg"
	manifest["panel"] = map[string]any{"defaultSlot": "rightBottom", "permissions": []string{"clipboard-read"}}
	rawManifest, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "app.json"), rawManifest, 0o644))

	da, err := newDaemonApps(dbCtx, daemonAppsOptions{
		DataDir:      dir,
		State:        st,
		DB:           g,
		Issuer:       extidentity.NewIssuer(),
		PortForwards: port_forward_repo.NewPortForward(),
		GatewayURL:   func() string { return "http://127.0.0.1:19999" },
		StartTimeout: 5 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = da.Close(context.Background()) })

	_, err = da.AppPort().Install(dbCtx, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{
			Type: pluginstore.SourceTypeDirectory,
			Path: appDir,
		},
		Config:  map[string]string{"APP_TEST_VERSION": "custom"},
		Secrets: map[string]string{"APP_TOKEN": "top-secret-token"},
	})
	require.NoError(t, err)

	listResp, err := da.AppPort().List(dbCtx, &agentrewire.AppListRequest{})
	require.NoError(t, err)
	require.Len(t, listResp.GetApps(), 1)
	appPB := listResp.GetApps()[0]
	assert.True(t, strings.HasPrefix(appPB.GetIcon(), "data:image/svg+xml;base64,"), "APP_LIST must carry icon data URI up to 64 KiB")
	assert.Greater(t, len(appPB.GetIcon()), maxFactAppIconBytes)
	require.Len(t, appPB.GetConfigFields(), 3)
	assert.Equal(t, map[string]string{"APP_TEST_VERSION": "custom"}, appPB.GetConfig())
	assert.NotContains(t, appPB.GetConfig(), "APP_TOKEN")
	assert.Equal(t, []string{"APP_TOKEN"}, appPB.GetSecretsSet())
	assert.Empty(t, appPB.GetMissingConfig())
	assert.Equal(t, "rightBottom", appPB.GetPanel().GetDefaultSlot())
	assert.True(t, appPB.GetPanel().GetFollow())
	assert.Equal(t, []string{"clipboard-read"}, appPB.GetPanel().GetPermissions())
	assert.True(t, appPB.GetShareable())

	// DeviceFactsApps 仍遵守 8 KiB 规则：超过 8 KiB 的图标必须省略。
	facts := da.DeviceFactsApps()
	require.Len(t, facts, 1)
	assert.Empty(t, facts[0].Icon, "facts must omit icon larger than 8 KiB")
	assert.Equal(t, syncwire.AppPanel{DefaultSlot: "rightBottom", Follow: true, Permissions: []string{"clipboard-read"}}, facts[0].Panel)
	assert.True(t, facts[0].Shareable)
}

// Given 完整装配的 Daemon 实例，
// When  通过真实 protobuf RPC 安装应用、写入 app 密钥、打开映射并读取 deviceFacts 与转录，
// Then  所有 AppPort / PLUGIN_SET_SECRETS(app) RPC 联通、deviceFacts 包含 apps 且轻量刷新不重跑 CLI 探测、
// 用户消息的 TurnOrigin 随 StartTurn 落转录并可被投影还原。
func TestDaemon_AppsRPCDeviceFactsFastChangeAndTurnOrigin(t *testing.T) {
	dir := t.TempDir()
	var probeCalls int
	var probeMu sync.Mutex
	d, err := New(Options{
		DataDir: dir,
		DeviceFactsRuntimes: func(context.Context) []syncwire.RuntimeFact {
			probeMu.Lock()
			probeCalls++
			probeMu.Unlock()
			return nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { d.shutdown(context.Background()) })

	ctx, cancel := context.WithCancel(dbpkg.WithContextDB(context.Background(), d.db))
	t.Cleanup(cancel)

	// 先采集一次完整设备情况，再触发轻量变更：确认不再次运行 CLI 探测。
	_, err = d.deviceFacts.Current(ctx)
	require.NoError(t, err)
	probeMu.Lock()
	afterFirstProbe := probeCalls
	probeMu.Unlock()
	assert.Equal(t, 1, afterFirstProbe)

	clientSide, serverSide := relaypeer.Pipe()
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverSide), d.protobufRegistry.Clone())
	server.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "desk-a"})
	d.bindProtobufConn(server)
	go server.Serve(ctx)
	conn := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientSide), protorpc.NewRegistry())
	go conn.Serve(ctx)

	appDir := t.TempDir()
	rawManifest, err := json.Marshal(helperHTTPManifest("rpc-app", "1.0.0", false))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "app.json"), rawManifest, 0o600))

	installResp := &agentrewire.AppInstallResponse{}
	require.NoError(t, protorpc.CallMessage(ctx, conn, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_INSTALL),
		&agentrewire.AppInstallRequest{
			Source: &agentrewire.AppInstallSource{Type: pluginstore.SourceTypeDirectory, Path: appDir},
		}, installResp))
	assert.Equal(t, "rpc-app", installResp.GetApp().GetId())
	assert.Equal(t, syncwire.AppStateRunning, installResp.GetApp().GetState())

	// PLUGIN_SET_SECRETS (subject.kind="app") 路由到 daemonApps
	secResp := &agentrewire.PluginSetSecretsResponse{}
	require.NoError(t, protorpc.CallMessage(ctx, conn, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_SET_SECRETS),
		&agentrewire.PluginSetSecretsRequest{
			Subject: &agentrewire.SecretSubject{Kind: string(extidentity.KindApp), Id: "rpc-app"},
			Values:  map[string]string{"APP_TOKEN": "rpc-secret"},
		}, secResp))
	assert.Equal(t, []string{"APP_TOKEN"}, secResp.GetSecretsSet())

	// deviceFacts 立刻可见新装的应用，且未再次触发 CLI 探测
	report, err := d.deviceFacts.Current(ctx)
	require.NoError(t, err)
	require.Len(t, report.Apps, 1)
	assert.Equal(t, "rpc-app", report.Apps[0].ID)

	probeMu.Lock()
	assert.Equal(t, afterFirstProbe, probeCalls, "app changes must use NotifyFastChange, not re-run CLI probes")
	probeMu.Unlock()

	// StartTurn 盖上 TurnOrigin 并能经 transcript.ProjectMessage 还原
	seedSession(t, ctx, d.sessionStore, "desk-a", "conv-origin-1", wire.SessionLifecycleRunning)
	userMsg, _, err := d.transcript.StartTurn(ctx, "conv-origin-1", "hello", nil, transcript.UserSource{
		Origin: &agentruntime.TurnOrigin{Kind: "app", Name: "Demo App"},
	})
	require.NoError(t, err)
	require.NotNil(t, userMsg)
	assert.Contains(t, userMsg.BlocksJSON, `"origin":{"kind":"app","name":"Demo App"}`)
}

// Given agentred 上运行着一个应用，When 对端经真实连接带着伪造的凭据头打开它，Then 应用收到的是自己
// 这一次启动的那份凭据；重启后同一个映射仍能打开，凭据换成新的；手动映射指着同一个端口也不带。
// 停掉后打不开。凭据不出现在应用的任何 RPC 应答与设备情况里。
func TestDaemon_AppForward_CarriesTheAccessKeyOfTheCurrentProcess(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir(), DeviceFactsRuntimes: func(context.Context) []syncwire.RuntimeFact { return nil }})
	require.NoError(t, err)
	t.Cleanup(func() { d.shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(dbpkg.WithContextDB(context.Background(), d.db))
	t.Cleanup(cancel)

	clientSide, serverSide := relaypeer.Pipe()
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverSide), d.protobufRegistry.Clone())
	server.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "desk-a"})
	d.bindProtobufConn(server)
	go server.Serve(ctx)
	conn := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientSide), protorpc.NewRegistry())
	bodies := make(chan string, 1)
	var mu sync.Mutex
	var body strings.Builder
	conn.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		mu.Lock()
		defer mu.Unlock()
		body.Write(n.GetPortForwardData().GetData())
		if n.GetPortForwardClosed() != nil {
			bodies <- body.String()
			body.Reset()
		}
		return nil
	})
	go conn.Serve(ctx)
	caller := wirecall.On(conn)

	streams := 0
	forward := func(mappingID int64) (string, error) {
		streams++
		_, err := wirecall.PortForwardOpen(ctx, caller, &agentrewire.PortForwardOpenRequest{
			StreamId: fmt.Sprintf("s%d", streams), MappingId: mappingID, Method: http.MethodGet, Path: "/access",
			Headers: map[string]*agentrewire.HeaderValues{"x-agentre-app-access": {Values: []string{"forged"}}},
		})
		if err != nil {
			return "", err
		}
		select {
		case got := <-bodies:
			return got, nil
		case <-time.After(10 * time.Second):
			return "", errors.New("no response")
		}
	}

	appDir := t.TempDir()
	rawManifest, err := json.Marshal(helperHTTPManifest("key-app", "1.0.0", false))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "app.json"), rawManifest, 0o600))
	installed, err := wirecall.AppInstall(ctx, caller, &agentrewire.AppInstallRequest{
		Source: &agentrewire.AppInstallSource{Type: pluginstore.SourceTypeDirectory, Path: appDir},
	})
	require.NoError(t, err)
	opened, err := wirecall.AppOpen(ctx, caller, &agentrewire.AppOpenRequest{AppId: "key-app"})
	require.NoError(t, err)
	got, err := forward(opened.GetMappingId())
	require.NoError(t, err)
	assert.Equal(t, "1 true", got)
	first, ok := d.apps.Manager().Running("key-app")
	require.True(t, ok)

	manual, err := wirecall.PortForwardCreate(ctx, caller, &agentrewire.PortForwardCreateRequest{Target: strconv.Itoa(first.Port), Name: "mine"})
	require.NoError(t, err)
	got, err = forward(manual.GetMapping().GetId())
	require.NoError(t, err)
	assert.Equal(t, "0 false", got)

	control := func(action apphost.Action) *agentrewire.AppControlResponse {
		resp, err := wirecall.AppControl(ctx, caller, &agentrewire.AppControlRequest{AppId: "key-app", Action: string(action)})
		require.NoError(t, err)
		return resp
	}
	restarted := control(apphost.ActionRestart)
	second, ok := d.apps.Manager().Running("key-app")
	require.True(t, ok)
	assert.NotEqual(t, first.Key.Reveal(), second.Key.Reveal())
	got, err = forward(opened.GetMappingId())
	require.NoError(t, err)
	assert.Equal(t, "1 true", got)

	list, err := wirecall.AppList(ctx, caller, &agentrewire.AppListRequest{})
	require.NoError(t, err)
	log, err := wirecall.AppLog(ctx, caller, &agentrewire.AppLogRequest{AppId: "key-app"})
	require.NoError(t, err)
	facts, err := d.deviceFacts.Current(ctx)
	require.NoError(t, err)
	for _, out := range []any{installed, opened, manual, restarted, list, log, facts} {
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), first.Key.Reveal())
		assert.NotContains(t, string(raw), second.Key.Reveal())
	}

	control(apphost.ActionStop)
	_, err = forward(opened.GetMappingId())
	var refused *rpcerror.Error
	require.ErrorAs(t, err, &refused)
	assert.EqualValues(t, rpcerror.CodePortForwardDisabled, refused.Code)
}

// Given 插件运行在 agentred 设备 A，会话运行在另一台设备 B（事件到达 A 时不带 owned/startedBy），
// When  设备 B 发来事件经 A 的 Inbox 投递给插件，
// Then  A 按本机记录补齐 owned 与 startedBy；人工发起的会话在插件轮次结束后，下一轮人工轮次不再 owned。
func TestDaemonPlugins_CrossDeviceOwnershipCompletedInInbox(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
	require.NoError(t, st.RecordExtSession("conv-plugin-started", state.ExtSessionOwner{
		SubjectKind: string(extidentity.KindPlugin),
		SubjectID:   "plug-tg",
		Person:      "tg:owner",
		CreatedAt:   time.Now().UnixMilli(),
	}))
	g, _ := testDaemonDB(t)

	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "dev-a",
		State:           st,
		DB:              g,
		SessionOrigin: func(conversationID string) *pluginevents.Origin {
			owner, ok := st.ExtSessionOwner(conversationID)
			if !ok || owner.SubjectKind != string(extidentity.KindPlugin) {
				return nil
			}
			return &pluginevents.Origin{PluginSyncID: owner.SubjectID, ExternalID: owner.Person}
		},
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	var delivered []pluginevents.Event
	// 用自定义 inbox 投递回调捕获实际交给插件的事件（保持 dp 装配的 ResolveOwnership / OnTurnHandled）。
	dp.inbox = pluginevents.NewInbox(pluginevents.InboxOptions{
		Deliver: func(_ context.Context, _ string, env pluginevents.Envelope) ([]string, error) {
			delivered = append(delivered, env.Events...)
			ids := make([]string, len(env.Events))
			for i, ev := range env.Events {
				ids[i] = ev.ID
			}
			return ids, nil
		},
		ResolveOwnership: dp.resolveInboxOwnership,
		OnTurnHandled:    dp.onInboxTurnHandled,
	})

	// 1. 插件发起的远端会话：设备 B 发来无 owned/startedBy 的事件 -> 补齐 owned + startedBy
	_, err = dp.inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-remote-1", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-plugin-started"},
	})
	require.NoError(t, err)
	require.Len(t, delivered, 1)
	assert.True(t, delivered[0].Owned)
	assert.Equal(t, "tg:owner", delivered[0].StartedBy)

	// 2. 人工发起的远端会话：插件触发一轮 -> waiting 与 turn.ended 均补齐 owned + startedBy
	dp.NotePluginTurn("conv-human-remote", "plug-tg", "tg:alice")
	_, err = dp.inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-remote-wait", Kind: pluginevents.KindSessionWaiting, ConversationID: "conv-human-remote"},
	})
	require.NoError(t, err)
	require.Len(t, delivered, 2)
	assert.True(t, delivered[1].Owned)
	assert.Equal(t, "tg:alice", delivered[1].StartedBy)

	_, err = dp.inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-remote-end-1", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-human-remote"},
	})
	require.NoError(t, err)
	require.Len(t, delivered, 3)
	assert.True(t, delivered[2].Owned)
	assert.Equal(t, "tg:alice", delivered[2].StartedBy)

	// 3. 同一人工会话的下一轮由人类发起 -> 不再 owned
	_, err = dp.inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-remote-end-2", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-human-remote"},
	})
	require.NoError(t, err)
	require.Len(t, delivered, 4)
	assert.False(t, delivered[3].Owned)
	assert.Empty(t, delivered[3].StartedBy)
}

// Given 应用/插件在 agentred 上发起的会话可能跑在另一台设备上（本机无行），
// When  统计该主体的活跃会话数（3 条上限），
// Then  本机与远端 running/waiting 均计入并短缓存账号列表；账号列表不可读时，1 小时内发起且无已知终态的按运行中计入（永不放任无限）。
func TestDaemonExtSessions_RunningCountsRemoteAndFallback(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	g, dbCtx := testDaemonDB(t)
	now := time.Unix(1700000000, 0)
	sub := extidentity.Subject{Kind: extidentity.KindApp, ID: "my-app"}

	// 本机 1 条 running + 远端 2 条（1 running, 1 waiting）+ 远端 1 条 idle + 远端 1 条 2 小时前发起
	seedSession(t, dbCtx, daemonSessionStore{db: g}, "desk-a", "conv-local-run", wire.SessionLifecycleRunning)
	for _, item := range []struct {
		cid string
		at  time.Time
	}{
		{"conv-local-run", now.Add(-5 * time.Minute)},
		{"conv-remote-run", now.Add(-10 * time.Minute)},
		{"conv-remote-wait", now.Add(-20 * time.Minute)},
		{"conv-remote-idle", now.Add(-15 * time.Minute)},
		{"conv-remote-old", now.Add(-2 * time.Hour)},
	} {
		require.NoError(t, st.RecordExtSession(item.cid, state.ExtSessionOwner{
			SubjectKind: string(sub.Kind),
			SubjectID:   sub.ID,
			CreatedAt:   item.at.UnixMilli(),
		}))
	}

	var listCalls int
	var listErr error
	remoteRows := []ctlaccount.SessionRow{
		{ID: "conv-remote-run", Status: ctlaccount.StatusRunning},
		{ID: "conv-remote-wait", Status: ctlaccount.StatusWaiting},
		{ID: "conv-remote-idle", Status: ctlaccount.StatusIdle},
		{ID: "conv-remote-old", Status: ctlaccount.StatusIdle},
		{ID: "conv-someone-else", Status: ctlaccount.StatusRunning},
	}

	curTime := now
	sessions := newDaemonExtSessions(st, g, nil, func(context.Context) ([]ctlaccount.SessionRow, error) {
		listCalls++
		if listErr != nil {
			return nil, listErr
		}
		return remoteRows, nil
	})
	sessions.now = func() time.Time { return curTime }

	// 1. 本机 1 running + 远端 1 running + 远端 1 waiting = 3（命中上限）
	assert.Equal(t, 3, sessions.Running(sub))
	assert.Equal(t, 1, listCalls)

	// 2. 短缓存内再次查询不重复拉取账号列表
	curTime = curTime.Add(2 * time.Second)
	assert.Equal(t, 3, sessions.Running(sub))
	assert.Equal(t, 1, listCalls)

	// 刚发起的会话还没出现在账号列表（含缓存）里，也要占名额，否则短时间内连续发起会越过上限。
	require.NoError(t, st.RecordExtSession("conv-just-started", state.ExtSessionOwner{
		SubjectKind: string(sub.Kind), SubjectID: sub.ID, CreatedAt: curTime.UnixMilli(),
	}))
	assert.Equal(t, 4, sessions.Running(sub))
	sessions.MarkEnded("conv-just-started")
	assert.Equal(t, 3, sessions.Running(sub))

	// 3. 缓存过期后账号列表不可读：回退为「1 小时内发起且无已知终态」
	//    conv-local-run(本机运行中) + conv-remote-run(10m前) + conv-remote-wait(20m前) + conv-remote-idle(15m前) = 4
	//    conv-remote-old(2h前) 不计入；标记 conv-remote-idle 已结束后变为 3。
	curTime = curTime.Add(10 * time.Second)
	listErr = errors.New("account server unreachable")
	assert.Equal(t, 4, sessions.Running(sub))
	assert.Equal(t, 2, listCalls)

	sessions.MarkEnded("conv-remote-idle")
	assert.Equal(t, 3, sessions.Running(sub))
}

// Given 两个程序应用 app-a 与 app-b、以及仅被通知而非发起的会话和已删除行的会话，
// When  调用入站 APP_SESSIONS 查询 app-a 与 app-b 发起过的会话，
// Then  只返回各自发起且行仍存在的会话，按时间倒序排列、最多 50 条，且标题/状态/agent 信息正确映射。
func TestDaemonApps_Sessions_GivenTwoAppsStartedNotifiedMissingAndOrdering(t *testing.T) {
	prevSessionRepo := session_repo.Session()
	session_repo.RegisterSession(session_repo.NewSession())
	t.Cleanup(func() { session_repo.RegisterSession(prevSessionRepo) })

	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	g, dbCtx := testDaemonDB(t)

	insertRow := func(cid, title, agentSyncID, lifecycle string, createdAt int64) {
		t.Helper()
		require.NoError(t, session_repo.Session().Upsert(dbCtx, &session_repo.DaemonSession{
			ConversationID:  cid,
			PeerFingerprint: "sha256:peer",
			Title:           title,
			AgentSyncID:     agentSyncID,
			LifecycleState:  lifecycle,
			Createtime:      createdAt,
		}))
	}

	// app-a 发起 5 条不同状态会话 + 1 条行已删除的会话。
	insertRow("conv-a-old", "Older check", "ag-ops", wire.SessionLifecycleIdle, 1000)
	insertRow("conv-a-run", "Live run", "ag-ops", wire.SessionLifecycleRunning, 3000)
	insertRow("conv-a-wait", "Waiting approval", "ag-sec", ctlaccount.StatusWaiting, 2000)
	insertRow("conv-a-fail", "Failed job", "ag-ops", wire.SessionLifecycleFailed, 4000)
	insertRow("conv-a-stop", "", "ag-ops", wire.SessionLifecycleInterrupted, 5000)

	for _, item := range []struct {
		cid string
		at  int64
	}{
		{"conv-a-old", 1000},
		{"conv-a-run", 3000},
		{"conv-a-wait", 2000},
		{"conv-a-fail", 4000},
		{"conv-a-stop", 5000},
		{"conv-a-gone", 6000}, // daemon_sessions 中无行，应被跳过
	} {
		require.NoError(t, st.RecordExtSession(item.cid, state.ExtSessionOwner{
			SubjectKind: string(extidentity.KindApp),
			SubjectID:   "app-a",
			CreatedAt:   item.at,
		}))
	}

	// 另一主体（插件）发起的会话 + 仅存在 daemon_sessions 而非 app-a 发起（如仅被通知）的会话。
	insertRow("conv-plugin-started", "Plugin chat", "ag-ops", wire.SessionLifecycleIdle, 7000)
	require.NoError(t, st.RecordExtSession("conv-plugin-started", state.ExtSessionOwner{
		SubjectKind: string(extidentity.KindPlugin),
		SubjectID:   "plg-1",
		CreatedAt:   7000,
	}))
	insertRow("conv-notified-only", "Notified chat", "ag-ops", wire.SessionLifecycleIdle, 8000)

	// app-b 发起 55 条会话，验证按最新倒序截断到 50 条。
	for i := 1; i <= 55; i++ {
		cid := fmt.Sprintf("conv-b-%02d", i)
		ts := int64(10000 + i*10)
		insertRow(cid, fmt.Sprintf("Task %02d", i), "ag-ops", wire.SessionLifecycleIdle, ts)
		require.NoError(t, st.RecordExtSession(cid, state.ExtSessionOwner{
			SubjectKind: string(extidentity.KindApp),
			SubjectID:   "app-b",
			CreatedAt:   ts,
		}))
	}

	da, err := newDaemonApps(dbCtx, daemonAppsOptions{
		DataDir: dir,
		State:   st,
		DB:      g,
		AgentName: func(syncID string) string {
			switch syncID {
			case "ag-ops":
				return "Ops Bot"
			case "ag-sec":
				return "Sec Bot"
			default:
				return ""
			}
		},
	})
	require.NoError(t, err)
	defer func() { _ = da.Close(context.Background()) }()

	respA, err := da.AppPort().Sessions(context.Background(), &agentrewire.AppSessionsRequest{AppId: "app-a"})
	require.NoError(t, err)
	require.Len(t, respA.Sessions, 5)

	assert.Equal(t, []string{"conv-a-stop", "conv-a-fail", "conv-a-run", "conv-a-wait", "conv-a-old"}, []string{
		respA.Sessions[0].ConversationId,
		respA.Sessions[1].ConversationId,
		respA.Sessions[2].ConversationId,
		respA.Sessions[3].ConversationId,
		respA.Sessions[4].ConversationId,
	})
	assert.Equal(t, "conv-a-stop", respA.Sessions[0].Title, "空标题回退为 conversation_id")
	assert.Equal(t, "stopped", respA.Sessions[0].State)
	assert.Equal(t, "failed", respA.Sessions[1].State)
	assert.Equal(t, "running", respA.Sessions[2].State)
	assert.Equal(t, "waiting", respA.Sessions[3].State)
	assert.Equal(t, "Sec Bot", respA.Sessions[3].AgentName)
	assert.Equal(t, "ag-sec", respA.Sessions[3].AgentSyncId)
	assert.Equal(t, "done", respA.Sessions[4].State)
	assert.Equal(t, "Ops Bot", respA.Sessions[4].AgentName)
	assert.Equal(t, int64(1000), respA.Sessions[4].CreatedAt)

	respB, err := da.AppPort().Sessions(context.Background(), &agentrewire.AppSessionsRequest{AppId: "app-b"})
	require.NoError(t, err)
	require.Len(t, respB.Sessions, 50)
	assert.Equal(t, "conv-b-55", respB.Sessions[0].ConversationId)
	assert.Equal(t, "conv-b-06", respB.Sessions[49].ConversationId)

	// 读库失败如实报错，不冒充「没有发起过会话」。
	sqlDB, err := g.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	_, err = da.AppPort().Sessions(context.Background(), &agentrewire.AppSessionsRequest{AppId: "app-a"})
	require.Error(t, err)
}

func TestDaemon_LookupSessionOrigins_ResolvesAppPluginAndRemovedFallback(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)

	require.NoError(t, st.RecordExtSession("conv-app", state.ExtSessionOwner{
		SubjectKind: string(extidentity.KindApp),
		SubjectID:   "status-panel",
		CreatedAt:   1000,
	}))
	require.NoError(t, st.RecordExtSession("conv-plugin", state.ExtSessionOwner{
		SubjectKind: string(extidentity.KindPlugin),
		SubjectID:   "plg-tg",
		Person:      "ext-alice",
		CreatedAt:   2000,
	}))
	require.NoError(t, st.RecordExtSession("conv-unbound", state.ExtSessionOwner{
		SubjectKind: string(extidentity.KindPlugin),
		SubjectID:   "plg-tg",
		Person:      "ext-unbound",
		CreatedAt:   2500,
	}))
	require.NoError(t, st.RecordExtSession("conv-removed", state.ExtSessionOwner{
		SubjectKind: string(extidentity.KindApp),
		SubjectID:   "removed-app",
		CreatedAt:   3000,
	}))

	// 安装一个名为「状态面板」的程序应用，验证应用名复用 daemonExtHost.SubjectName 解析。
	appDir := filepath.Join(t.TempDir(), "status-panel")
	require.NoError(t, os.MkdirAll(appDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "app.json"), []byte(`{
		"id":"status-panel","name":"状态面板","version":"1.0.0","kind":"program","run":["true"],"entry":"/"
	}`), 0o600))
	da, err := newDaemonApps(context.Background(), daemonAppsOptions{
		DataDir:      dir,
		State:        st,
		StartTimeout: 200 * time.Millisecond,
	})
	require.NoError(t, err)
	defer func() { _ = da.Close(context.Background()) }()
	_, err = da.manager.Install(context.Background(), apphost.InstallRequest{Dir: appDir})
	require.NoError(t, err)

	// 在引擎快照里放入一个 Telegram 插件，验证插件名复用 daemonExtHost.SubjectName 解析。
	snapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": syncwire.EngineSnapshot{
				Plugins: []syncwire.SnapshotPlugin{
					{SyncID: "plg-tg", PluginPayload: syncwire.PluginPayload{Key: "telegram", Name: "Telegram", Enabled: true, Link: &syncwire.PluginLink{
						People: []syncwire.PluginBoundPerson{{ExternalID: "ext-alice", Name: "Alice"}},
					}}},
				},
			},
		})
	}))
	defer snapSrv.Close()
	st.Mutate(func(s *state.State) { s.AccountServerURL = snapSrv.URL })
	st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
	require.NoError(t, st.Save())
	snap := enginesnapshot.New(enginesnapshot.Options{
		State:       st,
		ServerURL:   func() string { return snapSrv.URL },
		AccessToken: func() string { return "tok-1" },
		HTTPClient:  snapSrv.Client(),
		Gate:        syncgate.New(st.AccountConnection),
	})
	require.NoError(t, snap.Pull(context.Background()))
	dp := &daemonPlugins{snapshot: snap, state: st}

	d := &Daemon{state: st, apps: da, plugins: dp}
	got, err := d.lookupSessionOrigins(context.Background(), []string{"conv-app", "conv-plugin", "conv-unbound", "conv-removed", "conv-human"})
	require.NoError(t, err)
	assert.Equal(t, map[string]*agentrewire.TurnOrigin{
		"conv-app":     {Kind: "app", Name: "状态面板"},
		"conv-plugin":  {Kind: "plugin", Name: "Telegram", Person: "Alice"},
		"conv-unbound": {Kind: "plugin", Name: "Telegram"},
		"conv-removed": {Kind: "app", Name: "removed-app"},
	}, got)
	_, hasHuman := got["conv-human"]
	assert.False(t, hasHuman)
}
