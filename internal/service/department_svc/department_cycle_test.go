package department_svc

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
)

// 部门循环引用（规格 2026-11-30「部门循环引用」）：组织页与成员统计照常返回，同一项
// 统计里每个部门、每个成员只算一次；编辑仍不能形成新的循环。同步下来的脏数据里，
// 部门可以 A→B→A、可以是自己的上级、也可以是接在环上的一条尾巴，Agent 的上级链同理。

func cycleDept(id, parentID int64) *department_entity.Department {
	return &department_entity.Department{ID: id, ParentID: parentID, Name: "d", Status: 1}
}

func cycleAgent(id, departmentID, parentAgentID int64) *agent_entity.Agent {
	return &agent_entity.Agent{
		ID: id, DepartmentID: departmentID, ParentAgentID: parentAgentID,
		Name: "a", Status: 1, PromptJSON: "[]", ToolsJSON: "[]",
	}
}

type orgCounts struct {
	direct, sub, members int
}

func loadCounts(t *testing.T, depts []*department_entity.Department, agents []*agent_entity.Agent) map[int64]orgCounts {
	t.Helper()
	_, deptMock, agentMock, svc := setupLoadSvc(t)
	deptMock.EXPECT().List(gomock.Any()).Return(depts, nil)
	agentMock.EXPECT().List(gomock.Any()).Return(agents, nil)

	resp, err := svc.Load(t.Context(), &LoadOrgRequest{})
	require.NoError(t, err)

	out := make(map[int64]orgCounts, len(resp.Departments))
	for _, item := range resp.Departments {
		out[item.ID] = orgCounts{direct: item.DirectAgentCount, sub: item.SubdepartmentCount, members: item.MemberCount}
	}
	return out
}

func reversedDepartments(in []*department_entity.Department) []*department_entity.Department {
	out := make([]*department_entity.Department, 0, len(in))
	for i := len(in) - 1; i >= 0; i-- {
		out = append(out, in[i])
	}
	return out
}

func reversedAgents(in []*agent_entity.Agent) []*agent_entity.Agent {
	out := make([]*agent_entity.Agent, 0, len(in))
	for i := len(in) - 1; i >= 0; i-- {
		out = append(out, in[i])
	}
	return out
}

// 上级就是自己的部门不是自己的子部门。
func TestLoad_SubdepartmentCount_GivenSelfParent_ThenItIsNotItsOwnSubdepartment(t *testing.T) {
	got := loadCounts(t, []*department_entity.Department{cycleDept(1, 1), cycleDept(2, 1)}, nil)
	assert.Equal(t, 1, got[1].sub)
	assert.Equal(t, 0, got[2].sub)
}

// 没有环时先锁住今天的数字：下属 Agent 与「上级在别的部门」的 Agent 都算在顶层主管
// 所在的那个部门，成员数按子树累加。
func TestLoad_MemberCounts_GivenTree_ThenTodaysNumbers(t *testing.T) {
	depts := []*department_entity.Department{
		cycleDept(1, 0), cycleDept(2, 1), cycleDept(3, 2), cycleDept(5, 0),
	}
	agents := []*agent_entity.Agent{
		cycleAgent(10, 1, 0),
		cycleAgent(11, 0, 10),
		cycleAgent(12, 3, 11),
		cycleAgent(20, 2, 0),
		cycleAgent(30, 3, 0),
	}

	got := loadCounts(t, depts, agents)

	assert.Equal(t, orgCounts{direct: 1, sub: 1, members: 5}, got[1])
	assert.Equal(t, orgCounts{direct: 1, sub: 1, members: 2}, got[2])
	assert.Equal(t, orgCounts{direct: 1, sub: 0, members: 1}, got[3])
	assert.Equal(t, orgCounts{direct: 0, sub: 0, members: 0}, got[5])
}

