package issue_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_backend_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_backend_repo/mock_agent_backend_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo/mock_issue_repo"
	"github.com/agentre-hub/agentre/internal/service/issue_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// fakeDevices 是参与派发的设备清单（issue_svc.DeviceCatalog 的测试替身）。
type fakeDevices struct {
	known map[devicefp.Carrier]bool
	err   error
	calls int
}

func (f *fakeDevices) IsDispatchDevice(_ context.Context, fp devicefp.Carrier) (bool, error) {
	f.calls++
	return f.known[fp], f.err
}

type execFixture struct {
	ctx      context.Context
	issues   *mock_issue_repo.MockIssueRepo
	links    *mock_issue_repo.MockIssueLabelRepo
	profiles *mock_agent_backend_repo.MockEngineProfileRepo
	devices  *fakeDevices
	svc      issue_svc.IssueSvc
}

func setupExecution(t *testing.T) *execFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	f := &execFixture{
		ctx:      context.Background(),
		issues:   mock_issue_repo.NewMockIssueRepo(ctrl),
		links:    mock_issue_repo.NewMockIssueLabelRepo(ctrl),
		profiles: mock_agent_backend_repo.NewMockEngineProfileRepo(ctrl),
		devices:  &fakeDevices{known: map[devicefp.Carrier]bool{"sha256:laptop": true}},
	}
	issue_repo.RegisterIssue(f.issues)
	issue_repo.RegisterLabel(mock_issue_repo.NewMockLabelRepo(ctrl))
	issue_repo.RegisterIssueLabel(f.links)
	agent_backend_repo.RegisterEngineProfile(f.profiles)
	f.svc = issue_svc.New(issue_svc.WithDevices(f.devices))
	return f
}

func activeProfile(id int64) *agent_backend_entity.EngineProfile {
	return &agent_backend_entity.EngineProfile{ID: id, Status: consts.ACTIVE}
}

// Given 任务表单选了一份活的引擎配置与一台参与派发的设备
// When 建任务
// Then 两项都落进实体（从任务开会话时分别作为本会话的引擎配置与手动指定的设备）。
func TestIssueSvcCreate_StoresEngineProfileAndDevice(t *testing.T) {
	f := setupExecution(t)
	f.profiles.EXPECT().Find(f.ctx, int64(21)).Return(activeProfile(21), nil)
	f.issues.EXPECT().MaxPosition(f.ctx, issue_entity.StageTodo).Return(0.0, nil)
	f.issues.EXPECT().Create(f.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, i *issue_entity.Issue) error {
		i.ID = 9
		assert.Equal(t, int64(21), i.EngineProfileID)
		assert.Equal(t, devicefp.Carrier("sha256:laptop"), i.DeviceFingerprint)
		assert.Equal(t, int64(3), i.AssigneeAgentID)
		assert.Zero(t, i.AgentBackendID, "旧的「执行后端」不再由表单写")
		return nil
	})
	f.links.EXPECT().SetLabels(f.ctx, int64(9), nil).Return(nil)

	got, err := f.svc.Create(f.ctx, &issue_svc.CreateIssueRequest{
		Title: "demo",
		Execution: issue_svc.ExecutionAssignment{
			AssigneeAgentID: 3, EngineProfileID: 21, DeviceFingerprint: "  sha256:laptop ",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, devicefp.Carrier("sha256:laptop"), got.Issue.DeviceFingerprint, "去掉首尾空白再存")
}

// Given 两项都不指定 When 建任务 Then 不查引擎配置也不查设备清单（都是可选项）。
func TestIssueSvcCreate_WithoutEngineProfileOrDevice_SkipsLookups(t *testing.T) {
	f := setupExecution(t)
	f.issues.EXPECT().MaxPosition(f.ctx, issue_entity.StageTodo).Return(0.0, nil)
	f.issues.EXPECT().Create(f.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, i *issue_entity.Issue) error {
		i.ID = 9
		assert.Zero(t, i.EngineProfileID)
		assert.Empty(t, i.DeviceFingerprint)
		return nil
	})
	f.links.EXPECT().SetLabels(f.ctx, int64(9), nil).Return(nil)

	_, err := f.svc.Create(f.ctx, &issue_svc.CreateIssueRequest{Title: "demo"})
	require.NoError(t, err)
	assert.Zero(t, f.devices.calls)
}

// Given 选的引擎配置不存在或已删除 When 建任务 Then 报 EngineProfileNotFound，什么都不写。
func TestIssueSvcCreate_UnknownEngineProfile_Rejected(t *testing.T) {
	for name, found := range map[string]*agent_backend_entity.EngineProfile{
		"不存在": nil,
		"已删除": {ID: 21, Status: consts.DELETE},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupExecution(t)
			f.profiles.EXPECT().Find(f.ctx, int64(21)).Return(found, nil)

			_, err := f.svc.Create(f.ctx, &issue_svc.CreateIssueRequest{
				Title: "demo", Execution: issue_svc.ExecutionAssignment{EngineProfileID: 21},
			})
			assertCode(t, err, code.EngineProfileNotFound)
		})
	}
}

