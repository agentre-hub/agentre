package plugin_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

type failingAfterNKeychain struct {
	inner     keychain.Keychain
	failOnSet int
	setCalls  int
}

func (k *failingAfterNKeychain) Get(account string) (string, error) {
	return k.inner.Get(account)
}

func (k *failingAfterNKeychain) Set(account, value string) error {
	k.setCalls++
	if k.setCalls == k.failOnSet {
		return errors.New("keychain locked")
	}
	return k.inner.Set(account, value)
}

func (k *failingAfterNKeychain) Delete(account string) error {
	return k.inner.Delete(account)
}

type countingDeviceFacts struct {
	calls atomic.Int32
	views []*device_facts_svc.DeviceFactsView
}

func (c *countingDeviceFacts) List(context.Context) ([]*device_facts_svc.DeviceFactsView, error) {
	c.calls.Add(1)
	return c.views, nil
}

type countingRemoteDevices struct {
	fp    devicefp.Carrier
	calls atomic.Int32
	list  []*plugin_svc.RemoteDeviceSummary
}

func (c *countingRemoteDevices) DeviceFingerprint() (devicefp.Carrier, error) {
	return c.fp, nil
}

func (c *countingRemoteDevices) List(context.Context) ([]*plugin_svc.RemoteDeviceSummary, error) {
	c.calls.Add(1)
	return c.list, nil
}

type slowUpdatePluginRepo struct {
	*memPluginRepo
	updateDelay time.Duration
}

func (r *slowUpdatePluginRepo) Update(ctx context.Context, p *plugin_entity.Plugin) error {
	if r.updateDelay > 0 {
		time.Sleep(r.updateDelay)
	}
	return r.memPluginRepo.Update(ctx, p)
}

func TestDefectI_PersistInstalledPluginRollsBackOnSecretStoreError(t *testing.T) {
	repo := newMemPluginRepo()
	baseKC := keychain.NewMemory()
	failKC := &failingAfterNKeychain{inner: baseKC, failOnSet: 2}
	notify := &spySyncNotifier{}

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:    repo,
		Keychain:   failKC,
		SyncNotify: notify,
		DataDir:    t.TempDir(),
	})
	defer func() { _ = svc.Close(context.Background()) }()

	_, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceRemote,
		Name: "Broken Secret Plugin",
		URL:  "https://mcp.example.com/sse",
		Headers: map[string]string{
			"Authorization": "Bearer secret-1",
			"X-Second-Key":  "secret-2",
		},
	})
	require.Error(t, err)

	rows, listErr := repo.List(context.Background())
	require.NoError(t, listErr)
	assert.Empty(t, rows, "密钥落盘失败时应回滚删除已创建的插件行")
	assert.Empty(t, notify.created, "回滚后不应通知同步")
}

func TestDefectJ_LocalDeviceNameUsesHostname(t *testing.T) {
	wantHost, err := os.Hostname()
	require.NoError(t, err)
	require.NotEmpty(t, wantHost)

	repo := newMemPluginRepo()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      keychain.NewMemory(),
		RemoteDevices: &countingRemoteDevices{fp: "sha256:self-host"},
		DataDir:       t.TempDir(),
	})
	defer func() { _ = svc.Close(context.Background()) }()

	devs, err := svc.ListDevices(context.Background())
	require.NoError(t, err)
	require.Len(t, devs, 1)
	assert.Equal(t, wantHost, devs[0].Name, "ListDevices 本机名称应为机器主机名")

	view, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceRemote,
		Name: "Host Name Check",
		URL:  "https://mcp.example.com/sse",
	})
	require.NoError(t, err)
	require.NotEmpty(t, view.Devices)
	assert.Equal(t, wantHost, view.Devices[0].Name, "buildPluginDevicesView 本机名称应为机器主机名")
}

