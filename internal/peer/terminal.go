package peer

import (
	"context"

	"github.com/agentre-hub/agentre/internal/daemon/terminal"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/service/app_settings_svc"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// kindConsole 是浏览器控制台入站时 server 核验出的身份种类。
const kindConsole = "relay_client"

// bindTerminal 把终端族挂到这条连接上。这台电脑的终端只对控制台开放,且要用户在设置里
// 打开「允许控制台使用终端」;开关关掉时,已经开着的终端一并结束。
func (p *Inbound) bindTerminal(conn *protorpc.Conn) {
	terminals := terminal.BindConn(conn, p.terminals, requireConsoleTerminal)
	cancel := app_settings_svc.AppSettings().OnConsoleTerminalRevoked(terminals.EndAll)
	go func() {
		<-conn.Done()
		cancel()
	}()
}

// requireConsoleTerminal 是终端族每次调用都过的闸门:开关当场读,不缓存。种类先于开关判定,
// 别的机器因此问不出这台电脑的开关状态。
func requireConsoleTerminal(ctx context.Context) error {
	if err := wireinbound.RequireAuthenticated(ctx); err != nil {
		return err
	}
	if protorpc.ConnFromContext(ctx).Auth().Kind != kindConsole {
		return &protorpc.Error{Code: rpcerror.CodeScopeDenied, Message: "only the console may use this desktop's terminal"}
	}
	if !app_settings_svc.AppSettings().ConsoleTerminalAllowed(ctx) {
		return &protorpc.Error{Code: rpcerror.CodeTerminalNotAllowed, Message: "this desktop does not allow the console to use its terminal"}
	}
	return nil
}
