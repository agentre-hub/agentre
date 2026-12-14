package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// errAutomationExecutionDeviceUnknown 表示本机既没有记下执行设备、也拿不到本机
// 指纹：这一行不能带着空执行设备上行，否则别的设备会把它读成「谁都能跑」。
var errAutomationExecutionDeviceUnknown = errors.New("sync: automation has no execution device and this machine has no fingerprint")

// automationAdapter 同步自动化定义（规格 2026-12-10-automation「同步范围」）。
//
// 同步的是定义本身；数据源 state、去重记录、下次 / 上次检查时间与运行记录都只活
// 在执行设备上。密钥类环境变量的值同样只存在执行设备上——上行把它们裁剪成
// key + secret，下行按 key 合并回本机已有的值（守卫还会再挡一次带值的密钥项）。
//
// 执行设备是承载者指纹，与任务的指定设备同一套形状。未登录时创建的自动化本机
// 执行设备为空；上行把它解释成「这台机器」并填上本机指纹（见 load）。
type automationAdapter struct {
	baseAdapter
	// now 是测试接缝：next_run_at 从「现在」起算，真时钟会让断言落在分钟边界上。
	// 生产恒为 nil，走 time.Now。
	now func() int64
}

func (a automationAdapter) currentTime() int64 {
	if a.now != nil {
		return a.now()
	}
	return time.Now().UnixMilli()
}

func (automationAdapter) kind() string { return syncwire.KindAutomation }

func (a automationAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &automation_entity.Automation{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindAutomation, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	projectSyncID := ""
	if row.ProjectID > 0 {
		project, ferr := project_repo.Project().Find(ctx, row.ProjectID)
		if ferr != nil {
			return nil, ferr
		}
		if project != nil {
			projectSyncID = syncIDOf(project.SyncMeta)
		}
	}
	agentSyncID, err := agentSyncIDOfLocalID(ctx, row.AgentID)
	if err != nil {
		return nil, err
	}
	engineSyncID, err := engineProfileSyncIDOf(ctx, row.EngineProfileID)
	if err != nil {
		return nil, err
	}
	env, err := automation_entity.ParseEnvVars(row.SourceEnvJSON)
	if err != nil {
		return nil, err
	}
	sourceEnv := make([]syncwire.AutomationEnvVar, 0, len(env))
	for _, item := range env {
		// 密钥项只带键与「是否密钥」：值只存执行设备上。
		entry := syncwire.AutomationEnvVar{Key: item.Key, Secret: item.Secret}
		if !item.Secret {
			entry.Value = item.Value
		}
		sourceEnv = append(sourceEnv, entry)
	}
	executionDevice := row.ExecutionDeviceFingerprint
	if executionDevice == "" {
		// 未登录时创建的行执行设备为空，含义是「这台机器」。上行必须把它落成具体
		// 指纹；拿不到本机指纹时宁可报错，也不发一个空执行设备。
		self, ferr := localAutomationFingerprint(ctx)
		if ferr != nil {
			return nil, ferr
		}
		executionDevice = self
	}
	payload, err := json.Marshal(syncwire.AutomationPayload{
		Name:                       row.Name,
		Enabled:                    row.IsEnabled(),
		ExecutionDeviceFingerprint: string(executionDevice),
		ScheduleEnabled:            row.IsScheduleEnabled(),
		ScheduleCron:               row.ScheduleCron,
		ScheduleTimezone:           row.ScheduleTimezone,
		WebhookEnabled:             row.IsWebhookEnabled(),
		SourceEnabled:              row.IsSourceEnabled(),
		SourceInterpreter:          row.SourceInterpreter,
		SourceInterpreterPath:      row.SourceInterpreterPath,
		SourceScript:               row.SourceScript,
		SourceEnv:                  sourceEnv,
		ProjectSyncID:              projectSyncID,
		AgentSyncID:                agentSyncID,
		EngineProfileSyncID:        engineSyncID,
		SessionDeviceFingerprint:   string(row.SessionDeviceFingerprint),
		LLMProviderKey:             row.LLMProviderKey,
		LLMModelKey:                row.LLMModelKey,
		PermissionMode:             row.PermissionMode,
		Prompt:                     row.Prompt,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{SyncID: row.SyncID, UpdatedAt: row.Updatetime, Payload: payload}, nil
}

// localAutomationFingerprint 取本机承载者指纹。它是 server_state 的单行字段（登出
// 保留），与账号登录用的那一枚是同一个值。
func localAutomationFingerprint(ctx context.Context) (devicefp.Carrier, error) {
	repo := server_state_repo.ServerState()
	if repo == nil {
		return "", errAutomationExecutionDeviceUnknown
	}
	row, err := repo.Get(ctx)
	if err != nil {
		return "", err
	}
	if row == nil || row.DeviceFingerprint == "" {
		return "", errAutomationExecutionDeviceUnknown
	}
	return row.DeviceFingerprint, nil
}

// refs 三个引用都是阻塞的（R2a）：项目 / Agent / 引擎配置必须先在本机有行，否则
// 写下去就是悬空引用。空引用（未选项目 / 跟随 Agent / 跟随默认）不参与解析。
func (automationAdapter) refs(in *inbound) []ref {
	var p syncwire.AutomationPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindProject, SyncID: p.ProjectSyncID},
		{Kind: syncwire.KindAgent, SyncID: p.AgentSyncID},
		{Kind: syncwire.KindEngineProfile, SyncID: p.EngineProfileSyncID},
	}
}

func (a automationAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.AutomationPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &automation_entity.Automation{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindAutomation, in.SyncID, row)
	if err != nil {
		return err
	}
	executionDevice := devicefp.Carrier(p.ExecutionDeviceFingerprint)
	// 触发配置是否变了要在覆盖之前判：新建、启停、定时（开关 / 表达式 / 时区）与
	// 执行设备的变化会让下一次运行失去意义，必须从此刻重算；其余改动不动它。
	triggerChanged := !found ||
		row.Enabled != automationBoolInt(p.Enabled) ||
		row.ExecutionDeviceFingerprint != executionDevice ||
		row.ScheduleEnabled != automationBoolInt(p.ScheduleEnabled) ||
		row.ScheduleCron != p.ScheduleCron ||
		row.ScheduleTimezone != p.ScheduleTimezone

	row.Name = p.Name
	row.Enabled = automationBoolInt(p.Enabled)
	row.ExecutionDeviceFingerprint = executionDevice
	row.ScheduleEnabled = automationBoolInt(p.ScheduleEnabled)
	row.ScheduleCron, row.ScheduleTimezone = p.ScheduleCron, p.ScheduleTimezone
	row.WebhookEnabled = automationBoolInt(p.WebhookEnabled)
	row.SourceEnabled = automationBoolInt(p.SourceEnabled)
	row.SourceInterpreter = p.SourceInterpreter
	row.SourceInterpreterPath = p.SourceInterpreterPath
	row.SourceScript = p.SourceScript
	// 本机是不是载荷里的执行设备决定「非密钥改成密钥」时那份明文值留不留。这个
	// 判断只在真的需要时才做：没有密钥项时不必读本机指纹。
	localFingerprintChecked, isExecutionDevice := false, false
	resolvedExecutionDevice := func() bool {
		if !localFingerprintChecked {
			localFingerprintChecked = true
			if local, ferr := localAutomationFingerprint(ctx); ferr == nil && local != "" {
				isExecutionDevice = local == executionDevice
			}
		}
		return isExecutionDevice
	}
	mergedEnv, err := mergeAutomationEnv(row.SourceEnvJSON, p.SourceEnv, resolvedExecutionDevice)
	if err != nil {
		return err
	}
	row.SourceEnvJSON = mergedEnv
	row.ProjectID = resolvedID(resolved, ref{Kind: syncwire.KindProject, SyncID: p.ProjectSyncID})
	row.AgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.AgentSyncID})
	row.EngineProfileID = resolvedID(resolved,
		ref{Kind: syncwire.KindEngineProfile, SyncID: p.EngineProfileSyncID})
	row.SessionDeviceFingerprint = devicefp.Carrier(p.SessionDeviceFingerprint)
	row.LLMProviderKey, row.LLMModelKey = p.LLMProviderKey, p.LLMModelKey
	row.PermissionMode, row.Prompt = p.PermissionMode, p.Prompt
	// 与标签、任务同理：软删的行由它自己的墓碑上行表达，server 不会再发活着的下行项。
	row.Status = consts.ACTIVE
	// state_json / next_run_at / last_checked_at 是本机运行期列，载荷里没有它们，
	// 更新走仓储的窄写口（Update 不碰这三列）。停用的自动化不定时触发，next_run_at 恒为 0。
	nextRunAt := int64(0)
	if row.IsEnabled() {
		nextRunAt = row.NextRun(a.currentTime())
	}
	if !found {
		row.SyncID = in.SyncID
		row.NextRunAt = nextRunAt
		return automation_repo.Automation().Create(ctx, row)
	}
	if err := automation_repo.Automation().Update(ctx, row); err != nil {
		return err
	}
	if !triggerChanged {
		return nil
	}
	return automation_repo.Automation().UpdateNextRunAt(ctx, row.ID, nextRunAt)
}

