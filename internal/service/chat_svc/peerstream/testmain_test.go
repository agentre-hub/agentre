package peerstream

import (
	"context"
	"os"
	"testing"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
)

// TestMain 装成员生效的引擎配置：= 成员自己引用的那份（生产继承链「成员 › 部门链 › 账号默认」
// 的第一段），按 Agent.EngineProfileID 从用例注册的 EngineProfile 仓储 mock 读。还没钉住的会话
// 的运行时类型由它回答（sessionengine.ForSession）；钉住的会话读 FindAnyStatus。
func TestMain(m *testing.M) {
	sessionengine.RegisterEffective(memberOwnProfile)
	os.Exit(m.Run())
}

func memberOwnProfile(ctx context.Context, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
	if a == nil || a.EngineProfileID <= 0 {
		return nil, nil
	}
	return engine_profile_repo.EngineProfile().Find(ctx, a.EngineProfileID)
}
