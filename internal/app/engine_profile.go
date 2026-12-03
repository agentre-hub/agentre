package app

import (
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
)

// 引擎配置（spec 2026-11-25 决策 2）：用什么、怎么干活的那份配置，不属于某台设备；
// 在哪台设备上跑由派发决定，CLI 路径属于设备设置。

// ListEngineProfiles 列出全部活的引擎配置（带账号默认标记与直接引用它的成员数）。
func (a *App) ListEngineProfiles() (*engine_profile_svc.ListEngineProfilesResponse, error) {
	res, err := engine_profile_svc.EngineProfile().List(a.ctx, &engine_profile_svc.ListEngineProfilesRequest{})
	return res, codedError(err)
}

// GetEngineProfile 取一份引擎配置；已删除的也取得到（Active=false）。
func (a *App) GetEngineProfile(req *engine_profile_svc.GetEngineProfileRequest) (*engine_profile_svc.GetEngineProfileResponse, error) {
	res, err := engine_profile_svc.EngineProfile().Get(a.ctx, req)
	return res, codedError(err)
}

// CreateEngineProfile 新建引擎配置。名称留空取运行时名；第一份自动成为账号默认。
func (a *App) CreateEngineProfile(req *engine_profile_svc.CreateEngineProfileRequest) (*engine_profile_svc.CreateEngineProfileResponse, error) {
	res, err := engine_profile_svc.EngineProfile().Create(a.ctx, req)
	return res, codedError(err)
}

// UpdateEngineProfile 更新引擎配置。运行时类型不可改。
func (a *App) UpdateEngineProfile(req *engine_profile_svc.UpdateEngineProfileRequest) (*engine_profile_svc.UpdateEngineProfileResponse, error) {
	res, err := engine_profile_svc.EngineProfile().Update(a.ctx, req)
	return res, codedError(err)
}

// ListEngineProfileReferences 直接引用某份配置的成员与部门（删除确认里列出）。
func (a *App) ListEngineProfileReferences(req *engine_profile_svc.ListEngineProfileReferencesRequest) (*engine_profile_svc.EngineProfileReferences, error) {
	res, err := engine_profile_svc.EngineProfile().ListReferences(a.ctx, req)
	return res, codedError(err)
}

// DeleteEngineProfile 删除引擎配置；引用它的成员与部门改为跟随上一级。账号默认不能删。
func (a *App) DeleteEngineProfile(req *engine_profile_svc.DeleteEngineProfileRequest) (*engine_profile_svc.DeleteEngineProfileResponse, error) {
	res, err := engine_profile_svc.EngineProfile().Delete(a.ctx, req)
	return res, codedError(err)
}

// SetAccountDefaultEngineProfile 把一份引擎配置设为账号默认。
func (a *App) SetAccountDefaultEngineProfile(req *engine_profile_svc.SetAccountDefaultEngineProfileRequest) (*engine_profile_svc.SetAccountDefaultEngineProfileResponse, error) {
	res, err := engine_profile_svc.EngineProfile().SetAccountDefault(a.ctx, req)
	return res, codedError(err)
}

// CreateOpenClawEngineProfile 新建 OpenClaw 引擎配置。token 是一次性的单独参数，从不出现在
// Wails 请求 / 应答模型与同步载荷里；它只写进本机 keychain 里这份配置的槽位。
func (a *App) CreateOpenClawEngineProfile(req *engine_profile_svc.CreateEngineProfileRequest, token string) (*engine_profile_svc.CreateEngineProfileResponse, error) {
	res, err := engine_profile_svc.EngineProfile().CreateOpenClaw(a.ctx, req, token)
	return res, codedError(err)
}

// UpdateOpenClawEngineProfile 更新 OpenClaw 引擎配置；token 空且 clearToken=false 保留已存的。
func (a *App) UpdateOpenClawEngineProfile(req *engine_profile_svc.UpdateEngineProfileRequest, token string, clearToken bool) (*engine_profile_svc.UpdateEngineProfileResponse, error) {
	res, err := engine_profile_svc.EngineProfile().UpdateOpenClaw(a.ctx, req, token, clearToken)
	return res, codedError(err)
}

// TestOpenClawEngineProfile 测试 OpenClaw 引擎配置（engineProfileID=0 为未保存的草稿）；
// token 留空时用这份配置在本机存着的 token。
func (a *App) TestOpenClawEngineProfile(engineProfileID int64, req *engine_profile_svc.TestEngineProfileRequest, token string) (*engine_profile_svc.TestEngineProfileResponse, error) {
	res, err := engine_profile_svc.EngineProfile().TestOpenClaw(a.ctx, engineProfileID, req, token)
	return res, codedError(err)
}

// ListEngineProfileCLIModels 引擎配置在某台设备上的 CLI 自带模型目录（Device 空 = 本机）。
func (a *App) ListEngineProfileCLIModels(req *engine_profile_svc.ListEngineProfileCLIModelsRequest) (*engine_profile_svc.ListCLIModelsResponse, error) {
	res, err := engine_profile_svc.EngineDevice().ListEngineProfileCLIModels(a.ctx, req)
	return res, codedError(err)
}
