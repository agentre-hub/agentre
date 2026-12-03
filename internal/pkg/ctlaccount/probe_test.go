package ctlaccount

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

type deviceListServer struct{ body string }

func (s deviceListServer) GetRaw(context.Context, string) ([]byte, error) { return []byte(s.body), nil }
func (deviceListServer) PostRaw(context.Context, string, []byte) ([]byte, error) {
	return nil, errors.New("unexpected write")
}

// probePeer 让每台设备对 ENGINE_TEST / ENGINE_DISCOVER 答它自己的错误，错误真的过一次线。
type probePeer struct {
	t       *testing.T
	answers map[string]error
}

func (probePeer) Close() {}

func (p probePeer) Open(ctx context.Context, target string) (*relaypeer.Conn, error) {
	answer, ok := p.answers[target]
	require.True(p.t, ok, target)
	registry := protorpc.NewRegistry()
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		func() *agentrewire.AuthAccountRequest { return &agentrewire.AuthAccountRequest{} },
		func(context.Context, *agentrewire.AuthAccountRequest) (*agentrewire.AuthAccountResponse, error) {
			return &agentrewire.AuthAccountResponse{Ok: true, ProtocolVersion: wireversion.Protocol}, nil
		})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_TEST),
		func() *agentrewire.EngineTestRequest { return &agentrewire.EngineTestRequest{} },
		func(context.Context, *agentrewire.EngineTestRequest) (*agentrewire.EngineTestResponse, error) {
			return &agentrewire.EngineTestResponse{Ok: true}, answer
		})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_DISCOVER),
		func() *agentrewire.EngineDiscoverRequest { return &agentrewire.EngineDiscoverRequest{} },
		func(context.Context, *agentrewire.EngineDiscoverRequest) (*agentrewire.EngineDiscoverResponse, error) {
			return &agentrewire.EngineDiscoverResponse{}, answer
		})
	client, server := relaypeer.Pipe()
	go protorpc.NewConn(protorpc.NewPayloadFrameConn(server), registry).Serve(ctx)
	return relaypeer.OpenChannel(ctx, client, "credential")
}

// Given 一台设备报同步版本不一致，When agrctl 测试供应商或发现模型，Then 说清是哪台、两端各是
// 什么版本；没点名设备时，另一台还没收到供应商不会把它盖成「稍后再试」，有一台能跑就用那台。
func TestProbes_GivenADeviceWithAnotherSyncVersion_ThenTheMismatchIsReportedWithItsDevice(t *testing.T) {
	const want = `agentred on device old-box and the account server use different sync versions (the server uses "0.2.0", agentred uses "0.1.0"); both sides must use the same version`
	mismatch := rpcerror.SyncVersionMismatch("0.2.0", "0.1.0")
	devices := deviceListServer{body: `{"devices":[
		{"id":1,"name":"old-box","kind":"agentred","fingerprint":"fp-old","online":true},
		{"id":2,"name":"new-box","kind":"agentred","fingerprint":"fp-new","online":true}]}`}
	for name, tc := range map[string]struct {
		device string
		other  error
		ok     bool
	}{
		"named":                                  {device: "old-box"},
		"any, the other has not received it yet": {other: rpcerror.ErrProviderMissing},
		"any, the other works":                   {ok: true},
	} {
		t.Run(name, func(t *testing.T) {
			client := New(Options{Server: devices, Peer: probePeer{t: t, answers: map[string]error{
				relaypeer.MachineTarget("fp-old"): mismatch, relaypeer.MachineTarget("fp-new"): tc.other,
			}}})
			in := ProbeInput{ProviderKey: "pk", Device: tc.device}
			_, testErr := client.TestProvider(context.Background(), in)
			_, _, discoverErr := client.DiscoverModels(context.Background(), in)
			for _, err := range []error{testErr, discoverErr} {
				if tc.ok {
					require.NoError(t, err)
					continue
				}
				assert.EqualError(t, err, want)
			}
		})
	}
}
