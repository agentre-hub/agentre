package app

import (
	"errors"
	"fmt"

	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

// 界面插件调用的五个绑定与事件流的约定见 internal/service/plugin_svc/calls.go 开头。

func pluginCallError(err error) error {
	var refused *plugingate.CallError
	if errors.As(err, &refused) {
		return fmt.Errorf("%s%s %s", PluginErrorPrefix, refused.Code, refused.Message)
	}
	return pluginError(err)
}

// AttachPluginCallPage 登记窗口的一次页面加载；脚本载入时调一次，返回打开调用要带的 pageId。
func (a *App) AttachPluginCallPage() (string, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return "", err
	}
	return svc.AttachPluginCallPage(), nil
}

// OpenPluginCall 为界面插件打开一次调用；事件从 AckPluginCall(callId, 0) 之后开始发。
func (a *App) OpenPluginCall(req plugin_svc.OpenPluginCallInput) (*plugin_svc.OpenPluginCallResult, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.OpenPluginCall(req, func(event string, payload plugin_svc.PluginCallEvent) {
		a.emit(a.pluginContext(), event, payload)
	})
	return out, pluginCallError(err)
}

// SendPluginCall 向调用发一条消息；返回之前不能发下一条。
func (a *App) SendPluginCall(callID string, message plugingate.CallMessage) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	return pluginCallError(svc.SendPluginCall(callID, message))
}

// AckPluginCall 确认已处理 seq 及以前的事件；0 表示监听已登记。
func (a *App) AckPluginCall(callID string, seq int64) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	svc.AckPluginCall(callID, seq)
	return nil
}

// CancelPluginCall 结束一次调用；界面卸载或切走会话时 uiClosed 传 true。
func (a *App) CancelPluginCall(callID string, uiClosed bool) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	svc.CancelPluginCall(callID, uiClosed)
	return nil
}
