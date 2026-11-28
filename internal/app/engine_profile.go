package app

import (
	"github.com/agentre-hub/agentre/internal/service/agent_backend_svc"
)

// 引擎配置（spec 2026-11-25 决策 2）：后端去掉设备与 CLI 路径之后的那份配置。旧的
// *AgentBackend 绑定在执行目标被移除前照常保留。

// ListEngineProfiles 列出全部活的引擎配置（带账号默认标记与直接引用它的成员数）。
func (a *App) ListEngineProfiles() (*agent_backend_svc.ListEngineProfilesResponse, error) {
	res, err := agent_backend_svc.EngineProfile().List(a.ctx, &agent_backend_svc.ListEngineProfilesRequest{})
	return res, codedError(err)
}

// GetEngineProfile 取一份引擎配置；已删除的也取得到（Active=false）。
func (a *App) GetEngineProfile(req *agent_backend_svc.GetEngineProfileRequest) (*agent_backend_svc.GetEngineProfileResponse, error) {
	res, err := agent_backend_svc.EngineProfile().Get(a.ctx, req)
	return res, codedError(err)
}

// CreateEngineProfile 新建引擎配置。名称留空取运行时名；第一份自动成为账号默认。
func (a *App) CreateEngineProfile(req *agent_backend_svc.CreateEngineProfileRequest) (*agent_backend_svc.CreateEngineProfileResponse, error) {
	res, err := agent_backend_svc.EngineProfile().Create(a.ctx, req)
	return res, codedError(err)
}

// UpdateEngineProfile 更新引擎配置。运行时类型不可改。
func (a *App) UpdateEngineProfile(req *agent_backend_svc.UpdateEngineProfileRequest) (*agent_backend_svc.UpdateEngineProfileResponse, error) {
	res, err := agent_backend_svc.EngineProfile().Update(a.ctx, req)
	return res, codedError(err)
}

// ListEngineProfileReferences 直接引用某份配置的成员与部门（删除确认里列出）。
func (a *App) ListEngineProfileReferences(req *agent_backend_svc.ListEngineProfileReferencesRequest) (*agent_backend_svc.EngineProfileReferences, error) {
	res, err := agent_backend_svc.EngineProfile().ListReferences(a.ctx, req)
	return res, codedError(err)
}

// DeleteEngineProfile 删除引擎配置；引用它的成员与部门改为跟随上一级。账号默认不能删。
func (a *App) DeleteEngineProfile(req *agent_backend_svc.DeleteEngineProfileRequest) (*agent_backend_svc.DeleteEngineProfileResponse, error) {
	res, err := agent_backend_svc.EngineProfile().Delete(a.ctx, req)
	return res, codedError(err)
}

// SetAccountDefaultEngineProfile 把一份引擎配置设为账号默认。
func (a *App) SetAccountDefaultEngineProfile(req *agent_backend_svc.SetAccountDefaultEngineProfileRequest) (*agent_backend_svc.SetAccountDefaultEngineProfileResponse, error) {
	res, err := agent_backend_svc.EngineProfile().SetAccountDefault(a.ctx, req)
	return res, codedError(err)
}

// CreateOpenClawEngineProfile 新建 OpenClaw 引擎配置。token 是一次性的单独参数，从不出现在
// Wails 请求 / 应答模型与同步载荷里；它只写进本机 keychain 里这份配置的槽位。
func (a *App) CreateOpenClawEngineProfile(req *agent_backend_svc.CreateEngineProfileRequest, token string) (*agent_backend_svc.CreateEngineProfileResponse, error) {
	res, err := agent_backend_svc.EngineProfile().CreateOpenClaw(a.ctx, req, token)
	return res, codedError(err)
}

// UpdateOpenClawEngineProfile 更新 OpenClaw 引擎配置；token 空且 clearToken=false 保留已存的。
func (a *App) UpdateOpenClawEngineProfile(req *agent_backend_svc.UpdateEngineProfileRequest, token string, clearToken bool) (*agent_backend_svc.UpdateEngineProfileResponse, error) {
	res, err := agent_backend_svc.EngineProfile().UpdateOpenClaw(a.ctx, req, token, clearToken)
	return res, codedError(err)
}

// TestOpenClawEngineProfile 测试 OpenClaw 引擎配置（engineProfileID=0 为未保存的草稿）；
// token 留空时用这份配置在本机存着的 token。
func (a *App) TestOpenClawEngineProfile(engineProfileID int64, req *agent_backend_svc.TestBackendRequest, token string) (*agent_backend_svc.TestBackendResponse, error) {
	res, err := agent_backend_svc.EngineProfile().TestOpenClaw(a.ctx, engineProfileID, req, token)
	return res, codedError(err)
}

// ListEngineProfileCLIModels 引擎配置在某台设备上的 CLI 自带模型目录（Device 空 = 本机）。
func (a *App) ListEngineProfileCLIModels(req *agent_backend_svc.ListEngineProfileCLIModelsRequest) (*agent_backend_svc.ListCLIModelsResponse, error) {
	res, err := agent_backend_svc.AgentBackend().ListEngineProfileCLIModels(a.ctx, req)
	return res, codedError(err)
}
