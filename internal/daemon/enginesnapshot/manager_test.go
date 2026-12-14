package enginesnapshot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	testAccessToken = "device-access-token"
	testCLIPath     = "/private/bin/claude"
	// leakedKey 是一份「不该出现」的 key:快照里即使带了 api_key,它也绝不能
	// 落进 state.json。
	leakedKey = "sk-leaked-in-a-snapshot"
)

func loggedInState(t *testing.T) *state.State {
	t.Helper()
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	st.Login("account-1", state.AccountCredential{AccessToken: testAccessToken})
	require.NoError(t, st.Save())
	return st
}

func testProvider(providerKey string) syncwire.SnapshotProvider {
	return syncwire.SnapshotProvider{
		ProviderKey: providerKey, Name: "Anthropic", Type: "anthropic", BaseURL: "https://api.example",
		DefaultModelKey: "model-1",
		Models: []syncwire.LLMProviderModel{
			{
				ModelKey: "model-1", ModelID: "claude-1", Name: "Claude", Enabled: true,
				ContextWindow: 200000, MaxOutput: 8192,
			},
			{
				ModelKey: "model-text", ModelID: "deepseek-r1", Name: "R1", Enabled: true,
				TextOnly: true,
			},
		},
	}
}

func profile(syncID, typ string, cfg syncwire.EngineProfileConfig) syncwire.SnapshotEngineProfile {
	return syncwire.SnapshotEngineProfile{SyncID: syncID, EngineProfilePayload: syncwire.EngineProfilePayload{Type: typ, Name: syncID, Config: cfg}}
}

func encodeSnapshot(snapshot syncwire.EngineSnapshot) string {
	encoded, _ := json.Marshal(map[string]any{"data": snapshot})
	return string(encoded)
}

func serve(t *testing.T, body func() string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body())
	}))
	t.Cleanup(server.Close)
	return server
}

func newManager(st *state.State, server *httptest.Server) *Manager {
	return New(Options{
		State:       st,
		ServerURL:   func() string { return server.URL },
		AccessToken: func() string { return testAccessToken },
		HTTPClient:  server.Client(),
	})
}

