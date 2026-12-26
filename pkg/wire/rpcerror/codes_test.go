package rpcerror_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// TestDomainCodes_GivenReleasedPeers_WhenTheyBranchOnTheNumber_ThenTheValuesNeverMove
// 钉死每一个领域错误码的数值。
//
// 这些码是**过线的稳定协议值**:对端按数字分支,不按 message 文本。已发布的
// agentred、桌面端与 agentre-server 各自认这些数字,改一个就是协议破坏 ——
// 所以期望值在这里一个一个写死,而不是从常量本身推导。
func TestDomainCodes_GivenReleasedPeers_WhenTheyBranchOnTheNumber_ThenTheValuesNeverMove(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		got  int32
		want int32
	}{
		{"CodeRuntimeNoActiveTurn", rpcerror.CodeRuntimeNoActiveTurn, -32010},
		{"CodeRuntimeSteerNotFound", rpcerror.CodeRuntimeSteerNotFound, -32011},
		{"CodeRuntimeUnsupported", rpcerror.CodeRuntimeUnsupported, -32012},
		{"CodeRuntimeAborted", rpcerror.CodeRuntimeAborted, -32013},
		{"CodeRuntimeSessionNotFound", rpcerror.CodeRuntimeSessionNotFound, -32014},
		{"CodeRuntimePeerExecutionUnavailable", rpcerror.CodeRuntimePeerExecutionUnavailable, -32015},
		{"CodeRuntimeSessionRunning", rpcerror.CodeRuntimeSessionRunning, -32016},
		{"CodeRuntimeEngineProfileUnavailable", rpcerror.CodeRuntimeEngineProfileUnavailable, -32017},
		{"CodeRuntimeOutcomeUnknown", rpcerror.CodeRuntimeOutcomeUnknown, -32018},

		{"CodeRemoteFSPathRefused", rpcerror.CodeRemoteFSPathRefused, -32030},
		{"CodeRemoteFSPermDenied", rpcerror.CodeRemoteFSPermDenied, -32031},
		{"CodeRemoteFSNotFound", rpcerror.CodeRemoteFSNotFound, -32032},
		{"CodeRemoteFSNotDir", rpcerror.CodeRemoteFSNotDir, -32033},
		{"CodeRemoteFSMkdirExists", rpcerror.CodeRemoteFSMkdirExists, -32034},
		{"CodeRemoteFSInvalidName", rpcerror.CodeRemoteFSInvalidName, -32035},

		{"CodeWorkspaceFSPathRefused", rpcerror.CodeWorkspaceFSPathRefused, -32040},
		{"CodeWorkspaceFSBaselineRequired", rpcerror.CodeWorkspaceFSBaselineRequired, -32041},
		{"CodeWorkspaceFSNoCwd", rpcerror.CodeWorkspaceFSNoCwd, -32042},
		{"CodeWorkspaceFSNotFound", rpcerror.CodeWorkspaceFSNotFound, -32043},

		{"CodeProjectNotSynced", rpcerror.CodeProjectNotSynced, -32050},
		{"CodeProjectInvalidPath", rpcerror.CodeProjectInvalidPath, -32051},
		{"CodeProjectPathNotFound", rpcerror.CodeProjectPathNotFound, -32052},

		{"CodeSessionProcessNotOwned", rpcerror.CodeSessionProcessNotOwned, -32080},

		{"CodeProviderLeaseUnavailable", rpcerror.CodeProviderLeaseUnavailable, -32008},
		{"CodeSyncVersionMismatch", rpcerror.CodeSyncVersionMismatch, -32009},
	} {
		require.Equalf(t, c.want, c.got, "%s 是过线的稳定值,改它就是协议破坏", c.name)
	}
}

// TestProviderLeaseUnavailable_IsItsOwnCodeDistinctFromProviderMissing 钉住「拿不到凭据租约」
// 与「供应商没配」是两件事:前者是账号服务器连不上 / 租约过期,稍后重试即可;后者要去配供应商。
func TestProviderLeaseUnavailable_IsItsOwnCodeDistinctFromProviderMissing(t *testing.T) {
	t.Parallel()
	require.Equal(t, rpcerror.CodeProviderLeaseUnavailable, rpcerror.ErrProviderLeaseUnavailable.Code)
	require.NotEqual(t, rpcerror.CodeProviderMissing, rpcerror.ErrProviderLeaseUnavailable.Code)
	require.NotEmpty(t, rpcerror.ErrProviderLeaseUnavailable.Message)
}
