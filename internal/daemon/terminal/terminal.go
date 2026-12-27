// Package terminal 是 terminal.* 的每连接注册面,两种执行端(agentred 的 bindProtobufConn、
// 桌面端 peer 的每连接注册面)共用。PTY 的登记与生命周期在 handlers.TerminalHandlers。
package terminal

import (
	"context"
	"math"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/pkg/pty"
	"github.com/agentre-hub/agentre/internal/pkg/pty/local"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/agentred/protocol"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// localBackend bridges *local.Backend (returns pty.Handle) to handlers.PTYBackend
// (returns handlers.PTYHandle, an identical method set).
type localBackend struct{ be *local.Backend }

func (b localBackend) Open(ctx context.Context, spec pty.Spec) (handlers.PTYHandle, error) {
	return b.be.Open(ctx, spec)
}

// LocalBackend 在本机起 PTY。
func LocalBackend() handlers.PTYBackend { return localBackend{be: local.NewBackend()} }

type emitter struct{ conn *protorpc.Conn }

// BindConn 把终端族挂到这一条连接上,并让终端的生命周期跟着它走:连接一断就全部关掉。
// 登记表是这条连接自己的,别的连接拿着终端号也够不着。
//
// gate 是宿主的闸门,四个方法每次调用都先过它。nil 不等于放行:那时整族不注册。
func BindConn(conn *protorpc.Conn, backend handlers.PTYBackend, gate func(context.Context) error) *handlers.TerminalHandlers {
	terminals := handlers.NewTerminalHandlers(backend, &emitter{conn: conn})
	registerMethods(conn.Registry(), terminals, gate)
	go func() {
		<-conn.Done()
		terminals.CloseAll()
	}()
	return terminals
}

func (e *emitter) Emit(_ context.Context, name string, payload any) {
	var notification *agentrewire.RpcNotification
	switch name {
	case handlers.EventNameTerminalData:
		event, ok := payload.(handlers.TerminalDataEvent)
		if !ok {
			return
		}
		notification = &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_TerminalData{
			TerminalData: &agentrewire.TerminalDataNotification{TerminalId: event.TerminalID, Data: event.Data},
		}}
	case handlers.EventNameTerminalExit:
		event, ok := payload.(protocol.TerminalExitEvent)
		if !ok {
			return
		}
		notification = &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_TerminalExit{
			TerminalExit: &agentrewire.TerminalExitNotification{TerminalId: event.TerminalID, Code: int32(event.Code), Reason: event.Reason, Message: event.Msg},
		}}
	default:
		return
	}
	_ = e.conn.Notify(notification)
}

func registerMethods(registry *protorpc.Registry, terminal *handlers.TerminalHandlers, gate func(context.Context) error) {
	if gate == nil {
		return
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_OPEN),
		func() *agentrewire.TerminalOpenRequest { return &agentrewire.TerminalOpenRequest{} },
		func(ctx context.Context, request *agentrewire.TerminalOpenRequest) (*agentrewire.TerminalOpenResponse, error) {
			if err := gate(ctx); err != nil {
				return nil, err
			}
			if request.Cols > math.MaxUint16 || request.Rows > math.MaxUint16 {
				return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: "terminal dimensions exceed uint16"}
			}
			result, err := terminal.Open(ctx, protocol.TerminalOpenParams{
				TerminalID: request.TerminalId, Cwd: request.Cwd,
				Shell: request.Shell, Command: request.Command, Env: append([]string(nil), request.Env...),
				Cols: uint16(request.Cols), Rows: uint16(request.Rows),
			})
			// 放行之后闸门可能已经关上。开完再问一次:关上发生在登记之前时,EndAll 看不见
			// 这一条,只有这里能把它关掉。
			if denied := gate(ctx); denied != nil {
				if err == nil {
					_, _ = terminal.Close(ctx, protocol.TerminalCloseParams{TerminalID: result.TerminalID})
				}
				return nil, denied
			}
			if err != nil {
				return nil, wireinbound.ConvertError(err)
			}
			return &agentrewire.TerminalOpenResponse{TerminalId: result.TerminalID}, nil
		})

	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_WRITE),
		func() *agentrewire.TerminalWriteRequest { return &agentrewire.TerminalWriteRequest{} },
		func(ctx context.Context, request *agentrewire.TerminalWriteRequest) (*agentrewire.Empty, error) {
			if err := gate(ctx); err != nil {
				return nil, err
			}
			_, err := terminal.Write(ctx, protocol.TerminalWriteParams{TerminalID: request.TerminalId, Data: string(request.Data)})
			if err != nil {
				return nil, wireinbound.ConvertError(err)
			}
			return &agentrewire.Empty{}, nil
		})

	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_RESIZE),
		func() *agentrewire.TerminalResizeRequest { return &agentrewire.TerminalResizeRequest{} },
		func(ctx context.Context, request *agentrewire.TerminalResizeRequest) (*agentrewire.Empty, error) {
			if err := gate(ctx); err != nil {
				return nil, err
			}
			if request.Cols > math.MaxUint16 || request.Rows > math.MaxUint16 {
				return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: "terminal dimensions exceed uint16"}
			}
			_, err := terminal.Resize(ctx, protocol.TerminalResizeParams{TerminalID: request.TerminalId, Cols: uint16(request.Cols), Rows: uint16(request.Rows)})
			if err != nil {
				return nil, wireinbound.ConvertError(err)
			}
			return &agentrewire.Empty{}, nil
		})

	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_CLOSE),
		func() *agentrewire.TerminalCloseRequest { return &agentrewire.TerminalCloseRequest{} },
		func(ctx context.Context, request *agentrewire.TerminalCloseRequest) (*agentrewire.Empty, error) {
			if err := gate(ctx); err != nil {
				return nil, err
			}
			_, err := terminal.Close(ctx, protocol.TerminalCloseParams{TerminalID: request.TerminalId, CancelPendingOpen: request.CancelPendingOpen})
			if err != nil {
				return nil, wireinbound.ConvertError(err)
			}
			return &agentrewire.Empty{}, nil
		})
}