func TestDefectM_ListPluginsLoadsDeviceFactsAndRemoteDevicesOnce(t *testing.T) {
	repo := newMemPluginRepo()
	facts := &countingDeviceFacts{
		views: []*device_facts_svc.DeviceFactsView{
			{Fingerprint: "sha256:peer-1", Name: "Peer 1", Kind: "agentred", Reachable: true},
		},
	}
	remote := &countingRemoteDevices{
		fp: "sha256:self-m",
		list: []*plugin_svc.RemoteDeviceSummary{
			{DaemonFingerprint: "sha256:peer-1", Name: "Peer 1", Online: true},
		},
	}
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      keychain.NewMemory(),
		DeviceFacts:   facts,
		RemoteDevices: remote,
		DataDir:       t.TempDir(),
	})
	defer func() { _ = svc.Close(context.Background()) }()

	for _, name := range []string{"Alpha", "Beta", "Gamma"} {
		_, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
			Type: syncwire.PluginSourceRemote,
			Name: name,
			URL:  "https://mcp.example.com/" + name,
		})
		require.NoError(t, err)
	}

	facts.calls.Store(0)
	remote.calls.Store(0)

	list, err := svc.ListPlugins(context.Background())
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, int32(1), facts.calls.Load(), "ListPlugins 单次请求只应读取一次 deviceFacts")
	assert.Equal(t, int32(1), remote.calls.Load(), "ListPlugins 单次请求只应读取一次 remoteDevices")
}

func TestDefectG_UpdatePluginCreatesLinkAndDevicePlacement(t *testing.T) {
	if _, err := execLookPath("git"); err != nil {
		t.Skip("git not available")
	}

	bare, work := initTestGitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(work, "mcp.json"), []byte(`{"mcpServers":{"main":{"type":"stdio","command":"echo","args":["ok"]}}}`), 0o644))
	writeTestPluginManifest(t, work, "grow-plugin", "1.0.0", `{
		"name": "grow-plugin",
		"version": "1.0.0",
		"description": "v1 simple"
	}`)
	commitTestGit(t, work, "v1")

	dataDir := t.TempDir()
	store := pluginstore.New(filepath.Join(dataDir, "plugins", "store"), pluginstore.WithAllowFileGit(true))
	repo := newMemPluginRepo()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Store:         store,
		Keychain:      keychain.NewMemory(),
		RemoteDevices: &countingRemoteDevices{fp: "sha256:this-desktop"},
		DataDir:       dataDir,
	})
	defer func() { _ = svc.Close(context.Background()) }()

	added, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + bare,
	})
	require.NoError(t, err)
	assert.Nil(t, added.Link)
	assert.Equal(t, syncwire.PluginPlacementSession, added.Placement.Mode)

	// v2 新增事件、回调与固定设备放置要求
	writeTestPluginManifest(t, work, "grow-plugin", "2.0.0", `{
		"name": "grow-plugin",
		"version": "2.0.0",
		"description": "v2 with events",
		"extensions": {
			"com.agentrehub": {
				"placement": "device",
				"events": ["turn.ended"],
				"eventBody": true,
				"callbacks": ["reply", "create"]
			}
		}
	}`)
	commitTestGit(t, work, "v2")

	preview, err := svc.PreviewUpdate(context.Background(), added.SyncID)
	require.NoError(t, err)
	require.True(t, preview.HasUpdate)
	require.NotEmpty(t, preview.ConfirmToken)

	v2, err := svc.UpdatePlugin(context.Background(), added.SyncID, preview.ConfirmToken)
	require.NoError(t, err)
	require.NotNil(t, v2.Link, "新版本新增事件/回调时应自动初始化 Link")
	assert.True(t, v2.Link.Events["turn.ended"], "新增事件默认开启")
	assert.True(t, v2.Link.IncludeBody)
	assert.True(t, v2.Link.Can.Reply, "确认过的新增 reply 回调应开启")
	assert.False(t, v2.Link.Can.Create, "create 回调默认关闭")
	assert.Equal(t, syncwire.PluginPlacementDevice, v2.Placement.Mode, "新版本要求固定设备放置时应默认设为本机")
	assert.Equal(t, "sha256:this-desktop", v2.Placement.DeviceFingerprint)

	// 用户手动关闭 turn.ended 并开启 create；v3 再新增 session.waiting 和 approve
	_, err = svc.PatchPlugin(context.Background(), added.SyncID, plugin_svc.PluginPatchInput{
		Link: &plugin_svc.PluginLinkView{
			Events:             map[string]bool{"turn.ended": false},
			IncludeBody:        false,
			Can:                plugin_svc.PluginLinkCapabilitiesView{Reply: true, Create: true},
			CreateAgentSyncIDs: []string{"ag-1"},
			DefaultAgentSyncID: "ag-1",
		},
	})
	require.NoError(t, err)

	writeTestPluginManifest(t, work, "grow-plugin", "3.0.0", `{
		"name": "grow-plugin",
		"version": "3.0.0",
		"description": "v3 more events",
		"extensions": {
			"com.agentrehub": {
				"placement": "device",
				"events": ["turn.ended", "session.waiting"],
				"eventBody": true,
				"callbacks": ["reply", "approve", "create"]
			}
		}
	}`)
	commitTestGit(t, work, "v3")

	preview3, err := svc.PreviewUpdate(context.Background(), added.SyncID)
	require.NoError(t, err)
	v3, err := svc.UpdatePlugin(context.Background(), added.SyncID, preview3.ConfirmToken)
	require.NoError(t, err)
	require.NotNil(t, v3.Link)
	assert.False(t, v3.Link.Events["turn.ended"], "已有事件的用户开关应保留")
	assert.True(t, v3.Link.Events["session.waiting"], "新增事件应默认开启")
	assert.False(t, v3.Link.IncludeBody, "已有 IncludeBody 开关应保留")
	assert.True(t, v3.Link.Can.Reply)
	assert.True(t, v3.Link.Can.Approve, "确认过的新增 approve 回调应开启")
	assert.True(t, v3.Link.Can.Create, "用户已开启的 create 开关应保留")
}

