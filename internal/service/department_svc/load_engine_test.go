package department_svc

import (
	"errors"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/service/department_svc/mock_deps"
)

// TestLoad_EffectiveEngine 锁住组织索引行尾的「生效引擎配置」（spec 2026-11-25「组织索引」）：
// LoadOrg 一次给出每名成员按 成员 › 所在部门 › 上级部门 › 账号默认 解析出的配置，
// 与 agent_svc.EffectiveEngine 同一条链；引擎配置只读一次清单，不逐成员查库。
func TestLoad_EffectiveEngine(t *testing.T) {
	convey.Convey("LoadOrg 的生效引擎配置", t, func() {
		ctx, deptMock, agentMock, svc := setupLoadSvc(t)
		profiles := mock_deps.NewMockEngineProfilePort(gomock.NewController(t))
		svc.engineProfiles = profiles

		accountDefault := profile(1, "默认 Claude", "claudecode")
		accountDefault.IsAccountDefault = true
		deptProfile := profile(8, "工程 Codex", "codex")
		ownProfile := profile(9, "个人 Pi", "piagent")

		expectAgents := func(agents []*agent_entity.Agent) {
			agentMock.EXPECT().List(gomock.Any()).Return(agents, nil)
		}
		member := func(id, deptID, parentAgentID, engineProfileID int64) *agent_entity.Agent {
			return &agent_entity.Agent{
				ID: id, Name: "a", Status: 1, DepartmentID: deptID, ParentAgentID: parentAgentID,
				EngineProfileID: engineProfileID, PromptJSON: "[]", ToolsJSON: "[]",
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-sync-10"},
			}
		}

		convey.Convey("Given members that set their own profile, follow an ancestor department, or have no department When Load Then each carries the profile the chain resolves to", func() {
			deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
				dept(1, 0, 8, "工程部"),
				dept(3, 1, 0, "后端组"),
				dept(5, 0, 0, "市场部"),
			}, nil)
			profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{accountDefault, deptProfile, ownProfile}, nil)
			expectAgents([]*agent_entity.Agent{
				member(10, 3, 0, 9),  // 自己引用
				member(11, 3, 0, 0),  // 跟随：后端组没设，工程部设了
				member(12, 5, 0, 0),  // 跟随：整条链都没设 → 账号默认
				member(13, 0, 0, 0),  // CEO：没有部门 → 账号默认
				member(14, 3, 0, 77), // 引用的配置已不在 → 回落到部门链
			})

			resp, err := svc.Load(ctx, &LoadOrgRequest{})
			require.NoError(t, err)
			require.Len(t, resp.Agents, 5)

			got := map[int64]*EffectiveEngineView{}
			for _, a := range resp.Agents {
				got[a.ID] = a.EffectiveEngine
			}
			require.NotNil(t, got[10])
			assert.Equal(t, EffectiveEngineView{EngineProfileID: 9, EngineProfileName: "个人 Pi", RuntimeType: "piagent", Source: EngineSourceMember}, *got[10])
			require.NotNil(t, got[11])
			assert.Equal(t, EffectiveEngineView{
				EngineProfileID: 8, EngineProfileName: "工程 Codex", RuntimeType: "codex",
				Source: EngineSourceDepartment, SourceDepartmentID: 1, SourceDepartmentName: "工程部",
			}, *got[11])
			require.NotNil(t, got[12])
			assert.Equal(t, EngineSourceAccountDefault, got[12].Source)
			assert.Equal(t, int64(1), got[12].EngineProfileID)
			require.NotNil(t, got[13])
			assert.Equal(t, EngineSourceAccountDefault, got[13].Source)
			require.NotNil(t, got[14])
			assert.Equal(t, int64(8), got[14].EngineProfileID)

			assert.Equal(t, int64(9), resp.Agents[0].EngineProfileID)
			assert.Equal(t, "ag-sync-10", resp.Agents[0].SyncID)
			assert.Equal(t, int64(77), resp.Agents[4].EngineProfileID)

			deptDefaults := map[int64]int64{}
			for _, d := range resp.Departments {
				deptDefaults[d.ID] = d.DefaultEngineProfileID
			}
			assert.Equal(t, map[int64]int64{1: 8, 3: 0, 5: 0}, deptDefaults)
		})

		convey.Convey("Given no account default and nothing on the chain When Load Then the member has no effective engine", func() {
			deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{dept(3, 0, 0, "后端组")}, nil)
			profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{deptProfile}, nil)
			expectAgents([]*agent_entity.Agent{member(11, 3, 0, 0)})

			resp, err := svc.Load(ctx, &LoadOrgRequest{})
			require.NoError(t, err)
			require.Len(t, resp.Agents, 1)
			assert.Nil(t, resp.Agents[0].EffectiveEngine)
		})

		convey.Convey("Given listing engine profiles fails When Load Then the error is returned", func() {
			deptMock.EXPECT().List(gomock.Any()).Return(nil, nil)
			agentMock.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
			profiles.EXPECT().List(gomock.Any()).Return(nil, errors.New("db down"))

			_, err := svc.Load(ctx, &LoadOrgRequest{})
			assert.Error(t, err)
		})
	})
}

// 同步后可能同时有两份账号默认(两台离线桌面端各建了第一份配置)。一次读清单的批量解析与
// 逐级查库的 ResolveEngine(FindAccountDefault 取 id 最小的一份)必须选同一份,
// 否则组织索引显示的生效配置与实际派发用的不一样。
func TestOrgEngines_GivenTwoAccountDefaults_ThenPicksTheSameOneAsFindAccountDefault(t *testing.T) {
	first := profile(1, "默认 Claude", "claudecode")
	first.IsAccountDefault = true
	second := profile(4, "另一份默认", "codex")
	second.IsAccountDefault = true
	engines := newOrgEngines([]*engine_profile_entity.EngineProfile{first, second}, nil)

	eff := engines.member(&agent_entity.Agent{ID: 13})
	require.NotNil(t, eff)
	assert.Equal(t, int64(1), eff.Profile.ID)
	assert.Equal(t, EngineSourceAccountDefault, eff.Source)
}
