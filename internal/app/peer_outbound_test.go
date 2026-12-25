package app

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/peer_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// stubPeerSvc 是绑定层测试用的 PeerSvc 假实现：记录调用、返回可配置结果。
type stubPeerSvc struct {
	lastListFingerprint devicefp.Carrier
	lastAttach          peer_svc.AttachRequest
	lastSteer           peer_svc.SteerRequest
	lastChangeMode      peer_svc.ChangeSteerModeRequest
	lastClaim           peer_svc.ClaimQueuedRequest
	claimResult         *chat_svc.ClaimQueuedMessagesResponse
	lastCapabilities    peer_svc.CapabilitiesRequest
	capabilities        *peer_svc.SessionCapabilities
	lastRun             peer_svc.RunRequest
	lastAnswer          peer_svc.SubmitAnswerRequest
	lastPermission      peer_svc.SubmitToolPermissionRequest
	lastDetachSession   string
	runFreshResult      wire.RunAck
	runResult           wire.RunAck
	steerResult         wire.SteerResult
	listResult          *wire.SessionListResult
	lastListLimit       int
	attachResult        *wire.SessionAttachResult
	controlResult       *wire.PeerSessionControlResult
	err                 error
}

func (s *stubPeerSvc) ListSessions(_ context.Context, req peer_svc.ListSessionsRequest) (*wire.SessionListResult, error) {
	s.lastListFingerprint = req.Fingerprint
	s.lastListLimit = req.Limit
	return s.listResult, s.err
}
func (s *stubPeerSvc) RunFresh(_ context.Context, _ peer_svc.RunFreshRequest) (wire.RunAck, error) {
	return s.runFreshResult, s.err
}
func (s *stubPeerSvc) Run(_ context.Context, req peer_svc.RunRequest) (wire.RunAck, error) {
	s.lastRun = req
	return s.runResult, s.err
}
func (s *stubPeerSvc) Attach(_ context.Context, req peer_svc.AttachRequest) (*wire.SessionAttachResult, error) {
	s.lastAttach = req
	return s.attachResult, s.err
}
func (s *stubPeerSvc) Pull(_ context.Context, _ peer_svc.PullRequest) (*wire.SessionPullResult, error) {
	return &wire.SessionPullResult{Cursor: 1}, s.err
}
func (s *stubPeerSvc) Steer(_ context.Context, req peer_svc.SteerRequest) (wire.SteerResult, error) {
	s.lastSteer = req
	return s.steerResult, s.err
}
func (s *stubPeerSvc) ChangeSteerMode(_ context.Context, req peer_svc.ChangeSteerModeRequest) (wire.SteerResult, error) {
	s.lastChangeMode = req
	return s.steerResult, s.err
}
func (s *stubPeerSvc) ClaimQueued(_ context.Context, req peer_svc.ClaimQueuedRequest) (*chat_svc.ClaimQueuedMessagesResponse, error) {
	s.lastClaim = req
	return s.claimResult, s.err
}
func (s *stubPeerSvc) MessageQueue(fingerprint devicefp.Carrier, conversationID string) *peer_svc.PeerMessageQueue {
	return &peer_svc.PeerMessageQueue{Fingerprint: fingerprint, ConversationID: conversationID}
}
func (s *stubPeerSvc) Capabilities(_ context.Context, req peer_svc.CapabilitiesRequest) (*peer_svc.SessionCapabilities, error) {
	s.lastCapabilities = req
	return s.capabilities, s.err
}
func (s *stubPeerSvc) SubmitAnswer(_ context.Context, req peer_svc.SubmitAnswerRequest) (*wire.PeerSessionControlResult, error) {
	s.lastAnswer = req
	return s.controlResult, s.err
}
func (s *stubPeerSvc) SubmitToolPermission(_ context.Context, req peer_svc.SubmitToolPermissionRequest) (*wire.PeerSessionControlResult, error) {
	s.lastPermission = req
	return s.controlResult, s.err
}
func (s *stubPeerSvc) Detach(_ context.Context, _ devicefp.Carrier, conversationID string) error {
	s.lastDetachSession = conversationID
	return s.err
}
func (s *stubPeerSvc) Close() error { return nil }