func TestDefectH_PatchPluginPreservesBoundPeople(t *testing.T) {
	repo := newMemPluginRepo()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  repo,
		Keychain: keychain.NewMemory(),
		DataDir:  t.TempDir(),
	})
	defer func() { _ = svc.Close(context.Background()) }()

	added, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceRemote,
		Name: "People Guard",
		URL:  "https://mcp.example.com/sse",
	})
	require.NoError(t, err)

	// 模拟已通过绑定流程落库的合法成员
	row, err := repo.FindBySyncID(context.Background(), added.SyncID)
	require.NoError(t, err)
	require.NoError(t, row.SetLink(&plugin_entity.Link{
		Events: map[string]bool{"session.done": true},
		People: []plugin_entity.BoundPerson{{ExternalID: "u-legit", Name: "Alice", BoundAt: 1000}},
	}))
	require.NoError(t, repo.Update(context.Background(), row))

	// 设置表单带着陈旧/伪造的 people 调用 PatchPlugin，不应抹掉 Alice 也不应写入伪造人员
	patched, err := svc.PatchPlugin(context.Background(), added.SyncID, plugin_svc.PluginPatchInput{
		Link: &plugin_svc.PluginLinkView{
			Events: map[string]bool{"session.done": false},
			People: []plugin_svc.PluginBoundPersonView{{ExternalID: "u-spoof", Name: "Mallory", BoundAt: 2000}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, patched.Link)
	assert.False(t, patched.Link.Events["session.done"])
	require.Len(t, patched.Link.People, 1, "PatchPlugin 不得接受调用方传入的 people")
	assert.Equal(t, "u-legit", patched.Link.People[0].ExternalID)
	assert.Equal(t, "Alice", patched.Link.People[0].Name)
}

func TestDefectH_ConcurrentRowMutationsDoNotLoseUpdates(t *testing.T) {
	base := newMemPluginRepo()
	repo := &slowUpdatePluginRepo{memPluginRepo: base, updateDelay: 25 * time.Millisecond}
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  repo,
		Keychain: keychain.NewMemory(),
		DataDir:  t.TempDir(),
	})
	defer func() { _ = svc.Close(context.Background()) }()

	added, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceRemote,
		Name: "Race Plugin",
		URL:  "https://mcp.example.com/sse",
	})
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		disabled := false
		_, perr := svc.PatchPlugin(context.Background(), added.SyncID, plugin_svc.PluginPatchInput{
			Enabled: &disabled,
		})
		assert.NoError(t, perr)
	}()
	go func() {
		defer wg.Done()
		agents := []string{"agent-a"}
		_, perr := svc.PatchPlugin(context.Background(), added.SyncID, plugin_svc.PluginPatchInput{
			AgentSyncIDs: &agents,
		})
		assert.NoError(t, perr)
	}()
	wg.Wait()

	final, err := svc.GetPlugin(context.Background(), added.SyncID)
	require.NoError(t, err)
	require.NotNil(t, final)
	assert.False(t, final.Enabled, "并发修改不应丢失 Enabled 更新")
	assert.Equal(t, []string{"agent-a"}, final.AgentSyncIDs, "并发修改不应丢失 AgentSyncIDs 更新")
}

