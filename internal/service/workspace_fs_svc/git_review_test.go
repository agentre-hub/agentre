package workspace_fs_svc

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	mockRD "github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// pipeTransport 是测试用的内存双工 protorpc.Transport，用于在单测里起一个真实的假 agentred 服务端。
type pipeTransport struct {
	in     chan []byte
	out    chan []byte
	closed chan struct{}
	once   sync.Once
}

func newPipeTransportPair() (*pipeTransport, *pipeTransport) {
	a2b := make(chan []byte, 32)
	b2a := make(chan []byte, 32)
	return &pipeTransport{in: b2a, out: a2b, closed: make(chan struct{})},
		&pipeTransport{in: a2b, out: b2a, closed: make(chan struct{})}
}

func (p *pipeTransport) ReadFrame() ([]byte, error) {
	select {
	case <-p.closed:
		return nil, io.EOF
	case b, ok := <-p.in:
		if !ok {
			return nil, io.EOF
		}
		return b, nil
	}
}

func (p *pipeTransport) WriteFrame(frame []byte) error {
	cp := append([]byte(nil), frame...)
	select {
	case <-p.closed:
		return io.ErrClosedPipe
	case p.out <- cp:
		return nil
	}
}

func (p *pipeTransport) Close() error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

func (p *pipeTransport) Done() <-chan struct{} { return p.closed }

// connAdapter 把 protorpc.Conn 适配成 client.ProtobufConnection 供 MockLease.Client() 返回。
type connAdapter struct {
	conn *protorpc.Conn
}

func (a *connAdapter) Conn() *protorpc.Conn    { return a.conn }
func (a *connAdapter) Closed() <-chan struct{} { return a.conn.Done() }
func (a *connAdapter) Close() error            { return a.conn.Close() }
func (a *connAdapter) SelfFingerprint() string { return "sha256:test-desktop" }

func startFakeDaemon(t *testing.T, reg *protorpc.Registry) *connAdapter {
	t.Helper()
	cliTr, srvTr := newPipeTransportPair()
	cli := protorpc.NewConn(cliTr, protorpc.NewRegistry())
	srv := protorpc.NewConn(srvTr, reg)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = cli.Close()
		_ = srv.Close()
	})
	go cli.Serve(ctx)
	go srv.Serve(ctx)
	return &connAdapter{conn: cli}
}

func initLocalGitRepoForReviewTest(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...) //nolint:gosec // G204: 测试在临时仓库内执行固定 git 子命令
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, string(out))
	}
	run("init", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("init\n"), 0o644))
	run("add", ".")
	run("commit", "-m", "initial")
	run("checkout", "-b", "feat")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello review\n"), 0o644))
	run("add", ".")
	run("commit", "-m", "feat: add hello")
	return dir
}

