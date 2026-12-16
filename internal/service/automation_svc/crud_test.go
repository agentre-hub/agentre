package automation_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo/mock_automation_repo"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/automation_svc/mock_automation_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const (
	selfFP  = devicefp.Carrier("sha256:self")
	otherFP = devicefp.Carrier("sha256:other")
	// now 是测试里的「现在」：2026-12-10T00:00:00Z。
	now = int64(1796860800000)
)

// at 是 now 之后 d 的时刻（unix 毫秒）。
func at(d time.Duration) int64 { return now + d.Milliseconds() }

type testEnv struct {
	ctx      context.Context
	repo     *mock_automation_repo.MockAutomationRepo
	runs     *mock_automation_repo.MockAutomationRunRepo
	seen     *mock_automation_repo.MockAutomationSeenKeyRepo
	agents   *mock_agent_repo.MockAgentRepo
	identity *mock_automation_svc.MockDeviceIdentity
	notifier *mock_automation_svc.MockChangeNotifier
	runner   *mock_automation_svc.MockScriptRunner
	clock    *mock_automation_svc.MockClock
	svc      automation_svc.AutomationSvc
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctrl := gomock.NewController(t)
	e := &testEnv{
		ctx:      context.Background(),
		repo:     mock_automation_repo.NewMockAutomationRepo(ctrl),
		runs:     mock_automation_repo.NewMockAutomationRunRepo(ctrl),
		seen:     mock_automation_repo.NewMockAutomationSeenKeyRepo(ctrl),
		agents:   mock_agent_repo.NewMockAgentRepo(ctrl),
		identity: mock_automation_svc.NewMockDeviceIdentity(ctrl),
		notifier: mock_automation_svc.NewMockChangeNotifier(ctrl),
		runner:   mock_automation_svc.NewMockScriptRunner(ctrl),
		clock:    mock_automation_svc.NewMockClock(ctrl),
	}
	automation_repo.RegisterAutomation(e.repo)
	automation_repo.RegisterAutomationRun(e.runs)
	automation_repo.RegisterAutomationSeenKey(e.seen)
	agent_repo.RegisterAgent(e.agents)
	t.Cleanup(func() {
		automation_repo.RegisterAutomation(nil)
		automation_repo.RegisterAutomationRun(nil)
		automation_repo.RegisterAutomationSeenKey(nil)
		agent_repo.RegisterAgent(nil)
	})
	e.clock.EXPECT().Now().Return(now).AnyTimes()
	e.svc = automation_svc.New(
		automation_svc.WithDeviceIdentity(e.identity),
		automation_svc.WithChangeNotifier(e.notifier),
		automation_svc.WithScriptRunner(e.runner),
		automation_svc.WithClock(e.clock),
	)
	return e
}

// loggedIn 让这台机器以「登录着账号」出现，账号里的桌面端设备是 devices。
func (e *testEnv) loggedIn(devices ...automation_svc.AccountDevice) {
	e.identity.EXPECT().SelfFingerprint(gomock.Any()).Return(selfFP, nil).AnyTimes()
	e.identity.EXPECT().LoggedIn(gomock.Any()).Return(true, nil).AnyTimes()
	e.identity.EXPECT().DesktopDevices(gomock.Any()).Return(devices, nil).AnyTimes()
}

// loggedOut 让这台机器以未登录出现：DesktopDevices 不会被调用（严格 mock 保证）。
func (e *testEnv) loggedOut() {
	e.identity.EXPECT().SelfFingerprint(gomock.Any()).Return(selfFP, nil).AnyTimes()
	e.identity.EXPECT().LoggedIn(gomock.Any()).Return(false, nil).AnyTimes()
}

func errCode(t *testing.T, err error) int {
	t.Helper()
	require.Error(t, err)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	return httpErr.Code
}

