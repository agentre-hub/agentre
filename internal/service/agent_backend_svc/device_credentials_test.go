package agent_backend_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/hermes"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
	"github.com/agentre-hub/agentre/internal/repository/agent_backend_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_backend_repo/mock_agent_backend_repo"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// fakeRemoteCredentials 是 remoteCredentialsPort 的测试替身:记录每次调用的目标设备
// 与请求,按 setup 时塞的应答回话。
type fakeRemoteCredentials struct {
	deviceIDs []int64

	statusReq  *agentrewire.BackendCredentialStatusRequest
	statusResp *agentrewire.BackendCredentialStatusResponse

	tokenReq *agentrewire.OpenClawTokenSetRequest
	tokenErr error

	providersReq  *agentrewire.HermesAuthProvidersRequest
	providersResp *agentrewire.HermesAuthProvidersResponse

	loginReq  *agentrewire.HermesLoginRequest
	loginResp *agentrewire.HermesLoginResponse

	logoutReq  *agentrewire.HermesLogoutRequest
	logoutCall int

	testReq  *agentrewire.BackendConnectionTestRequest
	testResp *agentrewire.BackendConnectionTestResponse
}

func (f *fakeRemoteCredentials) Status(_ context.Context, deviceID int64, request *agentrewire.BackendCredentialStatusRequest) (*agentrewire.BackendCredentialStatusResponse, error) {
	f.deviceIDs = append(f.deviceIDs, deviceID)
	f.statusReq = request
	return f.statusResp, nil
}

func (f *fakeRemoteCredentials) SetOpenClawToken(_ context.Context, deviceID int64, request *agentrewire.OpenClawTokenSetRequest) (*agentrewire.OpenClawTokenSetResponse, error) {
	f.deviceIDs = append(f.deviceIDs, deviceID)
	f.tokenReq = request
	if f.tokenErr != nil {
		return nil, f.tokenErr
	}
	return &agentrewire.OpenClawTokenSetResponse{TokenSaved: !request.GetClear()}, nil
}

func (f *fakeRemoteCredentials) HermesAuthProviders(_ context.Context, deviceID int64, request *agentrewire.HermesAuthProvidersRequest) (*agentrewire.HermesAuthProvidersResponse, error) {
	f.deviceIDs = append(f.deviceIDs, deviceID)
	f.providersReq = request
	return f.providersResp, nil
}

func (f *fakeRemoteCredentials) HermesLogin(_ context.Context, deviceID int64, request *agentrewire.HermesLoginRequest) (*agentrewire.HermesLoginResponse, error) {
	f.deviceIDs = append(f.deviceIDs, deviceID)
	f.loginReq = request
	return f.loginResp, nil
}

func (f *fakeRemoteCredentials) HermesLogout(_ context.Context, deviceID int64, request *agentrewire.HermesLogoutRequest) (*agentrewire.HermesLogoutResponse, error) {
	f.deviceIDs = append(f.deviceIDs, deviceID)
	f.logoutReq = request
	f.logoutCall++
	return &agentrewire.HermesLogoutResponse{}, nil
}

func (f *fakeRemoteCredentials) TestConnection(_ context.Context, deviceID int64, request *agentrewire.BackendConnectionTestRequest) (*agentrewire.BackendConnectionTestResponse, error) {
	f.deviceIDs = append(f.deviceIDs, deviceID)
	f.testReq = request
	return f.testResp, nil
}

// remoteHermesDraft 是一份要在 remoteTestFingerprint 那台设备上试的 hermes 草稿。
func remoteHermesDraft(rawURL string) *TestBackendRequest {
	return &TestBackendRequest{
		Type: string(agent_backend_entity.TypeHermes), Name: "remote hermes",
		HermesURL: rawURL, DeviceID: remoteTestFingerprint,
	}
}