func TestManager_GivenSuccessfulSnapshot_WhenPulling_ThenReplacesProviderMetadataAndKeepsCLIPathsMemoryOnly(t *testing.T) {
	st := loggedInState(t)
	st.Mutate(func(s *state.State) {
		s.LLMProviders["removed-provider"] = state.LLMProviderMeta{Name: "Removed"}
	})
	require.NoError(t, st.Save())

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/prefix"+syncwire.PathEngineSnapshot, r.URL.Path)
		assert.Equal(t, "Bearer "+testAccessToken, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, encodeSnapshot(syncwire.EngineSnapshot{
			Providers: []syncwire.SnapshotProvider{testProvider("provider-1")},
			CLIPaths:  []syncwire.SnapshotCLIPath{{Runtime: "claudecode", CLIPath: testCLIPath}},
		}))
	}))
	t.Cleanup(server.Close)

	manager := New(Options{
		State:       st,
		ServerURL:   func() string { return server.URL + "/prefix" },
		AccessToken: func() string { return testAccessToken },
		HTTPClient:  server.Client(),
	})
	require.NoError(t, manager.Pull(context.Background()))

	snapshot := st.Snapshot()
	require.Len(t, snapshot.LLMProviders, 1)
	provider := snapshot.LLMProviders["provider-1"]
	assert.Equal(t, "https://api.example", provider.BaseURL)
	assert.Equal(t, "model-1", provider.DefaultModelKey)
	require.Len(t, provider.Models, 2)
	assert.Equal(t, int64(200000), *provider.Models[0].ContextWindow)
	assert.Equal(t, int64(8192), *provider.Models[0].MaxOutput)
	assert.False(t, provider.Models[0].TextOnly)
	assert.True(t, provider.Models[1].TextOnly)
	assert.NotContains(t, snapshot.LLMProviders, "removed-provider")

	path, authoritative := manager.ResolveCLIPath("claudecode")
	assert.True(t, authoritative)
	assert.Equal(t, testCLIPath, path)
	path, authoritative = manager.ResolveCLIPath("codex")
	assert.True(t, authoritative, "after a snapshot an absent runtime authoritatively means PATH")
	assert.Empty(t, path)

	onDisk, err := os.ReadFile(filepath.Join(st.Dir(), "state.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(onDisk), testCLIPath, "absolute CLI paths are execution-only and must not enter state.json")
}

// Given 一份带着 api_key 的快照,When 拉取并应用,Then state.json 里没有
// 那份 key 的任何字节 —— 快照只带元数据,key 从不落盘。
func TestManager_GivenASnapshotThatCarriesAKey_WhenPulling_ThenNoKeyBytesReachStateJSON(t *testing.T) {
	st := loggedInState(t)
	server := serve(t, func() string {
		encoded, _ := json.Marshal(map[string]any{"data": map[string]any{
			"providers": []map[string]any{{
				"provider_key": "provider-1", "name": "Anthropic", "type": "anthropic",
				"base_url": "https://api.example", "api_key": leakedKey, "default_model_key": "model-1",
			}},
		}})
		return string(encoded)
	})
	require.NoError(t, newManager(st, server).Pull(context.Background()))

	require.Contains(t, st.Snapshot().LLMProviders, "provider-1")
	onDisk, err := os.ReadFile(filepath.Join(st.Dir(), "state.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(onDisk), leakedKey)
}

// 本地用 `agentred llm add` 添加的供应商是那台机器上的明确操作:快照整份替换账号供应商时
// 碰不到它,它的 key 照旧在。
func TestManager_GivenALocallyAddedProvider_WhenASnapshotIsApplied_ThenItSurvivesWithItsKey(t *testing.T) {
	st := loggedInState(t)
	require.NoError(t, st.UpsertLocalLLMProvider("local-1", state.LocalLLMProvider{
		LLMProviderMeta: state.LLMProviderMeta{Name: "Ollama", Type: "openai-chat", BaseURL: "http://127.0.0.1:11434"},
		APIKey:          "local-key",
	}))
	server := serve(t, func() string {
		return encodeSnapshot(syncwire.EngineSnapshot{Providers: []syncwire.SnapshotProvider{testProvider("provider-1")}})
	})
	require.NoError(t, newManager(st, server).Pull(context.Background()))

	snapshot := st.Snapshot()
	assert.Contains(t, snapshot.LLMProviders, "provider-1")
	require.Contains(t, snapshot.LocalLLMProviders, "local-1")
	assert.Equal(t, "local-key", snapshot.LocalLLMProviders["local-1"].APIKey)
}

// 引擎配置按 sync_id 寻址,带类型与整份 config;缺席的 sync_id 不是权威空值。
func TestManager_GivenSnapshotWithEngineProfiles_WhenPulling_ThenResolvesTheWholeProfileBySyncID(t *testing.T) {
	st := loggedInState(t)
	cc := profile("eng-cc", "claudecode", syncwire.EngineProfileConfig{
		Sandbox: "read-only", ModelRoutes: json.RawMessage(`{"OPUS":{"providerKey":"p","modelKey":"m"}}`),
	})
	cc.ProviderKey, cc.ModelKey, cc.ReasoningEffort, cc.EnvJSON = "provider-1", "model-1", "high", `{"HTTPS_PROXY":"http://127.0.0.1:7890"}`
	server := serve(t, func() string {
		return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
			cc,
			profile("eng-acp", "acp", syncwire.EngineProfileConfig{ACPCommand: "npx", ACPArgs: []string{"-y", "@agentclientprotocol/codex-acp"}}),
		}})
	})
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))

	got, authoritative := manager.ResolveEngineProfile("eng-cc")
	require.True(t, authoritative)
	assert.Equal(t, "claudecode", got.Type)
	assert.Equal(t, "provider-1", got.ProviderKey)
	assert.Equal(t, "model-1", got.ModelKey)
	assert.Equal(t, "high", got.ReasoningEffort)
	assert.Equal(t, `{"HTTPS_PROXY":"http://127.0.0.1:7890"}`, got.EnvJSON)
	assert.Equal(t, "read-only", got.Sandbox)
	assert.JSONEq(t, `{"OPUS":{"providerKey":"p","modelKey":"m"}}`, string(got.ModelRoutes))

	acp, authoritative := manager.ResolveEngineProfile("eng-acp")
	require.True(t, authoritative)
	assert.Equal(t, "npx", acp.ACPCommand)
	assert.Equal(t, []string{"-y", "@agentclientprotocol/codex-acp"}, acp.ACPArgs)

	_, authoritative = manager.ResolveEngineProfile("eng-absent")
	assert.False(t, authoritative, "an absent entry must not look like an authoritative empty profile")
}

