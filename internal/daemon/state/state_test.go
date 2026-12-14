package state

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupStateTest(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func TestStateLoadSave(t *testing.T) {
	convey.Convey("Load/Save state.json", t, func() {
		dir := setupStateTest(t)

		convey.Convey("when state.json absent, Load returns default + writes file", func() {
			st, err := Load(dir)
			require.NoError(t, err)
			assert.NotEmpty(t, st.DaemonInstanceUUID)
			assert.Equal(t, 1, st.SchemaVersion)
			_, err = os.Stat(filepath.Join(dir, "state.json"))
			assert.NoError(t, err)
		})

		convey.Convey("when state.json present, Load reuses persisted UUID", func() {
			st1, _ := Load(dir)
			uuid1 := st1.DaemonInstanceUUID
			st2, err := Load(dir)
			require.NoError(t, err)
			assert.Equal(t, uuid1, st2.DaemonInstanceUUID,
				"daemonInstanceUUID must be stable across boots")
		})

		convey.Convey("Save writes atomically and is readable back", func() {
			st, _ := Load(dir)
			st.Mutate(func(s *State) {
				s.PairedPeers["sha256:x"] = PairedPeer{
					DeviceName: "foo", DeviceToken: "t", PairedAt: 1, LastSeenAt: 1,
				}
			})
			require.NoError(t, st.Save())

			st2, _ := Load(dir)
			peer, ok := st2.PairedPeers["sha256:x"]
			require.True(t, ok)
			assert.Equal(t, "foo", peer.DeviceName)
		})

		convey.Convey("Schema version mismatch is an error (no auto-migrate)", func() {
			path := filepath.Join(dir, "state.json")
			require.NoError(t, os.WriteFile(path, []byte(`{"schemaVersion":99}`), 0o600))
			_, err := Load(dir)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "schemaVersion")
		})

		convey.Convey("Concurrent Mutate calls are race-free", func() {
			st, _ := Load(dir)
			var wg sync.WaitGroup
			for i := 0; i < 100; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					st.Mutate(func(s *State) {
						s.LLMProviders[string(rune('a'+i%26))] = LLMProviderMeta{Name: "x"}
					})
				}(i)
			}
			wg.Wait()
			assert.NotEmpty(t, st.LLMProviders)
		})

		convey.Convey("Atomic write: partial write does not corrupt", func() {
			st, _ := Load(dir)
			require.NoError(t, st.Save())
			info, err := os.Stat(filepath.Join(dir, "state.json"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		})

		convey.Convey("Given a complete engine snapshot, replacing providers deletes absent keys and persists the new catalog", func() {
			st, _ := Load(dir)
			st.Mutate(func(s *State) {
				s.LLMProviders["removed"] = LLMProviderMeta{Name: "old"}
			})
			require.NoError(t, st.Save())

			replacement := map[string]LLMProviderMeta{
				"provider-1": {
					Name: "Anthropic", Type: "anthropic", BaseURL: "https://api.example",
					DefaultModelKey: "model-1",
					Models:          []LLMModelMeta{{ModelKey: "model-1", ModelID: "claude-1", Name: "Claude", Enabled: true}},
				},
			}
			require.NoError(t, st.ReplaceLLMProviders(st.AccountConnection(), replacement))

			assert.Equal(t, replacement, st.Snapshot().LLMProviders)
			reloaded, err := Load(dir)
			require.NoError(t, err)
			assert.Equal(t, replacement, reloaded.LLMProviders)
			assert.NotContains(t, reloaded.LLMProviders, "removed")
		})

		convey.Convey("Given state.json cannot be replaced, replacing providers keeps the previous in-memory and on-disk map", func() {
			st, _ := Load(dir)
			previous := map[string]LLMProviderMeta{"provider-old": {Name: "Old"}}
			st.Mutate(func(s *State) { s.LLMProviders = previous })
			require.NoError(t, st.Save())
			require.NoError(t, os.Mkdir(filepath.Join(dir, "state.json.tmp"), 0o700))

			err := st.ReplaceLLMProviders(st.AccountConnection(), map[string]LLMProviderMeta{"provider-new": {Name: "New"}})
			require.Error(t, err)
			assert.Equal(t, previous, st.Snapshot().LLMProviders)

			reloaded, loadErr := Load(dir)
			require.NoError(t, loadErr)
			assert.Equal(t, previous, reloaded.LLMProviders)
		})

		// `agentred login` 是另一个进程：它把凭据写进 state.json 就退出。运行中的
		// daemon 手里是启动时读到的内存副本，不重新读盘就永远看不到自己已登录。
		convey.Convey("AdoptLoginFromDisk picks up a claim written by another process", func() {
			st, _ := Load(dir)
			require.NoError(t, st.Save())
			require.False(t, st.IsLoggedIn())

			// 另一个进程完成登录。
			other, _ := Load(dir)
			other.Mutate(func(s *State) { s.AccountServerURL = "https://server.example" })
			other.Login("42", AccountCredential{DeviceID: 7, AccessToken: "at", RefreshToken: "rt"})
			require.NoError(t, other.Save())

			adopted, err := st.AdoptLoginFromDisk()
			require.NoError(t, err)
			assert.True(t, adopted, "登录是新出现的，应报告已采纳")
			assert.True(t, st.IsLoggedIn())

			snap := st.Snapshot()
			assert.Equal(t, "42", snap.AccountID)
			assert.Equal(t, "https://server.example", snap.AccountServerURL)
			assert.Equal(t, "at", snap.Credential.AccessToken)
			assert.Equal(t, "rt", snap.Credential.RefreshToken)
			assert.Equal(t, int64(7), snap.Credential.DeviceID)
		})

		convey.Convey("AdoptLoginFromDisk leaves an already-claimed state alone", func() {
			st, _ := Load(dir)
			st.Login("mine", AccountCredential{AccessToken: "mine-at"})
			require.NoError(t, st.Save())

			// 盘上换成了另一个账号（例如 logout + 重新登录留下的残留）。
			other, _ := Load(dir)
			other.Login("theirs", AccountCredential{AccessToken: "theirs-at"})
			require.NoError(t, other.Save())

			adopted, err := st.AdoptLoginFromDisk()
			require.NoError(t, err)
			assert.False(t, adopted, "已登录时不读盘、不覆盖内存里那份")
			assert.Equal(t, "mine", st.Snapshot().AccountID)
			assert.Equal(t, "mine-at", st.Snapshot().Credential.AccessToken)
		})

		convey.Convey("AdoptLoginFromDisk reports no login when disk is still logged out", func() {
			st, _ := Load(dir)
			require.NoError(t, st.Save())
			adopted, err := st.AdoptLoginFromDisk()
			require.NoError(t, err)
			assert.False(t, adopted)
			assert.False(t, st.IsLoggedIn())
		})

		convey.Convey("Snapshot returns an independent copy of maps", func() {
			st, _ := Load(dir)
			st.Mutate(func(s *State) {
				s.LLMProviders["a"] = LLMProviderMeta{Name: "orig"}
			})
			snap := st.Snapshot()
			snap.LLMProviders["a"] = LLMProviderMeta{Name: "changed"}
			// Live state unchanged.
			assert.Equal(t, "orig", st.LLMProviders["a"].Name)
		})
	})
}