// 读到的顺序不影响结果：同一份数据反过来给，每项计数都一样。
func TestLoad_MemberCounts_GivenSameDataInReverseOrder_ThenSameCounts(t *testing.T) {
	depts := []*department_entity.Department{
		cycleDept(1, 0), cycleDept(2, 1), cycleDept(3, 2), cycleDept(5, 0),
	}
	agents := []*agent_entity.Agent{
		cycleAgent(10, 1, 0),
		cycleAgent(11, 0, 10),
		cycleAgent(12, 3, 11),
		cycleAgent(20, 2, 0),
		cycleAgent(30, 3, 0),
	}

	forward := loadCounts(t, depts, agents)
	backward := loadCounts(t, reversedDepartments(depts), reversedAgents(agents))

	assert.Equal(t, forward, backward)
}

func TestLoad_MemberCounts_GivenDepartmentCycle(t *testing.T) {
	cases := []struct {
		name   string
		depts  []*department_entity.Department
		agents []*agent_entity.Agent
		want   map[int64]int
	}{
		{
			name:   "A→B→A：两个部门各自包含环上两个成员，各算一次",
			depts:  []*department_entity.Department{cycleDept(1, 2), cycleDept(2, 1)},
			agents: []*agent_entity.Agent{cycleAgent(10, 1, 0), cycleAgent(20, 2, 0)},
			want:   map[int64]int{1: 2, 2: 2},
		},
		{
			name:   "自己是自己的上级",
			depts:  []*department_entity.Department{cycleDept(1, 1), cycleDept(2, 0)},
			agents: []*agent_entity.Agent{cycleAgent(10, 1, 0), cycleAgent(20, 2, 0)},
			want:   map[int64]int{1: 1, 2: 1},
		},
		{
			name: "接在环上的尾巴：环上两个部门都算到它，它自己只算自己",
			depts: []*department_entity.Department{
				cycleDept(1, 2), cycleDept(2, 1), cycleDept(3, 1),
			},
			agents: []*agent_entity.Agent{cycleAgent(10, 1, 0), cycleAgent(20, 2, 0), cycleAgent(30, 3, 0)},
			want:   map[int64]int{1: 3, 2: 3, 3: 1},
		},
		{
			name: "两个互不相干的环",
			depts: []*department_entity.Department{
				cycleDept(1, 2), cycleDept(2, 1), cycleDept(5, 6), cycleDept(6, 5), cycleDept(9, 0),
			},
			agents: []*agent_entity.Agent{
				cycleAgent(10, 1, 0), cycleAgent(20, 2, 0),
				cycleAgent(50, 5, 0), cycleAgent(60, 6, 0), cycleAgent(90, 9, 0),
			},
			want: map[int64]int{1: 2, 2: 2, 5: 2, 6: 2, 9: 1},
		},
		{
			name: "Agent 上级链成环：够不到顶层 Agent，不属于任何部门，照常返回",
			depts: []*department_entity.Department{
				cycleDept(1, 0), cycleDept(2, 0),
			},
			agents: []*agent_entity.Agent{
				cycleAgent(10, 0, 20), cycleAgent(20, 0, 10), cycleAgent(30, 0, 10),
				cycleAgent(40, 2, 0), cycleAgent(41, 0, 40),
			},
			want: map[int64]int{1: 0, 2: 2},
		},
		{
			name: "Agent 的上级是自己",
			depts: []*department_entity.Department{
				cycleDept(1, 0),
			},
			agents: []*agent_entity.Agent{cycleAgent(10, 0, 10)},
			want:   map[int64]int{1: 0},
		},
		{
			name: "上级不存在的 Agent 不算进任何部门",
			depts: []*department_entity.Department{
				cycleDept(1, 0),
			},
			agents: []*agent_entity.Agent{cycleAgent(10, 1, 99)},
			want:   map[int64]int{1: 0},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, memberCounts(loadCounts(t, tc.depts, tc.agents)))
			// 反过来读同一份数据，结论一样。
			backward := loadCounts(t, reversedDepartments(tc.depts), reversedAgents(tc.agents))
			assert.Equal(t, tc.want, memberCounts(backward))
		})
	}
}

func memberCounts(counts map[int64]orgCounts) map[int64]int {
	out := make(map[int64]int, len(counts))
	for id, c := range counts {
		out[id] = c.members
	}
	return out
}