// storedAutomation 是一行已存在的自动化：默认启用、无定时、无数据源、本机执行。
func storedAutomation(env []automation_entity.EnvVar) *automation_entity.Automation {
	raw, _ := json.Marshal(env)
	return &automation_entity.Automation{
		ID: 7, SyncID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", Name: "每日审查", Enabled: 1,
		ScheduleTimezone:  "Asia/Shanghai",
		SourceInterpreter: "bash", SourceScript: "printf '{}'", SourceEnvJSON: string(raw),
		StateJSON: "{}", AgentID: 5, Prompt: "审查 {{items}}", Status: consts.ACTIVE,
	}
}

// 新建：执行设备默认本机、按 5 段 cron 从「现在」算下次运行、密钥只落库不明文回给界面。
func TestCreate_GivenLoggedInAndValidDraft_ThenItemIsBuiltFromStoredRows(t *testing.T) {
	e := newTestEnv(t)
	e.loggedIn(automation_svc.AccountDevice{Fingerprint: selfFP, Name: "本机 Mac", Online: true})
	e.repo.EXPECT().FindByName(e.ctx, "每日审查").Return(nil, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)

	var created *automation_entity.Automation
	e.repo.EXPECT().Create(e.ctx, gomock.AssignableToTypeOf(&automation_entity.Automation{})).
		DoAndReturn(func(_ context.Context, a *automation_entity.Automation) error {
			created = a
			a.ID = 12
			return nil
		})
	var notified string
	e.notifier.EXPECT().Created(e.ctx, gomock.Any()).Do(func(_ context.Context, syncID string) {
		notified = syncID
	})
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{12}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	item, err := e.svc.Create(e.ctx, &automation_svc.SaveAutomationRequest{
		Name: "每日审查", Enabled: true,
		Schedule: automation_svc.AutomationSchedule{Enabled: true, Cron: "0 9 * * *", Timezone: "Asia/Shanghai"},
		Source: automation_svc.AutomationSource{
			Enabled: true, Interpreter: "bash", Script: "printf '{}'",
			Env: []automation_svc.EnvVar{{Key: "TOKEN", Value: "s3cret", Secret: true}, {Key: "REPO", Value: "acme/tools"}},
		},
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "审查 {{items}}"},
	})
	require.NoError(t, err)

	require.NotNil(t, created, "必须写库")
	assert.Equal(t, selfFP, created.ExecutionDeviceFingerprint, "执行设备默认是这台机器")
	assert.Equal(t, int64(12), item.ID)
	assert.NotEmpty(t, item.SyncID)
	assert.Equal(t, item.SyncID, notified, "写成功后按同步标识通知")
	require.NotNil(t, item.ExecutionDevice)
	assert.True(t, item.ExecutionDevice.IsCurrent)
	assert.Equal(t, "本机 Mac", item.ExecutionDevice.Name)
	// 2026-12-10 09:00 +08:00 = 2026-12-10 01:00 UTC。
	assert.Equal(t, time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC).UnixMilli(), item.NextRunAt)
	require.Len(t, item.Source.Env, 2)
	assert.Equal(t, "********", item.Source.Env[0].Value, "密钥只回占位")
	assert.False(t, item.Source.Env[0].Missing)
	assert.Equal(t, "acme/tools", item.Source.Env[1].Value)
	// 落库的那一份是真实的密钥值（只在执行设备上）。
	var stored []automation_entity.EnvVar
	require.NoError(t, json.Unmarshal([]byte(created.SourceEnvJSON), &stored))
	require.Len(t, stored, 2)
	assert.Equal(t, "s3cret", stored[0].Value)
	assert.True(t, stored[0].Secret)
}

func TestCreate_GivenDuplicateName_ThenRejectedBeforeAnyWrite(t *testing.T) {
	e := newTestEnv(t)
	e.repo.EXPECT().FindByName(e.ctx, "每日审查").Return(storedAutomation(nil), nil)

	_, err := e.svc.Create(e.ctx, &automation_svc.SaveAutomationRequest{Name: "每日审查", Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "x"}})
	assert.Equal(t, code.AutomationNameDuplicated, errCode(t, err))
}