// 快照在多个运行轮次之间共享,消费方改自己手里那份不能反噬下一轮。
func TestManager_GivenProfileWithMutableFields_WhenResolving_ThenReturnsDefensiveCopies(t *testing.T) {
	st := loggedInState(t)
	server := serve(t, func() string {
		return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
			profile("eng-acp", "acp", syncwire.EngineProfileConfig{
				ACPCommand: "npx", ACPArgs: []string{"-y", "acp"},
				ModelRoutes: json.RawMessage(`{"OPUS":{"providerKey":"p","modelKey":"m"}}`),
			}),
		}})
	})
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))

	first, authoritative := manager.ResolveEngineProfile("eng-acp")
	require.True(t, authoritative)
	first.ACPArgs[0] = "tampered"
	first.ModelRoutes[0] = 'X'

	second, authoritative := manager.ResolveEngineProfile("eng-acp")
	require.True(t, authoritative)
	assert.Equal(t, []string{"-y", "acp"}, second.ACPArgs)
	assert.JSONEq(t, `{"OPUS":{"providerKey":"p","modelKey":"m"}}`, string(second.ModelRoutes))
}

// 快照里多出本端不认识的键时,整份快照不能被打挂,已知键照常落地。
func TestManager_GivenSnapshotWithUnknownKeys_WhenPulling_ThenIgnoresThemAndKeepsKnownFields(t *testing.T) {
	st := loggedInState(t)
	server := serve(t, func() string {
		encoded, _ := json.Marshal(map[string]any{"data": map[string]any{
			"unknown_top_level": "ignored",
			"engine_profiles": []map[string]any{{
				"sync_id": "eng-acp", "type": "acp", "future_entry_key": 7,
				"config": map[string]any{"acpCommand": "npx", "futureConfigKey": true},
			}},
		}})
		return string(encoded)
	})
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))

	cfg, authoritative := manager.ResolveEngineProfile("eng-acp")
	require.True(t, authoritative)
	assert.Equal(t, "npx", cfg.ACPCommand)
}

func TestManager_GivenLoggedOutDaemon_WhenResolving_ThenReportsNoAuthoritativeEntry(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	manager := New(Options{State: st})

	_, authoritative := manager.ResolveEngineProfile("eng-acp")
	assert.False(t, authoritative)
	path, authoritative := manager.ResolveCLIPath("claudecode")
	assert.False(t, authoritative, "a paired desktop's own CLI path is left untouched")
	assert.Empty(t, path)
}

func TestManager_GivenSnapshotPullFailure_WhenPullingAgain_ThenKeepsPreviousProvidersAndPaths(t *testing.T) {
	st := loggedInState(t)
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, encodeSnapshot(syncwire.EngineSnapshot{
			Providers: []syncwire.SnapshotProvider{testProvider("provider-1")},
			CLIPaths:  []syncwire.SnapshotCLIPath{{Runtime: "claudecode", CLIPath: testCLIPath}},
		}))
	}))
	t.Cleanup(server.Close)
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))
	before := st.Snapshot().LLMProviders
	fail.Store(true)

	require.Error(t, manager.Pull(context.Background()))
	assert.Equal(t, before, st.Snapshot().LLMProviders)
	path, authoritative := manager.ResolveCLIPath("claudecode")
	assert.True(t, authoritative)
	assert.Equal(t, testCLIPath, path)
}

// 账号信号(sync_version 等)触发 Pull 不由 Manager 自己拨号:账号信号经由 daemon 那条
// 中继连接上的保留通道抵达(relaytransport.SignalChannelID),由 internal/daemon 包的
// serveAccountSignal 消费后直接调 Manager.PullAsync——所以本包没有 websocket 拨号测试。

