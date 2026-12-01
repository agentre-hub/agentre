package agent_backend_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
)

const hermesServe = "http://127.0.0.1:9119"

func savedHermesProfile(id int64, url string) *engine_profile_entity.EngineProfile {
	p := activeProfile(id, string(engine_profile_entity.TypeHermes), false)
	p.HermesURL = url
	p.HermesAuthProvider = "basic"
	p.HermesUserID = "user-7"
	return p
}

// setupHermesProfileTest 在引擎配置服务上接一个内存 keychain 作 Hermes 凭据存储，
// 并在 serve 槽位里预置一份 refresh token。
func setupHermesProfileTest(t *testing.T) (context.Context, engineProfileMocks, *engineProfileSvc, keychain.Keychain) {
	t.Helper()
	ctx, m, svc := setupEngineProfileTest(t)
	memory := keychain.NewMemory()
	svc.backends.now = svc.now
	svc.backends.hermes = backendcred.NewHermesCredentials(func() backendcred.Store { return memory })
	require.NoError(t, memory.Set(backendcred.HermesAccount(hermesServe), "refresh-1"))
	return ctx, m, svc, memory
}

func expectProfileDeleted(m engineProfileMocks, p *engine_profile_entity.EngineProfile) {
	m.profiles.EXPECT().Find(gomock.Any(), p.ID).Return(p, nil)
	m.agents.EXPECT().ListByEngineProfile(gomock.Any(), p.ID).Return(nil, nil)
	m.depts.EXPECT().ListByDefaultEngineProfile(gomock.Any(), p.ID).Return(nil, nil)
	m.agents.EXPECT().ClearEngineProfile(gomock.Any(), p.ID).Return(nil)
	m.depts.EXPECT().ClearDefaultEngineProfile(gomock.Any(), p.ID).Return(nil)
	m.profiles.EXPECT().Delete(gomock.Any(), p.ID).Return(nil)
}

func TestEngineProfileSvc_DeleteHermesCredential(t *testing.T) {
	t.Run("Given the only Hermes profile on a serve When it is deleted Then this desktop's login for that serve is cleared", func(t *testing.T) {
		ctx, m, svc, memory := setupHermesProfileTest(t)
		deleted := savedHermesProfile(40, "ws://127.0.0.1:9119/")
		expectProfileDeleted(m, deleted)
		other := savedHermesProfile(41, "http://127.0.0.1:9200")
		m.profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{other}, nil)

		_, err := svc.Delete(ctx, &DeleteEngineProfileRequest{ID: 40})

		require.NoError(t, err)
		_, err = memory.Get(backendcred.HermesAccount(hermesServe))
		assert.ErrorIs(t, err, keychain.ErrNotFound, "the address is normalized before the slot is looked up")
	})

	t.Run("Given another Hermes profile still points at the same serve When one is deleted Then the shared login is kept", func(t *testing.T) {
		ctx, m, svc, memory := setupHermesProfileTest(t)
		deleted := savedHermesProfile(40, hermesServe)
		expectProfileDeleted(m, deleted)
		m.profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{
			deleted, savedHermesProfile(42, "ws://127.0.0.1:9119"),
		}, nil)

		_, err := svc.Delete(ctx, &DeleteEngineProfileRequest{ID: 40})

		require.NoError(t, err)
		stored, err := memory.Get(backendcred.HermesAccount(hermesServe))
		require.NoError(t, err)
		assert.Equal(t, "refresh-1", stored)
	})

	t.Run("Given the remaining profiles cannot be listed When a Hermes profile is deleted Then the delete succeeds and the login is kept", func(t *testing.T) {
		ctx, m, svc, memory := setupHermesProfileTest(t)
		expectProfileDeleted(m, savedHermesProfile(40, hermesServe))
		m.profiles.EXPECT().List(gomock.Any()).Return(nil, errors.New("db gone"))

		_, err := svc.Delete(ctx, &DeleteEngineProfileRequest{ID: 40})

		require.NoError(t, err)
		_, err = memory.Get(backendcred.HermesAccount(hermesServe))
		assert.NoError(t, err)
	})
}

func TestLogoutHermes_GivenSavedEngineProfile(t *testing.T) {
	t.Run("Given a saved Hermes profile showing a provider and user When logged out by profile Then the login is cleared and the profile no longer shows them", func(t *testing.T) {
		ctx, m, svc, memory := setupHermesProfileTest(t)
		m.profiles.EXPECT().Find(gomock.Any(), int64(40)).Return(savedHermesProfile(40, hermesServe), nil)
		var updated *engine_profile_entity.EngineProfile
		m.profiles.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
			updated = p
			return nil
		})

		_, err := svc.backends.LogoutHermes(ctx, &LogoutHermesRequest{EngineProfileID: 40, URL: "http://ignored.example"})

		require.NoError(t, err)
		require.NotNil(t, updated)
		assert.Empty(t, updated.HermesAuthProvider)
		assert.Empty(t, updated.HermesUserID)
		assert.Equal(t, hermesServe, updated.HermesURL)
		assert.Equal(t, svc.now(), updated.Updatetime)
		_, err = memory.Get(backendcred.HermesAccount(hermesServe))
		assert.ErrorIs(t, err, keychain.ErrNotFound, "the saved profile's address decides which login is dropped")
	})

	t.Run("Given a deleted engine profile When logged out by profile Then it reports not found and keeps the login", func(t *testing.T) {
		ctx, m, svc, memory := setupHermesProfileTest(t)
		m.profiles.EXPECT().Find(gomock.Any(), int64(40)).Return(nil, nil)

		_, err := svc.backends.LogoutHermes(ctx, &LogoutHermesRequest{EngineProfileID: 40, URL: hermesServe})

		requireSvcCode(t, err, code.EngineProfileNotFound)
		_, err = memory.Get(backendcred.HermesAccount(hermesServe))
		assert.NoError(t, err)
	})
}