func TestCreate_GivenMissingAgent_ThenRejected(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.repo.EXPECT().FindByName(e.ctx, "每日审查").Return(nil, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(nil, nil)

	_, err := e.svc.Create(e.ctx, &automation_svc.SaveAutomationRequest{Name: "每日审查", Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "x"}})
	assert.Equal(t, code.AutomationAgentNotFound, errCode(t, err))
}

// 执行设备不是本机时必须是账号里的桌面端：agentred 不在 DesktopDevices 里，于是被拒。
func TestCreate_GivenForeignDeviceNotInAccount_ThenRejected(t *testing.T) {
	e := newTestEnv(t)
	e.loggedIn(automation_svc.AccountDevice{Fingerprint: selfFP, Name: "本机 Mac", Online: true})
	e.repo.EXPECT().FindByName(e.ctx, "每日审查").Return(nil, nil)

	_, err := e.svc.Create(e.ctx, &automation_svc.SaveAutomationRequest{
		Name:                       "每日审查",
		ExecutionDeviceFingerprint: "sha256:agentred",
		Action:                     automation_svc.AutomationAction{AgentID: 5, Prompt: "x"},
	})
	assert.Equal(t, code.AutomationExecutionDeviceInvalid, errCode(t, err))
}

// Webhook 需要账号：未登录时开着 Webhook 保存必须被拒，而不是存下来一个永远收不到的地址。
func TestCreate_GivenWebhookWhileLoggedOut_ThenLoginRequired(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.repo.EXPECT().FindByName(e.ctx, "每日审查").Return(nil, nil)

	_, err := e.svc.Create(e.ctx, &automation_svc.SaveAutomationRequest{
		Name: "每日审查", WebhookEnabled: true,
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "x"},
	})
	assert.Equal(t, code.AutomationLoginRequired, errCode(t, err))
}

// 改定时（启用 / cron）要从「现在」重算下次运行，而不是沿用旧值。
func TestUpdate_GivenScheduleChanged_ThenNextRunIsRecomputedFromNow(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation(nil)
	stored.NextRunAt = at(-time.Hour)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	e.repo.EXPECT().Update(e.ctx, gomock.AssignableToTypeOf(&automation_entity.Automation{})).Return(nil)
	// now 在 Asia/Shanghai 是 08:00，下一个 09:00 就是 1 小时后。
	e.repo.EXPECT().UpdateNextRunAt(e.ctx, int64(7), at(time.Hour)).Return(nil)
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	_, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true,
		Schedule: automation_svc.AutomationSchedule{Enabled: true, Cron: "0 9 * * *", Timezone: "Asia/Shanghai"},
		Action:   automation_svc.AutomationAction{AgentID: 5, Prompt: "审查 {{items}}"},
	})
	require.NoError(t, err)
}

// 只改提示词不碰调度：不能把下次运行时间拍成「从这次编辑起算」。
func TestUpdate_GivenOnlyPromptChanged_ThenNextRunIsLeftAlone(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation(nil)
	stored.NextRunAt = at(time.Hour)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	e.repo.EXPECT().Update(e.ctx, gomock.AssignableToTypeOf(&automation_entity.Automation{})).Return(nil)
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	_, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true,
		Schedule: automation_svc.AutomationSchedule{Enabled: false, Timezone: "Asia/Shanghai"},
		Action:   automation_svc.AutomationAction{AgentID: 5, Prompt: "换个说法 {{items}}"},
	})
	require.NoError(t, err)
}

// 写库失败不能通知同步层：同步层看不到没落库的改动。
func TestUpdate_GivenRepoFailure_ThenNotNotified(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation(nil)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	e.repo.EXPECT().Update(e.ctx, gomock.Any()).Return(errors.New("disk I/O error"))

	_, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true,
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "x"},
	})
	require.Error(t, err)
}

