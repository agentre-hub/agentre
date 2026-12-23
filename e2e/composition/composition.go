// Package composition is the dedicated E2E composition root. Production
// entrypoints must never import it.
package composition

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/e2e/fakes"
	"github.com/agentre-hub/agentre/e2e/preflight"
	daemonidentity "github.com/agentre-hub/agentre/internal/daemon/identity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/agent_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const (
	// signedOutEnv is set to "1" for a desktop that has never signed in and knows no other device.
	signedOutEnv = "AGENTRE_E2E_SIGNED_OUT"

	syncServerURLEnv    = "AGENTRE_E2E_SERVER_URL"
	syncServerUserIDEnv = "AGENTRE_E2E_SERVER_USER_ID"
	syncDeviceIDEnv     = "AGENTRE_E2E_DEVICE_ID"
	syncDeviceFPEnv     = "AGENTRE_E2E_DEVICE_FINGERPRINT"
	syncRefreshTokenEnv = "AGENTRE_E2E_REFRESH_TOKEN" //nolint:gosec // G101: environment-variable name, not a credential

	remotePeerURLEnv            = "AGENTRE_E2E_REMOTE_PEER_URL"
	remoteDaemonFPEnv           = "AGENTRE_E2E_REMOTE_DAEMON_FINGERPRINT"
	remoteInstanceUUIDEnv       = "AGENTRE_E2E_REMOTE_INSTANCE_UUID"
	remoteDeviceTokenEnv        = "AGENTRE_E2E_REMOTE_DEVICE_TOKEN" //nolint:gosec // G101: environment-variable name, not a credential
	remoteDeviceName            = "E2E Remote Agentred"
	remoteBackendName           = "E2E Remote Backend"
	remoteAgentName             = "E2E Remote Agent"
	remoteKeychainAccountPrefix = "agentre-daemon-token-"
)

// LoggedInIdentity is runner-generated and accepted only by the dedicated E2E
// composition after storage preflight succeeds.
type LoggedInIdentity struct {
	ServerURL         string
	ServerUserID      int64
	DeviceID          int64
	DeviceFingerprint string
	RefreshToken      string
}

// RemotePeerIdentity is generated for this run and consumed only by E2E composition.
type RemotePeerIdentity struct {
	URL               string
	DaemonFingerprint string
	InstanceUUID      string
	DeviceToken       string
}

// Config extends validated storage with isolated fake external identities.
type Config struct {
	preflight.Config
	// SignedOut runs carry neither of the identities below.
	SignedOut bool
	Identity  LoggedInIdentity
	Remote    RemotePeerIdentity
}

// FromPreflight reads runner-owned fake identities after path/token preflight.
func FromPreflight(config preflight.Config) (Config, error) {
	if os.Getenv(signedOutEnv) == "1" {
		for _, name := range []string{syncServerURLEnv, syncRefreshTokenEnv, remotePeerURLEnv, remoteDeviceTokenEnv} {
			if os.Getenv(name) != "" {
				return Config{}, fmt.Errorf("signed-out e2e composition must not carry %s", name)
			}
		}
		return Config{Config: config, SignedOut: true}, nil
	}
	userID, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(syncServerUserIDEnv)), 10, 64)
	if err != nil || userID <= 0 {
		return Config{}, fmt.Errorf("e2e composition requires a valid fake server user id")
	}
	deviceID, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(syncDeviceIDEnv)), 10, 64)
	if err != nil || deviceID <= 0 {
		return Config{}, fmt.Errorf("e2e composition requires a valid fake device id")
	}
	identity := LoggedInIdentity{
		ServerURL:         strings.TrimSpace(os.Getenv(syncServerURLEnv)),
		ServerUserID:      userID,
		DeviceID:          deviceID,
		DeviceFingerprint: strings.TrimSpace(os.Getenv(syncDeviceFPEnv)),
		RefreshToken:      strings.TrimSpace(os.Getenv(syncRefreshTokenEnv)),
	}
	if !isLoopbackHTTP(identity.ServerURL) || identity.DeviceFingerprint == "" || identity.RefreshToken == "" {
		return Config{}, fmt.Errorf("e2e composition requires a loopback fake sync identity")
	}
	remote := RemotePeerIdentity{
		URL:               strings.TrimSpace(os.Getenv(remotePeerURLEnv)),
		DaemonFingerprint: strings.TrimSpace(os.Getenv(remoteDaemonFPEnv)),
		InstanceUUID:      strings.TrimSpace(os.Getenv(remoteInstanceUUIDEnv)),
		DeviceToken:       strings.TrimSpace(os.Getenv(remoteDeviceTokenEnv)),
	}
	if !isLoopbackRPC(remote.URL) || remote.DaemonFingerprint == "" || remote.InstanceUUID == "" ||
		remote.DeviceToken == "" || devicefp.Carrier(remote.DaemonFingerprint) != daemonidentity.DaemonFingerprint(remote.InstanceUUID) {
		return Config{}, fmt.Errorf("e2e composition requires a loopback fake remote peer identity")
	}
	return Config{Config: config, Identity: identity, Remote: remote}, nil
}

func isLoopbackHTTP(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && u.Path == "" && loopbackHost(u.Hostname()) && u.Port() != ""
}

func isLoopbackRPC(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "ws" && u.Path == "/rpc" && loopbackHost(u.Hostname()) && u.Port() != ""
}

func loopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var installFakes = fakes.Install