// remoteOpenClawDraft 是一份要在 remoteTestFingerprint 那台设备上试的 openclaw 草稿。
func remoteOpenClawDraft() *TestBackendRequest {
	return &TestBackendRequest{
		Type: string(agent_backend_entity.TypeOpenClaw), Name: "remote openclaw",
		OpenClawGatewayURL: "wss://10.0.0.7:18789/", OpenClawAgentID: "main",
		OpenClawDefaultModel: "anthropic/claude-sonnet-4-6",
		OpenClawSessionMode:  agent_backend_entity.OpenClawSessionPerAgentRESession,
		DeviceID:             remoteTestFingerprint,
	}
}

// registerEngineProfiles 把引擎配置仓库换成只回 rows 的 mock（List 任意次）。
func registerEngineProfiles(t *testing.T, rows ...*agent_backend_entity.EngineProfile) {
	t.Helper()
	profiles := mock_agent_backend_repo.NewMockEngineProfileRepo(gomock.NewController(t))
	profiles.EXPECT().List(gomock.Any()).Return(rows, nil).AnyTimes()
	prev := agent_backend_repo.EngineProfile()
	agent_backend_repo.RegisterEngineProfile(profiles)
	t.Cleanup(func() { agent_backend_repo.RegisterEngineProfile(prev) })
}

// TestBackendCredentialStatus_RoutesByBoundDevice 是这条规格的核心:同一个查询,
// 问本机就读本机 keychain,问别的设备就只问那台设备,而且绝不回传凭据本身。
func TestBackendCredentialStatus_RoutesByBoundDevice(t *testing.T) {
	t.Run("Given an OpenClaw backend bound to this machine then the local keychain answers", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		memory := keychain.NewMemory()
		svc.secrets = memory
		remote := &fakeRemoteCredentials{}
		svc.remoteCredentials = remote
		require.NoError(t, memory.Set(backendcred.OpenClawTokenAccount("sync-1"), strings.Repeat("t", 40)))

		resp, err := svc.BackendCredentialStatus(context.Background(), &BackendCredentialStatusRequest{
			Type: string(agent_backend_entity.TypeOpenClaw), SyncID: "sync-1",
		})

		require.NoError(t, err)
		assert.True(t, resp.OpenClawTokenSaved)
		assert.Empty(t, remote.deviceIDs, "本机后端不该拨远端")
		raw, err := json.Marshal(resp)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), strings.Repeat("t", 40))
	})

	t.Run("Given an OpenClaw backend bound to another device then only that device is asked", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		memory := keychain.NewMemory()
		svc.secrets = memory
		remote := &fakeRemoteCredentials{statusResp: &agentrewire.BackendCredentialStatusResponse{OpenclawTokenSaved: true}}
		svc.remoteCredentials = remote

		resp, err := svc.BackendCredentialStatus(context.Background(), &BackendCredentialStatusRequest{
			Type: string(agent_backend_entity.TypeOpenClaw), SyncID: "sync-1", DeviceID: remoteTestFingerprint,
		})

		require.NoError(t, err)
		assert.True(t, resp.OpenClawTokenSaved)
		require.Equal(t, []int64{42}, remote.deviceIDs)
		assert.Equal(t, "sync-1", remote.statusReq.GetSyncId())
		_, getErr := memory.Get(backendcred.OpenClawTokenAccount("sync-1"))
		assert.ErrorIs(t, getErr, keychain.ErrNotFound, "远端后端不该碰本机 keychain")
	})

	// 登录成谁（provider / userId）写在指向这个 serve 的 Hermes 引擎配置上，凭据只在
	// keychain：本机作答时从引擎配置里取展示身份，不认别的 serve、也不认别的运行时。
	t.Run("Given a Hermes serve logged in on this machine then the login state comes from the local keychain and the identity from its engine profile", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		memory := keychain.NewMemory()
		svc.secrets = memory
		svc.hermes = backendcred.NewHermesCredentials(func() backendcred.Store { return memory })
		require.NoError(t, memory.Set(backendcred.HermesAccount("http://127.0.0.1:9119"), "refresh-1"))
		otherServe := activeProfile(2, string(agent_backend_entity.TypeHermes), false)
		otherServe.HermesURL, otherServe.HermesAuthProvider, otherServe.HermesUserID = "http://10.0.0.8:9119", "oidc", "someone-else"
		notHermes := activeProfile(4, string(agent_backend_entity.TypeCodex), false)
		profile := activeProfile(3, string(agent_backend_entity.TypeHermes), false)
		profile.HermesURL, profile.HermesAuthProvider, profile.HermesUserID = "http://127.0.0.1:9119", "basic", "user-7"
		registerEngineProfiles(t, otherServe, notHermes, profile)

		resp, err := svc.BackendCredentialStatus(context.Background(), &BackendCredentialStatusRequest{
			Type: string(agent_backend_entity.TypeHermes), HermesURL: "http://127.0.0.1:9119/",
		})

		require.NoError(t, err)
		assert.True(t, resp.HermesLoggedIn)
		assert.Equal(t, "basic", resp.HermesProvider)
		assert.Equal(t, "user-7", resp.HermesUserID)
	})

	t.Run("Given a Hermes backend bound to another device then that device answers", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		remote := &fakeRemoteCredentials{statusResp: &agentrewire.BackendCredentialStatusResponse{
			HermesLoggedIn: true, HermesProvider: "basic", HermesUserId: "user-9",
		}}
		svc.remoteCredentials = remote

		resp, err := svc.BackendCredentialStatus(context.Background(), &BackendCredentialStatusRequest{
			Type: string(agent_backend_entity.TypeHermes), HermesURL: "http://10.0.0.7:9119",
			DeviceID: remoteTestFingerprint,
		})

		require.NoError(t, err)
		assert.True(t, resp.HermesLoggedIn)
		assert.Equal(t, "user-9", resp.HermesUserID)
		require.Equal(t, []int64{42}, remote.deviceIDs)
		assert.Equal(t, "http://10.0.0.7:9119", remote.statusReq.GetHermesUrl())
	})

	t.Run("Given the bound device is not paired then the caller is told so", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		svc.remoteCredentials = &fakeRemoteCredentials{}

		_, err := svc.BackendCredentialStatus(context.Background(), &BackendCredentialStatusRequest{
			Type: string(agent_backend_entity.TypeHermes), HermesURL: "http://10.0.0.9:9119",
			DeviceID: "sha256:unpaired-device",
		})

		require.Error(t, err)
	})
}