// 未登录时不能把执行设备换成别处：换设备需要账号校验那台设备还在不在。
func TestUpdate_GivenExecutionDeviceChangedWhileLoggedOut_ThenLoginRequired(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(storedAutomation(nil), nil)

	_, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true, ExecutionDeviceFingerprint: otherFP,
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "x"},
	})
	assert.Equal(t, code.AutomationLoginRequired, errCode(t, err))
}

// 已经开着 Webhook 的自动化在登出后仍然可以改名 / 改提示词：只拒绝「这次保存把
// Webhook 打开」，不拒绝「保持开着」。
func TestUpdate_GivenWebhookAlreadyOn_ThenAllowedWhileLoggedOut(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation(nil)
	stored.WebhookEnabled = 1
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.repo.EXPECT().FindByName(e.ctx, "每日审查（改名）").Return(nil, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	e.repo.EXPECT().Update(e.ctx, gomock.Any()).Return(nil)
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	item, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查（改名）", Enabled: true, WebhookEnabled: true,
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "新提示词 {{items}}"},
	})
	require.NoError(t, err)
	assert.Equal(t, "每日审查（改名）", item.Name)
	assert.True(t, item.WebhookEnabled)
}

// 未登录时把 Webhook 从关打开仍然要被拒。
func TestUpdate_GivenWebhookTurnedOnWhileLoggedOut_ThenLoginRequired(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(storedAutomation(nil), nil)

	_, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true, WebhookEnabled: true,
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "x"},
	})
	assert.Equal(t, code.AutomationLoginRequired, errCode(t, err))
}

func TestDelete_GivenExisting_ThenSoftDeletesAndNotifies(t *testing.T) {
	e := newTestEnv(t)
	stored := storedAutomation(nil)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.repo.EXPECT().Delete(e.ctx, int64(7)).Return(nil)
	e.notifier.EXPECT().Deleted(e.ctx, stored.SyncID)

	require.NoError(t, e.svc.Delete(e.ctx, 7))
}

func TestDelete_GivenMissing_ThenNotFound(t *testing.T) {
	e := newTestEnv(t)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(nil, nil)

	assert.Equal(t, code.AutomationNotFound, errCode(t, e.svc.Delete(e.ctx, 7)))
}

// 停用要把下次运行时间清掉，启用时再从「现在」算。
func TestSetEnabled_GivenDisable_ThenNextRunIsCleared(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation(nil)
	stored.ScheduleEnabled = 1
	stored.ScheduleCron = "0 9 * * *"
	stored.NextRunAt = at(time.Hour)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.repo.EXPECT().Update(e.ctx, gomock.Any()).Return(nil)
	e.repo.EXPECT().UpdateNextRunAt(e.ctx, int64(7), int64(0)).Return(nil)
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	item, err := e.svc.SetEnabled(e.ctx, 7, false)
	require.NoError(t, err)
	assert.False(t, item.Enabled)
	assert.Zero(t, item.NextRunAt)
}

// 重复点同一个开关不算变化：不写库、不重算、不通知。
func TestSetEnabled_GivenAlreadyInThatState_ThenNothingIsWritten(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation(nil)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	item, err := e.svc.SetEnabled(e.ctx, 7, true)
	require.NoError(t, err)
	assert.True(t, item.Enabled)
}

