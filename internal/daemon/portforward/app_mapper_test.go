package portforward_test

import (
	"context"
	"net"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

type memPortForwardRepo struct {
	mu     sync.Mutex
	nextID int64
	rows   map[int64]*port_forward_entity.PortForward
}

func newMemPortForwardRepo() *memPortForwardRepo {
	return &memPortForwardRepo{
		nextID: 1,
		rows:   make(map[int64]*port_forward_entity.PortForward),
	}
}

func (r *memPortForwardRepo) Create(_ context.Context, p *port_forward_entity.PortForward) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.rows {
		if existing.Target == p.Target {
			return portforward.ErrPortTaken
		}
	}
	cp := *p
	cp.ID = r.nextID
	r.nextID++
	r.rows[cp.ID] = &cp
	p.ID = cp.ID
	return nil
}

func (r *memPortForwardRepo) Get(_ context.Context, id int64) (*port_forward_entity.PortForward, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[id]
	if !ok {
		return nil, nil
	}
	cp := *row
	return &cp, nil
}

func (r *memPortForwardRepo) FindByTarget(_ context.Context, target string) (*port_forward_entity.PortForward, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.Target == target {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *memPortForwardRepo) List(_ context.Context) ([]*port_forward_entity.PortForward, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*port_forward_entity.PortForward, 0, len(r.rows))
	for _, row := range r.rows {
		cp := *row
		out = append(out, &cp)
	}
	return out, nil
}

func (r *memPortForwardRepo) SetEnabled(_ context.Context, id int64, enabled bool) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[id]
	if !ok {
		return 0, nil
	}
	row.Enabled = enabled
	return 1, nil
}

func (r *memPortForwardRepo) UpdateTarget(_ context.Context, id int64, port int, target string, enabled bool) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[id]
	if !ok {
		return 0, nil
	}
	for otherID, other := range r.rows {
		if otherID != id && other.Target == target {
			return 0, portforward.ErrPortTaken
		}
	}
	row.Port = port
	row.Target = target
	row.Enabled = enabled
	return 1, nil
}

func (r *memPortForwardRepo) Delete(_ context.Context, id int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.rows[id]; !ok {
		return 0, nil
	}
	delete(r.rows, id)
	return 1, nil
}

var _ port_forward_repo.PortForwardRepo = (*memPortForwardRepo)(nil)

func TestAppMapper_PreservesIDOnPortChangeAndSuspendRestore(t *testing.T) {
	ctx := context.Background()
	repo := newMemPortForwardRepo()
	mapper := portforward.NewAppMapper(repo)

	// 1. Sync on unknown app must not create a mapping.
	require.NoError(t, mapper.Sync(ctx, "app-a", 41001))
	rows, err := repo.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, rows)

	// 2. Ensure creates mapping with reserved prefix.
	id1, err := mapper.Ensure(ctx, "app-a", 41001)
	require.NoError(t, err)
	require.NotZero(t, id1)
	row, err := repo.Get(ctx, id1)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.True(t, portforward.IsAppOwnedPortForwardName(row.Name))
	assert.Equal(t, "http://127.0.0.1:41001", row.Target)
	assert.True(t, row.Enabled)

	// 3. Suspend parks the mapping: disabled, port=0, un-diallable unique target, same ID.
	require.NoError(t, mapper.Suspend(ctx, "app-a"))
	parked, err := repo.Get(ctx, id1)
	require.NoError(t, err)
	require.NotNil(t, parked)
	assert.Equal(t, id1, parked.ID)
	assert.False(t, parked.Enabled)
	assert.Equal(t, 0, parked.Port)
	assert.Equal(t, portforward.ParkedAppTarget("app-a"), parked.Target)

	// DialDeclared on parked mapping must return ErrDisabled without dialing.
	dialed := false
	h := portforward.NewHandlers(portforward.Options{
		Repo: repo,
		Dial: func(context.Context, portforward.Target) (net.Conn, error) {
			dialed = true
			return nil, nil
		},
	})
	_, _, dialErr := h.DialDeclared(ctx, id1)
	assert.ErrorIs(t, dialErr, portforward.ErrDisabled)
	assert.False(t, dialed)

	// 4. Sync restores parked mapping on a new port in-place, preserving ID.
	require.NoError(t, mapper.Sync(ctx, "app-a", 41002))
	restored, err := repo.Get(ctx, id1)
	require.NoError(t, err)
	require.NotNil(t, restored)
	assert.Equal(t, id1, restored.ID)
	assert.True(t, restored.Enabled)
	assert.Equal(t, 41002, restored.Port)
	assert.Equal(t, "http://127.0.0.1:41002", restored.Target)

	// 5. Ensure on another port also updates in-place, preserving ID.
	id2, err := mapper.Ensure(ctx, "app-a", 41003)
	require.NoError(t, err)
	assert.Equal(t, id1, id2, "mapping id must remain stable across port changes")
	updated, err := repo.Get(ctx, id1)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:41003", updated.Target)
	assert.True(t, updated.Enabled)

	// 6. Remove deletes the row.
	require.NoError(t, mapper.Remove(ctx, "app-a"))
	gone, err := repo.Get(ctx, id1)
	require.NoError(t, err)
	assert.Nil(t, gone)
}

