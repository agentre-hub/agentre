package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/remotefs"
	"github.com/agentre-hub/agentre/internal/daemon/workspacefs"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

func TestProtobufPeripheralMethodsPreserveNativeBinaryPayloads(t *testing.T) {
	registry := protorpc.NewRegistry()
	wantBody := []byte{0, 255, 1, 254}
	wireinbound.RegisterPeripheralMethods(registry, wireinbound.PeripheralDeps{
		MCPProxy: func(_ context.Context, request *agentrewire.MCPProxyRequest) (*agentrewire.MCPProxyResponse, error) {
			require.Equal(t, wantBody, request.Body)
			return &agentrewire.MCPProxyResponse{Status: 201, Body: append([]byte(nil), request.Body...)}, nil
		},
		Skills:      handlers.NewSkillsHandlers(),
		RemoteFS:    remotefs.NewHandlers(remotefs.Options{}),
		WorkspaceFS: workspacefs.NewHandlers(workspacefs.Options{}),
	})
	clientTransport, serverTransport := protobufTestPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, registry)
	server.SetAuth(protorpc.AuthState{Authenticated: true})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)

	response, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_MCP_PROXY),
		&agentrewire.MCPProxyRequest{Body: wantBody}, func() *agentrewire.MCPProxyResponse { return &agentrewire.MCPProxyResponse{} })
	require.NoError(t, err)
	require.Equal(t, int32(201), response.Status)
	require.Equal(t, wantBody, response.Body)
}

func TestProtobufPeripheralMethodsRequireAuthentication(t *testing.T) {
	registry := protorpc.NewRegistry()
	wireinbound.RegisterPeripheralMethods(registry, wireinbound.PeripheralDeps{
		Skills: handlers.NewSkillsHandlers(), RemoteFS: remotefs.NewHandlers(remotefs.Options{}), WorkspaceFS: workspacefs.NewHandlers(workspacefs.Options{}),
	})
	clientTransport, serverTransport := protobufTestPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, registry)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)

	_, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_REMOTE_FS_LIST_DIR),
		&agentrewire.RemoteFsListDirRequest{}, func() *agentrewire.RemoteFsListDirResponse { return &agentrewire.RemoteFsListDirResponse{} })
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, int32(-32001), rpcErr.Code)
}

func TestProtobufWorkspaceReadFileReturnsImageAsNativeBytes(t *testing.T) {
	root := t.TempDir()
	want := []byte{0x89, 'P', 'N', 'G', 0, 255}
	require.NoError(t, os.WriteFile(filepath.Join(root, "sample.png"), want, 0o600))
	registry := protorpc.NewRegistry()
	wireinbound.RegisterPeripheralMethods(registry, wireinbound.PeripheralDeps{WorkspaceFS: workspacefs.NewHandlers(workspacefs.Options{})})
	clientTransport, serverTransport := protobufTestPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, registry)
	server.SetAuth(protorpc.AuthState{Authenticated: true})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)

	response, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE),
		&agentrewire.WorkspaceFsReadFileRequest{Root: root, RelPath: "sample.png"}, func() *agentrewire.WorkspaceFsReadFileResponse { return &agentrewire.WorkspaceFsReadFileResponse{} })
	require.NoError(t, err)
	require.Equal(t, "image/png", response.ContentType)
	require.Equal(t, want, response.Content)
}

func TestProtobufWorkspaceErrorsKeepStableTypedCodes(t *testing.T) {
	registry := protorpc.NewRegistry()
	wireinbound.RegisterPeripheralMethods(registry, wireinbound.PeripheralDeps{WorkspaceFS: workspacefs.NewHandlers(workspacefs.Options{})})
	clientTransport, serverTransport := protobufTestPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, registry)
	server.SetAuth(protorpc.AuthState{Authenticated: true})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)

	_, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE),
		&agentrewire.WorkspaceFsReadFileRequest{}, func() *agentrewire.WorkspaceFsReadFileResponse { return &agentrewire.WorkspaceFsReadFileResponse{} })
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, int32(-32042), rpcErr.Code)
}