// Install replaces only external/runtime boundaries and seeds deterministic
// E2E state after production bootstrap has completed.
func Install(ctx context.Context, validated preflight.Config) error {
	config, err := FromPreflight(validated)
	if err != nil {
		return err
	}
	defer func() {
		_ = os.Unsetenv(syncRefreshTokenEnv)
		_ = os.Unsetenv(remoteDeviceTokenEnv)
	}()
	if config.RunRoot == "" || config.DataDir == "" || config.KeychainDir == "" {
		return fmt.Errorf("e2e composition requires validated preflight config")
	}
	if config.SignedOut {
		if err := installFakes(ctx); err != nil {
			return fmt.Errorf("seed local fake runtime: %w", err)
		}
		return nil
	}
	identityEnv := map[string]string{
		syncServerURLEnv:    config.Identity.ServerURL,
		syncServerUserIDEnv: strconv.FormatInt(config.Identity.ServerUserID, 10),
		syncDeviceIDEnv:     strconv.FormatInt(config.Identity.DeviceID, 10),
		syncDeviceFPEnv:     config.Identity.DeviceFingerprint,
		syncRefreshTokenEnv: config.Identity.RefreshToken,
	}
	for name, value := range identityEnv {
		if err := os.Setenv(name, value); err != nil {
			return fmt.Errorf("set fake login identity: %w", err)
		}
	}
	if err := installFakes(ctx); err != nil {
		return fmt.Errorf("seed local fake runtime: %w", err)
	}
	if err := installRemotePeer(ctx, config.Remote); err != nil {
		return err
	}
	return nil
}

func installRemotePeer(ctx context.Context, identity RemotePeerIdentity) error {
	deviceID, err := ensureRemoteDevice(ctx, identity)
	if err != nil {
		return fmt.Errorf("seed remote device: %w", err)
	}
	if err := keychain.Default().Set(remoteKeychainAccountPrefix+strconv.FormatInt(deviceID, 10), identity.DeviceToken); err != nil {
		return fmt.Errorf("seed remote device token: %w", err)
	}
	profileID, err := ensureRemoteEngineProfile(ctx)
	if err != nil {
		return fmt.Errorf("seed remote backend: %w", err)
	}
	if err := ensureRemoteAgent(ctx, profileID, identity.DaemonFingerprint); err != nil {
		return fmt.Errorf("seed remote agent: %w", err)
	}
	return nil
}

func ensureRemoteDevice(ctx context.Context, identity RemotePeerIdentity) (int64, error) {
	repo := remote_device_repo.PairedAgentred()
	row, err := repo.FindByURL(ctx, identity.URL)
	if err != nil {
		return 0, err
	}
	if row != nil {
		return row.ID, nil
	}
	now := time.Now().UnixMilli()
	row = &paired_agentred_entity.PairedAgentred{
		Name: remoteDeviceName, URL: identity.URL,
		DaemonFingerprint: devicefp.Carrier(identity.DaemonFingerprint), InstanceUUID: identity.InstanceUUID,
		TLSMode: "default", PairedAt: now, LastSeenAt: now, Status: consts.ACTIVE,
	}
	if err := row.Check(ctx); err != nil {
		return 0, err
	}
	if err := repo.Create(ctx, row); err != nil {
		return 0, err
	}
	return row.ID, nil
}

// ensureRemoteEngineProfile 远端冒烟用的 claudecode 引擎配置（配置不带设备：落在哪台由
// 成员的「在哪跑」约束决定）。
func ensureRemoteEngineProfile(ctx context.Context) (int64, error) {
	rows, err := engine_profile_repo.EngineProfile().List(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range rows {
		if p != nil && p.Name == remoteBackendName {
			return p.ID, nil
		}
	}
	response, err := engine_profile_svc.EngineProfile().Create(ctx, &engine_profile_svc.CreateEngineProfileRequest{
		Type: string(engine_profile_entity.TypeClaudeCode), Name: remoteBackendName,
	})
	if err != nil {
		return 0, err
	}
	return response.Item.ID, nil
}

// ensureRemoteAgent 远端冒烟成员：引用上面那份引擎配置，「在哪跑」限定为那台 agentred。
func ensureRemoteAgent(ctx context.Context, profileID int64, daemonFingerprint string) error {
	existing, err := agent_repo.Agent().FindByName(ctx, remoteAgentName)
	if err != nil {
		return err
	}
	agentID := int64(0)
	if existing != nil {
		agentID = existing.ID
	} else {
		parent, err := agent_repo.Agent().FindSystem(ctx)
		if err != nil {
			return err
		}
		if parent == nil {
			return errors.New("system agent not found")
		}
		created, err := agent_svc.Agent().Create(ctx, &agent_svc.CreateAgentRequest{
			Name: remoteAgentName, ParentAgentID: parent.ID,
		})
		if err != nil {
			return err
		}
		agentID = created.Item.ID
	}
	if _, err := agent_svc.Agent().SetMemberEngine(ctx, &agent_svc.SetMemberEngineRequest{
		AgentID: agentID, EngineProfileID: profileID,
	}); err != nil {
		return err
	}
	_, err = agent_svc.Agent().SetMemberExecConstraint(ctx, &agent_svc.SetMemberExecConstraintRequest{
		AgentID: agentID, Constraint: agent_svc.ExecConstraintDTO{Mode: "devices", Devices: []string{daemonFingerprint}},
	})
	return err
}
