package agent_backend_svc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
)

func openClawProfileCreateRequest() *CreateEngineProfileRequest {
	return &CreateEngineProfileRequest{
		Type:                 string(agent_backend_entity.TypeOpenClaw),
		Name:                 "OpenClaw Local",
		OpenClawGatewayURL:   " ws://LOCALHOST:18789/ ",
		OpenClawAgentID:      "main",
		OpenClawDefaultModel: "anthropic/claude-sonnet-4-6",
	}
}

func savedOpenClawProfile(id int64) *agent_backend_entity.EngineProfile {
	p := activeProfile(id, string(agent_backend_entity.TypeOpenClaw), false)
	p.Name = "OpenClaw Local"
	p.OpenClawGatewayURL = "ws://localhost:18789/"
	p.OpenClawAgentID = "main"
	p.OpenClawDefaultModel = "anthropic/claude-sonnet-4-6"
	p.OpenClawSessionMode = agent_backend_entity.OpenClawSessionPerAgentRESession
	p.SyncID = "sync-openclaw-profile"
	return p
}

func openClawProfileUpdateRequest(id int64) *UpdateEngineProfileRequest {
	return &UpdateEngineProfileRequest{
		ID: id, Name: "OpenClaw Renamed",
		OpenClawGatewayURL: "ws://localhost:18789/", OpenClawAgentID: "main",
		OpenClawDefaultModel: "anthropic/claude-sonnet-4-6",
	}
}