// 已有的环不经过 selfID 时，沿父链爬的环检测也必须结束。
func TestHasCycle_GivenExistingCycleOutsideSelf_ThenEnds(t *testing.T) {
	all := []*department_entity.Department{
		cycleDept(1, 2), cycleDept(2, 1), cycleDept(3, 1), cycleDept(4, 0),
	}

	assert.False(t, hasCycle(all, 1, 99), "从环上往上爬不会走回 99")
	assert.False(t, hasCycle(all, 4, 99), "顶层往上爬不到任何人")
	assert.True(t, hasCycle(all, 3, 1), "3 的上级链经过 1")
	assert.True(t, hasCycle(all, 1, 2), "2 的上级链经过 1")
}

// 级联删除的子树就是「自己 + 可达后代」，环上每个部门只列一次，环外的部门一个都不碰。
func TestCollectSubtree_GivenCycle_ThenEachReachableDepartmentOnce(t *testing.T) {
	all := []*department_entity.Department{
		cycleDept(1, 2), cycleDept(2, 1), cycleDept(3, 1), cycleDept(4, 0),
	}

	got := collectSubtree(all, 1)

	assert.Equal(t, []int64{1, 2, 3}, sortedIDs(got))
}

func sortedIDs(in []int64) []int64 {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// 级联预览与级联删除同一口径：环上的部门与成员各算一次，环外的一个都不算。
func TestCascadeImpact_GivenCycle_ThenEachItemOnce(t *testing.T) {
	_, deptMock, agentMock, svc := setupSvc(t)
	deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
		cycleDept(1, 2), cycleDept(2, 1), cycleDept(3, 1), cycleDept(4, 0),
	}, nil)
	agentMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
		cycleAgent(10, 1, 0), cycleAgent(20, 2, 0), cycleAgent(30, 3, 0),
		cycleAgent(11, 1, 12), cycleAgent(12, 4, 11), cycleAgent(40, 4, 0), cycleAgent(31, 0, 30),
	}, nil)

	depts, agents, err := svc.CascadeImpact(t.Context(), 1)

	require.NoError(t, err)
	assert.Equal(t, 2, depts, "环上另一个部门 + 尾巴，不含自己")
	assert.Equal(t, 4, agents, "从顶层 Agent 往下走得到的各一次；上级链成环的不跟着任何部门删，4 号部门的不算")
}

// 级联删除：只删自己可达的部门与成员，每个只删一次。
func TestDeleteDepartment_Cascade_GivenCycle_ThenDeletesEachReachableOnce(t *testing.T) {
	ctx, deptMock, agentMock, svc := setupSvc(t)
	mem := registerMemoryMock(t)

	deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(cycleDept(1, 2), nil)
	deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
		cycleDept(1, 2), cycleDept(2, 1), cycleDept(3, 1), cycleDept(4, 0),
	}, nil)
	agentMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
		cycleAgent(10, 1, 0), cycleAgent(20, 2, 0), cycleAgent(30, 3, 20),
		// 上级链成环、又各带一个部门（坏数据）：它们不归属任何部门，删 1 号不能连累 4 号的。
		cycleAgent(11, 1, 12), cycleAgent(12, 4, 11),
		cycleAgent(40, 4, 0),
	}, nil)
	for _, id := range []int64{10, 20, 30} {
		agentMock.EXPECT().Delete(gomock.Any(), id).Return(nil).Times(1)
	}
	for _, id := range []int64{1, 2, 3} {
		deptMock.EXPECT().Delete(gomock.Any(), id).Return(nil).Times(1)
	}
	mem.EXPECT().ListByOwners(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	mem.EXPECT().DeleteByOwners(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	_, err := svc.Delete(ctx, &DeleteDepartmentRequest{ID: 1, Strategy: StrategyCascade})

	require.NoError(t, err)
}

// 改父部门：把环上的一个部门挪到合法的上级（或顶层）仍要能保存，这是用户修环的出路。
func TestMoveDepartment_GivenCycle_ThenRepairStillWorks(t *testing.T) {
	ctx, deptMock, _, svc := setupSvc(t)

	deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(cycleDept(1, 2), nil)
	deptMock.EXPECT().NextSortOrder(gomock.Any(), int64(0)).Return(1, nil)
	deptMock.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	resp, err := svc.Move(ctx, &MoveDepartmentRequest{ID: 1, NewParentID: 0})

	require.NoError(t, err)
	assert.Equal(t, int64(0), resp.Item.ParentID)
}

// 把环上的部门挪到环里的另一个部门仍然是环，必须拒绝。
func TestMoveDepartment_GivenCycle_ThenStillRefusesNewCycle(t *testing.T) {
	ctx, deptMock, _, svc := setupSvc(t)

	deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(cycleDept(1, 2), nil)
	deptMock.EXPECT().Find(gomock.Any(), int64(2)).Return(cycleDept(2, 1), nil)
	deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{
		cycleDept(1, 2), cycleDept(2, 1),
	}, nil)

	_, err := svc.Move(ctx, &MoveDepartmentRequest{ID: 1, NewParentID: 2})

	assert.Error(t, err)
}