func execLookPath(name string) (string, error) {
	return exec.LookPath(name)
}

func initTestGitRepo(t *testing.T) (bare, work string) {
	t.Helper()
	bare = t.TempDir()
	work = t.TempDir()
	runGit(t, bare, "init", "--bare", "-b", "main")
	runGit(t, work, "init", "-b", "main")
	runGit(t, work, "remote", "add", "origin", bare)
	return bare, work
}

func commitTestGit(t *testing.T, work, msg string) {
	t.Helper()
	runGit(t, work, "add", "-A")
	runGit(t, work, "commit", "-m", msg)
	runGit(t, work, "push", "origin", "HEAD:refs/heads/main")
	runGit(t, work, "symbolic-ref", "HEAD", "refs/heads/main")
	runGit(t, work, "branch", "-M", "main")
}

func writeTestPluginManifest(t *testing.T, dir, name, version, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(content), 0o644))
	_ = name
	_ = version
}

func TestDefectD_AccountSwitchAndExpiredLoginSecrets(t *testing.T) {
	dataDir := t.TempDir()
	kc := keychain.NewMemory()
	repo := newMemPluginRepo()

	newSvc := func() *plugin_svc.Service {
		return newTestPluginSvc(plugin_svc.Deps{
			Plugins:  repo,
			Keychain: kc,
			DataDir:  dataDir,
		})
	}

	svc := newSvc()
	// 安装一个同步插件和一个 local_only 插件，并写入密钥
	synced, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type:    syncwire.PluginSourceRemote,
		Name:    "Synced Plugin",
		URL:     "https://mcp.example.com/synced",
		Headers: map[string]string{"Authorization": "Bearer synced-token"},
	})
	require.NoError(t, err)

	localDir := t.TempDir()
	writePluginFiles(t, localDir, "local-dev", "1.0.0", nil, nil)
	localOnly, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type: plugin_entity.SourceDirectory,
		Path: localDir,
	})
	require.NoError(t, err)
	require.True(t, localOnly.LocalOnly)
	require.NoError(t, svc.SetSecrets(context.Background(), localOnly.SyncID, plugin_svc.SetPluginSecretsInput{
		Secrets: map[string]string{"API_TOKEN": "local-secret"},
	}))

	// 1. 账号 A 登录
	svc.OnAccountLogin(context.Background(), "https://hub.example#1")
	secStore := plugin_svc.NewKeychainSecretStore(kc, filepath.Join(dataDir, "plugins"))
	getSec := func(syncID, key string) string {
		v, _, _ := secStore.Get(syncID, key)
		return v
	}
	assert.Equal(t, "Bearer synced-token", getSec(synced.SyncID, "HEADER_AUTHORIZATION"))
	assert.Equal(t, "local-secret", getSec(localOnly.SyncID, "API_TOKEN"))

	// 2. 模拟凭据过期（clearLogin 不调用 OnAccountLogout）+ 重启后同账号 A 重登：密钥全部保留
	require.NoError(t, svc.Close(context.Background()))
	svc = newSvc()
	svc.OnAccountLogin(context.Background(), "https://hub.example#1")
	assert.Equal(t, "Bearer synced-token", getSec(synced.SyncID, "HEADER_AUTHORIZATION"), "同账号重登应保留同步插件密钥")
	assert.Equal(t, "local-secret", getSec(localOnly.SyncID, "API_TOKEN"), "local_only 密钥应始终保留")

	// 3. 模拟凭据过期 + 切换到另一个账号 B：删除同步插件密钥，保留 local_only
	svc.OnAccountLogin(context.Background(), "https://hub.example#2")
	assert.Empty(t, getSec(synced.SyncID, "HEADER_AUTHORIZATION"), "切换账号必须删除旧账号同步插件密钥")
	assert.Equal(t, "local-secret", getSec(localOnly.SyncID, "API_TOKEN"), "切换账号仍须保留 local_only 密钥")

	// 4. 重新给账号 B 写入密钥，显式 Logout 必须删除同步插件密钥、保留 local_only
	require.NoError(t, svc.SetSecrets(context.Background(), synced.SyncID, plugin_svc.SetPluginSecretsInput{
		Secrets: map[string]string{"HEADER_AUTHORIZATION": "Bearer acct-b-token"},
	}))
	assert.Equal(t, "Bearer acct-b-token", getSec(synced.SyncID, "HEADER_AUTHORIZATION"))
	svc.OnAccountLogout(context.Background())
	assert.Empty(t, getSec(synced.SyncID, "HEADER_AUTHORIZATION"), "显式退出登录必须删除同步插件密钥")
	assert.Equal(t, "local-secret", getSec(localOnly.SyncID, "API_TOKEN"), "显式退出登录仍须保留 local_only 密钥")
	_ = svc.Close(context.Background())
}

