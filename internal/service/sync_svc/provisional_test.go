package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 新电脑第一次打开时还没登录，会按本机 CLI 自动建一套引擎配置；再登录到已有配置的账号，
// 这一套不该变成账号里的第二份，更不该把账号默认换掉（规格 2026-12-18 决策 14）。
// 断言落在「账号里最后有什么、默认是谁」上。

// memEngines 是引擎配置仓储的内存替身，账号默认唯一、软删与真仓储同义。
type memEngines struct {
	engine_profile_repo.EngineProfileRepo
	rows []*engine_profile_entity.EngineProfile
	used map[int64]bool
}

func (m *memEngines) active() []*engine_profile_entity.EngineProfile {
	return slices.DeleteFunc(slices.Clone(m.rows), func(p *engine_profile_entity.EngineProfile) bool {
		return p.Status != consts.ACTIVE
	})
}

func (m *memEngines) bySyncID(syncID string) *engine_profile_entity.EngineProfile {
	for _, p := range m.rows {
		if p.SyncID == syncID {
			return p
		}
	}
	return nil
}

func (m *memEngines) List(context.Context) ([]*engine_profile_entity.EngineProfile, error) {
	return m.active(), nil
}

func (m *memEngines) Create(_ context.Context, p *engine_profile_entity.EngineProfile) error {
	p.ID = int64(len(m.rows) + 1)
	m.rows = append(m.rows, p)
	return p.MarshalConfig()
}

func (m *memEngines) SetAccountDefault(_ context.Context, id int64) error {
	for _, p := range m.rows {
		p.IsAccountDefault = p.ID == id
	}
	return nil
}

func (m *memEngines) Delete(_ context.Context, id int64) error {
	for _, p := range m.rows {
		if p.ID == id {
			p.Status = consts.DELETE
		}
	}
	return nil
}

func (m *memEngines) IsUsed(_ context.Context, id int64) (bool, error) { return m.used[id], nil }

// engineState 让同步元数据替身认得内存里的引擎配置行。
type engineState struct {
	*fakeSyncState
	engines *memEngines
}

func (s *engineState) FindRow(_ context.Context, kind, syncID string, dest any) (bool, error) {
	p := s.engines.bySyncID(syncID)
	if kind != syncwire.KindEngineProfile || p == nil {
		return false, nil
	}
	*dest.(*engine_profile_entity.EngineProfile) = *p
	return true, nil
}

func (s *engineState) SaveMeta(ctx context.Context, kind, syncID string, meta syncmeta_entity.SyncMeta) error {
	if p := s.engines.bySyncID(syncID); kind == syncwire.KindEngineProfile && p != nil {
		p.SyncMeta = meta
	}
	return s.fakeSyncState.SaveMeta(ctx, kind, syncID, meta)
}

func (s *engineState) ClaimForAccount(
	ctx context.Context, kind string, accountID int64, except ...string,
) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindEngineProfile {
		return s.fakeSyncState.ClaimForAccount(ctx, kind, accountID, except...)
	}
	var out []syncstate_repo.ClaimedRow
	for _, p := range s.engines.active() {
		if p.SyncAccountID != accountID && !slices.Contains(except, p.SyncID) {
			p.SyncAccountID = accountID
			out = append(out, syncstate_repo.ClaimedRow{SyncID: p.SyncID})
		}
	}
	return out, nil
}

// engineWorld 是一台还没登录的新电脑，加上它将要登录的账号。
type engineWorld struct {
	*harness
	t       *testing.T
	ctx     context.Context
	account *accountServer
	engines *memEngines
	changed [][]string
}

func newEngineWorld(t *testing.T) *engineWorld {
	t.Helper()
	h := newHarness(t, false)
	w := &engineWorld{
		harness: h, t: t, ctx: context.Background(), account: newAccountServer(),
		engines: &memEngines{used: map[int64]bool{}},
	}
	prev := engine_profile_repo.EngineProfile()
	engine_profile_repo.RegisterEngineProfile(w.engines)
	syncstate_repo.RegisterSyncState(&engineState{fakeSyncState: h.state, engines: w.engines})
	SetConfigChangeEmitter(func(kinds []string) { w.changed = append(w.changed, kinds) })
	t.Cleanup(func() {
		engine_profile_repo.RegisterEngineProfile(prev)
		SetConfigChangeEmitter(nil)
	})
	h.svc.adapters[syncwire.KindEngineProfile] = engineProfileAdapter{}
	h.svc.transport = w.account
	return w
}