// TestHermesAuthOperations_RouteToBoundDevice 覆盖列提供方 / 登录 / 登出三条:
// 带上绑定设备就只在那台设备上做,本机 keychain 不留痕迹。
func TestHermesAuthOperations_RouteToBoundDevice(t *testing.T) {
	t.Run("Given a bound device when listing providers then that device reads the directory", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		remote := &fakeRemoteCredentials{providersResp: &agentrewire.HermesAuthProvidersResponse{
			Providers: []*agentrewire.HermesAuthProvider{{Name: "basic", DisplayName: "Basic", SupportsPassword: true}},
		}}
		svc.remoteCredentials = remote

		resp, err := svc.ListHermesAuthProviders(context.Background(), &ListHermesAuthProvidersRequest{
			URL: "http://10.0.0.7:9119", DeviceID: remoteTestFingerprint,
		})

		require.NoError(t, err)
		require.Len(t, resp.Providers, 1)
		assert.Equal(t, "basic", resp.Providers[0].Name)
		assert.True(t, resp.Providers[0].SupportsPassword)
		require.Equal(t, []int64{42}, remote.deviceIDs)
	})

	t.Run("Given the device cannot reach the serve then the reason is readable", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		svc.remoteCredentials = &fakeRemoteCredentials{providersResp: &agentrewire.HermesAuthProvidersResponse{
			Code: HermesCodeUnreachable,
		}}

		_, err := svc.ListHermesAuthProviders(context.Background(), &ListHermesAuthProvidersRequest{
			URL: "http://10.0.0.7:9119", DeviceID: remoteTestFingerprint,
		})

		require.Error(t, err)
		assert.NotContains(t, err.Error(), HermesCodeUnreachable, "界面不贴机器原话")
	})

	t.Run("Given a bound device when logging in then the password only crosses to that device", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		memory := keychain.NewMemory()
		svc.secrets = memory
		svc.hermes = backendcred.NewHermesCredentials(func() backendcred.Store { return memory })
		remote := &fakeRemoteCredentials{loginResp: &agentrewire.HermesLoginResponse{Provider: "basic", UserId: "user-9"}}
		svc.remoteCredentials = remote

		resp, err := svc.LoginHermes(context.Background(), &LoginHermesRequest{
			URL: "http://10.0.0.7:9119", Provider: "basic", Username: "alice", Password: "correct-horse",
			DeviceID: remoteTestFingerprint,
		})

		require.NoError(t, err)
		assert.Equal(t, "user-9", resp.UserID)
		require.Equal(t, []int64{42}, remote.deviceIDs)
		assert.Equal(t, "correct-horse", remote.loginReq.GetPassword())
		_, getErr := memory.Get(backendcred.HermesAccount("http://10.0.0.7:9119"))
		assert.ErrorIs(t, getErr, keychain.ErrNotFound, "远端登录不该在本机留凭据")
		raw, err := json.Marshal(resp)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "correct-horse")
	})

	t.Run("Given the device rejects the credentials then the reason is localized", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		svc.remoteCredentials = &fakeRemoteCredentials{loginResp: &agentrewire.HermesLoginResponse{
			Code: HermesCodeInvalidCredentials,
		}}

		_, err := svc.LoginHermes(context.Background(), &LoginHermesRequest{
			URL: "http://10.0.0.7:9119", Username: "alice", Password: "nope", DeviceID: remoteTestFingerprint,
		})

		require.Error(t, err)
		assert.NotContains(t, err.Error(), HermesCodeInvalidCredentials)
	})

	t.Run("Given a bound device when logging out then only that device drops the credential", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		memory := keychain.NewMemory()
		svc.secrets = memory
		svc.hermes = backendcred.NewHermesCredentials(func() backendcred.Store { return memory })
		require.NoError(t, memory.Set(backendcred.HermesAccount("http://10.0.0.7:9119"), "local-refresh"))
		remote := &fakeRemoteCredentials{}
		svc.remoteCredentials = remote

		_, err := svc.LogoutHermes(context.Background(), &LogoutHermesRequest{
			URL: "http://10.0.0.7:9119", DeviceID: remoteTestFingerprint,
		})

		require.NoError(t, err)
		require.Equal(t, []int64{42}, remote.deviceIDs)
		assert.Equal(t, "http://10.0.0.7:9119", remote.logoutReq.GetHermesUrl())
		stored, getErr := memory.Get(backendcred.HermesAccount("http://10.0.0.7:9119"))
		require.NoError(t, getErr, "远端登出不该删本机同 URL 的凭据")
		assert.Equal(t, "local-refresh", stored)
	})
}