// Given a wired peer service, when the binding is called, then it is a thin
// passthrough to peer_svc (parse → svc.X → return), and the desktop App-not-
// running sentinel surfaces unchanged.
func TestAppPeerBindings_GivenWiredService_WhenCalled_ThenPassThrough(t *testing.T) {
	stub := &stubPeerSvc{
		listResult:    &wire.SessionListResult{Sessions: []wire.SessionSummary{{ConversationID: convID(7)}}},
		attachResult:  &wire.SessionAttachResult{ConversationID: convID(7), LatestSeq: 12},
		controlResult: &wire.PeerSessionControlResult{AlreadyHandled: true},
		runResult:     wire.RunAck{ConversationID: convID(7)},
		capabilities:  &peer_svc.SessionCapabilities{Capabilities: []string{"image_input"}},
		steerResult:   wire.SteerResult{QueuedID: "desktop-42", Mode: agentruntime.DeliverInsert, Cancellable: true},
	}
	previous := peerSvcAccessor
	peerSvcAccessor = func() peer_svc.PeerSvc { return stub }
	t.Cleanup(func() { peerSvcAccessor = previous })

	a := &App{}
	ctx := context.Background()
	a.ctx = ctx

	list, err := a.PeerListSessions(peer_svc.ListSessionsRequest{Fingerprint: "sha256:peer-desktop", Limit: 20})
	require.NoError(t, err)
	assert.Equal(t, devicefp.Carrier("sha256:peer-desktop"), stub.lastListFingerprint)
	require.Len(t, list.Sessions, 1)

	att, err := a.PeerAttach(peer_svc.AttachRequest{Fingerprint: "sha256:peer-desktop", ConversationID: convID(7)})
	require.NoError(t, err)
	assert.Equal(t, int64(12), att.LatestSeq)

	receipt, err := a.PeerSteer(peer_svc.SteerRequest{Fingerprint: "sha256:peer-desktop", ConversationID: convID(7), Text: "接着干", Mode: agentruntime.DeliverInsert})
	require.NoError(t, err)
	assert.Equal(t, "接着干", stub.lastSteer.Text)
	assert.Equal(t, agentruntime.DeliverInsert, stub.lastSteer.Mode)
	assert.Equal(t, stub.steerResult, receipt)

	receipt, err = a.PeerChangeSteerMode(peer_svc.ChangeSteerModeRequest{Fingerprint: "sha256:peer-desktop", ConversationID: convID(7), QueuedID: "desktop-42", Mode: agentruntime.DeliverNow})
	require.NoError(t, err)
	assert.Equal(t, "desktop-42", stub.lastChangeMode.QueuedID)
	assert.Equal(t, agentruntime.DeliverNow, stub.lastChangeMode.Mode)
	assert.Equal(t, stub.steerResult, receipt)

	caps, err := a.PeerCapabilities(peer_svc.CapabilitiesRequest{Fingerprint: "sha256:peer-desktop", ConversationID: convID(7), BackendType: "codex"})
	require.NoError(t, err)
	assert.Equal(t, "codex", stub.lastCapabilities.BackendType)
	assert.Same(t, stub.capabilities, caps)

	// 空闲会话上开新一轮:与 Steer 并列的另一条路,同样只是穿透。
	ack, err := a.PeerRun(peer_svc.RunRequest{Fingerprint: "sha256:peer-desktop", ConversationID: convID(7), UserText: "空闲时也要发得出去"})
	require.NoError(t, err)
	assert.Equal(t, convID(7), stub.lastRun.ConversationID)
	assert.Equal(t, "空闲时也要发得出去", stub.lastRun.UserText)
	assert.Equal(t, convID(7), ack.ConversationID)

	res, err := a.PeerSubmitAnswer(peer_svc.SubmitAnswerRequest{Fingerprint: "sha256:peer-desktop", ConversationID: convID(7), RequestID: "req-1"})
	require.NoError(t, err)
	assert.True(t, res.AlreadyHandled, "alreadyHandled must reach the binding caller")

	require.NoError(t, a.PeerDetach("sha256:peer-desktop", convID(7)))
	assert.Equal(t, convID(7), stub.lastDetachSession)
}

// Given the desktop App on the target is not running, when the binding calls
// peer_svc, then the distinct sentinel is what the frontend sees (R2).
func TestAppPeerBindings_GivenDesktopAppNotRunning_ThenSentinelSurfaces(t *testing.T) {
	stub := &stubPeerSvc{err: errPeerServiceUnavailable}
	previous := peerSvcAccessor
	peerSvcAccessor = func() peer_svc.PeerSvc { return stub }
	t.Cleanup(func() { peerSvcAccessor = previous })

	a := &App{ctx: context.Background()}
	_, err := a.PeerListSessions(peer_svc.ListSessionsRequest{Fingerprint: "sha256:peer-desktop", Limit: 20})
	require.Error(t, err)
	assert.True(t, errors.Is(err, errPeerServiceUnavailable))
}

// Given the peer service is not wired (nil), when the binding is called, then
// it fails open with the sentinel instead of panicking.
func TestAppPeerBindings_GivenNoService_WhenCalled_ThenFailOpen(t *testing.T) {
	previous := peerSvcAccessor
	peerSvcAccessor = func() peer_svc.PeerSvc { return nil }
	t.Cleanup(func() { peerSvcAccessor = previous })

	a := &App{ctx: context.Background()}
	_, err := a.PeerListSessions(peer_svc.ListSessionsRequest{Fingerprint: "sha256:peer-desktop", Limit: 20})
	require.Error(t, err)
	assert.True(t, errors.Is(err, errPeerServiceUnavailable))
}

// 动远端队列的几个绑定都要把业务码带过桥:前端据它分「没有在跑的一轮」「没有这一条」「不知道对端收没
// 收到」。
func TestAppPeerQueueBindings_CarryTheBusinessCode(t *testing.T) {
	stub := &stubPeerSvc{err: &httputils.Error{Code: code.RemoteRunnerConnectionLost, Msg: "relay closed"}}
	previous := peerSvcAccessor
	peerSvcAccessor = func() peer_svc.PeerSvc { return stub }
	t.Cleanup(func() { peerSvcAccessor = previous })
	a := &App{ctx: context.Background()}

	for name, call := range map[string]func() error{
		"PeerSteer":           func() error { _, err := a.PeerSteer(peer_svc.SteerRequest{}); return err },
		"PeerChangeSteerMode": func() error { _, err := a.PeerChangeSteerMode(peer_svc.ChangeSteerModeRequest{}); return err },
		"PeerClaimQueued":     func() error { _, err := a.PeerClaimQueued(peer_svc.ClaimQueuedRequest{}); return err },
	} {
		assert.EqualError(t, call(), "agentre-code:20502 relay closed", name)
	}
}