// 列表：最近一次运行按自动化批量取（一次调用，不是每条一次），执行设备带名字 / 在线 / 本机，
// 密钥只在执行设备上标 missing。
func TestList_GivenMixedRows_ThenProjectsDeviceAndLastRunInOneBatch(t *testing.T) {
	e := newTestEnv(t)
	e.loggedIn(
		automation_svc.AccountDevice{Fingerprint: selfFP, Name: "本机 Mac", Online: true},
		automation_svc.AccountDevice{Fingerprint: otherFP, Name: "客厅 iMac", Online: false},
	)
	mine := storedAutomation([]automation_entity.EnvVar{{Key: "TOKEN", Secret: true}})
	mine.ID = 7
	mine.ExecutionDeviceFingerprint = selfFP
	theirs := storedAutomation([]automation_entity.EnvVar{{Key: "TOKEN", Secret: true}})
	theirs.ID = 8
	theirs.ExecutionDeviceFingerprint = otherFP
	e.repo.EXPECT().List(e.ctx).Return([]*automation_entity.Automation{mine, theirs}, nil)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7, 8}).Return(map[int64]*automation_entity.AutomationRun{
		7: {AutomationID: 7, RunStatus: automation_entity.RunStatusCompleted, FiredAt: 1234},
	}, nil)

	items, err := e.svc.List(e.ctx)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.NotNil(t, items[0].ExecutionDevice)
	assert.True(t, items[0].ExecutionDevice.IsCurrent)
	assert.Equal(t, "本机 Mac", items[0].ExecutionDevice.Name)
	require.Len(t, items[0].Source.Env, 1)
	assert.True(t, items[0].Source.Env[0].Missing, "执行设备上没值的密钥要标出来")
	require.NotNil(t, items[0].LastRun)
	assert.Equal(t, automation_entity.RunStatusCompleted, items[0].LastRun.Status)
	assert.Equal(t, int64(1234), items[0].LastRun.At)

	require.NotNil(t, items[1].ExecutionDevice)
	assert.False(t, items[1].ExecutionDevice.IsCurrent)
	assert.Equal(t, "客厅 iMac", items[1].ExecutionDevice.Name)
	assert.False(t, items[1].ExecutionDevice.Online)
	assert.False(t, items[1].Source.Env[0].Missing, "不是执行设备就不标缺值")
	assert.Nil(t, items[1].LastRun)
}

// 账号设备清单读不到（server 够不着、退避重试中）：列表照常出，执行设备仍是这台机器
// （试运行、密钥与立即运行都按它判定），但不声称知道那台设备的任何信息 —— 那不等于「已移除」。
func TestList_GivenAccountDeviceListUnreadable_ThenDeviceStaysButItsNameIsUnknown(t *testing.T) {
	e := newTestEnv(t)
	e.identity.EXPECT().SelfFingerprint(gomock.Any()).Return(selfFP, nil).AnyTimes()
	e.identity.EXPECT().LoggedIn(gomock.Any()).Return(true, nil).AnyTimes()
	e.identity.EXPECT().DesktopDevices(gomock.Any()).Return(nil, errors.New("server unreachable")).AnyTimes()
	stored := storedAutomation(nil)
	stored.ExecutionDeviceFingerprint = selfFP
	e.repo.EXPECT().List(e.ctx).Return([]*automation_entity.Automation{stored}, nil)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	items, err := e.svc.List(e.ctx)
	require.NoError(t, err, "读不到设备清单不该让整个列表不可用")
	require.Len(t, items, 1)
	require.NotNil(t, items[0].ExecutionDevice, "清单读不到也仍然知道执行设备是这台机器")
	assert.Equal(t, selfFP, items[0].ExecutionDevice.Fingerprint)
	assert.True(t, items[0].ExecutionDevice.IsCurrent)
	assert.Empty(t, items[0].ExecutionDevice.Name)
	assert.False(t, items[0].ExecutionDevice.NameKnown, "不知道名字，不是知道它已移除")
}

