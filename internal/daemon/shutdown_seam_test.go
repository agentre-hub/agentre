package daemon

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// 进程级「正在收尾」标记一旦立起就不会放下(生产上进程随后退出)。本包的用例在同一个
// 进程里反复启停 daemon,所以默认把收尾后的标记立刻复位;要断言标记本身的用例调用
// useRealAgentShutdown 换回不复位的真实收尾。
func init() {
	shutdownAgents = func(ctx context.Context) {
		agentruntime.ShutdownAll(ctx)
		cliprocess.ResetShutdownForTest()
	}
}

func useRealAgentShutdown(t *testing.T) {
	t.Helper()
	prev := shutdownAgents
	shutdownAgents = agentruntime.ShutdownAll
	t.Cleanup(func() {
		shutdownAgents = prev
		cliprocess.ResetShutdownForTest()
	})
}
