package chat_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Given 成员在它生效的那份引擎配置上覆盖了思考力度（spec 2026-12-10「会话」：跟随的那一项按
// 成员覆盖 > 引擎配置解析），When 复制这条跟随会话的启动命令，Then 命令里的力度是成员的 ——
// 与这条会话续轮实际跑的同一个（spec 2026-08-11：复制启动命令与执行同一解析结果）。
func TestGetLaunchCommand_FollowsTheMemberOverride(t *testing.T) {
	ctx, m, svc := setupEnginePinTest(t)
	ctrl := gomock.NewController(t)
	installPairedDevice(t, ctrl, 7)
	memberEffective(t, claudeProfile(31)) // 引擎配置自己的档位是 high
	installCLIPathRepo(t, ctrl).EXPECT().
		Find(gomock.Any(), string(engine_profile_entity.TypeClaudeCode), devicefp.Carrier("sha256:self")).
		Return(nil, nil)
	prevCwd := CurrentCwdResolver()
	t.Cleanup(func() { RegisterCwdResolver(prevCwd) })
	dir := t.TempDir()
	RegisterCwdResolver(func(context.Context, *chat_entity.Session) (string, error) { return dir, nil })
	a := &agent_entity.Agent{ID: 401}
	a.SetMemberOverride(syncwire.MemberOverride{ReasoningEffort: "max"})
	m.session.EXPECT().Find(ctx, int64(78)).Return(&chat_entity.Session{ID: 78, AgentID: 401, ProviderSessionID: "ps-1"}, nil)
	m.agent.EXPECT().Find(ctx, int64(401)).Return(a, nil)

	resp, err := svc.GetLaunchCommand(ctx, &LaunchCommandRequest{SessionID: 78})
	require.NoError(t, err)
	assert.Contains(t, resp.Command, "--effort max")
	assert.NotContains(t, resp.Command, "--effort high")
}