func TestEngineProfileSvc_OpenClawToken(t *testing.T) {
	t.Run("Given a transient token When an OpenClaw profile is created Then only this desktop's keychain slot of the profile receives it", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		memory := keychain.NewMemory()
		svc.backends.secrets = memory
		credential := strings.Repeat("t", 48)
		m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(activeProfile(1, "codex", true), nil)
		var created *agent_backend_entity.EngineProfile
		m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *agent_backend_entity.EngineProfile) error {
			created = p
			p.ID, p.SyncID = 31, "sync-openclaw-31"
			return nil
		})

		resp, err := svc.CreateOpenClaw(ctx, openClawProfileCreateRequest(), credential)
		require.NoError(t, err)
		assert.True(t, resp.Item.HasToken)
		stored, err := memory.Get(backendcred.OpenClawTokenAccount("sync-openclaw-31"))
		require.NoError(t, err)
		assert.Equal(t, credential, stored)
		rowJSON, _ := json.Marshal(created)
		respJSON, _ := json.Marshal(resp)
		assert.NotContains(t, string(rowJSON), credential, "the synced profile row must never carry the token")
		assert.NotContains(t, string(respJSON), credential)
	})

	t.Run("Given the keychain refuses the token When an OpenClaw profile is created Then the new profile is rolled back", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		svc.backends.secrets = &failingOpenClawKeychain{setErr: errors.New("keychain locked")}
		m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(activeProfile(1, "codex", true), nil)
		m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *agent_backend_entity.EngineProfile) error {
			p.ID, p.SyncID = 32, "sync-openclaw-32"
			return nil
		})
		m.profiles.EXPECT().Delete(gomock.Any(), int64(32)).Return(nil)

		_, err := svc.CreateOpenClaw(ctx, openClawProfileCreateRequest(), "token")
		require.ErrorContains(t, err, "keychain locked")
	})

	t.Run("Given a non-OpenClaw profile When created through the OpenClaw entry Then it is refused before anything is written", func(t *testing.T) {
		ctx, _, svc := setupEngineProfileTest(t)
		_, err := svc.CreateOpenClaw(ctx, &CreateEngineProfileRequest{Type: "codex"}, "token")
		requireSvcCode(t, err, code.AgentBackendInvalidType)
	})

	t.Run("Given a saved token When the profile is updated with an empty token and no clear Then the token is kept", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		memory := keychain.NewMemory()
		svc.backends.secrets = memory
		account := backendcred.OpenClawTokenAccount("sync-openclaw-profile")
		require.NoError(t, memory.Set(account, "kept"))
		m.profiles.EXPECT().Find(gomock.Any(), int64(33)).Return(savedOpenClawProfile(33), nil)
		m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

		resp, err := svc.UpdateOpenClaw(ctx, openClawProfileUpdateRequest(33), "", false)
		require.NoError(t, err)
		assert.Equal(t, "OpenClaw Renamed", resp.Item.Name)
		got, err := memory.Get(account)
		require.NoError(t, err)
		assert.Equal(t, "kept", got)
	})

	t.Run("Given a saved token When the profile is updated with clear Then the slot is emptied", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		memory := keychain.NewMemory()
		svc.backends.secrets = memory
		account := backendcred.OpenClawTokenAccount("sync-openclaw-profile")
		require.NoError(t, memory.Set(account, "old"))
		m.profiles.EXPECT().Find(gomock.Any(), int64(33)).Return(savedOpenClawProfile(33), nil)
		m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

		resp, err := svc.UpdateOpenClaw(ctx, openClawProfileUpdateRequest(33), "", true)
		require.NoError(t, err)
		assert.False(t, resp.Item.HasToken)
		_, err = memory.Get(account)
		assert.ErrorIs(t, err, keychain.ErrNotFound)
	})

	t.Run("Given the keychain refuses a new token When the profile is updated Then the profile is restored to its saved settings", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		svc.backends.secrets = &failingOpenClawKeychain{setErr: errors.New("keychain locked")}
		m.profiles.EXPECT().Find(gomock.Any(), int64(33)).Return(savedOpenClawProfile(33), nil)
		var writes []string
		m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *agent_backend_entity.EngineProfile) error {
			writes = append(writes, p.Name)
			return nil
		}).Times(2)

		_, err := svc.UpdateOpenClaw(ctx, openClawProfileUpdateRequest(33), "new", false)
		require.ErrorContains(t, err, "keychain locked")
		assert.Equal(t, []string{"OpenClaw Renamed", "OpenClaw Local"}, writes)
	})

	t.Run("Given a saved token When the saved profile is tested with an empty token field Then the probe uses the profile's stored token", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		memory := keychain.NewMemory()
		svc.backends.secrets = memory
		credential := strings.Repeat("c", 43)
		require.NoError(t, memory.Set(backendcred.OpenClawTokenAccount("sync-openclaw-profile"), credential))
		m.profiles.EXPECT().FindAnyStatus(gomock.Any(), int64(34)).Return(savedOpenClawProfile(34), nil)
		svc.backends.openClawProbe = func(_ context.Context, config openclawgateway.Config, selection openclawgateway.ProbeSelection) (*openclawgateway.ProbeResult, error) {
			assert.Equal(t, credential, config.Token)
			assert.Equal(t, "other", selection.AgentID, "the draft's settings override the saved profile")
			return successfulOpenClawProbeResult(), nil
		}

		resp, err := svc.TestOpenClaw(ctx, 34, &TestBackendRequest{
			UseDraft: true, Type: string(agent_backend_entity.TypeOpenClaw), Name: "OpenClaw Local",
			OpenClawGatewayURL: "ws://localhost:18789/", OpenClawAgentID: "other",
			OpenClawDefaultModel: "anthropic/claude-sonnet-4-6",
		}, "")
		require.NoError(t, err)
		assert.True(t, resp.OK)
	})

	t.Run("Given a non-OpenClaw profile When tested through the OpenClaw entry Then it is refused", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		m.profiles.EXPECT().FindAnyStatus(gomock.Any(), int64(35)).Return(activeProfile(35, "codex", false), nil)
		_, err := svc.TestOpenClaw(ctx, 35, &TestBackendRequest{}, "")
		requireSvcCode(t, err, code.AgentBackendInvalidType)
	})

	t.Run("Given an OpenClaw profile with a saved token When it is deleted Then this desktop's token slot is cleared", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		memory := keychain.NewMemory()
		svc.backends.secrets = memory
		account := backendcred.OpenClawTokenAccount("sync-openclaw-profile")
		require.NoError(t, memory.Set(account, "secret"))
		m.profiles.EXPECT().Find(gomock.Any(), int64(36)).Return(savedOpenClawProfile(36), nil)
		m.agents.EXPECT().ListByEngineProfile(gomock.Any(), int64(36)).Return(nil, nil)
		m.depts.EXPECT().ListByDefaultEngineProfile(gomock.Any(), int64(36)).Return(nil, nil)
		m.agents.EXPECT().ClearEngineProfile(gomock.Any(), int64(36)).Return(nil)
		m.depts.EXPECT().ClearDefaultEngineProfile(gomock.Any(), int64(36)).Return(nil)
		m.profiles.EXPECT().Delete(gomock.Any(), int64(36)).Return(nil)

		_, err := svc.Delete(ctx, &DeleteEngineProfileRequest{ID: 36})
		require.NoError(t, err)
		_, err = memory.Get(account)
		assert.ErrorIs(t, err, keychain.ErrNotFound)
	})
}
