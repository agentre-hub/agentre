package claudecode

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// Given Claude Code 会话的 UIEnabled 开关，
// When 组装 CLI 启动选项与复用身份，
// Then 关闭时下发 --disallowedTools Skill(agentre:agentre-visualize)，开启时不加额外禁用规则，
// 且开关切换会改变 launchIdentity 驱逐复用中的旧进程。
func TestCCBuildClientOpts_GivenUIEnabledSwitch_ThenDisallowsVisualizeSkillOnlyWhenOff(t *testing.T) {
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)},
	}

	reqOff := agentruntime.RunRequest{Backend: be, UIEnabled: false}
	cOff := claudecode.New(ccBuildClientOpts(ccLaunchSpec{Req: reqOff}, "claude")...)
	assert.Equal(t, []string{agentruntime.ClaudeVisualizeSkillDenyRule}, cOff.DisallowedTools())

	reqOn := agentruntime.RunRequest{Backend: be, UIEnabled: true}
	cOn := claudecode.New(ccBuildClientOpts(ccLaunchSpec{Req: reqOn}, "claude")...)
	assert.Empty(t, cOn.DisallowedTools())

	assert.NotEqual(t, launchIdentity(reqOff), launchIdentity(reqOn),
		"UIEnabled 切换必须改变 launchIdentity，确保池里旧进程被驱逐重建")
}
