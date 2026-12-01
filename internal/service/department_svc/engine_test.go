package department_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/department_repo/mock_department_repo"
	"github.com/agentre-hub/agentre/internal/service/department_svc/mock_deps"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

func setupEngineTest(t *testing.T) (context.Context, *mock_department_repo.MockDepartmentRepo, *mock_deps.MockEngineProfilePort, *departmentSvc) {
	t.Helper()
	ctx, deptMock, _, svc := setupSvc(t)
	profiles := mock_deps.NewMockEngineProfilePort(gomock.NewController(t))
	svc.engineProfiles = profiles
	return ctx, deptMock, profiles, svc
}

func dept(id, parentID, defaultProfile int64, name string) *department_entity.Department {
	return &department_entity.Department{ID: id, ParentID: parentID, DefaultEngineProfileID: defaultProfile, Name: name, Status: consts.ACTIVE}
}

func profile(id int64, name, typ string) *engine_profile_entity.EngineProfile {
	return &engine_profile_entity.EngineProfile{ID: id, Name: name, Type: typ, Status: consts.ACTIVE}
}

func requireDeptCode(t *testing.T, err error, want int) {
	t.Helper()
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, want, httpErr.Code)
}

func TestResolveEngine(t *testing.T) {
	convey.Convey("部门的生效引擎", t, func() {
		ctx, deptMock, profiles, svc := setupEngineTest(t)

		convey.Convey("Given the department sets its own default When resolved Then it comes from that department", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(dept(3, 1, 9, "后端组"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(profile(9, "Codex", "codex"), nil)

			got, err := svc.ResolveEngine(ctx, dispatch.MemberRefs[int64]{Department: 3})
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, int64(9), got.Profile.ID)
			assert.Equal(t, EngineSourceDepartment, got.Source)
			assert.Equal(t, int64(3), got.Department.ID)
		})

		convey.Convey("Given the department follows its parent When resolved Then the nearest ancestor with a default wins", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(dept(3, 1, 0, "后端组"), nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(dept(1, 0, 8, "工程部"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(8)).Return(profile(8, "Claude Code", "claudecode"), nil)

			got, err := svc.ResolveEngine(ctx, dispatch.MemberRefs[int64]{Department: 3})
			require.NoError(t, err)
			assert.Equal(t, int64(8), got.Profile.ID)
			assert.Equal(t, EngineSourceDepartment, got.Source)
			assert.Equal(t, "工程部", got.Department.Name)
		})

		convey.Convey("Given no department on the chain sets a default When resolved Then the account default is used", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(dept(3, 1, 0, "后端组"), nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(dept(1, 0, 0, "工程部"), nil)
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(profile(1, "Default", "claudecode"), nil)

			got, err := svc.ResolveEngine(ctx, dispatch.MemberRefs[int64]{Department: 3})
			require.NoError(t, err)
			assert.Equal(t, int64(1), got.Profile.ID)
			assert.Equal(t, EngineSourceAccountDefault, got.Source)
			assert.Nil(t, got.Department)
		})

		convey.Convey("Given a department's default points at a deleted profile When resolved Then it falls through to the next level", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(dept(3, 0, 9, "后端组"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(nil, nil)
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(profile(1, "Default", "claudecode"), nil)

			got, err := svc.ResolveEngine(ctx, dispatch.MemberRefs[int64]{Department: 3})
			require.NoError(t, err)
			assert.Equal(t, EngineSourceAccountDefault, got.Source)
		})

		convey.Convey("Given a parent cycle in the data When resolved Then the walk stops and falls back to the account default", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(dept(3, 4, 0, "A"), nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(4)).Return(dept(4, 3, 0, "B"), nil)
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(profile(1, "Default", "claudecode"), nil)

			got, err := svc.ResolveEngine(ctx, dispatch.MemberRefs[int64]{Department: 3})
			require.NoError(t, err)
			assert.Equal(t, EngineSourceAccountDefault, got.Source)
		})

		convey.Convey("Given nothing anywhere When resolved Then there is no effective engine", func() {
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil)

			got, err := svc.ResolveEngine(ctx, dispatch.MemberRefs[int64]{Department: 0})
			require.NoError(t, err)
			assert.Nil(t, got)
		})
	})
}

