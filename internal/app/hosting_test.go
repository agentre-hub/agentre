package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/hosting_svc"
)

type spyHostingSvc struct {
	statusView      *hosting_svc.HostingView
	statusErr       error
	enableCalled    int
	pushBaseCalled  int
	updateCalled    int
	clearCalled     int
	syncCalled      int
	disableCalled   int
	deleteCalled    int
	invalidateCount atomic.Int32
	ensureDeviceID  atomic.Int64
	lastUpstream    string
	lastToken       *string
}

func (s *spyHostingSvc) Status(_ context.Context, _ int64, _ bool) (*hosting_svc.HostingView, error) {
	if s.statusErr != nil {
		return nil, s.statusErr
	}
	return s.statusView, nil
}
func (s *spyHostingSvc) Enable(_ context.Context, _ int64, upstreamURL string, token *string) (*hosting_svc.HostingView, error) {
	s.enableCalled++
	s.lastUpstream = upstreamURL
	s.lastToken = token
	return s.statusView, nil
}
func (s *spyHostingSvc) PushBase(_ context.Context, _ int64) (*hosting_svc.HostingView, error) {
	s.pushBaseCalled++
	return s.statusView, nil
}
func (s *spyHostingSvc) UpdateUpstream(_ context.Context, _ int64, upstreamURL string, token *string) (*hosting_svc.HostingView, error) {
	s.updateCalled++
	s.lastUpstream = upstreamURL
	s.lastToken = token
	return s.statusView, nil
}
func (s *spyHostingSvc) ClearToken(_ context.Context, _ int64) (*hosting_svc.HostingView, error) {
	s.clearCalled++
	return s.statusView, nil
}
func (s *spyHostingSvc) SyncNow(_ context.Context, _ int64) (*hosting_svc.HostingView, error) {
	s.syncCalled++
	return s.statusView, nil
}
func (s *spyHostingSvc) Disable(_ context.Context, _ int64) (*hosting_svc.HostingView, error) {
	s.disableCalled++
	return s.statusView, nil
}
func (s *spyHostingSvc) DeleteRepo(_ context.Context, _ int64) (*hosting_svc.HostingView, error) {
	s.deleteCalled++
	return s.statusView, nil
}
func (s *spyHostingSvc) EnsureRemotesForProject(_ context.Context, _ int64, _ bool) {}
func (s *spyHostingSvc) EnsureRemotesForDevice(_ context.Context, deviceID int64) {
	s.ensureDeviceID.Store(deviceID)
}
func (s *spyHostingSvc) InvalidateCache() { s.invalidateCount.Add(1) }

func TestAppHostingBindings_DelegateThinlyToHostingSvc(t *testing.T) {
	spy := &spyHostingSvc{
		statusView: &hosting_svc.HostingView{
			State:   hosting_svc.StateEnabled,
			RepoURL: "https://app.agentrehub.com/git/p1.git",
		},
	}
	prev := hosting_svc.Default()
	hosting_svc.Register(spy)
	t.Cleanup(func() { hosting_svc.Register(prev) })

	a := &App{ctx: context.Background()}

	got, err := a.ProjectHostingGet(1)
	require.NoError(t, err)
	assert.Equal(t, hosting_svc.StateEnabled, got.State)

	tok := "ghp_tok"
	_, err = a.ProjectHostingEnable(1, "https://github.com/org/repo.git", &tok)
	require.NoError(t, err)
	assert.Equal(t, 1, spy.enableCalled)
	assert.Equal(t, "https://github.com/org/repo.git", spy.lastUpstream)
	require.NotNil(t, spy.lastToken)
	assert.Equal(t, "ghp_tok", *spy.lastToken)

	_, err = a.ProjectHostingPushBase(1)
	require.NoError(t, err)
	assert.Equal(t, 1, spy.pushBaseCalled)

	_, err = a.ProjectHostingUpdateUpstream(1, "https://github.com/org/repo2.git", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, spy.updateCalled)
	assert.Nil(t, spy.lastToken)

	_, err = a.ProjectHostingClearToken(1)
	require.NoError(t, err)
	assert.Equal(t, 1, spy.clearCalled)

	_, err = a.ProjectHostingSync(1)
	require.NoError(t, err)
	assert.Equal(t, 1, spy.syncCalled)

	_, err = a.ProjectHostingDisable(1)
	require.NoError(t, err)
	assert.Equal(t, 1, spy.disableCalled)

	_, err = a.ProjectHostingDelete(1)
	require.NoError(t, err)
	assert.Equal(t, 1, spy.deleteCalled)
}
