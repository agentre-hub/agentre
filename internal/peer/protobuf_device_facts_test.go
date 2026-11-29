package peer

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

type fakeSelfFacts struct{ refreshes int }

func (f *fakeSelfFacts) Current(context.Context) (syncwire.DeviceFactsReport, error) {
	return syncwire.DeviceFactsReport{CollectedAt: 100}, nil
}

func (f *fakeSelfFacts) Refresh(context.Context) (syncwire.DeviceFactsReport, error) {
	f.refreshes++
	return syncwire.DeviceFactsReport{CollectedAt: 200}, nil
}

// 规格「设备页」:另一台桌面端在设备页点这台电脑的「刷新」,经账号中继调这里的
// device.facts —— 这台电脑立即重探(并照常报给 server),交回新情况;不刷新时交回记下的那份。
func TestProtobufInboundRegistry_GivenAnotherDesktopAsksForFacts_ThenThisDesktopAnswersAndRefreshReprobes(t *testing.T) {
	source := &fakeSelfFacts{}
	client, ctx := peerControlClient(t, ProtobufInboundDeps{DeviceFacts: source})
	call := func(refresh bool) (*agentrewire.DeviceFactsResponse, error) {
		return protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS),
			&agentrewire.DeviceFactsRequest{Refresh: refresh}, func() *agentrewire.DeviceFactsResponse { return &agentrewire.DeviceFactsResponse{} })
	}

	current, err := call(false)
	require.NoError(t, err)
	require.Equal(t, int64(100), current.GetCollectedAtMs())
	require.Equal(t, 0, source.refreshes)

	refreshed, err := call(true)
	require.NoError(t, err)
	require.Equal(t, int64(200), refreshed.GetCollectedAtMs())
	require.Equal(t, 1, source.refreshes)
}

// 没有通过握手的连接读不到这台电脑的情况。
func TestProtobufInboundRegistry_GivenAnUnauthenticatedConn_ThenDeviceFactsIsRefused(t *testing.T) {
	registry := NewProtobufInboundRegistry(ProtobufInboundDeps{DeviceFacts: &fakeSelfFacts{}})
	clientTransport, serverTransport := peerProtoPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, registry)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Serve(ctx)
	go server.Serve(ctx)
	_, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS),
		&agentrewire.DeviceFactsRequest{}, func() *agentrewire.DeviceFactsResponse { return &agentrewire.DeviceFactsResponse{} })
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, int32(-32001), rpcErr.Code)
}