type fakeAccountDevices struct {
	mu      sync.Mutex
	calls   atomic.Int32
	devices []plugin_svc.AccountDeviceSummary
	delay   time.Duration
	err     error
}

func (f *fakeAccountDevices) ListDevices(ctx context.Context) ([]plugin_svc.AccountDeviceSummary, error) {
	f.calls.Add(1)
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := make([]plugin_svc.AccountDeviceSummary, len(f.devices))
	copy(out, f.devices)
	return out, nil
}

func TestDefectC_AccountDevicesOnlineCacheAndRouter(t *testing.T) {
	nowVal := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return nowVal
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		nowVal = nowVal.Add(d)
		nowMu.Unlock()
	}

	acctDevs := &fakeAccountDevices{
		devices: []plugin_svc.AccountDeviceSummary{
			{Fingerprint: "sha256:self-c", Name: "This Mac", Kind: "desktop", Online: true, IsThisDevice: true},
			{Fingerprint: "sha256:other-desktop", Name: "Work Mac", Kind: "desktop", Online: true},
			{Fingerprint: "sha256:unpaired-daemon", Name: "Cloud Box", Kind: "agentred", Online: true},
		},
	}
	facts := &countingDeviceFacts{
		views: []*device_facts_svc.DeviceFactsView{
			{
				Fingerprint: "sha256:other-desktop",
				Name:        "Work Mac",
				Kind:        "desktop",
				Reachable:   false, // 非直连配对的 agentred，Reachable 恒为 false
				InAccount:   true,
				Facts: &syncwire.DeviceFactsReport{
					Plugins: []syncwire.DevicePlugin{{
						SyncID: "plg-pinned",
						Key:    "pinned",
						State:  syncwire.PluginStateReady,
						Tools:  []syncwire.DevicePluginTool{{Name: "remote_ping", Title: "Ping"}},
					}},
				},
			},
		},
	}

	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{
		SyncID:  "plg-pinned",
		Key:     "pinned",
		Name:    "Pinned Desktop Plugin",
		Version: "1.0.0",
		Enabled: true,
		Status:  1,
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: "https://example.com/mcp"}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "sha256:other-desktop"}))
	require.NoError(t, row.SetAgentSyncIDs([]string{"ag-c"}))
	require.NoError(t, repo.Create(context.Background(), row))

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:                repo,
		Keychain:               keychain.NewMemory(),
		DeviceFacts:            facts,
		RemoteDevices:          &countingRemoteDevices{fp: "sha256:self-c"},
		AccountDevices:         acctDevs,
		AccountDevicesCacheTTL: 10 * time.Second,
		Now:                    nowFn,
		DataDir:                t.TempDir(),
	})
	svc.SetGatewayBaseURL("http://127.0.0.1:18080")
	defer func() { _ = svc.Close(context.Background()) }()

	// 1. ListDevices：另一台桌面与未配对账号 agentred 均显示在线
	devs, err := svc.ListDevices(context.Background())
	require.NoError(t, err)
	byFP := map[string]plugin_svc.PluginDeviceOption{}
	for _, d := range devs {
		byFP[d.Fingerprint] = d
	}
	require.Contains(t, byFP, "sha256:other-desktop")
	assert.True(t, byFP["sha256:other-desktop"].Online, "同账号另一台桌面应显示在线")
	require.Contains(t, byFP, "sha256:unpaired-daemon")
	assert.True(t, byFP["sha256:unpaired-daemon"].Online, "未配对同账号 agentred 应显示在线")
	assert.Equal(t, int32(1), acctDevs.calls.Load())

	// 2. TTL 内再次查询走缓存不发网络请求；且 gateRouterAdapter.Status 能识别另一台桌面在线并暴露工具
	specs := turnSpecs(svc, &agent_entity.Agent{ID: 1, SyncID: "ag-c"}, nil)
	require.NotEmpty(t, specs, "固定在另一台在线桌面上的插件工具应可注入会话")
	assert.Equal(t, int32(1), acctDevs.calls.Load(), "缓存 TTL 内不应重复请求 AccountDevicesPort")

	// 3. 超过 TTL 后先返回陈旧缓存，同时后台刷新
	acctDevs.mu.Lock()
	acctDevs.devices[1].Online = false
	acctDevs.mu.Unlock()
	advance(11 * time.Second)
	devsStale, err := svc.ListDevices(context.Background())
	require.NoError(t, err)
	for _, d := range devsStale {
		if d.Fingerprint == "sha256:other-desktop" {
			assert.True(t, d.Online, "过期瞬间应先返回旧缓存值并后台刷新")
		}
	}
	require.Eventually(t, func() bool {
		return acctDevs.calls.Load() >= 2
	}, time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		ds, _ := svc.ListDevices(context.Background())
		for _, d := range ds {
			if d.Fingerprint == "sha256:other-desktop" {
				return !d.Online
			}
		}
		return false
	}, time.Second, 10*time.Millisecond)
}