// Given 快照里有 ACP、Hermes、OpenClaw 与普通 CLI 引擎配置,When 设备情况要列账号引擎,
// Then 只交出有设备事实的三类,按引擎配置自己的类型认、按引擎配置的 sync_id 上报,
// 且每次成功应用快照之后通知一次,设备情况据此重新核对。
func TestManager_GivenProfilesInSnapshot_WhenListingEngines_ThenServiceAndACPEnginesAreKeyedByProfileAndApplyIsAnnounced(t *testing.T) {
	st := loggedInState(t)
	server := serve(t, func() string {
		return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
			profile("eng-acp", "acp", syncwire.EngineProfileConfig{ACPCommand: "gemini", ACPArgs: []string{"--acp"}}),
			profile("eng-hermes", "hermes", syncwire.EngineProfileConfig{HermesURL: "http://hermes.local:8642"}),
			profile("eng-openclaw", "openclaw", syncwire.EngineProfileConfig{OpenClawGatewayURL: "ws://gw.local"}),
			profile("eng-claude", "claudecode", syncwire.EngineProfileConfig{DefaultModel: "opus"}),
			// 类型说了算:一份 claudecode 配置哪怕带着别的类型的键也不是 ACP。
			profile("eng-claude-stray", "claudecode", syncwire.EngineProfileConfig{ACPCommand: "stray"}),
		}})
	})

	var applied atomic.Int32
	manager := New(Options{
		State:       st,
		ServerURL:   func() string { return server.URL },
		AccessToken: func() string { return testAccessToken },
		HTTPClient:  server.Client(),
		OnApplied:   func() { applied.Add(1) },
	})
	assert.Empty(t, manager.Engines(), "快照拉到之前没有账号引擎")

	require.NoError(t, manager.Pull(context.Background()))
	assert.Equal(t, int32(1), applied.Load())
	assert.Equal(t, []devicefacts.Engine{
		{SyncID: "eng-acp", Runtime: "acp", ACPCommand: "gemini"},
		{SyncID: "eng-hermes", Runtime: "hermes", HermesURL: "http://hermes.local:8642"},
		{SyncID: "eng-openclaw", Runtime: "openclaw", OpenClawGatewayURL: "ws://gw.local"},
	}, manager.Engines())
}

// 拉取失败不算一次应用:设备情况不必为一份没变的快照重探。
func TestManager_GivenFailedPull_ThenApplyIsNotAnnounced(t *testing.T) {
	st := loggedInState(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	var applied atomic.Int32
	manager := New(Options{
		State: st, ServerURL: func() string { return server.URL }, AccessToken: func() string { return testAccessToken },
		HTTPClient: server.Client(), OnApplied: func() { applied.Add(1) },
	})
	require.Error(t, manager.Pull(context.Background()))
	assert.Equal(t, int32(0), applied.Load())
}

// Given 快照里有一份引擎配置(带只读沙盒)，When 下一份快照里它被删了，
// Then 已钉住它的会话仍能读到**最后一份**设置（内存里，不落盘），而当前快照解析不到
// 它、设备情况也不上报它 —— 新建的会话不能选到一份已删的配置。
func TestManager_GivenAProfileDeletedFromTheSnapshot_WhenResolvingItForAPinnedSession_ThenTheLastCopySurvivesInMemoryOnly(t *testing.T) {
	st := loggedInState(t)
	current := atomic.Bool{}
	current.Store(true)
	server := serve(t, func() string {
		if !current.Load() {
			return encodeSnapshot(syncwire.EngineSnapshot{})
		}
		return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
			profile("eng-readonly", "codex", syncwire.EngineProfileConfig{Sandbox: "read-only"}),
			profile("eng-acp", "acp", syncwire.EngineProfileConfig{ACPCommand: "npx"}),
		}})
	})
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))
	require.Equal(t, []devicefacts.Engine{{SyncID: "eng-acp", Runtime: "acp", ACPCommand: "npx"}}, manager.Engines())

	current.Store(false)
	require.NoError(t, manager.Pull(context.Background()))

	_, authoritative := manager.ResolveEngineProfile("eng-readonly")
	assert.False(t, authoritative, "一份已删的配置不是当前账号配置")

	last, ok := manager.ResolvePinnedEngineProfile("eng-readonly")
	require.True(t, ok, "已钉住它的会话按最后的设置继续")
	assert.Equal(t, "read-only", last.Sandbox)
	assert.Equal(t, "codex", last.Type)
	acp, ok := manager.ResolvePinnedEngineProfile("eng-acp")
	require.True(t, ok)
	assert.Equal(t, "npx", acp.ACPCommand)
	assert.Empty(t, manager.Engines(), "已删的配置不能出现在设备情况里")

	onDisk, err := os.ReadFile(filepath.Join(st.Dir(), "state.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(onDisk), "read-only", "最后已知副本只在内存里")
	assert.NotContains(t, string(onDisk), "eng-readonly")
}

// Given 一份被删的配置又回来了（设置也改了），When 已钉住的会话再解析它，
// Then 当前这份说了算，旧副本不再被交出去。
func TestManager_GivenADeletedProfileComesBack_WhenResolvingForAPinnedSession_ThenTheCurrentSnapshotWins(t *testing.T) {
	st := loggedInState(t)
	step := atomic.Int32{}
	server := serve(t, func() string {
		switch step.Load() {
		case 0:
			return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
				profile("eng-x", "codex", syncwire.EngineProfileConfig{Sandbox: "read-only"}),
			}})
		case 1:
			return encodeSnapshot(syncwire.EngineSnapshot{})
		default:
			return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
				profile("eng-x", "codex", syncwire.EngineProfileConfig{Sandbox: "workspace-write"}),
			}})
		}
	})
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))
	step.Store(1)
	require.NoError(t, manager.Pull(context.Background()))
	step.Store(2)
	require.NoError(t, manager.Pull(context.Background()))

	got, ok := manager.ResolvePinnedEngineProfile("eng-x")
	require.True(t, ok)
	assert.Equal(t, "workspace-write", got.Sandbox)
}