// TestTestBackend_RemoteCredentialBackends 覆盖测试连接:绑定设备按自己的凭据连一次,
// 结果折回桌面端既有的结构化形状。
func TestTestBackend_RemoteCredentialBackends(t *testing.T) {
	t.Run("Given a saved OpenClaw profile tried on another device then that device tests it with the profile's token slot", func(t *testing.T) {
		ctx, m, profiles := setupEngineProfileTest(t)
		svc := profiles.backends
		installRemoteDeviceFixture(t)
		remote := &fakeRemoteCredentials{testResp: &agentrewire.BackendConnectionTestResponse{
			Ok: true, LatencyMs: 12, GatewayVersion: "1.2.3", Protocol: 3,
			OpenclawAgents: []*agentrewire.OpenClawAgentOption{{Id: "main", Name: "Main", IsDefault: true}},
			OpenclawModels: []*agentrewire.OpenClawModelOption{{Id: "m1", Name: "M1", Available: true}},
		}}
		svc.remoteCredentials = remote
		saved := savedOpenClawProfile(31)
		saved.SyncID = "sync-openclaw-31"
		m.profiles.EXPECT().FindAnyStatus(gomock.Any(), int64(31)).Return(saved, nil)

		resp, err := profiles.TestOpenClaw(ctx, 31, remoteOpenClawDraft(), "draft-token")

		require.NoError(t, err)
		assert.True(t, resp.OK)
		assert.Equal(t, "1.2.3", resp.GatewayVersion)
		require.Len(t, resp.OpenClawAgents, 1)
		require.Len(t, resp.OpenClawModels, 1)
		require.Equal(t, []int64{42}, remote.deviceIDs)
		assert.Equal(t, "draft-token", remote.testReq.GetOpenclawToken())
		assert.Equal(t, "sync-openclaw-31", remote.testReq.GetSyncId())
	})

	t.Run("Given the remote device reports a structured failure then the code is preserved", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		svc.remoteCredentials = &fakeRemoteCredentials{testResp: &agentrewire.BackendConnectionTestResponse{
			Code: "AUTH_FAILED", LatencyMs: 8,
		}}
		resp, err := svc.Test(context.Background(), remoteOpenClawDraft())

		require.NoError(t, err)
		assert.False(t, resp.OK)
		assert.Equal(t, "AUTH_FAILED", resp.Code)
	})

	t.Run("Given a Hermes draft tried on another device then that device tests it with its own login", func(t *testing.T) {
		_, _, _, svc := setupSvcTest(t)
		installRemoteDeviceFixture(t)
		remote := &fakeRemoteCredentials{testResp: &agentrewire.BackendConnectionTestResponse{
			Code: HermesCodeLoginRequired, LatencyMs: 5,
		}}
		svc.remoteCredentials = remote
		draft := remoteHermesDraft("http://10.0.0.7:9119")
		draft.HermesAuthProvider = "basic"

		resp, err := svc.Test(context.Background(), draft)

		require.NoError(t, err)
		assert.False(t, resp.OK)
		assert.Equal(t, HermesCodeLoginRequired, resp.Code)
		assert.NotEmpty(t, resp.Message, "结构化 code 之外还要给一句人话")
		require.Equal(t, []int64{42}, remote.deviceIDs)
		assert.Equal(t, "basic", remote.testReq.GetHermesAuthProvider())
	})
}

