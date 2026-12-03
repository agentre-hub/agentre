package peer

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

type fakeSelfFacts struct{}

func (fakeSelfFacts) Current(context.Context) (syncwire.DeviceFactsReport, error) {
	return syncwire.DeviceFactsReport{CollectedAt: 100}, nil
}

func (fakeSelfFacts) Refresh(context.Context) (syncwire.DeviceFactsReport, error) {
	return syncwire.DeviceFactsReport{CollectedAt: 200}, nil
}

// 规格「设备页」:另一台桌面端在设备页点这台电脑的「刷新」,经账号中继调这里的
// device.facts —— 这条表项确实接到了这台电脑的情况上,答得出它。
// 刷新重探、不刷新交回缓存的那些分歧由 daemon 的 device_facts 用例覆盖。
func TestProtobufInboundRegistry_GivenAnotherDesktopAsksForFacts_ThenThisDesktopAnswers(t *testing.T) {
	client, ctx := peerControlClient(t, ProtobufInboundDeps{DeviceFacts: fakeSelfFacts{}})

	resp, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS),
		&agentrewire.DeviceFactsRequest{}, func() *agentrewire.DeviceFactsResponse { return &agentrewire.DeviceFactsResponse{} })
	require.NoError(t, err)
	require.Equal(t, int64(100), resp.GetCollectedAtMs())
}

// 没有通过握手的连接读不到这台电脑的情况。
func TestProtobufInboundRegistry_GivenAnUnauthenticatedConn_ThenDeviceFactsIsRefused(t *testing.T) {
	registry := NewProtobufInboundRegistry(ProtobufInboundDeps{DeviceFacts: fakeSelfFacts{}})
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