// mergeAutomationEnv 按 key 合并环境变量：载荷是权威的键清单——不在载荷里的键被
// 移除。非密钥项用载荷里的值。
//
// 密钥项的值只存在执行设备上：本机本来就是密钥的键保留本机那份值；本机原来是非
// 密钥的键，只有这台机器就是载荷里的执行设备时才保留那份明文值，否则必须丢弃
// （isExecutionDevice 在这时才被问，拿不到本机指纹按「不是执行设备」处理）。
func mergeAutomationEnv(
	localJSON string, incoming []syncwire.AutomationEnvVar, isExecutionDevice func() bool,
) (string, error) {
	local, err := automation_entity.ParseEnvVars(localJSON)
	if err != nil {
		return "", err
	}
	localValues := make(map[string]automation_entity.EnvVar, len(local))
	for _, item := range local {
		if _, exists := localValues[item.Key]; !exists {
			localValues[item.Key] = item
		}
	}
	out := make([]automation_entity.EnvVar, 0, len(incoming))
	for _, item := range incoming {
		value := item.Value
		if item.Secret {
			localItem, held := localValues[item.Key]
			switch {
			case held && localItem.Secret:
				value = localItem.Value
			case held && isExecutionDevice():
				value = localItem.Value
			default:
				value = ""
			}
		}
		out = append(out, automation_entity.EnvVar{Key: item.Key, Value: value, Secret: item.Secret})
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// remove 墓碑到达：自动化在本机软删。运行记录留在自己的表里——它们不是同步对象，
// 也没有随本行一起落墓碑的从属行。
func (automationAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindAutomation, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	return automation_repo.Automation().Delete(ctx, id)
}

func automationBoolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
