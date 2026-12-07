package chat_svc

import (
	"context"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// GetSessionGitState 拉某 session 的 git 状态快照。
func (s *chatSvc) GetSessionGitState(ctx context.Context, req *GetSessionGitStateRequest) (*GetSessionGitStateResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	place, err := sessionPlace(ctx, sess)
	if err != nil {
		return nil, err
	}
	return s.gitStateOn(ctx, sess, place.Device)
}

// gitStateOn 读会话在 device(空 = 本机)上的 git 状态:
//   - 本地:直接调叶子包 workspacefs.GitState 读 cwd。
//   - 远端(claudecode/codex on agentred):经设备连接池调 workspacefs.gitState
//     RPC,daemon 侧调的是同一份叶子包实现(硬不变量 5:本地会话与远端 agentred
//     会话行为一致)。
//
// 在哪台、哪个目录答不出来(无处可跑、项目没有路径、读取失败)时报错,与会话文件同一个错误。
// 已经知道在哪、只是那里够不着(设备没配对、连不上、RPC 失败)或没有目录时降级为 notARepo=true,
// 让前端折叠 chip 区。
func (s *chatSvc) gitStateOn(ctx context.Context, sess *chat_entity.Session, device devicefp.Carrier) (*GetSessionGitStateResponse, error) {
	var deviceID int64
	if device != "" {
		view, err := remote_device_svc.ByDaemonFingerprint(ctx, device)
		if err != nil {
			return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", sess.ID))
		}
		if view == nil {
			return notARepoResponse(), nil
		}
		deviceID = view.ID
	}
	cwd, err := sessionCwd(ctx, sess, device)
	if err != nil {
		return nil, err
	}
	if cwd == "" {
		return notARepoResponse(), nil
	}
	if device == "" {
		return &GetSessionGitStateResponse{State: viewFromGitState(workspacefs.GitState(ctx, cwd))}, nil
	}
	return s.remoteGitState(ctx, deviceID, cwd), nil
}

// remoteGitState 走 workspacefs.gitState RPC 取那台设备上 cwd 的只读 git 状态快照。
// 租约借不到、RPC 调用失败一律降级为 notARepo。
func (s *chatSvc) remoteGitState(ctx context.Context, deviceID int64, cwd string) *GetSessionGitStateResponse {
	lease, err := s.pool().Borrow(ctx, deviceID)
	if err != nil {
		return notARepoResponse()
	}
	defer lease.Release()

	response, err := wirecall.WorkspaceFsGitState(ctx, lease.Client(), &agentrewire.WorkspaceFsGitStateRequest{Root: cwd})
	if err != nil {
		return notARepoResponse()
	}
	resp := protowire.WorkspaceGitStateResponseFromProto(response)
	return &GetSessionGitStateResponse{State: ChatSessionGitState{
		Branch: resp.Branch, Worktree: resp.Worktree, Dirty: resp.Dirty,
		Ahead: resp.Ahead, Behind: resp.Behind, HasUpstream: resp.HasUpstream,
		NotARepo: resp.NotARepo, UpdatedAt: time.Now().UnixMilli(),
	}}
}

// viewFromGitState 把叶子包的 GitStateResult 映射成 session git chip 的
// ChatSessionGitState。CommonDir 不在这个视图里——它是下游任务(工作根认领)
// 才消费的字段,session git chip 只关心 branch/worktree/dirty/ahead·behind。
func viewFromGitState(res workspacefs.GitStateResult) ChatSessionGitState {
	return ChatSessionGitState{
		Branch: res.Branch, Worktree: res.Worktree, Dirty: res.Dirty,
		Ahead: res.Ahead, Behind: res.Behind, HasUpstream: res.HasUpstream,
		NotARepo: res.NotARepo, UpdatedAt: time.Now().UnixMilli(),
	}
}

func notARepoResponse() *GetSessionGitStateResponse {
	return &GetSessionGitStateResponse{State: ChatSessionGitState{
		NotARepo:  true,
		UpdatedAt: time.Now().UnixMilli(),
	}}
}
