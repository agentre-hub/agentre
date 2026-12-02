package handlers_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// Given 已配对的桌面端 desk-a 经直连发来一轮并附带了租约、这一轮结束后会话进程仍在,
// When agentred 解除与 desk-a 的配对,Then 它附带的 key 不再提供给网关 —— 即使会话进程
// 还持着它。
func TestRuntime_SessionLeases_GivenTheAttachingDesktopIsUnpaired_ThenItsKeyIsNoLongerServed(t *testing.T) {
	turn := make(chan agentruntime.Event)
	rt := newSessionProcessRT(turn)
	f := newSessionLeaseFixture(t, rt)

	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN),
		func() *agentrewire.RuntimeRunRequest { return &agentrewire.RuntimeRunRequest{} },
		f.h.Run)
	clientSide, serverSide := relaypeer.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverSide), reg)
	server.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "desk-a"})
	go server.Serve(ctx)
	client := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientSide), protorpc.NewRegistry())
	go client.Serve(ctx)

	_, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		}),
		ConversationId: convID(406),
		ProviderLeases: []*agentrewire.ProviderLease{{
			ProviderKey: "pk-1", ApiKey: "desk-key", ExpiresAt: f.clock.Now().Add(24 * time.Hour).UnixMilli(),
		}},
	}, func() *agentrewire.RuntimeRunResponse { return &agentrewire.RuntimeRunResponse{} })
	require.NoError(t, err)
	close(turn)
	// 这一轮的 fanout 在终态帧之后才把租约交给会话进程；等它真的收尾，而不是睡一觉。
	require.Eventually(t, func() bool { return handlers.RunLeasesSettled(f.h, convID(406)) },
		2*time.Second, time.Millisecond, "the turn's fanout has not settled its leases yet")
	key, err := f.gatewayKey()
	require.NoError(t, err, "the session process still holds the lease")
	assert.Equal(t, "desk-key", key)

	f.leases.RevokeAttachedBy("desk-a")

	_, err = f.gatewayKey()
	assert.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
	close(rt.process)
}