func TestDaemonProtobufRegistryIncludesStaticPeripheralMethods(t *testing.T) {
	daemon, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(daemon.db) })
	clientTransport, serverTransport := protobufTestPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, daemon.protobufRegistry.Clone())
	server.SetAuth(protorpc.AuthState{Authenticated: true})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)

	_, err = protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE),
		&agentrewire.WorkspaceFsReadFileRequest{}, func() *agentrewire.WorkspaceFsReadFileResponse { return &agentrewire.WorkspaceFsReadFileResponse{} })
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, int32(-32042), rpcErr.Code, "registered workspace method must preserve the no-cwd domain error")

	skills, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_SKILLS_CATALOG),
		&agentrewire.SkillCatalogRequest{BackendType: "nonesuch"}, func() *agentrewire.SkillCatalogResponse { return &agentrewire.SkillCatalogResponse{} })
	require.NoError(t, err)
	require.Equal(t, "unsupported", skills.Discovery)

	// agentred 这一侧也必须认识命令清单 —— 远端档的 skill 只有它答得出。
	commands, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_SKILLS_COMMANDS),
		&agentrewire.SkillCommandsRequest{BackendType: "nonesuch"}, func() *agentrewire.SkillCommandsResponse { return &agentrewire.SkillCommandsResponse{} })
	require.NoError(t, err)
	require.Equal(t, "unsupported", commands.Discovery)
}

func TestDaemonProtobufRegistryServesReviewGitRPCs(t *testing.T) {
	daemon, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(daemon.db) })

	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...) //nolint:gosec // G204: 测试内常量参数
		cmd.Dir = root
		out, gerr := cmd.CombinedOutput()
		require.NoError(t, gerr, "git %v: %s", args, string(out))
	}
	runGit("init", "-q", "-b", "main")
	runGit("config", "user.email", "d@d")
	runGit("config", "user.name", "d")
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\n"), 0o600))
	runGit("add", "a.txt")
	runGit("commit", "-q", "-m", "init")
	runGit("checkout", "-q", "-b", "feat/daemon")
	require.NoError(t, os.WriteFile(filepath.Join(root, "b.txt"), []byte("b\n"), 0o600))
	runGit("add", "b.txt")
	runGit("commit", "-q", "-m", "feat")

	clientTransport, serverTransport := protobufTestPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, daemon.protobufRegistry.Clone())
	server.SetAuth(protorpc.AuthState{Authenticated: true})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)

	heads, err := wirecall.WorkspaceFsGitHeads(ctx, wirecall.On(client), &agentrewire.WorkspaceFsGitHeadsRequest{Root: root})
	require.NoError(t, err)
	require.Equal(t, "main", heads.GetDefaultBase())

	rng, err := wirecall.WorkspaceFsGitRange(ctx, wirecall.On(client), &agentrewire.WorkspaceFsGitRangeRequest{
		Root: root, Base: "main", Head: "feat/daemon",
	})
	require.NoError(t, err)
	require.Len(t, rng.GetFiles(), 1)

	fileAt, err := wirecall.WorkspaceFsGitFileAt(ctx, wirecall.On(client), &agentrewire.WorkspaceFsGitFileAtRequest{
		Root: root, Commit: rng.GetHead(), Path: "b.txt",
	})
	require.NoError(t, err)
	require.Equal(t, "b\n", string(fileAt.GetContent()))

	merged, err := wirecall.WorkspaceFsGitMerge(ctx, wirecall.On(client), &agentrewire.WorkspaceFsGitMergeRequest{
		Root: root, Base: "main", Source: "feat/daemon", ExpectedSource: rng.GetHead(),
		Method: gitkit.MergeMethodSquash, Title: "Merge feat/daemon",
	})
	require.NoError(t, err)
	require.Empty(t, merged.GetErrorCode())
	require.Len(t, merged.GetMergedSha(), 40)

	synced, err := wirecall.WorkspaceFsGitSyncRemote(ctx, wirecall.On(client), &agentrewire.WorkspaceFsGitSyncRemoteRequest{
		Root: root, RemoteName: "agentre", Url: "https://app.agentrehub.com/git/p2.git",
	})
	require.NoError(t, err)
	require.False(t, synced.GetConflict())
	require.Empty(t, synced.GetErrorCode())
}