// 本版不认识的字段(手改、别的工具写的、旧文件带来的)不影响读取,也不进内存:Load 不为
// 它们写盘,磁盘上的内容原样留着,等到下一次写盘才随整份重写消失。账号供应商条目里的
// apiKey 也只是这样一个字段:读不进来,自然也用不了、给不出去。
func TestLoad_GivenUnknownFields_WhenLoaded_ThenTheyAreIgnoredAndLeaveTheDiskOnlyWithTheNextSave(t *testing.T) {
	dir := setupStateTest(t)
	path := filepath.Join(dir, "state.json")
	const accountKey = "sk-made-up-account-key"
	original := `{"schemaVersion":1,"daemonInstanceUUID":"uuid-1","accountServerURL":"https://a.example",` +
		`"listen":{"lanHost":"127.0.0.1","lanPort":7001},"pairedPeers":{"sha256:desk":{"deviceName":"mac","deviceToken":"t"}},` +
		`"llmProviders":{"p1":{"name":"Anthropic","type":"anthropic","baseURL":"https://api.example",` +
		`"apiKey":"` + accountKey + `","defaultModelKey":"m1","updatedAt":1}},` +
		`"localLlmProviders":{"local-1":{"name":"Ollama","apiKey":"local-key"}},"preferences":{"logLevel":"warn"},` +
		`"accountId":"42","credential":{"deviceId":7,"accessToken":"at","refreshToken":"rt"},` +
		`"unknownList":["x"],"unknownNumber":1700}`
	require.NoError(t, os.WriteFile(path, []byte(original), 0o600))

	st, err := Load(dir)
	require.NoError(t, err)

	assert.Equal(t, original, readStateFile(t, dir), "Load must not rewrite an existing state.json")
	snap := st.Snapshot()
	inMemory, err := json.Marshal(snap)
	require.NoError(t, err)
	assert.NotContains(t, string(inMemory), accountKey)
	entry, ok := snap.LookupProvider("p1")
	require.True(t, ok)
	assert.Equal(t, ProviderEntry{LLMProviderMeta: LLMProviderMeta{
		Name: "Anthropic", Type: "anthropic", BaseURL: "https://api.example", DefaultModelKey: "m1", UpdatedAt: 1,
	}}, entry)

	require.NoError(t, st.Save())
	saved := readStateFile(t, dir)
	var onDisk map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(saved), &onDisk))
	assert.NotContains(t, onDisk, "unknownList")
	assert.NotContains(t, onDisk, "unknownNumber")
	assert.NotContains(t, saved, accountKey)

	reloaded, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, snap, reloaded.Snapshot(), "known fields survive the rewrite")
	assert.Equal(t, "local-key", reloaded.Snapshot().LocalLLMProviders["local-1"].APIKey)
	assert.Equal(t, "at", reloaded.Snapshot().Credential.AccessToken)
	assert.Equal(t, 7001, reloaded.Snapshot().Listen.LanPort)
}

