package apphost

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Given 已安装的受管程序应用，When 升级到新版本（运行中与已停止）、新增必填项、启动失败回滚或非法输入，
// Then 原子切换目录并保留状态/密钥/数据/自启/权限、丢弃已移除配置键、启动失败自动回滚并包装原因、非受管应用返回类型错误。
func TestManager_GivenManagedApp_WhenUpgraded_ThenSwapsAtomicallyPreservesStateAndRollsBackOnFailure(t *testing.T) {
	mgr, recs, secrets, _, _ := newTestManager(t, func(c *Config) {
		c.StartTimeout = 400 * time.Millisecond
	})

	// 1. 安装受管 v1，带 KEEP_KEY、DROP_KEY、密钥、autostart 与 agent_access。
	v1Dir := t.TempDir()
	pidDir1 := t.TempDir()
	writeAppManifest(t, v1Dir, map[string]any{
		"id":          "upgradable-app",
		"name":        "可升级应用 v1",
		"description": "v1 描述",
		"version":     "1.0.0",
		"kind":        "program",
		"run":         httpHelperRun("--ver=1"),
		"entry":       "/",
		"autostart":   true,
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHTTPServer},
			helperPIDDirEnv: map[string]any{"type": "string", "default": pidDir1},
			"KEEP_KEY":      map[string]any{"type": "string", "required": true},
			"DROP_KEY":      map[string]any{"type": "string"},
			"API_SECRET":    map[string]any{"type": "string", "secret": true, "required": true},
		},
	})
	require.NoError(t, os.WriteFile(filepath.Join(v1Dir, "marker.txt"), []byte("v1"), 0o600))

	appV1, err := mgr.Install(context.Background(), InstallRequest{
		Dir:     v1Dir,
		Source:  "market:v1",
		Managed: true,
		Config: map[string]string{
			"KEEP_KEY": "keep-val",
			"DROP_KEY": "drop-val",
		},
		Secrets: map[string]string{
			"API_SECRET": "sec-val-123",
		},
	})
	require.NoError(t, err)
	require.Equal(t, StateRunning, appV1.State)
	v1PID := readPIDFile(t, filepath.Join(pidDir1, "child.pid"))

	access := AgentAccess{Enabled: true, AgentSyncIDs: []string{"agent-1"}, Decided: true}
	_, err = mgr.Update(context.Background(), appV1.ID, UpdateRequest{AgentAccess: &access})
	require.NoError(t, err)

	// 在数据目录写入持久化数据，升级后必须保留。
	dataFile := filepath.Join(appV1.DataDir, "state.txt")
	require.NoError(t, os.WriteFile(dataFile, []byte("persisted-data"), 0o600))

	// 2. 升级到 v2：去掉 DROP_KEY，保留 KEEP_KEY 和 API_SECRET。
	v2Dir := t.TempDir()
	pidDir2 := t.TempDir()
	writeAppManifest(t, v2Dir, map[string]any{
		"id":          "upgradable-app",
		"name":        "可升级应用 v2",
		"description": "v2 描述",
		"version":     "2.0.0",
		"kind":        "program",
		"run":         httpHelperRun("--ver=2"),
		"entry":       "/",
		"autostart":   false, // 升级不应覆盖用户已持久化的 autostart
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHTTPServer},
			helperPIDDirEnv: map[string]any{"type": "string", "default": pidDir2},
			"KEEP_KEY":      map[string]any{"type": "string", "required": true},
			"API_SECRET":    map[string]any{"type": "string", "secret": true, "required": true},
		},
	})
	require.NoError(t, os.WriteFile(filepath.Join(v2Dir, "marker.txt"), []byte("v2"), 0o600))

	appV2, err := mgr.Upgrade(context.Background(), appV1.ID, UpgradeRequest{
		Dir:    v2Dir,
		Source: "market:v2",
	})
	require.NoError(t, err)
	assert.Equal(t, StateRunning, appV2.State)
	assert.Equal(t, "2.0.0", appV2.Version)
	assert.Equal(t, "可升级应用 v2", appV2.Name)
	assert.Equal(t, "market:v2", appV2.Source)
	assert.True(t, appV2.Autostart)
	assert.Equal(t, access, appV2.AgentAccess)
	assert.Equal(t, map[string]string{"KEEP_KEY": "keep-val"}, appV2.Config)
	assert.Equal(t, []string{"API_SECRET"}, appV2.SecretsSet)
	assertProcessGone(t, v1PID)

	// 数据目录、密钥与受管文件内容都正确。
	rawData, err := os.ReadFile(dataFile) //nolint:gosec // G304: 测试自有临时目录
	require.NoError(t, err)
	assert.Equal(t, "persisted-data", string(rawData))
	secVal, ok, err := secrets.Get(appV1.ID, "API_SECRET")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "sec-val-123", secVal)
	markerBytes, err := os.ReadFile(filepath.Join(appV2.Dir, "marker.txt"))
	require.NoError(t, err)
	assert.Equal(t, "v2", string(markerBytes))

	probeV2 := fetchProbe(t, appV2.Port, "/")
	assert.Equal(t, []string{"--ver=2"}, probeV2.Args)
	assert.Equal(t, "keep-val", probeV2.Env["KEEP_KEY"])
	assert.Empty(t, probeV2.Env["DROP_KEY"])
	assert.Equal(t, "sec-val-123", probeV2.Env["API_SECRET"])

	// 持久化记录同步更新且不留临时 staging/backup 目录。
	persisted, err := recs.List(context.Background())
	require.NoError(t, err)
	require.Len(t, persisted, 1)
	assert.Equal(t, "2.0.0", persisted[0].Version)
	assert.Equal(t, map[string]string{"KEEP_KEY": "keep-val"}, persisted[0].Config)
	entries, err := os.ReadDir(filepath.Dir(appV2.Dir))
	require.NoError(t, err)
	assert.Len(t, entries, 1)

	// 3. 升级到启动超时的坏版本 v3 -> 自动回滚到 v2 并重启 v2，返回 ErrUpgradeRolledBack 包装 ErrStartTimeout。
	badV3Dir := t.TempDir()
	pidDirBad := t.TempDir()
	writeAppManifest(t, badV3Dir, map[string]any{
		"id":      "upgradable-app",
		"name":    "坏版本 v3",
		"version": "3.0.0",
		"kind":    "program",
		"run":     httpHelperRun("--ver=3"),
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHang},
			helperPIDDirEnv: map[string]any{"type": "string", "default": pidDirBad},
			"KEEP_KEY":      map[string]any{"type": "string", "required": true},
		},
	})
	require.NoError(t, os.WriteFile(filepath.Join(badV3Dir, "marker.txt"), []byte("v3-bad"), 0o600))

	rolledBack, err := mgr.Upgrade(context.Background(), appV1.ID, UpgradeRequest{
		Dir:    badV3Dir,
		Source: "market:v3-bad",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrUpgradeRolledBack)
	assert.ErrorIs(t, err, ErrStartTimeout)
	assert.Equal(t, StateRunning, rolledBack.State)
	assert.Equal(t, "2.0.0", rolledBack.Version)
	assert.Equal(t, "market:v2", rolledBack.Source)

	badPID := readPIDFile(t, filepath.Join(pidDirBad, "child.pid"))
	assertProcessGone(t, badPID)

	markerBytes, err = os.ReadFile(filepath.Join(rolledBack.Dir, "marker.txt"))
	require.NoError(t, err)
	assert.Equal(t, "v2", string(markerBytes))
	probeBack := fetchProbe(t, rolledBack.Port, "/")
	assert.Equal(t, []string{"--ver=2"}, probeBack.Args)

	persisted, err = recs.List(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", persisted[0].Version)
	entries, err = os.ReadDir(filepath.Dir(rolledBack.Dir))
	require.NoError(t, err)
	assert.Len(t, entries, 1)

	// 4. 升级到新增必填配置的版本 v4 -> 合法进入 needs_config，不回滚。
	needsCfgDir := t.TempDir()
	writeAppManifest(t, needsCfgDir, map[string]any{
		"id":      "upgradable-app",
		"name":    "需要新配置 v4",
		"version": "4.0.0",
		"kind":    "program",
		"run":     httpHelperRun("--ver=4"),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
			"KEEP_KEY":    map[string]any{"type": "string", "required": true},
			"NEW_REQ":     map[string]any{"type": "string", "required": true},
		},
	})
	appV4, err := mgr.Upgrade(context.Background(), appV1.ID, UpgradeRequest{
		Dir:    needsCfgDir,
		Source: "market:v4",
	})
	require.NoError(t, err)
	assert.Equal(t, "4.0.0", appV4.Version)
	assert.Equal(t, StateFailed, appV4.State)
	assert.Equal(t, ReasonNeedsConfig, appV4.Reason)
	assert.Equal(t, []string{"NEW_REQ"}, appV4.MissingConfig)

	// 5. 已停止的应用升级后保持停止，不自动拉起。
	stoppedV5Dir := t.TempDir()
	writeAppManifest(t, stoppedV5Dir, map[string]any{
		"id":      "upgradable-app",
		"name":    "停止态升级 v5",
		"version": "5.0.0",
		"kind":    "program",
		"run":     httpHelperRun("--ver=5"),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})
	appV5, err := mgr.Upgrade(context.Background(), appV1.ID, UpgradeRequest{
		Dir:    stoppedV5Dir,
		Source: "market:v5",
	})
	require.NoError(t, err)
	assert.Equal(t, "5.0.0", appV5.Version)
	assert.Equal(t, StateStopped, appV5.State)
	assert.Equal(t, 0, appV5.Port)

	// 6. 非法升级：ID 不匹配、kind=web、不存在的 ID、非受管（本地目录）应用。
	wrongIDDir := t.TempDir()
	writeAppManifest(t, wrongIDDir, map[string]any{
		"id":      "other-id",
		"name":    "其他",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
	})
	_, err = mgr.Upgrade(context.Background(), appV1.ID, UpgradeRequest{Dir: wrongIDDir})
	require.ErrorIs(t, err, ErrIDMismatch)

	webDir := t.TempDir()
	writeAppManifest(t, webDir, map[string]any{
		"id":      "upgradable-app",
		"name":    "网页",
		"version": "6.0.0",
		"kind":    "web",
		"html":    "index.html",
	})
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<h1>hi</h1>"), 0o600))
	_, err = mgr.Upgrade(context.Background(), appV1.ID, UpgradeRequest{Dir: webDir})
	require.ErrorIs(t, err, ErrUnsupportedKind)

	missingDir := t.TempDir()
	writeAppManifest(t, missingDir, map[string]any{
		"id":      "missing-app",
		"name":    "不存在的应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
	})
	_, err = mgr.Upgrade(context.Background(), "missing-app", UpgradeRequest{Dir: missingDir})
	require.ErrorIs(t, err, ErrNotFound)

	localDir := t.TempDir()
	writeAppManifest(t, localDir, map[string]any{
		"id":      "local-unmanaged",
		"name":    "本地应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})
	_, err = mgr.Install(context.Background(), InstallRequest{Dir: localDir, Source: "directory", Managed: false})
	require.NoError(t, err)

	localV2Dir := t.TempDir()
	writeAppManifest(t, localV2Dir, map[string]any{
		"id":      "local-unmanaged",
		"name":    "本地应用 v2",
		"version": "2.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
	})
	_, err = mgr.Upgrade(context.Background(), "local-unmanaged", UpgradeRequest{Dir: localV2Dir})
	require.ErrorIs(t, err, ErrNotManaged)
}

// Given 同一应用上的并发 Start/Stop/Restart/Upgrade/Update/Delete，When 同时发起，
// Then 通过单应用操作锁串行化不交错，且不留孤儿进程。
func TestManager_GivenConcurrentLifecycleOps_WhenExecutedOnSameApp_ThenSerializedWithoutRaceOrOrphans(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, nil)

	v1Dir := t.TempDir()
	writeAppManifest(t, v1Dir, map[string]any{
		"id":      "race-app",
		"name":    "并发应用 v1",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun("--ver=1"),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
			"MODE":        map[string]any{"type": "string", "default": "a"},
		},
	})
	v2Dir := t.TempDir()
	writeAppManifest(t, v2Dir, map[string]any{
		"id":      "race-app",
		"name":    "并发应用 v2",
		"version": "2.0.0",
		"kind":    "program",
		"run":     httpHelperRun("--ver=2"),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
			"MODE":        map[string]any{"type": "string", "default": "b"},
		},
	})

	_, err := mgr.Install(context.Background(), InstallRequest{Dir: v1Dir, Managed: true})
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		_, _ = mgr.Upgrade(context.Background(), "race-app", UpgradeRequest{Dir: v2Dir, Source: "market:v2"})
	}()
	go func() {
		defer wg.Done()
		_, _ = mgr.Restart(context.Background(), "race-app")
	}()
	go func() {
		defer wg.Done()
		_, _ = mgr.Update(context.Background(), "race-app", UpdateRequest{Config: map[string]string{"MODE": "c"}})
	}()
	go func() {
		defer wg.Done()
		_, _ = mgr.Stop(context.Background(), "race-app")
	}()
	wg.Wait()

	// 并发后状态一致且可正常删除清理。
	_, err = mgr.Get("race-app")
	require.NoError(t, err)
	require.NoError(t, mgr.Delete(context.Background(), "race-app"))
	_, err = mgr.Get("race-app")
	require.ErrorIs(t, err, ErrNotFound)
}

