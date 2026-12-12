package ctlaccount

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	syncdispatch "github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// get agent 里「跟随 CLI 默认」的实际型号（spec 2026-12-10 :116，V33）：成员这一层之后交给
// CLI 的模型为空时，CLI 自己挑默认模型。写出它实际是哪个，要问一份 CLI 模型目录——桌面执行者
// 按本机查（与成员详情同一条），账号执行者不查，由这里与控制台的成员执行设置同一个来源去查：
// 派发计划里第一台能跑它的设备。解析不出时只留一句简短原因，不猜。

// FollowsCLIDefault 报告成员这一层之后是不是交给 CLI 它自己的默认模型：生效引擎配置走 CLI
// 自身登录、运行时支持成员覆盖（与 get agent 显示模型那一项同一道判定），且没有交给 CLI 的模型。
func FollowsCLIDefault(e *agentrewire.CtlEngine, a *agentrewire.CtlAgent) bool {
	return e != nil && e.GetProviderId() == 0 && syncdispatch.MemberOverrideSupported(e.GetType()) &&
		a.GetEffectiveCliModel() == ""
}

// CLIDefaultModel 从一份 CLI 模型目录里读出 CLI 默认实际是哪个型号（与成员详情的
// cliModelResolution 同一条）：目录里默认那一项的显示名，否则 CLI 报的模型标识；都没有时为空。
func CLIDefaultModel(resp *agentrewire.CLIModelsListResponse) string {
	if v := resp.GetEffectiveValue(); v != "" {
		for _, m := range resp.GetModels() {
			if m.GetValue() == v && m.GetDisplayName() != "" {
				return m.GetDisplayName()
			}
		}
	}
	return resp.GetEffectiveModelId()
}

// ShortReason 是解析不出时那句原因：只留第一行（CLI 的错误常带多行输出）。
func ShortReason(msg string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(msg), "\n")
	return strings.TrimSpace(first)
}

// ResolveCLIDefault 在成员跟随 CLI 默认时写出实际型号（agent.cli_default_model），解析不出时写
// 原因（agent.cli_default_unresolved）；不是这种情况时什么都不问、什么都不写。engine 是成员
// 生效的那份引擎配置。
func (a *Client) ResolveCLIDefault(ctx context.Context, agent *agentrewire.CtlAgent, engine *agentrewire.CtlEngine) {
	if !FollowsCLIDefault(engine, agent) {
		return
	}
	model, err := a.cliDefaultModel(ctx, agent, engine)
	if err != nil {
		agent.CliDefaultUnresolved = ShortReason(err.Error())
		return
	}
	agent.CliDefaultModel = model
}

func (a *Client) cliDefaultModel(ctx context.Context, agent *agentrewire.CtlAgent, engine *agentrewire.CtlEngine) (string, error) {
	if agent.GetSyncId() == "" {
		return "", errors.New("this agent has no account identity yet")
	}
	p, err := a.plan(ctx, agent.GetSyncId(), "", "", "")
	if err != nil {
		return "", err
	}
	var source *dispatchDev
	for i := range p.Devices {
		if p.Devices[i].Eligible {
			source = &p.Devices[i]
			break
		}
	}
	if source == nil {
		return "", errors.New("no device can run this agent's engine right now")
	}
	req, err := cliModelsRequest(engine)
	if err != nil {
		return "", err
	}
	conn, err := a.peer.Open(ctx, relaypeer.MachineTarget(source.DeviceFingerprint))
	if err != nil {
		return "", a.ReachErr(err, source.DeviceName, "")
	}
	defer func() { _ = conn.Close() }()
	resp, err := wirecall.CLIModelsList(ctx, conn, req)
	if err != nil {
		var rpcErr *rpcerror.Error
		if errors.As(err, &rpcErr) {
			return "", errors.New(rpcErr.Message) // CLI 的原文
		}
		return "", a.ReachErr(err, source.DeviceName, "")
	}
	model := CLIDefaultModel(resp)
	if model == "" {
		return "", errors.New("the CLI on " + source.DeviceName + " did not report its default model")
	}
	return model, nil
}

// cliModelsRequest 是这份引擎配置的 CLI 目录查询：与控制台同一组参数（运行时、环境、默认权限
// 模式、力度）。CLI 路径不带，由设备按自己的 PATH 找——设备级的 CLI 路径只有控制台读得到。
func cliModelsRequest(e *agentrewire.CtlEngine) (*agentrewire.CLIModelsListRequest, error) {
	req := &agentrewire.CLIModelsListRequest{BackendType: e.GetType(), ReasoningEffort: e.GetReasoningEffort()}
	if len(e.GetEnv()) > 0 {
		env, err := json.Marshal(e.GetEnv())
		if err != nil {
			return nil, err
		}
		req.EnvJson = string(env)
	}
	var cfg struct {
		DefaultPermissionMode string `json:"defaultPermissionMode"`
	}
	if raw := strings.TrimSpace(e.GetConfigJson()); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg) // 读不出就是没设
	}
	req.DefaultPermissionMode = cfg.DefaultPermissionMode
	return req, nil
}