// 读不懂的 state.json 报错返回,不覆盖也不删:里面可能还有用户要抢救的内容。报错里不带
// 文件内容。
func TestLoad_GivenAnUnusableStateFile_WhenLoaded_ThenItFailsWithoutTouchingTheFile(t *testing.T) {
	for name, content := range map[string]string{
		"truncated":      `{"schemaVersion":1,"llmProviders":{"p1":{"apiKey":"sk-made-up-account-key"`,
		"wrong type":     `{"schemaVersion":1,"llmProviders":"sk-made-up-account-key"}`,
		"another schema": `{"schemaVersion":99,"llmProviders":{"p1":{"apiKey":"sk-made-up-account-key"}}}`,
		"empty file":     ``,
	} {
		t.Run(name, func(t *testing.T) {
			dir := setupStateTest(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "state.json"), []byte(content), 0o600))

			_, err := Load(dir)

			require.Error(t, err)
			assert.NotContains(t, err.Error(), "sk-made-up-account-key")
			assert.Equal(t, content, readStateFile(t, dir))
		})
	}
}

// 手改时删掉的表读回来也要能直接写入:调用方(配对、账号快照)不先判空。
func TestLoad_GivenTheMapsAreMissing_WhenLoaded_ThenTheyCanBeWritten(t *testing.T) {
	dir := setupStateTest(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"schemaVersion":1,"pairedPeers":null}`), 0o600))

	st, err := Load(dir)

	require.NoError(t, err)
	assert.NotNil(t, st.PairedPeers)
	assert.NotNil(t, st.LLMProviders)
}

func readStateFile(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "state.json")) //nolint:gosec // G304: dir 是用例自己的临时目录。
	require.NoError(t, err)
	return string(b)
}

// ── Logout 的语义：留下什么，而不是删掉什么 ────────────────────────────────
//
// 老写法逐个列举要清的字段，于是**新加的账号绑定字段默认被留下**——accountServerURL
// 就是这么漏掉的（登录时由 login 写入，logout 从没清过），llmProviders 也是
// （enginesnapshot 从账号拉下来的整份供应商元数据）。
//
// 这个用例把判据倒过来：只有下面这份「与账号无关的本机状态」允许存活，其余一律
// 归零。往 State 上加字段时，它会逼着你在这里表态——默认答案是「跟着登录一起走」。
func TestLogout_KeepsOnlyMachineLocalState(t *testing.T) {
	survives := map[string]bool{
		"SchemaVersion":      true, // 结构版本，与账号无关
		"DaemonInstanceUUID": true, // 这台机器的身份，LAN 配对的指纹由它派生
		"Listen":             true, // 运行时监听配置
		"PairedPeers":        true, // LAN 配对：R19 说 logout 回到「只有配对」的状态
		"Preferences":        true, // 本机偏好（日志级别、配对码 TTL…）
		// 用 `agentred llm add` 在这台机器上加的供应商：用户在这台机器上的明确操作，
		// 不来自账号，也不随账号走（规格「agentred：按需租用」最后一条）。
		"LocalLLMProviders": true,
	}

	before := fullyPopulatedState(t)
	st := fullyPopulatedState(t)
	st.Logout()

	value := reflect.ValueOf(st).Elem()
	for i := 0; i < value.NumField(); i++ {
		field := value.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		got := value.Field(i).Interface()
		if survives[field.Name] {
			assert.Equal(t, reflect.ValueOf(before).Elem().Field(i).Interface(), got,
				"%s 是本机状态，logout 不该动它", field.Name)
			continue
		}
		assert.True(t, carriesNothing(value.Field(i)),
			"%s 没有被 logout 清掉。它要么是账号绑定的（那就该清），要么是本机状态"+
				"（那就把它加进上面的 survives 并说明理由）——不要默认留下", field.Name)
	}
}

// 两个具体的回归点，单独守一次：它们是这次真的漏掉的两个字段。
func TestLogout_ClearsTheAccountServerURLAndItsProviderSnapshot(t *testing.T) {
	convey.Convey("logout leaves no trace of the account the daemon just left", t, func() {
		st := fullyPopulatedState(t)
		st.Logout()

		convey.Convey("the account server address goes with the claim", func() {
			// 留着它，`run` 的持久化回退会在 logout 之后把 daemon 又指回旧 server。
			assert.Empty(t, st.AccountServerURL)
		})
		convey.Convey("so does the provider snapshot pulled from that account", func() {
			// enginesnapshot 从账号拉下来的供应商元数据：一台已经离开账号的机器上
			// 不该留着上一个账号的配置（R19）。
			assert.Empty(t, st.LLMProviders)
		})
		convey.Convey("but the LAN pairings stay: logout returns to the pairing-only state", func() {
			assert.Len(t, st.PairedPeers, 1)
		})
	})
}

// carriesNothing 判「这个字段不带任何内容」。map / slice 看长度而不是零值：清空后的
// 表要保持非 nil（Load 保证这一条，daemon 侧的写入方直接往里赋值），非 nil 的空表
// 不是零值，却确实什么都没带。
func carriesNothing(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Map, reflect.Slice:
		return v.Len() == 0
	default:
		return v.IsZero()
	}
}

// fullyPopulatedState 造一份**每个字段都非零**的 state：这样「清掉了」与「本来就是
// 零值」不会混为一谈。
func fullyPopulatedState(t *testing.T) *State {
	t.Helper()
	st, err := Load(t.TempDir())
	require.NoError(t, err)
	st.Mutate(func(s *State) {
		s.SchemaVersion = CurrentSchemaVersion
		s.DaemonInstanceUUID = "uuid-1"
		s.AccountServerURL = "https://a.example"
		s.Listen = ListenPrefs{LanHost: "0.0.0.0", LanPort: 7456}
		s.PairedPeers = map[string]PairedPeer{"desktop": {DeviceName: "mac", DeviceToken: "t"}}
		s.LLMProviders = map[string]LLMProviderMeta{"p": {Name: "OpenAI"}}
		s.LocalLLMProviders = map[string]LocalLLMProvider{"local": {LLMProviderMeta: LLMProviderMeta{Name: "Ollama"}, APIKey: "local-key"}}
		s.Preferences = Preferences{LogLevel: "info", LogRotateMB: 50}
		s.AccountID = "account-a"
		s.Credential = AccountCredential{DeviceID: 1, AccessToken: "a", RefreshToken: "r"}
		s.DirectCredentials = map[string]DirectCredential{"sha256:desk": {Credential: "c", AccountID: "account-a"}}
		s.BackendCredentials = map[string]string{"agentre.openclaw.backend.sync-1.token": "gateway-token"}
		s.HermesIdentities = map[string]HermesIdentity{"http://127.0.0.1:9119": {Provider: "basic", UserID: "7"}}
	})
	return st
}

// ── 本地直连凭据:按桌面端指纹记账,记下签发时的账号 ─────────────────────────

// D3:第一次为一台桌面端确保凭据时,记下候选值与账号并**原子落盘** —— daemon 重启后
// 桌面端手里那一张必须仍然认得,而写不下来的凭据不该被发出去。
func TestState_EnsureDirectCredential_GivenTheDesktopHoldsNone_WhenEnsured_ThenRecordsTheCandidateUnderTheAccountOnDisk(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)
	st.Login("account-a", AccountCredential{AccessToken: "at"})

	credential, issued, err := st.EnsureDirectCredential("sha256:desk", "account-a", "candidate-1")

	require.NoError(t, err)
	assert.True(t, issued)
	assert.Equal(t, "candidate-1", credential)
	reloaded, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, map[string]DirectCredential{"sha256:desk": {Credential: "candidate-1", AccountID: "account-a"}},
		reloaded.Snapshot().DirectCredentials)
	info, err := os.Stat(filepath.Join(dir, "state.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "state.json holds credentials and stays owner-only")
}

// D4:同一台桌面端再次握手沿用已有那一张,候选值被丢弃。
func TestState_EnsureDirectCredential_GivenTheDesktopAlreadyHoldsOne_WhenEnsuredAgain_ThenReturnsTheExistingOne(t *testing.T) {
	st, err := Load(setupStateTest(t))
	require.NoError(t, err)
	st.Login("account-a", AccountCredential{AccessToken: "at"})
	_, _, err = st.EnsureDirectCredential("sha256:desk", "account-a", "candidate-1")
	require.NoError(t, err)

	credential, issued, err := st.EnsureDirectCredential("sha256:desk", "account-a", "candidate-2")

	require.NoError(t, err)
	assert.False(t, issued)
	assert.Equal(t, "candidate-1", credential)
}

// 记在别的账号名下的那一张对当前账号不算「已有」:它在 auth.direct 上本来就会被拒。
func TestState_EnsureDirectCredential_GivenTheRecordIsUnderAnotherAccount_WhenEnsured_ThenReplacesIt(t *testing.T) {
	st, err := Load(setupStateTest(t))
	require.NoError(t, err)
	st.Login("account-a", AccountCredential{AccessToken: "at"})
	st.Mutate(func(s *State) {
		s.DirectCredentials = map[string]DirectCredential{"sha256:desk": {Credential: "stale", AccountID: "account-z"}}
	})

	credential, issued, err := st.EnsureDirectCredential("sha256:desk", "account-a", "candidate-1")

	require.NoError(t, err)
	assert.True(t, issued)
	assert.Equal(t, "candidate-1", credential)
	assert.Equal(t, DirectCredential{Credential: "candidate-1", AccountID: "account-a"}, st.Snapshot().DirectCredentials["sha256:desk"])
}

// 核验与记账之间 daemon 可能已经离开了那个账号:此时一张都不记,免得登出后留下残余。
func TestState_EnsureDirectCredential_GivenTheStateNoLongerBelongsToThatAccount_WhenEnsured_ThenRecordsNothing(t *testing.T) {
	for name, login := range map[string]string{"logged out": "", "another account": "account-b"} {
		t.Run(name, func(t *testing.T) {
			st, err := Load(setupStateTest(t))
			require.NoError(t, err)
			if login != "" {
				st.Login(login, AccountCredential{AccessToken: "at"})
			}

			_, _, err = st.EnsureDirectCredential("sha256:desk", "account-a", "candidate-1")

			require.Error(t, err)
			assert.Empty(t, st.Snapshot().DirectCredentials)
		})
	}
}

// 按桌面端指纹删:只删点名的那几台,并落盘。
func TestState_DeleteDirectCredentials_GivenSeveralDesktops_WhenSomeAreDeleted_ThenOnlyThoseAreGoneOnDisk(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)
	st.Login("account-a", AccountCredential{AccessToken: "at"})
	for _, fingerprint := range []string{"sha256:desk-1", "sha256:desk-2", "sha256:desk-3"} {
		_, _, err := st.EnsureDirectCredential(fingerprint, "account-a", "credential-"+fingerprint)
		require.NoError(t, err)
	}

	require.NoError(t, st.DeleteDirectCredentials("sha256:desk-1", "sha256:desk-3", "sha256:unknown"))

	reloaded, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, map[string]DirectCredential{"sha256:desk-2": {Credential: "credential-sha256:desk-2", AccountID: "account-a"}}, //nolint:gosec // G101: 这是本用例造出来的凭据字面量,不是真凭据。
		reloaded.Snapshot().DirectCredentials)
}

// Snapshot 是只读数据袋:改它手里的表不得改到活的状态。
func TestState_Snapshot_GivenDirectCredentials_WhenTheSnapshotIsMutated_ThenTheLiveStateIsUntouched(t *testing.T) {
	st, err := Load(setupStateTest(t))
	require.NoError(t, err)
	st.Login("account-a", AccountCredential{AccessToken: "at"})
	_, _, err = st.EnsureDirectCredential("sha256:desk", "account-a", "candidate-1")
	require.NoError(t, err)

	snapshot := st.Snapshot()
	delete(snapshot.DirectCredentials, "sha256:desk")

	assert.Contains(t, st.Snapshot().DirectCredentials, "sha256:desk")
}

// ── 设备本地后端凭据:按槽位存在 state.json,属于账号的后端,logout 一并清掉 ─────────

// 写入的凭据必须落盘:agentred 重启后 Hermes 登录与 OpenClaw token 都还在。
func TestState_SetBackendCredential_GivenASecret_WhenSet_ThenItIsReadableAfterReload(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)

	require.NoError(t, st.SetBackendCredential("agentre.openclaw.backend.sync-1.token", "gateway-token"))

	reloaded, err := Load(dir)
	require.NoError(t, err)
	secret, ok := reloaded.BackendCredential("agentre.openclaw.backend.sync-1.token")
	assert.True(t, ok)
	assert.Equal(t, "gateway-token", secret)
	_, ok = reloaded.BackendCredential("agentre.openclaw.backend.sync-2.token")
	assert.False(t, ok, "别的槽位不能读出这份凭据")
}

// 删掉的槽位落盘后也不在;删一个不存在的槽位不是错误。
func TestState_DeleteBackendCredential_GivenAStoredSecret_WhenDeleted_ThenItIsGoneOnDisk(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)
	require.NoError(t, st.SetBackendCredential("slot-a", "secret-a"))
	require.NoError(t, st.SetBackendCredential("slot-b", "secret-b"))

	require.NoError(t, st.DeleteBackendCredential("slot-a"))
	require.NoError(t, st.DeleteBackendCredential("slot-unknown"))

	reloaded, err := Load(dir)
	require.NoError(t, err)
	_, ok := reloaded.BackendCredential("slot-a")
	assert.False(t, ok)
	secret, ok := reloaded.BackendCredential("slot-b")
	assert.True(t, ok)
	assert.Equal(t, "secret-b", secret)
}

// 写盘失败时内存不能先变:否则这一刻报「已保存」,重启后却读不到。
func TestState_SetBackendCredential_GivenTheWriteFails_ThenMemoryIsUnchanged(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "state.json.tmp"), 0o700))

	require.Error(t, st.SetBackendCredential("slot-a", "secret-a"))

	_, ok := st.BackendCredential("slot-a")
	assert.False(t, ok)
}

// Hermes 登录的展示身份(provider / userId)按规范化 URL 记,登出即删。
func TestState_HermesIdentity_GivenALogin_WhenRecordedAndForgotten_ThenDiskFollows(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)

	require.NoError(t, st.SetHermesIdentity("http://127.0.0.1:9119", HermesIdentity{Provider: "basic", UserID: "7"}))
	reloaded, err := Load(dir)
	require.NoError(t, err)
	identity, ok := reloaded.HermesIdentity("http://127.0.0.1:9119")
	assert.True(t, ok)
	assert.Equal(t, HermesIdentity{Provider: "basic", UserID: "7"}, identity)

	require.NoError(t, st.DeleteHermesIdentity("http://127.0.0.1:9119"))
	reloaded, err = Load(dir)
	require.NoError(t, err)
	_, ok = reloaded.HermesIdentity("http://127.0.0.1:9119")
	assert.False(t, ok)
}

// 后端凭据属于该账号的后端:离开账号的机器上不留上一个账号的 Gateway token 与 Hermes 登录。
func TestLogout_ClearsBackendCredentials(t *testing.T) {
	st := fullyPopulatedState(t)

	st.Logout()

	assert.Empty(t, st.Snapshot().BackendCredentials)
	assert.Empty(t, st.Snapshot().HermesIdentities)
}

// Snapshot 的凭据表是拷贝:改它不得改到活的状态。
func TestState_Snapshot_GivenBackendCredentials_WhenTheSnapshotIsMutated_ThenTheLiveStateIsUntouched(t *testing.T) {
	st := fullyPopulatedState(t)

	snapshot := st.Snapshot()
	delete(snapshot.BackendCredentials, "agentre.openclaw.backend.sync-1.token")
	delete(snapshot.HermesIdentities, "http://127.0.0.1:9119")

	assert.Contains(t, st.Snapshot().BackendCredentials, "agentre.openclaw.backend.sync-1.token")
	assert.Contains(t, st.Snapshot().HermesIdentities, "http://127.0.0.1:9119")
}

// ── 供应商 key 不落盘:快照只有元数据,本地添加的供应商自成一节 ───────────────

// 账号供应商的 key 不落盘:写进 state.json 的账号供应商条目(连同它的模型)只有下面这些
// 非敏感字段。给这两个结构加字段时,这里会逼着你确认它不是 key。
func TestReplaceLLMProviders_GivenEveryFieldIsSet_WhenPersisted_ThenEntriesCarryOnlyMetadataFields(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)
	var provider LLMProviderMeta
	var model LLMModelMeta
	fillFields(t, &model)
	fillFields(t, &provider)
	provider.Models = []LLMModelMeta{model}
	require.NoError(t, st.ReplaceLLMProviders(st.AccountConnection(), map[string]LLMProviderMeta{"p1": provider}))

	var onDisk struct {
		LLMProviders map[string]map[string]any `json:"llmProviders"`
	}
	require.NoError(t, json.Unmarshal([]byte(readStateFile(t, dir)), &onDisk))
	entry := onDisk.LLMProviders["p1"]
	assert.ElementsMatch(t, []string{
		"name", "type", "baseURL", "model", "modelRoutes", "defaultModelKey", "models", "updatedAt",
	}, slices.Collect(maps.Keys(entry)), "an account provider on disk carries metadata only, never a key")
	models, ok := entry["models"].([]any)
	require.True(t, ok)
	require.Len(t, models, 1)
	modelEntry, ok := models[0].(map[string]any)
	require.True(t, ok)
	assert.ElementsMatch(t, []string{
		"modelKey", "modelId", "name", "enabled", "contextWindow", "maxOutput", "textOnly",
	}, slices.Collect(maps.Keys(modelEntry)), "an account model on disk carries metadata only, never a key")
}

// fillFields 把结构体的每个导出字段都填成非零值,让 omitempty 藏不住任何一个。
func fillFields(t *testing.T, target any) {
	t.Helper()
	value := reflect.ValueOf(target).Elem()
	for i := range value.NumField() {
		field := value.Field(i)
		if !field.CanSet() {
			continue
		}
		switch field.Kind() {
		case reflect.String:
			field.SetString("set")
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Int, reflect.Int64:
			field.SetInt(1)
		case reflect.Pointer:
			field.Set(reflect.New(field.Type().Elem()))
		case reflect.Map:
			field.Set(reflect.MakeMap(field.Type()))
			field.SetMapIndex(reflect.ValueOf("set"), reflect.ValueOf("set"))
		case reflect.Slice:
			field.Set(reflect.MakeSlice(field.Type(), 1, 1))
		default:
			t.Fatalf("fillFields: teach it about %s (%s)", value.Type().Field(i).Name, field.Kind())
		}
	}
}

// 本地添加的供应商带着自己的 key 落盘、重启后还在;快照整份替换账号供应商时不碰它。
func TestLocalLLMProviders_GivenAnUpsert_WhenReloadedAndSnapshotReplaced_ThenTheyKeepTheirKey(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)
	local := LocalLLMProvider{LLMProviderMeta: LLMProviderMeta{Name: "Ollama", Type: "openai-chat", BaseURL: "http://127.0.0.1:11434"}, APIKey: "local-key"}
	require.NoError(t, st.UpsertLocalLLMProvider("local-1", local))
	require.NoError(t, st.ReplaceLLMProviders(st.AccountConnection(), map[string]LLMProviderMeta{"p1": {Name: "Anthropic"}}))

	reloaded, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, local, reloaded.Snapshot().LocalLLMProviders["local-1"])
	assert.Contains(t, reloaded.Snapshot().LLMProviders, "p1")

	require.NoError(t, reloaded.DeleteLocalLLMProvider("local-1"))
	assert.NotContains(t, reloaded.Snapshot().LocalLLMProviders, "local-1")
	again, err := Load(dir)
	require.NoError(t, err)
	assert.NotContains(t, again.Snapshot().LocalLLMProviders, "local-1")
}

// 查一个供应商时本地添加的优先(它自带 key);账号供应商只有元数据,key 要另去租。
func TestLookupProvider_GivenLocalAndAccountProviders_ThenLocalCarriesItsKeyAndAccountDoesNot(t *testing.T) {
	st, err := Load(setupStateTest(t))
	require.NoError(t, err)
	require.NoError(t, st.UpsertLocalLLMProvider("local-1", LocalLLMProvider{LLMProviderMeta: LLMProviderMeta{Name: "Ollama"}, APIKey: "local-key"}))
	require.NoError(t, st.ReplaceLLMProviders(st.AccountConnection(), map[string]LLMProviderMeta{"p1": {Name: "Anthropic"}}))
	snap := st.Snapshot()

	local, ok := snap.LookupProvider("local-1")
	require.True(t, ok)
	assert.True(t, local.Local)
	assert.Equal(t, "local-key", local.APIKey)

	account, ok := snap.LookupProvider("p1")
	require.True(t, ok)
	assert.False(t, account.Local)
	assert.Empty(t, account.APIKey)
	assert.Equal(t, "Anthropic", account.Name)

	_, ok = snap.LookupProvider("absent")
	assert.False(t, ok)
}

// ── 账号连接与账号供应商元数据 ───────────────────────────────────────────────

// 账号连接随登出、登录（哪怕同一个账号）、换 server 与采纳盘上的登录而变；刷新凭据、写盘不变。
func TestState_AccountConnection_ChangesWithTheLoginNotWithTheCredential(t *testing.T) {
	dir := setupStateTest(t)
	st, err := Load(dir)
	require.NoError(t, err)
	seen := map[AccountConnection]string{st.AccountConnection(): "logged out"}
	for _, step := range []struct {
		name string
		do   func()
	}{
		{"login", func() { st.Login("42", AccountCredential{AccessToken: "a"}) }},
		{"another server", func() { st.Mutate(func(s *State) { s.AccountServerURL = "https://two.example" }) }},
		{"login again", func() { st.Login("42", AccountCredential{AccessToken: "a"}) }},
		{"logout", st.Logout},
		{"adopted from disk", func() {
			other, err := Load(dir)
			require.NoError(t, err)
			other.Login("42", AccountCredential{AccessToken: "a"})
			require.NoError(t, other.Save())
			adopted, err := st.AdoptLoginFromDisk()
			require.NoError(t, err)
			require.True(t, adopted)
		}},
	} {
		step.do()
		connection := st.AccountConnection()
		assert.Empty(t, seen[connection], "%s must be another connection", step.name)
		seen[connection] = step.name
	}

	connection := st.AccountConnection()
	st.Mutate(func(s *State) { s.Credential = AccountCredential{AccessToken: "rotated"} })
	require.NoError(t, st.Save())
	require.NoError(t, st.SetBackendCredential("slot", "secret"))
	require.NoError(t, st.ReplaceLLMProviders(st.AccountConnection(), map[string]LLMProviderMeta{"p": {}}))
	assert.Equal(t, connection, st.AccountConnection())
}

// 判断为否时，快照上的每个读取口都查不到账号供应商，本机添加的照常；内存与盘上的内容不动。
// 登出之后判断仍在。
func TestState_GateAccountProviders_HidesOnlyAccountProvidersFromEveryReader(t *testing.T) {
	st := fullyPopulatedState(t)
	require.NoError(t, st.Save())
	usable := false
	st.GateAccountProviders(func() bool { _ = st.AccountConnection(); return usable })

	hidden := st.Snapshot()
	assert.Empty(t, hidden.AccountProviders())
	assert.Len(t, hidden.ProviderCatalog(), 1)
	_, ok := hidden.LookupProvider("p")
	assert.False(t, ok)
	local, ok := hidden.LookupProvider("local")
	require.True(t, ok)
	assert.Equal(t, "local-key", local.APIKey)
	require.NoError(t, st.Save())
	reloaded, err := Load(st.Dir())
	require.NoError(t, err)
	assert.Contains(t, reloaded.LLMProviders, "p", "hiding never changes what is stored")

	usable = true
	_, ok = st.Snapshot().LookupProvider("p")
	assert.True(t, ok)

	usable = false
	st.Logout()
	st.Login("next", AccountCredential{})
	require.NoError(t, st.ReplaceLLMProviders(st.AccountConnection(), map[string]LLMProviderMeta{"p": {}}))
	_, ok = st.Snapshot().LookupProvider("p")
	assert.False(t, ok)
}

// 登录、登出、再从盘上采纳同一个账号：是另一个连接，尽管账号与 server 都没变。
func TestState_AccountConnection_GivenTheSameAccountIsAdoptedAgain_ThenItIsAnotherConnection(t *testing.T) {
	st, err := Load(setupStateTest(t))
	require.NoError(t, err)
	st.Login("42", AccountCredential{AccessToken: "a"})
	require.NoError(t, st.Save())
	first := st.AccountConnection()
	st.Logout()
	adopted, err := st.AdoptLoginFromDisk()
	require.NoError(t, err)
	require.True(t, adopted)
	assert.NotEqual(t, first, st.AccountConnection())
}

// 写盘与认账号在同一把锁里：判断之后、写入之前换了连接（包括登出），旧账号的元数据也落不到
// 内存和盘上。
func TestState_ReplaceLLMProviders_GivenAnotherConnection_ThenNothingChanges(t *testing.T) {
	for name, change := range map[string]func(*State){
		"logged in again": func(s *State) { s.Login("42", AccountCredential{AccessToken: "a"}) },
		"logged out":      func(s *State) { s.Logout() },
		"another server":  func(s *State) { s.Mutate(func(st *State) { st.AccountServerURL = "https://two.example" }) },
	} {
		t.Run(name, func(t *testing.T) {
			st, err := Load(setupStateTest(t))
			require.NoError(t, err)
			st.Login("42", AccountCredential{AccessToken: "a"})
			require.NoError(t, st.Save())
			connection := st.AccountConnection()
			change(st)

			require.ErrorIs(t, st.ReplaceLLMProviders(connection, map[string]LLMProviderMeta{"old": {Name: "Old account"}}), ErrAccountChanged)
			assert.NotContains(t, st.Snapshot().LLMProviders, "old")
			reloaded, err := Load(st.Dir())
			require.NoError(t, err)
			assert.NotContains(t, reloaded.LLMProviders, "old")
		})
	}
}