type defectMessageRepo struct {
	bySession map[int64][]*transcript_entity.Message
}

func (r *defectMessageRepo) List(_ context.Context, sessionID int64) ([]*transcript_entity.Message, error) {
	return r.bySession[sessionID], nil
}

type mapDialer struct {
	callers map[string]wirecall.Caller
	err     error
}

func (d *mapDialer) DialDevice(_ context.Context, fp string) (pluginrpc.ConnLease, error) {
	if d.err != nil {
		return pluginrpc.ConnLease{}, d.err
	}
	if c, ok := d.callers[fp]; ok {
		return pluginrpc.ConnLease{Caller: c}, nil
	}
	return pluginrpc.ConnLease{}, errors.New("device unreachable")
}

func TestDefectE_CallPluginPageLocalForwardedAndOffline(t *testing.T) {
	remoteFP := "sha256:logged-in-agentred"
	var forwardedReqs []*agentrewire.PluginCallOpenRequest
	var reqMu sync.Mutex

	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_OPEN),
		func() *agentrewire.PluginCallOpenRequest { return &agentrewire.PluginCallOpenRequest{} },
		func(ctx context.Context, req *agentrewire.PluginCallOpenRequest) (*agentrewire.PluginCallOpenResponse, error) {
			reqMu.Lock()
			forwardedReqs = append(forwardedReqs, req)
			reqMu.Unlock()
			return &agentrewire.PluginCallOpenResponse{}, protorpc.ConnFromContext(ctx).Notify(&agentrewire.RpcNotification{
				Payload: &agentrewire.RpcNotification_PluginCallEnd{PluginCallEnd: &agentrewire.PluginCallEndNotification{
					CallId: req.GetCallId(), Reason: "result", ResultJson: []byte(`{"ok":true,"from":"remote"}`),
				}},
			})
		})
	remoteCaller := newTestWireCaller(t, reg)

	remoteSess := &chat_entity.Session{
		ID:                    101,
		ConversationID:        "conv-remote-e",
		ExecDeviceFingerprint: devicefp.Carrier(remoteFP),
	}
	msg := &transcript_entity.Message{ID: 1, SessionID: 101}
	require.NoError(t, msg.SetBlocks([]cagoblocks.ContentBlock{
		blocks.PluginPageBlock{
			PluginSyncID: "plg-remote",
			CallID:       "call-1",
			Tool:         "inspect",
		},
	}))

	dialer := &mapDialer{callers: map[string]wirecall.Caller{remoteFP: remoteCaller}}
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  newMemPluginRepo(),
		Keychain: keychain.NewMemory(),
		Sessions: newStubSessionRepo(remoteSess),
		Messages: &defectMessageRepo{bySession: map[int64][]*transcript_entity.Message{101: {msg}}},
		DeviceFacts: &countingDeviceFacts{
			views: []*device_facts_svc.DeviceFactsView{
				{Fingerprint: devicefp.Carrier(remoteFP), Kind: "agentred", InAccount: true, Reachable: true},
			},
		},
		RemoteDevices: &countingRemoteDevices{fp: "sha256:self-e"},
		Dialer:        dialer,
		DataDir:       t.TempDir(),
	})
	defer func() { _ = svc.Close(context.Background()) }()

	// 1. 远端会话（已登录 agentred）：先校对本机已落库的 plugin_page 块，再转发给执行端
	_, err := svc.CallPluginPage(context.Background(), plugin_svc.CallPluginPageInput{
		ConversationID: "conv-remote-e",
		PluginSyncID:   "plg-spoofed",
		CallID:         "call-1",
		Tool:           "refresh",
	})
	require.Error(t, err)
	assert.Equal(t, plugin_svc.ReasonPageCallMismatch, plugin_svc.ReasonCodeOf(err), "转发前仍须校验本机已落库页面归属")

	res, err := svc.CallPluginPage(context.Background(), plugin_svc.CallPluginPageInput{
		ConversationID: "conv-remote-e",
		CallID:         "call-1",
		Tool:           "refresh",
		Arguments:      json.RawMessage(`{"page":2}`),
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true,"from":"remote"}`, string(res.ResultJSON))
	reqMu.Lock()
	require.Len(t, forwardedReqs, 1)
	assert.Equal(t, "plg-remote", forwardedReqs[0].GetPluginSyncId())
	assert.Equal(t, "call-1", forwardedReqs[0].GetPage().GetCallId())
	reqMu.Unlock()

	// 2. 别的设备打开的调用绝不再转发（防止环路）
	inbound := protorpc.NewRegistry()
	wireinbound.RegisterPeripheralMethods(inbound, wireinbound.PeripheralDeps{Plugins: svc.InboundPluginPort()})
	_, err = wirecall.PluginCallOpen(context.Background(), newTestWireCaller(t, inbound), &agentrewire.PluginCallOpenRequest{
		CallId:         "loop",
		ConversationId: "conv-remote-e",
		PluginSyncId:   "plg-remote",
		Tool:           "refresh",
		Origin:         &agentrewire.PluginCallOpenRequest_Page{Page: &agentrewire.PluginCallPage{CallId: "call-1"}},
	})
	require.Error(t, err)
	reqMu.Lock()
	assert.Len(t, forwardedReqs, 1, "别的设备打开的调用不得再次转发")
	reqMu.Unlock()

	// 3. 目标设备离线时返回稳定原因码 plugin_device_offline
	_ = remoteCaller.Conn().Close()
	dialer.err = errors.New("dial tcp: connection refused")
	_, err = svc.CallPluginPage(context.Background(), plugin_svc.CallPluginPageInput{
		ConversationID: "conv-remote-e",
		CallID:         "call-1",
		Tool:           "refresh",
	})
	require.Error(t, err)
	assert.Equal(t, plugin_svc.ReasonPluginOffline, plugin_svc.ReasonCodeOf(err))

	// 4. 非本机拥有的会话（sess == nil，传入目标设备指纹）直接转发
	dialer.err = nil
	dialer.callers[remoteFP] = newTestWireCaller(t, reg)
	res2, err := svc.CallPluginPage(context.Background(), plugin_svc.CallPluginPageInput{
		ConversationID:    "conv-foreign",
		PluginSyncID:      "plg-foreign",
		CallID:            "call-f",
		Tool:              "refresh",
		DeviceFingerprint: remoteFP,
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true,"from":"remote"}`, string(res2.ResultJSON))
}