// 账号设备清单读到了、里面没有这条自动化的执行设备：那台机器已经从账号移除，没人跑它的
// 定时 / Webhook / 远程运行 —— 名字确定为已移除，界面据此明说。
func TestList_GivenExecutionDeviceGoneFromTheAccount_ThenItsNameIsKnownToBeGone(t *testing.T) {
	e := newTestEnv(t)
	e.loggedIn(automation_svc.AccountDevice{Fingerprint: selfFP, Name: "本机 Mac", Online: true})
	stored := storedAutomation(nil)
	stored.ExecutionDeviceFingerprint = otherFP
	e.repo.EXPECT().List(e.ctx).Return([]*automation_entity.Automation{stored}, nil)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	items, err := e.svc.List(e.ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NotNil(t, items[0].ExecutionDevice)
	assert.Equal(t, otherFP, items[0].ExecutionDevice.Fingerprint)
	assert.False(t, items[0].ExecutionDevice.IsCurrent)
	assert.Empty(t, items[0].ExecutionDevice.Name)
	assert.True(t, items[0].ExecutionDevice.NameKnown, "清单读到了却没有它：名字确定为已移除")
}

// 未登录时不访问账号设备清单，执行设备字段为 null。
func TestList_GivenLoggedOut_ThenExecutionDeviceIsNullAndNoAccountCall(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation(nil)
	e.repo.EXPECT().List(e.ctx).Return([]*automation_entity.Automation{stored}, nil)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	items, err := e.svc.List(e.ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Nil(t, items[0].ExecutionDevice)
}

func TestGet_GivenMissing_ThenNotFound(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	e.repo.EXPECT().Find(e.ctx, int64(99)).Return(nil, nil)

	_, err := e.svc.Get(e.ctx, 99)
	assert.Equal(t, code.AutomationNotFound, errCode(t, err))
}

// ---- 密钥占位与「不在执行设备上不改」 ----

// parseStoredEnv 把落库的 env JSON 解出来按 key 索引。
func parseStoredEnv(t *testing.T, raw string) map[string]automation_entity.EnvVar {
	t.Helper()
	var out []automation_entity.EnvVar
	require.NoError(t, json.Unmarshal([]byte(raw), &out))
	byKey := make(map[string]automation_entity.EnvVar, len(out))
	for _, env := range out {
		byKey[env.Key] = env
	}
	return byKey
}

func TestUpdateSecretPlaceholder_GivenExecutionDevice_ThenStoredValueKept(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation([]automation_entity.EnvVar{{Key: "TOKEN", Value: "s3cret", Secret: true}})
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	var updated *automation_entity.Automation
	e.repo.EXPECT().Update(e.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *automation_entity.Automation) error {
		updated = a
		return nil
	})
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	item, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true,
		Source: automation_svc.AutomationSource{
			Enabled: true, Interpreter: "bash", Script: "printf '{}'",
			Env: []automation_svc.EnvVar{{Key: "TOKEN", Value: "********", Secret: true}},
		},
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "审查 {{items}}"},
	})
	require.NoError(t, err)
	require.NotNil(t, updated)
	assert.Equal(t, "s3cret", parseStoredEnv(t, updated.SourceEnvJSON)["TOKEN"].Value, "占位表示保留已存的值")
	require.Len(t, item.Source.Env, 1)
	assert.Equal(t, "********", item.Source.Env[0].Value, "读回来仍是占位")
	assert.False(t, item.Source.Env[0].Missing)
}

// 把密钥改成普通变量时界面仍是占位：不能把 `********` 当成真值存下去或回显。
func TestUpdateSecretPlaceholder_GivenSecretBecomesVisible_ThenValueBecomesEmpty(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation([]automation_entity.EnvVar{{Key: "TOKEN", Value: "s3cret", Secret: true}})
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	var updated *automation_entity.Automation
	e.repo.EXPECT().Update(e.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *automation_entity.Automation) error {
		updated = a
		return nil
	})
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	item, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true,
		Source: automation_svc.AutomationSource{
			Enabled: true, Interpreter: "bash", Script: "printf '{}'",
			Env: []automation_svc.EnvVar{{Key: "TOKEN", Value: "********", Secret: false}},
		},
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "审查 {{items}}"},
	})
	require.NoError(t, err)
	assert.Empty(t, parseStoredEnv(t, updated.SourceEnvJSON)["TOKEN"].Value, "占位不能被当成值存下去")
	require.Len(t, item.Source.Env, 1)
	assert.Empty(t, item.Source.Env[0].Value, "也不回显占位")
	assert.False(t, item.Source.Env[0].Secret)
	assert.False(t, item.Source.Env[0].Missing)
}

