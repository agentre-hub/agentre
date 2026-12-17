// Package fakes provides deterministic composition reachable only from the dedicated E2E main.
// 它和 e2e/ 下的 Playwright 工程同处一个目录树,但单独成包,避免 Go 源码与
// TS/Playwright 工具链在同一目录里混在一起。
package fakes

import (
	"context"
	"fmt"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	fakert "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/fake"
	"github.com/agentre-hub/agentre/internal/pkg/agentskill"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/agent_svc"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
)

type codexSkillDiscoverer struct{}

func (codexSkillDiscoverer) Discover(context.Context, agentskill.DiscoverQuery) ([]agentskill.SkillPack, error) {
	return []agentskill.SkillPack{
		{
			ID:              "browser@openai-bundled",
			Name:            "browser",
			Skills:          []string{"browser"},
			Source:          agentskill.SourceInstalled,
			Installed:       true,
			GloballyEnabled: true,
		},
		{
			ID:              "superpowers@openai-curated",
			Name:            "superpowers",
			Skills:          []string{"tdd"},
			Source:          agentskill.SourceInstalled,
			Installed:       true,
			GloballyEnabled: false,
		},
	}, nil
}

type claudeSkillDiscoverer struct{}

func (claudeSkillDiscoverer) Discover(context.Context, agentskill.DiscoverQuery) ([]agentskill.SkillPack, error) {
	return []agentskill.SkillPack{
		{
			ID:              "superpowers@claude-plugins-official",
			Name:            "superpowers",
			Skills:          []string{"tdd"},
			Source:          agentskill.SourceInstalled,
			Installed:       true,
			GloballyEnabled: true,
		},
	}, nil
}

// Install:
//  1. 用确定性 fake 覆盖 claudecode runtime(无子进程/无登录),本机设备情况随之报它装着并已登录;
//  2. seed 冒烟场景需要的最小 claudecode 引擎配置并设为默认 CEO agent 的引擎,
//     让前端"建会话→发消息→看回复"无需真实 CLI 即可跑通。
//
// 隔离 keychain 由 bootstrap(initKeychain,见 internal/bootstrap/keychain.go)在装配
// Server / Remote Device 之前按 AGENTRE_KEYCHAIN_DIR 建立,这里不再覆盖。
func Install(ctx context.Context) error {
	// 先接账号:随后 seed 出来的引擎配置 / agent 才会带着账号进出站队列(R3)。
	if err := installE2ELoggedInAccount(ctx); err != nil {
		return fmt.Errorf("seed logged-in account: %w", err)
	}
	agentruntime.RegisterRuntime(engine_profile_entity.TypeClaudeCode, newSteerableFake(fakert.New()))
	// 派发看设备情况判「本机装没装 claudecode」：让本机的情况说出被替换后的真相。
	if facts := device_facts_svc.Default(); facts != nil {
		device_facts_svc.SetDefault(WithFakeLocalRuntime(facts))
	}
	agentskill.RegisterDiscoverer(engine_profile_entity.TypeClaudeCode, claudeSkillDiscoverer{})
	agentskill.RegisterDiscoverer(engine_profile_entity.TypeCodex, codexSkillDiscoverer{})

	// 幂等:正常每次 e2e run 用全新 AGENTRE_DATA_DIR(临时目录),但 wails dev 热重载
	// 会重启 app 进程,引擎配置可能已存在 —— 命中则复用,避免重名报错后跳过挂载。
	profileID, err := ensureEngineProfile(ctx, "E2E Local Backend", engine_profile_entity.TypeClaudeCode)
	if err != nil {
		return fmt.Errorf("ensure local engine profile: %w", err)
	}

	ceo, err := agent_repo.Agent().FindSystem(ctx)
	if err != nil {
		return fmt.Errorf("find system agent: %w", err)
	}
	if ceo == nil {
		return fmt.Errorf("system agent not found")
	}

	if _, err := agent_svc.Agent().SetMemberEngine(ctx, &agent_svc.SetMemberEngineRequest{
		AgentID: ceo.ID, EngineProfileID: profileID,
	}); err != nil {
		return fmt.Errorf("attach local engine profile to system agent: %w", err)
	}

	logger.Ctx(ctx).Info("e2efakes.Install: e2e fakes installed",
		zap.Int64("engineProfileID", profileID), zap.Int64("agentID", ceo.ID))
	return nil
}

// ensureEngineProfile 按名字找一份活的引擎配置，没有就新建。
func ensureEngineProfile(ctx context.Context, name string, typ engine_profile_entity.BackendType) (int64, error) {
	rows, err := engine_profile_repo.EngineProfile().List(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range rows {
		if p != nil && p.Name == name {
			return p.ID, nil
		}
	}
	resp, err := engine_profile_svc.EngineProfile().Create(ctx, &engine_profile_svc.CreateEngineProfileRequest{
		Type: string(typ), Name: name,
	})
	if err != nil {
		return 0, err
	}
	return resp.Item.ID, nil
}
