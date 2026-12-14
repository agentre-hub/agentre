package app

import (
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
)

// automationPublisher 把自动化的「变了」推给界面（automation_svc.Publisher 的 Wails 实现）。
type automationPublisher func(automationID int64)

// AutomationChanged 见 automation_svc.Publisher。
func (p automationPublisher) AutomationChanged(automationID int64) { p(automationID) }

// ListAutomations 返回全部自动化（含各自最近一次运行）。
func (a *App) ListAutomations() ([]*automation_svc.AutomationItem, error) {
	res, err := automation_svc.Automation().List(a.ctx)
	return res, codedError(err)
}

// GetAutomation 读一条自动化的完整定义。
func (a *App) GetAutomation(id int64) (*automation_svc.AutomationItem, error) {
	res, err := automation_svc.Automation().Get(a.ctx, id)
	return res, codedError(err)
}

// CreateAutomation 新建一条自动化。
func (a *App) CreateAutomation(req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
	res, err := automation_svc.Automation().Create(a.ctx, req)
	return res, codedError(err)
}

// UpdateAutomation 更新一条自动化。
func (a *App) UpdateAutomation(req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error) {
	res, err := automation_svc.Automation().Update(a.ctx, req)
	return res, codedError(err)
}

// DeleteAutomation 删除一条自动化（它开出的会话保留为普通会话）。
func (a *App) DeleteAutomation(id int64) error {
	return codedError(automation_svc.Automation().Delete(a.ctx, id))
}

// SetAutomationEnabled 启用 / 停用一条自动化。
func (a *App) SetAutomationEnabled(id int64, enabled bool) (*automation_svc.AutomationItem, error) {
	res, err := automation_svc.Automation().SetEnabled(a.ctx, id, enabled)
	return res, codedError(err)
}

// RunAutomationNow 在执行设备上立即运行一次（停用的自动化也可以手动运行）。
func (a *App) RunAutomationNow(id int64) (*automation_svc.TriggerResult, error) {
	res, err := automation_svc.Automation().RunNow(a.ctx, id)
	return res, codedError(err)
}

// DryRunAutomation 用编辑中的草稿试运行一次数据源脚本，零副作用。
func (a *App) DryRunAutomation(req *automation_svc.DryRunRequest) (*automation_svc.DryRunResult, error) {
	res, err := automation_svc.Automation().DryRun(a.ctx, req)
	return res, codedError(err)
}

// ListAutomationRuns 读一条自动化的运行记录（新的在前）；limit <= 0 表示全部。
func (a *App) ListAutomationRuns(id int64, limit int) ([]*automation_svc.AutomationRunItem, error) {
	res, err := automation_svc.Automation().ListRuns(a.ctx, id, limit)
	return res, codedError(err)
}

// ProbeInterpreters 返回本平台可用的解释器及其安装情况（供数据源脚本下拉）。
func (a *App) ProbeInterpreters() ([]automation_svc.InterpreterOption, error) {
	res, err := automation_svc.Automation().ProbeInterpreters(a.ctx)
	return res, codedError(err)
}

// ListAutomationExecDevices 是账号里可做执行设备的桌面端（含在线状态与本机标记）；
// 未登录时为 null（界面不显示执行设备字段）。
func (a *App) ListAutomationExecDevices() ([]*automation_svc.AutomationExecutionDevice, error) {
	res, err := automation_svc.Automation().ListExecDevices(a.ctx)
	return res, codedError(err)
}

// GetAutomationWebhook 查看 / 开启一条自动化的 Webhook 地址（第一次调用时 server 生成）。
func (a *App) GetAutomationWebhook(id int64) (*automation_svc.AutomationWebhook, error) {
	res, err := automation_svc.Automation().GetWebhook(a.ctx, id)
	return res, codedError(err)
}

// RotateAutomationWebhook 重新生成 Webhook 地址，旧地址立即失效。
func (a *App) RotateAutomationWebhook(id int64) (*automation_svc.AutomationWebhook, error) {
	res, err := automation_svc.Automation().RotateWebhook(a.ctx, id)
	return res, codedError(err)
}

// SetAutomationWebhookSecret 设置 / 清除签名密钥（空串 = 清除）；密钥从不回给界面。
func (a *App) SetAutomationWebhookSecret(id int64, secret string) (*automation_svc.AutomationWebhook, error) {
	res, err := automation_svc.Automation().SetWebhookSecret(a.ctx, id, secret)
	return res, codedError(err)
}
