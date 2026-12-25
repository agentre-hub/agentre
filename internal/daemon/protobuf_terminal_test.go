package daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

func TestBindProtobufConnRegistersTerminalMethods(t *testing.T) {
	t.Run("given a daemon-bound protobuf connection, when terminal open is called before auth, then method 21 reaches its auth guard", func(t *testing.T) {
		daemon, err := New(Options{DataDir: t.TempDir()})
		require.NoError(t, err)
		t.Cleanup(func() { closeDB(daemon.db) })
		clientTransport, serverTransport := protobufTestPipePair()
		client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
		server := protorpc.NewConn(serverTransport, daemon.protobufRegistry.Clone())
		daemon.bindProtobufConn(server)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go client.Serve(ctx)
		go server.Serve(ctx)

		_, err = protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_OPEN),
			&agentrewire.TerminalOpenRequest{TerminalId: "bound-term", Cols: 80, Rows: 24},
			func() *agentrewire.TerminalOpenResponse { return &agentrewire.TerminalOpenResponse{} })
		var rpcErr *protorpc.Error
		require.ErrorAs(t, err, &rpcErr)
		require.Equal(t, int32(-32001), rpcErr.Code)
	})
}