// 环里的部门也可以正常改名（Update 不碰父链），重新排序也只动同一父级的那几个。
func TestUpdateAndReorder_GivenCycle_ThenStillWork(t *testing.T) {
	ctx, deptMock, _, svc := setupSvc(t)

	deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(cycleDept(1, 2), nil)
	deptMock.EXPECT().FindByName(gomock.Any(), "新名字", int64(2)).Return(nil, nil)
	deptMock.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	_, err := svc.Update(ctx, &UpdateDepartmentRequest{ID: 1, Name: "新名字", AccentColor: "agent-2"})
	require.NoError(t, err)

	deptMock.EXPECT().ListByParent(gomock.Any(), int64(1)).
		Return([]*department_entity.Department{cycleDept(2, 1), cycleDept(3, 1)}, nil)
	deptMock.EXPECT().ReorderSiblings(gomock.Any(), int64(1), []int64{3, 2}).Return(nil)
	require.NoError(t, svc.Reorder(ctx, &ReorderDepartmentsRequest{ParentID: 1, OrderedIDs: []int64{3, 2}}))
}

// 新建部门挂在环里的部门下也行：新部门没有任何后代，不可能因此成环。
func TestCreateDepartment_GivenCycle_ThenStillCreates(t *testing.T) {
	ctx, deptMock, _, svc := setupSvc(t)

	deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(cycleDept(1, 2), nil)
	deptMock.EXPECT().FindByName(gomock.Any(), "新部门", int64(1)).Return(nil, nil)
	deptMock.EXPECT().NextSortOrder(gomock.Any(), int64(1)).Return(1, nil)
	deptMock.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *department_entity.Department) error {
			d.ID = 9
			return nil
		})

	resp, err := svc.Create(ctx, &CreateDepartmentRequest{Name: "新部门", AccentColor: "agent-2", ParentID: 1})

	require.NoError(t, err)
	assert.Equal(t, int64(1), resp.Item.ParentID)
}

// 删环里的部门（搬走子部门那种）：它自己的子部门搬到它的上级，环上的另一个部门不动。
func TestDeleteDepartment_Reparent_GivenCycle_ThenEndsAndMovesChildren(t *testing.T) {
	ctx, deptMock, agentMock, svc := setupSvc(t)

	deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(cycleDept(1, 2), nil)
	deptMock.EXPECT().ReparentChildren(gomock.Any(), int64(1), int64(2)).Return(nil)
	agentMock.EXPECT().ListByDepartment(gomock.Any(), int64(1)).Return([]*agent_entity.Agent{
		cycleAgent(10, 1, 0),
	}, nil)
	agentMock.EXPECT().UpdatePlacement(gomock.Any(), int64(10), int64(2), int64(0), 0).Return(nil)
	deptMock.EXPECT().Delete(gomock.Any(), int64(1)).Return(nil)

	_, err := svc.Delete(ctx, &DeleteDepartmentRequest{ID: 1, Strategy: StrategyReparent})

	require.NoError(t, err)
}
