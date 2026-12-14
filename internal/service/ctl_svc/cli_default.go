package ctl_svc

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// get agent 里「跟随 CLI 默认」的实际型号（spec 2026-12-10 :116，V33）：成员这一层之后交给 CLI
// 的模型为空时，按本机的 CLI 模型目录写出 CLI 默认实际是哪个——与成员详情同一条
// （ListEngineProfileCLIModels，设备空 = 本机）。只在 get 里查：list 不起 CLI。

// resolveCLIDefault 写 agent 的 cli_default_model，解析不出时写 cli_default_unresolved；成员
// 不是跟随 CLI 默认时什么都不查。
func (h *ctlHandler) resolveCLIDefault(ctx context.Context, agent *agentrewire.CtlAgent) {
	engine, err := h.engineOf(ctx, agent.GetEngineId())
	if err != nil {
		agent.CliDefaultUnresolved = ctlaccount.ShortReason(err.Error())
		return
	}
	if !ctlaccount.FollowsCLIDefault(engine, agent) {
		return
	}
	model, err := h.localCLIDefault(ctx, agent.GetEngineId())
	if err != nil {
		agent.CliDefaultUnresolved = ctlaccount.ShortReason(err.Error())
		return
	}
	agent.CliDefaultModel = model
}

// engineOf 是 id 那份引擎配置；0 或找不到时为 nil。
func (h *ctlHandler) engineOf(ctx context.Context, id int64) (*agentrewire.CtlEngine, error) {
	if id == 0 {
		return nil, nil
	}
	engines, err := h.resources.Engines.ListEngines(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range engines {
		if e.GetId() == id {
			return e, nil
		}
	}
	return nil, nil
}

func (h *ctlHandler) localCLIDefault(ctx context.Context, engineID int64) (string, error) {
	if h.resources.CLIModels == nil {
		return "", errors.New("this executor cannot list the CLI's models")
	}
	resp, err := h.resources.CLIModels.ListEngineProfileCLIModels(ctx,
		&engine_profile_svc.ListEngineProfileCLIModelsRequest{EngineProfileID: engineID})
	if err != nil {
		return "", err
	}
	if resp.Error != "" {
		return "", errors.New(resp.Error)
	}
	model := ctlaccount.CLIDefaultModel(cliCatalogWire(resp))
	if model == "" {
		return "", errors.New("the CLI did not report its default model")
	}
	return model, nil
}

// cliCatalogWire 把本机目录写成 wire 上的同一份目录形状（账号模式经 relay 拿到的就是它）。
func cliCatalogWire(resp *engine_profile_svc.ListCLIModelsResponse) *agentrewire.CLIModelsListResponse {
	out := &agentrewire.CLIModelsListResponse{EffectiveValue: resp.EffectiveValue, EffectiveModelId: resp.EffectiveModelID}
	for _, m := range resp.Models {
		out.Models = append(out.Models, &agentrewire.CLIModel{Value: m.Value, DisplayName: m.DisplayName, ModelId: m.ModelID})
	}
	return out
}