// TestRebindingDevice_DoesNotCarryCredentials 钉住规格里的换绑语义:凭据留在旧设备,
// 新设备上按自己的存储回答。
func TestRebindingDevice_DoesNotCarryCredentials(t *testing.T) {
	_, _, _, svc := setupSvcTest(t)
	installRemoteDeviceFixture(t)
	memory := keychain.NewMemory()
	svc.secrets = memory
	require.NoError(t, memory.Set(backendcred.OpenClawTokenAccount("sync-rebind"), strings.Repeat("k", 32)))
	remote := &fakeRemoteCredentials{statusResp: &agentrewire.BackendCredentialStatusResponse{}}
	svc.remoteCredentials = remote

	resp, err := svc.BackendCredentialStatus(context.Background(), &BackendCredentialStatusRequest{
		Type: string(agent_backend_entity.TypeOpenClaw), SyncID: "sync-rebind", DeviceID: remoteTestFingerprint,
	})

	require.NoError(t, err)
	assert.False(t, resp.OpenClawTokenSaved, "换绑到别的设备后不该继承本机的 token")
}

// TestDeviceCredentialsPort_AnswersForBackendsBoundHere 是桌面端作为被调方的那一面:
// 控制台按指纹拨到这台桌面端时,同样的六个操作要用本机 keychain 答得出来。
func TestDeviceCredentialsPort_AnswersForBackendsBoundHere(t *testing.T) {
	newPort := func(t *testing.T) (*LocalBackendCredentials, keychain.Keychain) {
		t.Helper()
		memory := keychain.NewMemory()
		svc := &agentBackendSvc{
			now:     func() int64 { return 1 },
			secrets: memory,
			hermes:  backendcred.NewHermesCredentials(func() backendcred.Store { return memory }),
			probes:  map[string]context.CancelFunc{},
		}
		return &LocalBackendCredentials{svc: svc}, memory
	}

	t.Run("saving then clearing an OpenClaw token lands in this machine's keychain", func(t *testing.T) {
		port, memory := newPort(t)
		token := strings.Repeat("p", 36)

		saved, err := port.SetOpenClawToken(context.Background(), &agentrewire.OpenClawTokenSetRequest{
			SyncId: "sync-port", Token: token,
		})
		require.NoError(t, err)
		assert.True(t, saved.GetTokenSaved())
		stored, err := memory.Get(backendcred.OpenClawTokenAccount("sync-port"))
		require.NoError(t, err)
		assert.Equal(t, token, stored)

		status, err := port.Status(context.Background(), &agentrewire.BackendCredentialStatusRequest{
			BackendType: string(agent_backend_entity.TypeOpenClaw), SyncId: "sync-port",
		})
		require.NoError(t, err)
		assert.True(t, status.GetOpenclawTokenSaved())
		raw, err := json.Marshal(status)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), token)

		cleared, err := port.SetOpenClawToken(context.Background(), &agentrewire.OpenClawTokenSetRequest{
			SyncId: "sync-port", Clear: true,
		})
		require.NoError(t, err)
		assert.False(t, cleared.GetTokenSaved())
		_, getErr := memory.Get(backendcred.OpenClawTokenAccount("sync-port"))
		assert.ErrorIs(t, getErr, keychain.ErrNotFound)
	})

	t.Run("a blank sync id is rejected instead of sharing one slot", func(t *testing.T) {
		port, _ := newPort(t)

		_, err := port.SetOpenClawToken(context.Background(), &agentrewire.OpenClawTokenSetRequest{Token: "x"})

		require.Error(t, err)
	})

	t.Run("hermes login, status and logout go through this machine's keychain", func(t *testing.T) {
		server := httptest.NewServer(newFakeHermesServe().handler())
		t.Cleanup(server.Close)
		port, memory := newPort(t)

		login, err := port.HermesLogin(context.Background(), &agentrewire.HermesLoginRequest{
			HermesUrl: server.URL, Provider: "basic", Username: "alice", Password: "correct-horse",
		})
		require.NoError(t, err)
		assert.Empty(t, login.GetCode())
		assert.Equal(t, "user-7", login.GetUserId())
		stored, err := memory.Get(backendcred.HermesAccount(server.URL))
		require.NoError(t, err)
		assert.Equal(t, "refresh-1", stored)
		raw, err := json.Marshal(login)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "correct-horse")
		assert.NotContains(t, string(raw), "refresh-1")

		providers, err := port.HermesAuthProviders(context.Background(), &agentrewire.HermesAuthProvidersRequest{
			HermesUrl: server.URL,
		})
		require.NoError(t, err)
		require.Len(t, providers.GetProviders(), 2)

		_, err = port.HermesLogout(context.Background(), &agentrewire.HermesLogoutRequest{HermesUrl: server.URL})
		require.NoError(t, err)
		_, getErr := memory.Get(backendcred.HermesAccount(server.URL))
		assert.ErrorIs(t, getErr, keychain.ErrNotFound)
	})

	t.Run("a wrong password answers with a structured code instead of an error", func(t *testing.T) {
		server := httptest.NewServer(newFakeHermesServe().handler())
		t.Cleanup(server.Close)
		port, _ := newPort(t)

		login, err := port.HermesLogin(context.Background(), &agentrewire.HermesLoginRequest{
			HermesUrl: server.URL, Provider: "basic", Username: "alice", Password: "wrong",
		})

		require.NoError(t, err)
		assert.Equal(t, HermesCodeInvalidCredentials, login.GetCode())
	})

	t.Run("testing an OpenClaw backend uses the token saved on this machine", func(t *testing.T) {
		port, memory := newPort(t)
		require.NoError(t, memory.Set(backendcred.OpenClawTokenAccount("sync-port-test"), "saved-token"))
		var seenToken string
		port.svc.openClawProbe = fakeOpenClawProbe(&seenToken)

		resp, err := port.TestConnection(context.Background(), &agentrewire.BackendConnectionTestRequest{
			BackendType: string(agent_backend_entity.TypeOpenClaw), SyncId: "sync-port-test",
			OpenclawGatewayUrl: "ws://127.0.0.1:18789/", OpenclawAgentId: "main",
		})

		require.NoError(t, err)
		assert.True(t, resp.GetOk())
		assert.Equal(t, "saved-token", seenToken)
		raw, err := json.Marshal(resp)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "saved-token")
	})

	t.Run("a failing probe never carries the saved token back out", func(t *testing.T) {
		port, memory := newPort(t)
		token := strings.Repeat("s", 40)
		require.NoError(t, memory.Set(backendcred.OpenClawTokenAccount("sync-port-leak"), token))
		port.svc.openClawProbe = func(_ context.Context, config openclawgateway.Config, _ openclawgateway.ProbeSelection) (*openclawgateway.ProbeResult, error) {
			return nil, errors.New("gateway refused token " + config.Token)
		}

		resp, err := port.TestConnection(context.Background(), &agentrewire.BackendConnectionTestRequest{
			BackendType: string(agent_backend_entity.TypeOpenClaw), SyncId: "sync-port-leak",
			OpenclawGatewayUrl: "ws://127.0.0.1:18789/",
		})

		require.NoError(t, err)
		assert.False(t, resp.GetOk())
		raw, err := json.Marshal(resp)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), token)
	})

	// 「连不上」是规格列出的结构化结果之一(设备操作表「测试连接」),而这台桌面端被
	// 控制台当作绑定设备问到时,答的必须与 agentred 的同族应答是同一个码 —— 不能一边
	// 回 HERMES_UNREACHABLE、一边把 dial 的机器原话当正文递上去。
	t.Run("an unreachable serve answers with the unreachable code, not the dial text", func(t *testing.T) {
		port, _ := newPort(t)
		orig := hermesProbe
		hermesProbe = func(context.Context, hermes.ProbeRequest) (string, error) {
			return "", fmt.Errorf("%w: dial tcp 127.0.0.1:9119: connect: connection refused", hermes.ErrGatewayUnreachable)
		}
		t.Cleanup(func() { hermesProbe = orig })

		resp, err := port.TestConnection(context.Background(), &agentrewire.BackendConnectionTestRequest{
			BackendType: string(agent_backend_entity.TypeHermes), HermesUrl: "http://10.0.0.7:9119",
		})

		require.NoError(t, err)
		assert.False(t, resp.GetOk())
		assert.Equal(t, HermesCodeUnreachable, resp.GetCode())
		assert.NotContains(t, resp.GetMessage(), "dial tcp", "界面不贴机器原话")
	})

	t.Run("a draft token wins over the saved one and is not persisted", func(t *testing.T) {
		port, memory := newPort(t)
		var seenToken string
		port.svc.openClawProbe = fakeOpenClawProbe(&seenToken)

		_, err := port.TestConnection(context.Background(), &agentrewire.BackendConnectionTestRequest{
			BackendType: string(agent_backend_entity.TypeOpenClaw), SyncId: "sync-port-draft",
			OpenclawGatewayUrl: "ws://127.0.0.1:18789/", OpenclawToken: "draft-token",
		})

		require.NoError(t, err)
		assert.Equal(t, "draft-token", seenToken)
		_, getErr := memory.Get(backendcred.OpenClawTokenAccount("sync-port-draft"))
		assert.ErrorIs(t, getErr, keychain.ErrNotFound)
	})
}

// fakeOpenClawProbe 记下探测时用的 token,跳过真实 Gateway。
func fakeOpenClawProbe(seen *string) openClawProbeFunc {
	return func(_ context.Context, config openclawgateway.Config, _ openclawgateway.ProbeSelection) (*openclawgateway.ProbeResult, error) {
		*seen = config.Token
		return successfulOpenClawProbeResult(), nil
	}
}