// Given 一台 daemon 换了账号（或登出），When 已钉住的会话再解析上一账号的配置，
// Then 上一账号的当前配置与最后已知副本一律不交出去。
func TestManager_GivenTheDaemonChangesAccountOrLogsOut_WhenResolving_ThenNeverUsesThePreviousAccountsCopies(t *testing.T) {
	st := loggedInState(t)
	server := serve(t, func() string {
		return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
			profile("eng-x", "codex", syncwire.EngineProfileConfig{Sandbox: "read-only"}),
		}})
	})
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))
	_, ok := manager.ResolveEngineProfile("eng-x")
	require.True(t, ok)

	// 登出:内存里的快照还在,但它已不属于当前账号。
	st.Logout()
	_, authoritative := manager.ResolveEngineProfile("eng-x")
	assert.False(t, authoritative)
	_, pinned := manager.ResolvePinnedEngineProfile("eng-x")
	assert.False(t, pinned)
	assert.Empty(t, manager.Engines())
	_, authoritative = manager.ResolveCLIPath("codex")
	assert.False(t, authoritative, "登出后不拿上一账号的设备设置")

	// 重新登录到另一个账号:下一份快照落地前,上一账号的副本仍然不能用。
	st.Login("account-2", state.AccountCredential{AccessToken: testAccessToken})
	_, authoritative = manager.ResolveEngineProfile("eng-x")
	assert.False(t, authoritative)
	_, pinned = manager.ResolvePinnedEngineProfile("eng-x")
	assert.False(t, pinned)
}

// 换到另一个账号（账号 id 或 server 任一不同）并拉到新快照之后，上一账号的配置——当时
// 还在快照里的与已经被删的——都不能经「最后副本」交出去。账号 id 是各 server 自己的
// 用户编号，两台 server 上都可能是 1。
func TestManager_GivenANewAccountsSnapshot_ThenThePreviousAccountsProfilesAreGone(t *testing.T) {
	for name, next := range map[string]struct{ account, serverURL string }{
		"another account":                       {"account-2", "https://one.example"},
		"the same account id on another server": {"account-1", "https://two.example"},
	} {
		t.Run(name, func(t *testing.T) {
			st := loggedInState(t)
			login := func(account, serverURL string) {
				st.Login(account, state.AccountCredential{AccessToken: testAccessToken})
				st.Mutate(func(s *state.State) { s.AccountServerURL = serverURL })
			}
			login("account-1", "https://one.example")
			step := atomic.Int32{}
			server := serve(t, func() string {
				switch step.Load() {
				case 0:
					return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
						profile("eng-current", "codex", syncwire.EngineProfileConfig{Sandbox: "read-only"}),
						profile("eng-deleted", "codex", syncwire.EngineProfileConfig{Sandbox: "read-only"}),
					}})
				case 1:
					return encodeSnapshot(syncwire.EngineSnapshot{EngineProfiles: []syncwire.SnapshotEngineProfile{
						profile("eng-current", "codex", syncwire.EngineProfileConfig{Sandbox: "read-only"}),
					}})
				default:
					return encodeSnapshot(syncwire.EngineSnapshot{})
				}
			})
			manager := newManager(st, server)
			require.NoError(t, manager.Pull(context.Background()))
			step.Store(1)
			require.NoError(t, manager.Pull(context.Background()))
			_, ok := manager.ResolvePinnedEngineProfile("eng-deleted")
			require.True(t, ok)

			login(next.account, next.serverURL)
			for _, id := range []string{"eng-current", "eng-deleted"} {
				_, ok := manager.ResolvePinnedEngineProfile(id)
				assert.False(t, ok, "%s before the new snapshot", id)
			}
			step.Store(2)
			require.NoError(t, manager.Pull(context.Background()))
			for _, id := range []string{"eng-current", "eng-deleted"} {
				_, ok := manager.ResolvePinnedEngineProfile(id)
				assert.False(t, ok, "%s after the new snapshot", id)
			}
		})
	}
}