// 不是执行设备：提交上来的密钥值一概忽略，已存的那份原样保留（本机本来就没有值）。
func TestUpdateSecretPlaceholder_GivenOtherDevice_ThenSubmittedSecretIgnored(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation([]automation_entity.EnvVar{{Key: "TOKEN", Value: "", Secret: true}})
	stored.ExecutionDeviceFingerprint = otherFP
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	var updated *automation_entity.Automation
	e.repo.EXPECT().Update(e.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *automation_entity.Automation) error {
		updated = a
		return nil
	})
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	item, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true, ExecutionDeviceFingerprint: otherFP,
		Source: automation_svc.AutomationSource{
			Enabled: true, Interpreter: "bash", Script: "printf '{}'",
			Env: []automation_svc.EnvVar{{Key: "TOKEN", Value: "typed-on-wrong-machine", Secret: true}},
		},
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "审查 {{items}}"},
	})
	require.NoError(t, err)
	assert.Empty(t, parseStoredEnv(t, updated.SourceEnvJSON)["TOKEN"].Value,
		"密钥的值只存在执行设备上：别处提交的值不保存")
	require.Len(t, item.Source.Env, 1)
	assert.False(t, item.Source.Env[0].Missing, "缺值标记只出现在执行设备上")
}

// 关掉数据源开关后保存，必须保留脚本、解释器、路径、环境变量与执行设备上的密钥值，
// 且重新 Get 回来仍带回这些保留内容（供再次开启时恢复）。
func TestUpdateAndGet_GivenSourceTurnedOff_ThenKeepsContentsAndSecretValues(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	stored := storedAutomation([]automation_entity.EnvVar{
		{Key: "TOKEN", Value: "s3cret", Secret: true},
		{Key: "REPO", Value: "acme/tools", Secret: false},
	})
	stored.SourceEnabled = 1
	stored.SourceInterpreter = "python"
	stored.SourceInterpreterPath = "/opt/bin/python3"
	stored.SourceScript = "print('{\"items\":[]}')"

	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	var updated *automation_entity.Automation
	e.repo.EXPECT().Update(e.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *automation_entity.Automation) error {
		updated = a
		return nil
	})
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	item, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true,
		Source: automation_svc.AutomationSource{
			Enabled:         false,
			Interpreter:     "python",
			InterpreterPath: "/opt/bin/python3",
			Script:          "print('{\"items\":[]}')",
			Env: []automation_svc.EnvVar{
				{Key: "TOKEN", Value: "********", Secret: true},
				{Key: "REPO", Value: "acme/tools", Secret: false},
			},
		},
		Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "审查 {{items}}"},
	})
	require.NoError(t, err)
	require.NotNil(t, updated)
	assert.Equal(t, 0, updated.SourceEnabled)
	assert.Equal(t, "python", updated.SourceInterpreter)
	assert.Equal(t, "/opt/bin/python3", updated.SourceInterpreterPath)
	assert.Equal(t, "print('{\"items\":[]}')", updated.SourceScript)
	storedEnv := parseStoredEnv(t, updated.SourceEnvJSON)
	assert.Equal(t, "s3cret", storedEnv["TOKEN"].Value, "关闭数据源时占位仍须保留执行设备上的密钥值")
	assert.Equal(t, "acme/tools", storedEnv["REPO"].Value)

	assert.False(t, item.Source.Enabled)
	assert.Equal(t, "python", item.Source.Interpreter)
	assert.Equal(t, "/opt/bin/python3", item.Source.InterpreterPath)
	assert.Equal(t, "print('{\"items\":[]}')", item.Source.Script)
	require.Len(t, item.Source.Env, 2)
	assert.Equal(t, "********", item.Source.Env[0].Value)
	assert.False(t, item.Source.Env[0].Missing)
	assert.Equal(t, "acme/tools", item.Source.Env[1].Value)

	// 重新 Get 这条已关闭数据源的自动化，依然带回全部保留的脚本与 env（密钥为占位）。
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(updated, nil)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

	reloaded, err := e.svc.Get(e.ctx, 7)
	require.NoError(t, err)
	assert.False(t, reloaded.Source.Enabled)
	assert.Equal(t, "python", reloaded.Source.Interpreter)
	assert.Equal(t, "/opt/bin/python3", reloaded.Source.InterpreterPath)
	assert.Equal(t, "print('{\"items\":[]}')", reloaded.Source.Script)
	require.Len(t, reloaded.Source.Env, 2)
	assert.Equal(t, "********", reloaded.Source.Env[0].Value)
	assert.False(t, reloaded.Source.Env[0].Missing)
	assert.Equal(t, "acme/tools", reloaded.Source.Env[1].Value)
}

