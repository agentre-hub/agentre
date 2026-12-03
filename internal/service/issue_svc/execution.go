package issue_svc

import (
	"context"
	"slices"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/device_pref_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// DeviceCatalog 是本服务眼中「哪些设备参与派发」的窄端口（ISP）：任务只能指定其中一台。
type DeviceCatalog interface {
	IsDispatchDevice(ctx context.Context, fp devicefp.Carrier) (bool, error)
}

// dispatchDevices 生产实现：与设置 › 设备页同一份清单（本机、账号里的桌面端与 agentred、
// 本机配对的 agentred）。
type dispatchDevices struct{}

func (dispatchDevices) IsDispatchDevice(ctx context.Context, fp devicefp.Carrier) (bool, error) {
	resp, err := device_pref_svc.Default().ListDevices(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(resp.Items, func(it *device_pref_svc.DeviceItem) bool {
		return it.Fingerprint == fp
	}), nil
}

// applyExecution 校验并把执行归属（Agent / 引擎配置 / 设备 / 供应商 / 模型）整组落到实体上，
// 别在两处各写一半。引擎配置与设备只在**改了**时校验：任务上已存着的值后来失效（配置被删、
// 设备被移除）不该让编辑这张卡的别的字段保存不了——从任务开会话时由新会话的规则处理它们。
func (s *issueSvc) applyExecution(ctx context.Context, issue *issue_entity.Issue, exec ExecutionAssignment) error {
	if exec.EngineProfileID < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	device := devicefp.Carrier(strings.TrimSpace(string(exec.DeviceFingerprint)))
	if exec.EngineProfileID > 0 && exec.EngineProfileID != issue.EngineProfileID {
		profile, err := engine_profile_repo.EngineProfile().Find(ctx, exec.EngineProfileID)
		if err != nil {
			return err
		}
		if !profile.IsActive() {
			return i18n.NewError(ctx, code.EngineProfileNotFound)
		}
	}
	if device != "" && device != issue.DeviceFingerprint {
		ok, err := s.devices.IsDispatchDevice(ctx, device)
		if err != nil {
			return err
		}
		if !ok {
			return i18n.NewError(ctx, code.DevicePrefInvalidDevice)
		}
	}
	issue.AssigneeAgentID = exec.AssigneeAgentID
	issue.EngineProfileID = exec.EngineProfileID
	issue.DeviceFingerprint = device
	issue.LLMProviderKey = exec.LLMProviderKey
	issue.LLMModelKey = exec.LLMModelKey
	return nil
}