// autoAdd 是启动时按本机 CLI 自动建的一份：第一份顺带成为账号默认。
func (w *engineWorld) autoAdd(syncID, typ string) *engine_profile_entity.EngineProfile {
	w.t.Helper()
	p := &engine_profile_entity.EngineProfile{
		Type: typ, Name: typ, Status: consts.ACTIVE, IsAccountDefault: len(w.engines.active()) == 0,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: syncID},
	}
	require.NoError(w.t, w.engines.Create(w.ctx, p))
	w.svc.NotifyLocalChange(w.ctx, LocalChange{
		Kind: syncwire.KindEngineProfile, LocalID: p.ID, Op: OpCreate, Meta: p.SyncMeta, Provisional: true,
	})
	return p
}

func (w *engineWorld) accountHas(syncID string, p syncwire.EngineProfilePayload) {
	w.t.Helper()
	body, err := json.Marshal(p)
	require.NoError(w.t, err)
	w.account.put(syncwire.KindEngineProfile, syncID, string(body))
}

func (w *engineWorld) login() {
	w.row.ServerURL, w.row.ServerUserID, w.row.DeviceID, w.row.KeychainAccount = serverA, 7, 3, "k"
}

func (w *engineWorld) sync() {
	w.t.Helper()
	require.NoError(w.t, w.svc.SyncOnce(w.ctx))
}

// localProfiles 是本机还活着的配置。
func (w *engineWorld) localProfiles() []string {
	active := w.engines.active()
	out := make([]string, 0, len(active))
	for _, p := range active {
		out = append(out, p.SyncID)
	}
	return out
}

// accountProfiles 是账号里的配置 → 是不是账号默认。
func (w *engineWorld) accountProfiles() map[string]bool {
	w.t.Helper()
	out := map[string]bool{}
	for _, row := range w.account.rows {
		if row.Kind != syncwire.KindEngineProfile || row.DeletedAt != 0 {
			continue
		}
		var p syncwire.EngineProfilePayload
		require.NoError(w.t, json.Unmarshal(row.Payload, &p))
		out[row.SyncID] = p.AccountDefault
	}
	return out
}

func (w *engineWorld) pushedProfiles() []string {
	var out []string
	for _, batch := range w.account.pushed {
		for _, it := range batch {
			if it.Kind == syncwire.KindEngineProfile {
				out = append(out, it.SyncID)
			}
		}
	}
	return out
}

func TestSync_GivenAutoAddedProfilesOnANewMachine_WhenSigningInToAnAccountThatHasTheSame_ThenTheAccountNeverSeesThem(t *testing.T) {
	w := newEngineWorld(t)
	w.accountHas("acc-claude", syncwire.EngineProfilePayload{Type: "claudecode", Name: "我的 Claude", AccountDefault: true})
	w.autoAdd("new-claude", "claudecode")

	w.login()
	w.sync()

	assert.Empty(t, w.pushedProfiles(), "推上去再删，别的设备会看见它一闪而过，还会改掉账号默认")
	assert.Equal(t, map[string]bool{"acc-claude": true}, w.accountProfiles())
	assert.Equal(t, []string{"acc-claude"}, w.localProfiles())
	assert.Contains(t, w.changed, []string{syncwire.KindEngineProfile}, "本机列表少了一份，界面要重读")

	w.sync()
	assert.Equal(t, []string{"acc-claude"}, w.localProfiles())
	assert.Empty(t, w.pushedProfiles())
}

func TestSync_GivenAutoAddedProfiles_WhenSigningInToAnEmptyAccount_ThenTheyBecomeTheAccountsInTheSameRound(t *testing.T) {
	w := newEngineWorld(t)
	w.autoAdd("new-claude", "claudecode")
	w.autoAdd("new-codex", "codex")

	w.login()
	w.sync()

	assert.Equal(t, map[string]bool{"new-claude": true, "new-codex": false}, w.accountProfiles())
	assert.Equal(t, []string{"new-claude", "new-codex"}, w.localProfiles())
}