// Given 应用已持久化 LastPort，When 宿主重启后原端口空闲则优先复用，
// When 原端口被占用而切换新端口则持久化新端口并仅更新已有端口映射（未打开时不新建映射）。
func TestManager_GivenHostRestart_WhenLastPortFreeOrOccupied_ThenPersistsPortAndSyncsExistingMappingOnly(t *testing.T) {
	recs := newMemRecords()
	secrets := newMemSecrets()
	ident := newFakeIdentity("http://127.0.0.1:19999")
	mapper := newFakeMapper()
	appsDir := t.TempDir()
	dataDir := t.TempDir()

	newMgr := func() *Manager {
		m, err := New(context.Background(), Config{
			Records:  recs,
			Secrets:  secrets,
			Identity: ident,
			Mapper:   mapper,
			AppsDir:  appsDir,
			DataDir:  dataDir,
		})
		require.NoError(t, err)
		return m
	}

	// 1. 启动两个应用：app-mapped 会调用 Open 建立映射；app-unmapped 不调用 Open。
	dirA := t.TempDir()
	writeAppManifest(t, dirA, map[string]any{
		"id":      "app-mapped",
		"name":    "已映射应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})
	dirB := t.TempDir()
	writeAppManifest(t, dirB, map[string]any{
		"id":      "app-unmapped",
		"name":    "未映射应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})

	mgr1 := newMgr()
	appA1, err := mgr1.Install(context.Background(), InstallRequest{Dir: dirA})
	require.NoError(t, err)
	require.Equal(t, StateRunning, appA1.State)
	portA1 := appA1.Port
	require.Positive(t, portA1)

	appB1, err := mgr1.Install(context.Background(), InstallRequest{Dir: dirB})
	require.NoError(t, err)
	require.Equal(t, StateRunning, appB1.State)
	portB1 := appB1.Port
	require.Positive(t, portB1)

	// 仅对 app-mapped 建立映射；app-unmapped 不应因启动 Sync 而被新建映射。
	openInfo, err := mgr1.Open(context.Background(), appA1.ID)
	require.NoError(t, err)
	assert.Equal(t, portA1, openInfo.LocalPort)
	assert.Equal(t, portA1, mapper.active[appA1.ID])
	_, hasB := mapper.ids[appB1.ID]
	assert.False(t, hasB, "Sync must not create a mapping when none exists")

	// LastPort 已持久化到 Record。
	savedRecs, err := recs.List(context.Background())
	require.NoError(t, err)
	recByID := make(map[string]Record, len(savedRecs))
	for _, r := range savedRecs {
		recByID[r.ID] = r
	}
	assert.Equal(t, portA1, recByID[appA1.ID].LastPort)
	assert.Equal(t, portB1, recByID[appB1.ID].LastPort)

	// 2. 宿主重启（新 Manager 实例），原端口空闲时优先复用 LastPort。
	require.NoError(t, mgr1.Close(context.Background()))

	mgr2 := newMgr()
	appA2, err := mgr2.Start(context.Background(), appA1.ID)
	require.NoError(t, err)
	assert.Equal(t, portA1, appA2.Port, "should prefer persisted LastPort after host restart")
	require.NoError(t, mgr2.Close(context.Background()))

	// 3. 宿主再次重启，但原端口 portA1 与 portB1 都被外部进程占用 -> 分配新端口并 Sync 已有映射（不新建未映射应用的映射）。
	occA, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", portA1))
	require.NoError(t, err)
	defer func() { _ = occA.Close() }()

	occB, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", portB1))
	require.NoError(t, err)
	defer func() { _ = occB.Close() }()

	mgr3 := newMgr()
	defer func() { _ = mgr3.Close(context.Background()) }()

	appA3, err := mgr3.Start(context.Background(), appA1.ID)
	require.NoError(t, err)
	assert.Equal(t, StateRunning, appA3.State)
	assert.NotEqual(t, portA1, appA3.Port)
	assert.Equal(t, appA3.Port, mapper.active[appA1.ID], "existing mapping must be synced to new port")
	assert.Equal(t, openInfo.MappingID, mapper.ids[appA1.ID], "existing mapping ID must remain stable")

	appB3, err := mgr3.Start(context.Background(), appB1.ID)
	require.NoError(t, err)
	assert.Equal(t, StateRunning, appB3.State)
	assert.NotEqual(t, portB1, appB3.Port)
	_, hasB = mapper.ids[appB1.ID]
	assert.False(t, hasB, "Sync must not create a mapping for unmapped app even after port change")

	// 新端口也已持久化为最新 LastPort。
	savedRecs, err = recs.List(context.Background())
	require.NoError(t, err)
	for _, r := range savedRecs {
		recByID[r.ID] = r
	}
	assert.Equal(t, appA3.Port, recByID[appA1.ID].LastPort)
	assert.Equal(t, appB3.Port, recByID[appB1.ID].LastPort)
}