func TestDepartmentEngine_GetAndSet(t *testing.T) {
	convey.Convey("部门的成员默认引擎", t, func() {
		ctx, deptMock, profiles, svc := setupEngineTest(t)

		convey.Convey("Given a top-level department that follows When read Then it reports what it inherits from the account default", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(dept(1, 0, 0, "工程部"), nil)
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(profile(1, "Default", "claudecode"), nil)

			view, err := svc.GetDepartmentEngine(ctx, &GetDepartmentEngineRequest{DepartmentID: 1})
			require.NoError(t, err)
			assert.Equal(t, int64(0), view.EngineProfileID)
			require.NotNil(t, view.Inherited)
			assert.Equal(t, EngineSourceAccountDefault, view.Inherited.Source)
			assert.Equal(t, "Default", view.Inherited.EngineProfileName)
			assert.Equal(t, view.Inherited, view.Effective)
		})

		// A（设了 8）→ B（没设）→ A：「跟随上级」只能落到账号默认，不能绕回 A 自己的设置。
		convey.Convey("Given a parent cycle When a department in it is read Then its own setting is not shown as inherited and each department is read once", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(dept(3, 4, 8, "A"), nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(4)).Return(dept(4, 3, 0, "B"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(8)).Return(profile(8, "Codex", "codex"), nil)
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(profile(1, "Default", "claudecode"), nil)

			view, err := svc.GetDepartmentEngine(ctx, &GetDepartmentEngineRequest{DepartmentID: 3})
			require.NoError(t, err)
			require.NotNil(t, view.Inherited)
			assert.Equal(t, EngineSourceAccountDefault, view.Inherited.Source)
			assert.Equal(t, EngineSourceDepartment, view.Effective.Source)
			assert.Equal(t, int64(3), view.Effective.SourceDepartmentID)
		})

		convey.Convey("Given an active profile When set as the department default Then only that column is written and it becomes effective", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(dept(3, 1, 0, "后端组"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(profile(9, "Codex", "codex"), nil).Times(2)
			deptMock.EXPECT().UpdateDefaultEngineProfile(gomock.Any(), int64(3), int64(9)).Return(nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(1)).Return(dept(1, 0, 0, "工程部"), nil)
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(profile(1, "Default", "claudecode"), nil)

			view, err := svc.SetDepartmentEngine(ctx, &SetDepartmentEngineRequest{DepartmentID: 3, EngineProfileID: 9})
			require.NoError(t, err)
			assert.Equal(t, int64(9), view.EngineProfileID)
			assert.Equal(t, EngineSourceDepartment, view.Effective.Source)
			assert.Equal(t, int64(3), view.Effective.SourceDepartmentID)
			assert.Equal(t, EngineSourceAccountDefault, view.Inherited.Source)
		})

		convey.Convey("Given a deleted profile When set as the department default Then it is rejected and nothing is written", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(dept(3, 1, 0, "后端组"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(nil, nil)

			_, err := svc.SetDepartmentEngine(ctx, &SetDepartmentEngineRequest{DepartmentID: 3, EngineProfileID: 9})
			requireDeptCode(t, err, code.EngineProfileNotFound)
		})

		convey.Convey("Given a missing department When read Then it reports not found", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(nil, nil)

			_, err := svc.GetDepartmentEngine(ctx, &GetDepartmentEngineRequest{DepartmentID: 3})
			requireDeptCode(t, err, code.DepartmentNotFound)
		})
	})
}

