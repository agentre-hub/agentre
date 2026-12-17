package wirecall_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// Given 一条默认调用超时很短（40ms）的连接，以及一个耗时超过该默认超时的远端 git 合并 / 推送处理器，
// When 调用方不显式设置 ctx deadline 调用 WorkspaceFsGitMerge / WorkspaceFsGitSyncRemote，
// Then typed caller 自带的 2m+ 预算避免被连接的 DefaultCallTimeout 提前掐断。
func TestGitNetworkCallers_GivenShortConnDefaultTimeout_WhenCallerOmitsDeadline_ThenDoesNotTimeOutEarly(t *testing.T) {
	t.Parallel()

	clientTransport, serverTransport := pfPipePair()
	serverReg := protorpc.NewRegistry()
	protorpc.RegisterMethod(serverReg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_MERGE),
		func() *agentrewire.WorkspaceFsGitMergeRequest { return &agentrewire.WorkspaceFsGitMergeRequest{} },
		func(_ context.Context, _ *agentrewire.WorkspaceFsGitMergeRequest) (*agentrewire.WorkspaceFsGitMergeResponse, error) {
			time.Sleep(80 * time.Millisecond)
			return &agentrewire.WorkspaceFsGitMergeResponse{MergedSha: "abc123", Pushed: true}, nil
		})
	protorpc.RegisterMethod(serverReg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_SYNC_REMOTE),
		func() *agentrewire.WorkspaceFsGitSyncRemoteRequest {
			return &agentrewire.WorkspaceFsGitSyncRemoteRequest{}
		},
		func(_ context.Context, _ *agentrewire.WorkspaceFsGitSyncRemoteRequest) (*agentrewire.WorkspaceFsGitSyncRemoteResponse, error) {
			time.Sleep(80 * time.Millisecond)
			return &agentrewire.WorkspaceFsGitSyncRemoteResponse{HeadSha: "def456"}, nil
		})

	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry(), protorpc.WithCallTimeout(40*time.Millisecond))
	server := protorpc.NewConn(serverTransport, serverReg)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)

	mergeResp, err := wirecall.WorkspaceFsGitMerge(context.Background(), wirecall.On(client), &agentrewire.WorkspaceFsGitMergeRequest{Root: "/repo"})
	require.NoError(t, err)
	require.Equal(t, "abc123", mergeResp.GetMergedSha())
	require.True(t, mergeResp.GetPushed())

	syncResp, err := wirecall.WorkspaceFsGitSyncRemote(context.Background(), wirecall.On(client), &agentrewire.WorkspaceFsGitSyncRemoteRequest{Root: "/repo"})
	require.NoError(t, err)
	require.Equal(t, "def456", syncResp.GetHeadSha())
}
