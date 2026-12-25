package portforwardhost

import (
	"sync"

	"github.com/agentre-hub/agentre/pkg/wire/flowstream"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// uploadBudgets 记每条连接上全部代理共用的上行额度。
//
// 它按连接登记而不是由宿主传进来:一条连接上每条映射各有一个 Proxy,要宿主自己记得给
// 它们同一份额度,忘了就等于没有上限,而且看不出来。
var uploadBudgets = struct {
	mu     sync.Mutex
	byConn map[*protorpc.Conn]*sharedBudget
}{byConn: map[*protorpc.Conn]*sharedBudget{}}

type sharedBudget struct {
	budget *flowstream.Budget
	users  int
}

// borrowUploadBudget 取这条连接共用的额度,每取一次都要 returnUploadBudget 一次。
func borrowUploadBudget(conn *protorpc.Conn) *flowstream.Budget {
	uploadBudgets.mu.Lock()
	defer uploadBudgets.mu.Unlock()
	shared := uploadBudgets.byConn[conn]
	if shared == nil {
		shared = &sharedBudget{budget: flowstream.NewBudget(flowstream.Limits{
			Bytes:    wirelimits.PortForwardConnUploadWindowBytes,
			Messages: wirelimits.PortForwardConnUploadWindowMessages,
		})}
		uploadBudgets.byConn[conn] = shared
	}
	shared.users++
	return shared.budget
}

func returnUploadBudget(conn *protorpc.Conn) {
	uploadBudgets.mu.Lock()
	defer uploadBudgets.mu.Unlock()
	shared := uploadBudgets.byConn[conn]
	if shared == nil {
		return
	}
	if shared.users--; shared.users == 0 {
		delete(uploadBudgets.byConn, conn)
	}
}
