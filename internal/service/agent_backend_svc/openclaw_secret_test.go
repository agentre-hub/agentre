package agent_backend_svc

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
)

type failingOpenClawKeychain struct {
	setErr error
}

func (f *failingOpenClawKeychain) Get(string) (string, error) { return "", keychain.ErrNotFound }
func (f *failingOpenClawKeychain) Set(string, string) error   { return f.setErr }
func (f *failingOpenClawKeychain) Delete(string) error        { return nil }

func TestOpenClawTokenIsNotPartOfWailsDTOs(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeOf(BackendItem{}),
		reflect.TypeOf(EngineProfileItem{}),
		reflect.TypeOf(CreateEngineProfileRequest{}),
		reflect.TypeOf(UpdateEngineProfileRequest{}),
		reflect.TypeOf(TestBackendRequest{}),
		reflect.TypeOf(TestBackendResponse{}),
	} {
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			searchable := strings.ToLower(field.Name + " " + field.Tag.Get("json"))
			if field.Name == "HasToken" && (typ == reflect.TypeOf(BackendItem{}) || typ == reflect.TypeOf(EngineProfileItem{})) {
				assert.Equal(t, reflect.Bool, field.Type.Kind())
				continue
			}
			assert.NotContains(t, searchable, "token", "%s must not expose a token field", typ.Name())
			assert.NotContains(t, searchable, "secret", "%s must not expose a secret field", typ.Name())
		}
	}
}

func openClawView(syncID string) *agent_backend_entity.AgentBackend {
	p := savedOpenClawProfile(83)
	p.SyncID = syncID
	return agent_backend_entity.NewAgentBackend(p, "")
}

func TestOpenClawTokenSlot_IsKeyedBySyncID(t *testing.T) {
	t.Run("Given a token saved under the profile's sync_id when listing then has_token is reported and another sync_id's slot is not", func(t *testing.T) {
		svc := &agentBackendSvc{now: func() int64 { return 1 }}
		memory := keychain.NewMemory()
		svc.secrets = memory
		require.NoError(t, memory.Set(backendcred.OpenClawTokenAccount("sync-openclaw-83"), strings.Repeat("h", 40)))

		assert.True(t, svc.buildItem(openClawView("sync-openclaw-83"), nil, backendItemLookup{}).HasToken)
		assert.False(t, svc.buildItem(openClawView("sync-openclaw-other"), nil, backendItemLookup{}).HasToken,
			"two views that do not share a sync_id must not share a token")
	})

	t.Run("Given a view without a sync_id when listing then no token is reported", func(t *testing.T) {
		svc := &agentBackendSvc{now: func() int64 { return 1 }}
		svc.secrets = keychain.NewMemory()

		assert.False(t, svc.buildItem(openClawView(""), nil, backendItemLookup{}).HasToken)
	})

	t.Run("Given create cannot key a token because the profile has no sync_id then the profile is rolled back and nothing is stored", func(t *testing.T) {
		ctx, m, svc := setupEngineProfileTest(t)
		memory := &recordingSecretStore{Keychain: keychain.NewMemory()}
		svc.backends.secrets = memory
		m.profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(activeProfile(1, "codex", true), nil)
		m.profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *agent_backend_entity.EngineProfile) error {
			p.ID = 85
			return nil
		})
		m.profiles.EXPECT().Delete(gomock.Any(), int64(85)).Return(nil)

		response, err := svc.CreateOpenClaw(ctx, openClawProfileCreateRequest(), strings.Repeat("n", 40))

		assert.Error(t, err)
		assert.Nil(t, response)
		assert.Empty(t, memory.written)
	})
}
