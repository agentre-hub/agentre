package portforwardhost

import "github.com/agentre-hub/agentre/pkg/wire/protorpc"

// TracksConn 说这条连接此刻还有没有共用的上行额度登记着。
func TracksConn(conn *protorpc.Conn) bool {
	uploadBudgets.mu.Lock()
	defer uploadBudgets.mu.Unlock()
	return uploadBudgets.byConn[conn] != nil
}
