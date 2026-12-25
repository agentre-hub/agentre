package peer

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo/mock_port_forward_repo"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// Given 桌面端作为被访问的一方接下一条连接,When 看这条连接的注册面,Then 转发流族
// 三个方法都在上面,而且都在鉴权闸门后面。
//
// 断言打在**生产装配**上(newDevicePortForward + bindProtobufConn):测试里自己拼一份
// 会把「桌面端的每条连接到底挂了什么」偷换成「我这条用例挂了什么」,而后者永远是对的。
//
// 这一族不在 daemon 级注册面上,contract guard 那条也就问不到它 —— 少了这条用例,整族
// 可以一行不落地写完却从没被挂上去:编译绿、测试绿、浏览器打不开。
func TestBindProtobufConn_GivenADesktopBeingAccessed_WhenAConnectionArrives_ThenTheStreamFamilyIsRegistered(t *testing.T) {
	inbound := &Inbound{
		protobufRegistry: protorpc.NewRegistry(),
		portForward:      newDevicePortForward(),
	}

	clientTransport, serverTransport := peerProtoPipePair()
	server := protorpc.NewConn(serverTransport, inbound.protobufRegistry.Clone())
	inbound.bindProtobufConn(server)
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Serve(ctx)
	go server.Serve(ctx)

	registered := make(map[uint32]bool)
	for _, method := range server.Registry().RegisteredMethods() {
		registered[method] = true
	}
	for _, method := range []agentrewire.RpcMethod{
		agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN,
		agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CLOSE,
		agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_ACK,
	} {
		assert.True(t, registered[uint32(method)], "桌面端的每条连接上必须挂着 %s", method)
	}

	// 没握手的对端连一条流都不该开得动。答的必须是 -32001 而不是 -32601:后者说的是
	// 「这台机器没有这个能力」,那是另一件事,调用方据它换一台机器。
	_, err := protorpc.CallMethod(ctx, client,
		uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		&agentrewire.PortForwardOpenRequest{StreamId: "s1", Port: 3000, Method: "GET", Path: "/"},
		func() *agentrewire.PortForwardOpenResponse { return &agentrewire.PortForwardOpenResponse{} })
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.EqualValues(t, rpcerror.CodeUnauthorized, rpcErr.Code, "转发流族必须在鉴权闸门后面")
}

// Given 一条此刻没有通过鉴权的连接,When 它发来上行通知,Then 一个字节都到不了它先前开着
// 的那条流所连的本机服务,那条流也随之关掉。
//
// 上行是通知,不出现在注册面的方法清单里,上面那条用例因此看不见它。断言同样打在生产装配
// 上:这里证的是「这台机器给流族接的那道闸门,上行也过」。
func TestBindProtobufConn_GivenAnUnauthenticatedDesktopConnection_WhenItSendsAnUpload_ThenNothingReachesTheLocalService(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	received := make(chan []byte, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		request, readErr := http.ReadRequest(bufio.NewReader(conn))
		if readErr != nil {
			return
		}
		body, _ := io.ReadAll(request.Body)
		received <- body
	}()
	repo := mock_port_forward_repo.NewMockPortForwardRepo(gomock.NewController(t))
	repo.EXPECT().Get(gomock.Any(), int64(1)).Return(&port_forward_entity.PortForward{
		ID: 1, Target: "http://" + listener.Addr().String(), Enabled: true,
	}, nil)
	gate := portforward.NewHandlers(portforward.Options{Repo: repo, Dial: portforward.DialTarget})

	inbound := &Inbound{protobufRegistry: protorpc.NewRegistry(), portForward: gate}
	clientTransport, serverTransport := peerProtoPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, inbound.protobufRegistry.Clone())
	inbound.bindProtobufConn(server)

	closed := make(chan string, 1)
	client.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		if end := n.GetPortForwardClosed(); end != nil {
			closed <- end.GetReason()
		}
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Serve(ctx)
	go server.Serve(ctx)

	server.SetAuth(protorpc.AuthState{Authenticated: true})
	_, err = wirecall.PortForwardOpen(ctx, wirecall.On(client), &agentrewire.PortForwardOpenRequest{
		StreamId: "s1", MappingId: 1, Method: "POST", Path: "/", HasBody: true,
		Headers: map[string]*agentrewire.HeaderValues{"Content-Length": {Values: []string{"3"}}},
	})
	require.NoError(t, err)

	server.SetAuth(protorpc.AuthState{})
	require.NoError(t, client.Notify(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardUpload{
			PortForwardUpload: &agentrewire.PortForwardUploadNotification{StreamId: "s1", Seq: 1, Data: []byte("BAD")},
		},
	}))

	select {
	case reason := <-closed:
		assert.Equal(t, "unauthorized", reason)
	case <-time.After(10 * time.Second):
		t.Fatal("没有授权的上行没有让那条流关掉")
	}
	assert.Empty(t, <-received, "没有授权的上行写进了本机服务")
}