func TestGitReview_LocalAndRemoteAgentred(t *testing.T) {
	t.Run("local deviceID=0 runs workspacefs in-process", func(t *testing.T) {
		dir := initLocalGitRepoForReviewTest(t)
		client := NewGitReview(nil, "")

		heads, err := client.GitHeads(context.Background(), 0, dir)
		require.NoError(t, err)
		assert.Equal(t, "main", heads.DefaultBase)
		assert.Len(t, heads.Heads, 2)

		rng, err := client.GitRange(context.Background(), 0, dir, "main", "feat", false)
		require.NoError(t, err)
		assert.NotEmpty(t, rng.BaseSHA)
		assert.NotEmpty(t, rng.MergeBase)
		assert.NotEmpty(t, rng.Head)
		assert.Len(t, rng.Files, 1)
		assert.Equal(t, "hello.txt", rng.Files[0].Path)

		f, err := client.GitFileAt(context.Background(), 0, dir, rng.Head, "hello.txt")
		require.NoError(t, err)
		assert.True(t, f.Exists)
		assert.Equal(t, []byte("hello review\n"), f.Content)

		m, err := client.GitMerge(context.Background(), 0, workspacefs.GitMergeRequest{
			Root:           dir,
			Base:           "main",
			Source:         "feat",
			ExpectedSource: rng.Head,
			Method:         gitkit.MergeMethodSquash,
			Title:          "Review title",
			Body:           "feat: add hello",
		})
		require.NoError(t, err)
		assert.Empty(t, m.ErrorCode)
		assert.NotEmpty(t, m.MergedSHA)
		assert.False(t, m.Pushed)
	})

	t.Run("remote deviceID>0 calls fake agentred via wirecall", func(t *testing.T) {
		reg := protorpc.NewRegistry()
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_HEADS),
			func() *agentrewire.WorkspaceFsGitHeadsRequest { return &agentrewire.WorkspaceFsGitHeadsRequest{} },
			func(_ context.Context, req *agentrewire.WorkspaceFsGitHeadsRequest) (*agentrewire.WorkspaceFsGitHeadsResponse, error) {
				return &agentrewire.WorkspaceFsGitHeadsResponse{
					Heads:       []*agentrewire.WorkspaceFsGitHead{{Name: "main", Sha: "aaa", Current: true}},
					DefaultBase: "main",
				}, nil
			})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_RANGE),
			func() *agentrewire.WorkspaceFsGitRangeRequest { return &agentrewire.WorkspaceFsGitRangeRequest{} },
			func(_ context.Context, req *agentrewire.WorkspaceFsGitRangeRequest) (*agentrewire.WorkspaceFsGitRangeResponse, error) {
				return &agentrewire.WorkspaceFsGitRangeResponse{
					MergeBase: "aaa",
					BaseSha:   "aaa",
					Head:      "bbb",
					Files:     []*agentrewire.WorkspaceFsGitRangeFile{{Path: "x.go", Status: "A", Added: 5}},
					Commits:   []*agentrewire.WorkspaceFsGitCommit{{Sha: "bbb", Subject: "add x"}},
				}, nil
			})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_AT),
			func() *agentrewire.WorkspaceFsGitFileAtRequest { return &agentrewire.WorkspaceFsGitFileAtRequest{} },
			func(_ context.Context, req *agentrewire.WorkspaceFsGitFileAtRequest) (*agentrewire.WorkspaceFsGitFileAtResponse, error) {
				return &agentrewire.WorkspaceFsGitFileAtResponse{Content: []byte("package x\n"), Exists: true}, nil
			})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_MERGE),
			func() *agentrewire.WorkspaceFsGitMergeRequest { return &agentrewire.WorkspaceFsGitMergeRequest{} },
			func(_ context.Context, req *agentrewire.WorkspaceFsGitMergeRequest) (*agentrewire.WorkspaceFsGitMergeResponse, error) {
				return &agentrewire.WorkspaceFsGitMergeResponse{MergedSha: "ccc", Pushed: true}, nil
			})
		protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_SYNC_REMOTE),
			func() *agentrewire.WorkspaceFsGitSyncRemoteRequest {
				return &agentrewire.WorkspaceFsGitSyncRemoteRequest{}
			},
			func(_ context.Context, req *agentrewire.WorkspaceFsGitSyncRemoteRequest) (*agentrewire.WorkspaceFsGitSyncRemoteResponse, error) {
				return &agentrewire.WorkspaceFsGitSyncRemoteResponse{HeadSha: "bbb"}, nil
			})

		adapter := startFakeDaemon(t, reg)
		ctrl := gomock.NewController(t)
		rd := mockRD.NewMockRemoteDeviceSvc(ctrl)
		pool := mockRD.NewMockConnPool(ctrl)
		lease := mockRD.NewMockLease(ctrl)
		rd.EXPECT().Pool().Return(pool).AnyTimes()
		pool.EXPECT().Borrow(gomock.Any(), int64(7)).Return(lease, nil).AnyTimes()
		lease.EXPECT().Client().Return(adapter).AnyTimes()
		lease.EXPECT().Release().AnyTimes()

		client := NewGitReview(rd, "")
		ctx := context.Background()

		heads, err := client.GitHeads(ctx, 7, "/remote/repo")
		require.NoError(t, err)
		assert.Equal(t, "main", heads.DefaultBase)

		rng, err := client.GitRange(ctx, 7, "/remote/repo", "main", "feat", false)
		require.NoError(t, err)
		assert.Equal(t, "bbb", rng.Head)
		assert.Equal(t, "aaa", rng.BaseSHA)

		f, err := client.GitFileAt(ctx, 7, "/remote/repo", "bbb", "x.go")
		require.NoError(t, err)
		assert.Equal(t, []byte("package x\n"), f.Content)

		m, err := client.GitMerge(ctx, 7, workspacefs.GitMergeRequest{
			Root: "/remote/repo", Base: "main", Source: "feat", ExpectedSource: "bbb", Method: "squash", Title: "T",
		})
		require.NoError(t, err)
		assert.Equal(t, "ccc", m.MergedSHA)
		assert.True(t, m.Pushed)

		sr, err := client.GitSyncRemote(ctx, 7, workspacefs.GitSyncRemoteRequest{
			Root: "/remote/repo", RemoteName: "agentre", URL: "https://hub.example/git/p1.git", PushBranch: "feat",
		})
		require.NoError(t, err)
		assert.Equal(t, "bbb", sr.HeadSHA)
	})

	t.Run("outdated fake agentred returns protorpc CodeMethodNotFound", func(t *testing.T) {
		// 空注册表模拟旧版本 agentred 不支持 WORKSPACE_FS_GIT_HEADS
		adapter := startFakeDaemon(t, protorpc.NewRegistry())
		ctrl := gomock.NewController(t)
		rd := mockRD.NewMockRemoteDeviceSvc(ctrl)
		pool := mockRD.NewMockConnPool(ctrl)
		lease := mockRD.NewMockLease(ctrl)
		rd.EXPECT().Pool().Return(pool)
		pool.EXPECT().Borrow(gomock.Any(), int64(9)).Return(lease, nil)
		lease.EXPECT().Client().Return(adapter)
		lease.EXPECT().Release()

		client := NewGitReview(rd, "")
		_, err := client.GitHeads(context.Background(), 9, "/remote/repo")
		var rpcErr *protorpc.Error
		require.True(t, errors.As(err, &rpcErr))
		assert.Equal(t, protorpc.CodeMethodNotFound, rpcErr.Code)
	})
}

// Given 构造时没传 agrctl 路径（托管服务就是这样构造的），启动时已登记过安装路径；
// When 在本机仓库配置 agentre remote；Then 同时配上 agrctl 凭据助手，git fetch / push 才能鉴权。
func TestGitReview_LocalSyncRemoteFallsBackToRegisteredAgrctl(t *testing.T) {
	dir := initLocalGitRepoForReviewTest(t)
	agrctl := filepath.Join(t.TempDir(), "agrctl")
	agentruntime.RegisterAgrctlPath(agrctl)
	t.Cleanup(func() { agentruntime.RegisterAgrctlPath("") })

	res, err := NewGitReview(nil, "").GitSyncRemote(context.Background(), 0, workspacefs.GitSyncRemoteRequest{
		Root:       dir,
		RemoteName: "agentre",
		URL:        "https://app.example.com/git/proj.git",
	})
	require.NoError(t, err)
	require.False(t, res.Conflict)

	out, err := exec.Command("git", "-C", dir, "config", "--local", "--get-all", "credential.https://app.example.com.helper").CombinedOutput() //nolint:gosec // G204: 测试在临时仓库内执行固定 git 子命令
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), filepath.ToSlash(agrctl))
}