func TestAppMapper_TargetCollisionParksOtherAppNeverStealsID(t *testing.T) {
	ctx := context.Background()
	repo := newMemPortForwardRepo()
	mapper := portforward.NewAppMapper(repo)

	idA, err := mapper.Ensure(ctx, "app-a", 42000)
	require.NoError(t, err)

	// App B starts on port 42000 while app A still holds that target (e.g. stale row).
	idB, err := mapper.Ensure(ctx, "app-b", 42000)
	require.NoError(t, err)
	assert.NotEqual(t, idA, idB, "must never return another app's mapping id")

	rowA, err := repo.Get(ctx, idA)
	require.NoError(t, err)
	require.NotNil(t, rowA)
	assert.False(t, rowA.Enabled, "colliding app-a mapping must be parked")
	assert.Equal(t, 0, rowA.Port)
	assert.Equal(t, portforward.ParkedAppTarget("app-a"), rowA.Target)

	rowB, err := repo.Get(ctx, idB)
	require.NoError(t, err)
	require.NotNil(t, rowB)
	assert.True(t, rowB.Enabled)
	assert.Equal(t, "http://127.0.0.1:42000", rowB.Target)
}

func TestAppMapper_TargetHeldByManualMappingReusesManualID(t *testing.T) {
	ctx := context.Background()
	repo := newMemPortForwardRepo()
	manual := &port_forward_entity.PortForward{
		Port:    43000,
		Name:    "my manual forward",
		Target:  "http://127.0.0.1:43000",
		Enabled: false,
	}
	require.NoError(t, repo.Create(ctx, manual))

	mapper := portforward.NewAppMapper(repo)
	id, err := mapper.Ensure(ctx, "app-c", 43000)
	require.NoError(t, err)
	assert.Equal(t, manual.ID, id)

	got, err := repo.Get(ctx, manual.ID)
	require.NoError(t, err)
	assert.True(t, got.Enabled)
}

func TestHandlers_ListHidesAppOwnedMappings(t *testing.T) {
	ctx := context.Background()
	repo := newMemPortForwardRepo()
	manual := &port_forward_entity.PortForward{
		Port:    3000,
		Name:    "manual dev",
		Target:  "http://127.0.0.1:3000",
		Enabled: true,
	}
	require.NoError(t, repo.Create(ctx, manual))

	mapper := portforward.NewAppMapper(repo)
	appID, err := mapper.Ensure(ctx, "status-board", 41234)
	require.NoError(t, err)

	h := portforward.NewHandlers(portforward.Options{Repo: repo})
	resp, err := h.List(ctx, &agentrewire.PortForwardListRequest{})
	require.NoError(t, err)
	require.Len(t, resp.GetMappings(), 1)
	assert.Equal(t, manual.ID, resp.GetMappings()[0].GetId())
	assert.NotEqual(t, appID, resp.GetMappings()[0].GetId())
}