// 生效的与「跟随」会落到的一起取：自己引用的配置已删除时两份都走部门链，链上每样只读一次。
func TestResolveEngineWithInherited(t *testing.T) {
	convey.Convey("一次取生效的与跟随会落到的", t, func() {
		ctx, deptMock, profiles, svc := setupEngineTest(t)

		convey.Convey("Given the member's own profile When resolved Then it is effective and the department's is what it would inherit", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Times(1).Return(dept(3, 0, 8, "后端组"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(8)).Times(1).Return(profile(8, "Codex", "codex"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Times(1).Return(profile(9, "Pi", "piagent"), nil)

			effective, inherited, err := svc.ResolveEngineWithInherited(ctx, dispatch.MemberRefs[int64]{Profile: 9, Department: 3})
			require.NoError(t, err)
			assert.Equal(t, EngineSourceMember, effective.Source)
			assert.Equal(t, int64(9), effective.Profile.ID)
			assert.Nil(t, effective.Department)
			assert.Equal(t, EngineSourceDepartment, inherited.Source)
			assert.Equal(t, int64(3), inherited.Department.ID)
		})

		convey.Convey("Given the member's own profile was deleted When resolved Then both follow the chain and nothing is read twice", func() {
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Times(1).Return(nil, nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Times(1).Return(dept(3, 4, 0, "A"), nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(4)).Times(1).Return(nil, nil)
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Times(1).Return(profile(1, "Default", "claudecode"), nil)

			effective, inherited, err := svc.ResolveEngineWithInherited(ctx, dispatch.MemberRefs[int64]{Profile: 9, Department: 3})
			require.NoError(t, err)
			assert.Equal(t, EngineSourceAccountDefault, effective.Source)
			assert.Equal(t, effective, inherited)
		})

		convey.Convey("Given the member's own profile was deleted and its department sets one When resolved Then the department's is used for both and read once", func() {
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Times(1).Return(nil, nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Times(1).Return(dept(3, 0, 8, "后端组"), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(8)).Times(1).Return(profile(8, "Codex", "codex"), nil)

			effective, inherited, err := svc.ResolveEngineWithInherited(ctx, dispatch.MemberRefs[int64]{Profile: 9, Department: 3})
			require.NoError(t, err)
			assert.Equal(t, int64(8), effective.Profile.ID)
			assert.Equal(t, EngineSourceDepartment, effective.Source)
			assert.Equal(t, effective, inherited)
		})

		convey.Convey("Given a read fails When resolved Then the error is returned instead of the next level", func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(3)).Return(nil, errors.New("db down"))

			_, _, err := svc.ResolveEngineWithInherited(ctx, dispatch.MemberRefs[int64]{Profile: 9, Department: 3})
			assert.EqualError(t, err, "db down")
		})
	})
}

func TestEffectiveEngines(t *testing.T) {
	convey.Convey("一批成员各自生效的引擎配置", t, func() {
		ctx, deptMock, profiles, svc := setupEngineTest(t)

		convey.Convey("Given members resolving at each level When resolved in one batch Then each gets its own and the lookups do not grow with the member count", func() {
			deptMock.EXPECT().List(gomock.Any()).Times(1).Return([]*department_entity.Department{
				dept(1, 0, 8, "工程部"), dept(3, 1, 0, "后端组"), dept(5, 0, 0, "市场部"),
			}, nil)
			accountDefault := profile(7, "Claude Code", "claudecode")
			accountDefault.IsAccountDefault = true
			profiles.EXPECT().List(gomock.Any()).Times(1).Return([]*engine_profile_entity.EngineProfile{
				accountDefault, profile(8, "Codex", "codex"), profile(9, "Pi", "piagent"),
			}, nil)

			got, err := svc.EffectiveEngines(ctx, []*agent_entity.Agent{
				{ID: 100, DepartmentID: 3, EngineProfileID: 9}, // 成员自己引用
				{ID: 101, DepartmentID: 3},                     // 跟随上级部门 1
				{ID: 102, DepartmentID: 5},                     // 部门链都没有 → 账号默认
			})
			require.NoError(t, err)
			assert.Equal(t, int64(9), got[100].ID)
			assert.Equal(t, int64(8), got[101].ID)
			assert.Equal(t, int64(7), got[102].ID)
		})

		convey.Convey("Given no account default and a member following an empty chain When resolved Then that member is absent", func() {
			deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{dept(5, 0, 0, "市场部")}, nil)
			profiles.EXPECT().List(gomock.Any()).Return(nil, nil)

			got, err := svc.EffectiveEngines(ctx, []*agent_entity.Agent{{ID: 102, DepartmentID: 5}})
			require.NoError(t, err)
			assert.NotContains(t, got, int64(102))
		})

		convey.Convey("Given no members When resolved Then nothing is read", func() {
			got, err := svc.EffectiveEngines(ctx, nil)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})
}