// 数据源关闭时不要求非空脚本、也不校验解释器允许列表（新建与更新一致）。
func TestSave_GivenSourceOffWithEmptyScriptAndUnlistedInterpreter_ThenSucceeds(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		e := newTestEnv(t)
		e.loggedOut()
		e.repo.EXPECT().FindByName(e.ctx, "仅提示词").Return(nil, nil)
		e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
		var created *automation_entity.Automation
		e.repo.EXPECT().Create(e.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *automation_entity.Automation) error {
			created = a
			a.ID = 15
			return nil
		})
		e.notifier.EXPECT().Created(e.ctx, gomock.Any())
		e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{15}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

		item, err := e.svc.Create(e.ctx, &automation_svc.SaveAutomationRequest{
			Name: "仅提示词", Enabled: true,
			Source: automation_svc.AutomationSource{
				Enabled:     false,
				Interpreter: "ruby",
				Script:      "",
			},
			Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "今日例行检查 {{date}}"},
		})
		require.NoError(t, err)
		require.NotNil(t, created)
		assert.Equal(t, 0, created.SourceEnabled)
		assert.Equal(t, "ruby", created.SourceInterpreter)
		assert.Empty(t, created.SourceScript)
		assert.False(t, item.Source.Enabled)
		assert.Equal(t, "ruby", item.Source.Interpreter)
		assert.Empty(t, item.Source.Script)
	})

	t.Run("update", func(t *testing.T) {
		e := newTestEnv(t)
		e.loggedOut()
		stored := storedAutomation(nil)
		stored.SourceEnabled = 1
		e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
		e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
		var updated *automation_entity.Automation
		e.repo.EXPECT().Update(e.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *automation_entity.Automation) error {
			updated = a
			return nil
		})
		e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
		e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).Return(map[int64]*automation_entity.AutomationRun{}, nil)

		item, err := e.svc.Update(e.ctx, &automation_svc.SaveAutomationRequest{
			ID: 7, Name: "每日审查", Enabled: true,
			Source: automation_svc.AutomationSource{
				Enabled:     false,
				Interpreter: "ruby",
				Script:      "",
			},
			Action: automation_svc.AutomationAction{AgentID: 5, Prompt: "审查 {{date}}"},
		})
		require.NoError(t, err)
		require.NotNil(t, updated)
		assert.Equal(t, 0, updated.SourceEnabled)
		assert.Equal(t, "ruby", updated.SourceInterpreter)
		assert.Empty(t, updated.SourceScript)
		assert.False(t, item.Source.Enabled)
		assert.Equal(t, "ruby", item.Source.Interpreter)
		assert.Empty(t, item.Source.Script)
	})
}
