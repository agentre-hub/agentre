package app

import (
	"github.com/agentre-hub/agentre/internal/service/agent_backend_svc"
)

// TestAgentBackend 跑一次连通性自检。OK=false 时 Message 含错误文案,不通过 error 返回。
func (a *App) TestAgentBackend(req *agent_backend_svc.TestBackendRequest) (*agent_backend_svc.TestBackendResponse, error) {
	return agent_backend_svc.AgentBackend().Test(a.ctx, req)
}

// CancelTestAgentBackend 中断一个还在跑的 TestAgentBackend。
// 前端在用户点取消时调用，传入与 TestAgentBackend 时一致的 RequestID。
func (a *App) CancelTestAgentBackend(req *agent_backend_svc.CancelTestBackendRequest) (*agent_backend_svc.CancelTestBackendResponse, error) {
	return agent_backend_svc.AgentBackend().CancelTest(a.ctx, req)
}

// ResolveAgentBackendCLIPath 用 $PATH 查找 claudecode / codex 后端的可执行文件路径，
// 让前端 BackendEditor 在用户切换类型时自动填入识别到的绝对路径。
func (a *App) ResolveAgentBackendCLIPath(req *agent_backend_svc.ResolveCLIPathRequest) (*agent_backend_svc.ResolveCLIPathResponse, error) {
	return agent_backend_svc.AgentBackend().ResolveCLIPath(a.ctx, req)
}

// ListHermesAuthProviders 读取一个 hermes serve 支持的认证 provider（供弹窗下拉，不硬编码）。
func (a *App) ListHermesAuthProviders(req *agent_backend_svc.ListHermesAuthProvidersRequest) (*agent_backend_svc.ListHermesAuthProvidersResponse, error) {
	return agent_backend_svc.AgentBackend().ListHermesAuthProviders(a.ctx, req)
}

// LoginHermesBackend 跑原生 PKCE 登录：只把 refresh token 写入 keychain，绝不存密码。
// 失败带业务码（codedError），前端据此区分「密码错 / 限速 / 需要浏览器」等出路。
func (a *App) LoginHermesBackend(req *agent_backend_svc.LoginHermesRequest) (*agent_backend_svc.LoginHermesResponse, error) {
	resp, err := agent_backend_svc.AgentBackend().LoginHermes(a.ctx, req)
	if err != nil {
		return nil, codedError(err)
	}
	return resp, nil
}

// GetBackendCredentialStatus 问那台设备:凭据存了没、登录成了谁。
// 只回状态,凭据本身永远不出那台设备。设备离线 / 未配对时返回带业务码的错误,
// 编辑器据此显示「登录状态未知」。
func (a *App) GetBackendCredentialStatus(req *agent_backend_svc.BackendCredentialStatusRequest) (*agent_backend_svc.BackendCredentialStatusResponse, error) {
	resp, err := agent_backend_svc.AgentBackend().BackendCredentialStatus(a.ctx, req)
	if err != nil {
		return nil, codedError(err)
	}
	return resp, nil
}

// LogoutHermesBackend 删除那台设备上这个 serve 的凭据。
func (a *App) LogoutHermesBackend(req *agent_backend_svc.LogoutHermesRequest) (*agent_backend_svc.LogoutHermesResponse, error) {
	resp, err := agent_backend_svc.AgentBackend().LogoutHermes(a.ctx, req)
	if err != nil {
		return nil, codedError(err)
	}
	return resp, nil
}