func TestSync_GivenTheAccountLacksOneOfTheRuntimes_ThenOnlyThatOneIsAddedAndTheAccountDefaultStays(t *testing.T) {
	w := newEngineWorld(t)
	w.accountHas("acc-codex", syncwire.EngineProfilePayload{Type: "codex", Name: "Codex", AccountDefault: true})
	w.autoAdd("new-claude", "claudecode")
	w.autoAdd("new-codex", "codex")

	w.login()
	w.sync()

	assert.Equal(t, map[string]bool{"acc-codex": true, "new-claude": false}, w.accountProfiles())
	assert.ElementsMatch(t, []string{"acc-codex", "new-claude"}, w.localProfiles())
}

// 绑了供应商的同类配置是另一种用法，与扫描时的跳过规则（决策 8）同一口径。
func TestSync_GivenTheAccountsSameRuntimeIsBoundToAProvider_ThenTheAutoAddedOneIsKept(t *testing.T) {
	w := newEngineWorld(t)
	w.accountHas("acc-claude", syncwire.EngineProfilePayload{
		Type: "claudecode", Name: "Claude 走供应商", ProviderKey: "prov-1", AccountDefault: true,
	})
	w.autoAdd("new-claude", "claudecode")

	w.login()
	w.sync()

	assert.Equal(t, map[string]bool{"acc-claude": true, "new-claude": false}, w.accountProfiles())
}

func TestSync_GivenTheUserAlreadyTouchedOrUsedAnAutoAddedProfile_ThenItIsKept(t *testing.T) {
	for name, claim := range map[string]func(w *engineWorld, p *engine_profile_entity.EngineProfile){
		"edited": func(w *engineWorld, p *engine_profile_entity.EngineProfile) {
			p.Name = "改过名字"
			w.svc.NotifyLocalChange(w.ctx, LocalChange{
				Kind: syncwire.KindEngineProfile, LocalID: p.ID, Op: OpUpdate, Meta: p.SyncMeta,
			})
		},
		"used by a member or a conversation": func(w *engineWorld, p *engine_profile_entity.EngineProfile) {
			w.engines.used[p.ID] = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newEngineWorld(t)
			w.accountHas("acc-claude", syncwire.EngineProfilePayload{Type: "claudecode", Name: "Claude", AccountDefault: true})
			claim(w, w.autoAdd("new-claude", "claudecode"))

			w.login()
			w.sync()

			assert.ElementsMatch(t, []string{"acc-claude", "new-claude"}, w.localProfiles())
			assert.Contains(t, w.accountProfiles(), "new-claude")
		})
	}
}

// 账号默认永远要有一份：账号那边谁都没标默认时，不能把本机唯一的默认删掉。
func TestSync_GivenTheAccountHasNoDefault_ThenTheLocalDefaultIsKept(t *testing.T) {
	w := newEngineWorld(t)
	w.accountHas("acc-claude", syncwire.EngineProfilePayload{Type: "claudecode", Name: "Claude"})
	w.autoAdd("new-claude", "claudecode")

	w.login()
	w.sync()

	assert.Equal(t, map[string]bool{"acc-claude": false, "new-claude": true}, w.accountProfiles())
}

// 看不全账号就还不能裁定：先不推，下一轮拉完再说。
func TestSync_GivenTheAccountCannotBeReadYet_ThenTheAutoAddedProfileWaits(t *testing.T) {
	w := newEngineWorld(t)
	w.accountHas("acc-claude", syncwire.EngineProfilePayload{Type: "claudecode", Name: "Claude", AccountDefault: true})
	w.autoAdd("new-claude", "claudecode")
	w.login()

	w.account.onPull = func(pullCall) error { return errors.New("offline") }
	require.Error(t, w.svc.SyncOnce(w.ctx))
	assert.Empty(t, w.pushedProfiles())
	assert.Equal(t, []string{"new-claude"}, w.localProfiles())

	w.account.onPull = nil
	w.sync()
	assert.Empty(t, w.pushedProfiles())
	assert.Equal(t, []string{"acc-claude"}, w.localProfiles())
}

// 已登录时自动建的前提就是「账号确实为空」，没有什么可等的。
func TestSync_GivenAProfileIsAutoAddedWhileSignedIn_ThenItIsPushedRightAway(t *testing.T) {
	w := newEngineWorld(t)
	w.login()
	w.autoAdd("new-claude", "claudecode")

	assert.Equal(t, map[string]bool{"new-claude": true}, w.accountProfiles())
}