// Given 引擎配置 id 是负数 When 建任务 Then 参数错误。
func TestIssueSvcCreate_NegativeEngineProfile_Rejected(t *testing.T) {
	f := setupExecution(t)
	_, err := f.svc.Create(f.ctx, &issue_svc.CreateIssueRequest{
		Title: "demo", Execution: issue_svc.ExecutionAssignment{EngineProfileID: -1},
	})
	assertCode(t, err, code.InvalidParameter)
}

// Given 指定的设备不在参与派发的设备里 When 建任务 Then 报 DevicePrefInvalidDevice。
func TestIssueSvcCreate_UnknownDevice_Rejected(t *testing.T) {
	f := setupExecution(t)
	_, err := f.svc.Create(f.ctx, &issue_svc.CreateIssueRequest{
		Title: "demo", Execution: issue_svc.ExecutionAssignment{DeviceFingerprint: "sha256:stranger"},
	})
	assertCode(t, err, code.DevicePrefInvalidDevice)
}

// Given 设备清单读失败 When 建任务指定了设备 Then 原样报错，不当成「设备合法」。
func TestIssueSvcCreate_DeviceLookupFails_Propagates(t *testing.T) {
	f := setupExecution(t)
	f.devices.err = errors.New("boom")
	_, err := f.svc.Create(f.ctx, &issue_svc.CreateIssueRequest{
		Title: "demo", Execution: issue_svc.ExecutionAssignment{DeviceFingerprint: "sha256:laptop"},
	})
	require.Error(t, err)
}

// Given 任务上已存着的引擎配置后来被删、设备后来被移除
// When 只改标题（两项原样回传）
// Then 不重新校验它们——编辑一张旧卡不该因为别处的删除而保存不了；旧的执行后端原样保留。
func TestIssueSvcUpdate_UnchangedStaleExecution_NotRevalidated(t *testing.T) {
	f := setupExecution(t)
	f.issues.EXPECT().Find(f.ctx, int64(3)).Return(&issue_entity.Issue{
		ID: 3, Title: "old", State: issue_entity.StateOpen, Stage: issue_entity.StageTodo,
		EngineProfileID: 21, DeviceFingerprint: "sha256:gone", AgentBackendID: 11,
	}, nil)
	f.issues.EXPECT().Update(f.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, i *issue_entity.Issue) error {
		assert.Equal(t, "new", i.Title)
		assert.Equal(t, int64(21), i.EngineProfileID)
		assert.Equal(t, devicefp.Carrier("sha256:gone"), i.DeviceFingerprint)
		assert.Equal(t, int64(11), i.AgentBackendID, "旧列不由表单清掉，由后续迁移处理")
		return nil
	})
	f.links.EXPECT().SetLabels(f.ctx, int64(3), nil).Return(nil)

	_, err := f.svc.Update(f.ctx, &issue_svc.UpdateIssueRequest{
		ID: 3, Title: "new",
		Execution: issue_svc.ExecutionAssignment{EngineProfileID: 21, DeviceFingerprint: "sha256:gone"},
	})
	require.NoError(t, err)
	assert.Zero(t, f.devices.calls)
}

// Given 任务原来没指定设备 When 编辑时改成一台不参与派发的设备 Then 拒绝，不落库。
func TestIssueSvcUpdate_ChangedToUnknownDevice_Rejected(t *testing.T) {
	f := setupExecution(t)
	f.issues.EXPECT().Find(f.ctx, int64(3)).Return(&issue_entity.Issue{
		ID: 3, Title: "old", State: issue_entity.StateOpen, Stage: issue_entity.StageTodo,
	}, nil)

	_, err := f.svc.Update(f.ctx, &issue_svc.UpdateIssueRequest{
		ID: 3, Title: "new", Execution: issue_svc.ExecutionAssignment{DeviceFingerprint: "sha256:stranger"},
	})
	assertCode(t, err, code.DevicePrefInvalidDevice)
}

// Given 任务指定了设备与引擎配置 When 编辑时把两项都清空 Then 清空落库（回到「不指定」）。
func TestIssueSvcUpdate_ClearingExecution_Persists(t *testing.T) {
	f := setupExecution(t)
	f.issues.EXPECT().Find(f.ctx, int64(3)).Return(&issue_entity.Issue{
		ID: 3, Title: "old", State: issue_entity.StateOpen, Stage: issue_entity.StageTodo,
		EngineProfileID: 21, DeviceFingerprint: "sha256:laptop",
	}, nil)
	f.issues.EXPECT().Update(f.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, i *issue_entity.Issue) error {
		assert.Zero(t, i.EngineProfileID)
		assert.Empty(t, i.DeviceFingerprint)
		return nil
	})
	f.links.EXPECT().SetLabels(f.ctx, int64(3), nil).Return(nil)

	_, err := f.svc.Update(f.ctx, &issue_svc.UpdateIssueRequest{ID: 3, Title: "old"})
	require.NoError(t, err)
}

func assertCode(t *testing.T, err error, want int) {
	t.Helper()
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, want, httpErr.Code)
}
