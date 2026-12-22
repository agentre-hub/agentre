package app

import (
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
)

// TestEngineProfile 跑一次连通性自检。OK=false 时 Message 含错误文案,不通过 error 返回。
func (a *App) TestEngineProfile(req *engine_profile_svc.TestEngineProfileRequest) (*engine_profile_svc.TestEngineProfileResponse, error) {
	return engine_profile_svc.EngineDevice().Test(a.ctx, req)
}

// CancelTestEngineProfile 中断一个还在跑的 TestEngineProfile。
// 前端在用户点取消时调用，传入与 TestEngineProfile 时一致的 RequestID。
func (a *App) CancelTestEngineProfile(req *engine_profile_svc.CancelTestEngineProfileRequest) (*engine_profile_svc.CancelTestEngineProfileResponse, error) {
	return engine_profile_svc.EngineDevice().CancelTest(a.ctx, req)
}

// ResolveEngineProfileCLIPath 用 $PATH 查找 claudecode / codex 后端的可执行文件路径，
// 让前端 BackendEditor 在用户切换类型时自动填入识别到的绝对路径。
func (a *App) ResolveEngineProfileCLIPath(req *engine_profile_svc.ResolveCLIPathRequest) (*engine_profile_svc.ResolveCLIPathResponse, error) {
	return engine_profile_svc.EngineDevice().ResolveCLIPath(a.ctx, req)
}

// ScanEngineCLIs 在本机与在线的远程设备上找已装的 claude / codex / pi，供引擎配置自动添加
// 与「扫描 CLI」对话框使用。
func (a *App) ScanEngineCLIs(req *engine_profile_svc.ScanCLIsRequest) (*engine_profile_svc.ScanCLIsResponse, error) {
	return engine_profile_svc.EngineDevice().ScanCLIs(a.ctx, req)
}

// ListHermesAuthProviders 读取一个 hermes serve 支持的认证 provider（供弹窗下拉，不硬编码）。
func (a *App) ListHermesAuthProviders(req *engine_profile_svc.ListHermesAuthProvidersRequest) (*engine_profile_svc.ListHermesAuthProvidersResponse, error) {
	return engine_profile_svc.EngineDevice().ListHermesAuthProviders(a.ctx, req)
}

// LoginHermes 跑原生 PKCE 登录：只把 refresh token 写入 keychain，绝不存密码。
// 失败带业务码（codedError），前端据此区分「密码错 / 限速 / 需要浏览器」等出路。
func (a *App) LoginHermes(req *engine_profile_svc.LoginHermesRequest) (*engine_profile_svc.LoginHermesResponse, error) {
	resp, err := engine_profile_svc.EngineDevice().LoginHermes(a.ctx, req)
	if err != nil {
		return nil, codedError(err)
	}
	return resp, nil
}

// GetEngineProfileCredentialStatus 问那台设备:凭据存了没、登录成了谁。
// 只回状态,凭据本身永远不出那台设备。设备离线 / 未配对时返回带业务码的错误,
// 编辑器据此显示「登录状态未知」。
func (a *App) GetEngineProfileCredentialStatus(req *engine_profile_svc.EngineProfileCredentialStatusRequest) (*engine_profile_svc.EngineProfileCredentialStatusResponse, error) {
	resp, err := engine_profile_svc.EngineDevice().CredentialStatus(a.ctx, req)
	if err != nil {
		return nil, codedError(err)
	}
	return resp, nil
}

// LogoutHermes 删除那台设备上这个 serve 的凭据。
func (a *App) LogoutHermes(req *engine_profile_svc.LogoutHermesRequest) (*engine_profile_svc.LogoutHermesResponse, error) {
	resp, err := engine_profile_svc.EngineDevice().LogoutHermes(a.ctx, req)
	if err != nil {
		return nil, codedError(err)
	}
	return resp, nil
}