// 请求还在路上账号就换了：这份应答属于上一个账号，内存和 state 里一样都不能写。
func TestManager_GivenTheAccountChangesWhileAPullIsInFlight_ThenItsAnswerIsDropped(t *testing.T) {
	st := loggedInState(t)
	server := serve(t, func() string {
		st.Login("account-2", state.AccountCredential{AccessToken: testAccessToken})
		return encodeSnapshot(syncwire.EngineSnapshot{
			Providers:      []syncwire.SnapshotProvider{{ProviderKey: "pk-old", Name: "Old account"}},
			EngineProfiles: []syncwire.SnapshotEngineProfile{profile("eng-old", "codex", syncwire.EngineProfileConfig{})},
		})
	})
	manager := newManager(st, server)

	require.Error(t, manager.Pull(context.Background()))
	_, ok := manager.ResolveEngineProfile("eng-old")
	assert.False(t, ok)
	_, ok = manager.ResolvePinnedEngineProfile("eng-old")
	assert.False(t, ok)
	assert.NotContains(t, st.Snapshot().LLMProviders, "pk-old")
}

// Given 快照带成员一节（生效的引擎配置与覆盖），When 拉取后按成员同步标识查，Then 交回那名
// 成员；下一份快照改了覆盖或删了成员，查到的就是新的那份 —— 成员数据只随快照换，不另存。
func TestManager_GivenSnapshotWithMembers_WhenPullingAgain_ThenResolvesTheLatestMemberSection(t *testing.T) {
	st := loggedInState(t)
	effort := "high"
	members := func() []syncwire.SnapshotMember {
		return []syncwire.SnapshotMember{{
			SyncID: "agent-1", EngineProfileSyncID: "eng-1",
			MemberOverride: syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{
					Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "pk", ModelKey: "mk-member",
				},
				ReasoningEffort: effort,
			},
		}}
	}
	withMembers := true
	server := serve(t, func() string {
		snapshot := syncwire.EngineSnapshot{}
		if withMembers {
			snapshot.Members = members()
		}
		return encodeSnapshot(snapshot)
	})
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))

	got, ok := manager.ResolveMember("agent-1")
	require.True(t, ok)
	assert.Equal(t, "eng-1", got.EngineProfileSyncID)
	require.NotNil(t, got.Override.Model)
	assert.Equal(t, "mk-member", got.Override.Model.ModelKey)
	assert.Equal(t, "high", got.Override.ReasoningEffort)
	got.Override.Model.ModelKey = "tampered"
	again, ok := manager.ResolveMember("agent-1")
	require.True(t, ok)
	assert.Equal(t, "mk-member", again.Override.Model.ModelKey, "the stored member is never aliased by a caller")

	_, ok = manager.ResolveMember("agent-absent")
	assert.False(t, ok)

	effort = "low"
	require.NoError(t, manager.Pull(context.Background()))
	got, ok = manager.ResolveMember("agent-1")
	require.True(t, ok)
	assert.Equal(t, "low", got.Override.ReasoningEffort, "the next snapshot's override replaces the previous one")

	withMembers = false
	require.NoError(t, manager.Pull(context.Background()))
	_, ok = manager.ResolveMember("agent-1")
	assert.False(t, ok, "a member gone from the snapshot is gone, with no last copy kept")
}

func TestManager_GivenLoggedOutDaemon_WhenResolvingAMember_ThenNoneIsFound(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	manager := New(Options{State: st})

	_, ok := manager.ResolveMember("agent-1")
	assert.False(t, ok)
	_, ok = manager.ResolveMember("")
	assert.False(t, ok)
}
