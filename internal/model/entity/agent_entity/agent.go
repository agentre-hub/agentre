// Package agent_entity 维护 Agent 的充血实体。
package agent_entity

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// SystemBadgeDefault 标记不可删除的 CEO 助手。
const SystemBadgeDefault = "DEFAULT"

// DefaultAgentSyncID 是账号级默认 CEO 助手的固定同步身份。每台桌面端都会 seed
// 自己的本地行，但它们登录同一账号后必须在 server 上汇成同一个 Agent。
const DefaultAgentSyncID = "agent:system:default-ceo"

// AgentSkillItem Agent 技能包(= Claude Code plugin)开关。ID 形如 "name@marketplace"。
type AgentSkillItem struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// AgentToolItem Agent 内置工具开关（key 对应 internal/pkg/agenttool 注册表）。
type AgentToolItem struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
}

// Agent 一条 Agent 记录。
type Agent struct {
	ID            int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name          string `gorm:"column:name;type:text;not null"`
	Description   string `gorm:"column:description;type:text;not null;default:''"`
	AvatarColor   string `gorm:"column:avatar_color;type:text;not null;default:''"`
	AvatarIcon    string `gorm:"column:avatar_icon;type:text;not null;default:''"`
	AvatarDataURL string `gorm:"column:avatar_data_url;type:text;not null;default:''"`
	SystemBadge   string `gorm:"column:system_badge;type:text;not null;default:''"`
	DepartmentID  int64  `gorm:"column:department_id;type:bigint;not null;default:0"`
	ParentAgentID int64  `gorm:"column:parent_agent_id;type:bigint;not null;default:0"`
	SortOrder     int    `gorm:"column:sort_order;type:int;not null;default:0"`
	PromptJSON    string `gorm:"column:prompt_json;type:text;not null;default:'[]'"`
	ToolsJSON     string `gorm:"column:tools_json;type:text;not null;default:'[]'"`
	Status        int    `gorm:"column:status;type:int;not null;default:1"`
	Pinned        bool   `gorm:"column:pinned;type:boolean;not null;default:0"`
	Createtime    int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime    int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
	// SyncMeta 是账号级同步元数据。
	syncmeta_entity.SyncMeta `gorm:"embedded"`

	// MemoryEnabled 该 Agent 的会话是否带上记忆、能否写记忆。默认开（决策 17），迁移
	// 也把已有的 Agent 一并设为开。
	//
	// 不带 default 标注：gorm 会把零值当成未填并用默认值写回，关掉记忆会被写成开。
	// 新建入口要开记忆时由调用方写明 true；库上的 DEFAULT 1 仍留给省略这一列的 INSERT。
	MemoryEnabled bool `gorm:"column:memory_enabled;type:boolean;not null"`

	// UIEnabled 该 Agent 是否允许在对话里画出可操作的界面。默认开，迁移把已有 Agent
	// 一并设为开。不带 default 标注，理由同 MemoryEnabled：确保显式关闭（false）不被写回 true。
	UIEnabled bool `gorm:"column:ui_enabled;type:boolean;not null"`

	// EngineProfileID 成员引用的引擎配置（engine_profiles.id，spec 2026-11-25 决策 3）；
	// 0 = 跟随所在部门的成员默认引擎，沿上级部门向上，最后是账号默认。
	EngineProfileID int64 `gorm:"column:engine_profile_id;type:bigint;not null;default:0"`
	// ExecConstraintJSON 「在哪跑」约束（决策 4，见 engine.go 的 ExecConstraint）；空 / {} = 任意设备。
	ExecConstraintJSON string `gorm:"column:exec_constraint_json;type:text;not null;default:'{}'"`
	// SkillGrantsRuntime / SkillGrantsJSON 技能授权与授权时生效的运行时类型（决策 9）：技能包
	// ID 按运行时区分，换到另一种运行时的引擎配置后，这份授权整体失效（见 SkillGrantsFor）。
	SkillGrantsRuntime string `gorm:"column:skill_grants_runtime;type:text;not null;default:''"`
	SkillGrantsJSON    string `gorm:"column:skill_grants_json;type:text;not null;default:'[]'"`

	// 成员在引擎配置之上的模型 / 力度覆盖（spec 2026-12-10 决策 1）。各自独立，空 = 跟随
	// 引擎配置；哪个来源、适不适用于某一轮由共享规则 dispatch.ApplyMemberOverride 判定
	// （见 GetMemberOverride / MemberModelFor）。模型覆盖按来源只填一组列：供应商来源填
	// ProviderKey + ModelKey，CLI 来源填 Runtime + CLIModel。
	ModelOverrideSource      string `gorm:"column:model_override_source;type:text;not null;default:''"`
	ModelOverrideProviderKey string `gorm:"column:model_override_provider_key;type:text;not null;default:''"`
	ModelOverrideModelKey    string `gorm:"column:model_override_model_key;type:text;not null;default:''"`
	ModelOverrideRuntime     string `gorm:"column:model_override_runtime;type:text;not null;default:''"`
	ModelOverrideCLIModel    string `gorm:"column:model_override_cli_model;type:text;not null;default:''"`
	// ReasoningEffortOverride 力度覆盖档位；空 = 跟随引擎配置的 reasoning_effort。
	ReasoningEffortOverride string `gorm:"column:reasoning_effort_override;type:text;not null;default:''"`
}

func (*Agent) TableName() string { return "agents" }

func (a *Agent) IsActive() bool { return a != nil && a.Status == consts.ACTIVE }
func (a *Agent) IsSystem() bool { return a != nil && a.SystemBadge == SystemBadgeDefault }

// EnsureSyncID 保证默认 CEO 在所有桌面端使用同一个账号级同步身份；普通 Agent
// 继续沿用 SyncMeta 的随机 ULID，并保留已经生成的身份。
func (a *Agent) EnsureSyncID() {
	if a == nil {
		return
	}
	if a.IsSystem() {
		a.SyncID = DefaultAgentSyncID
		return
	}
	if a.SyncID != "" {
		return
	}
	a.SyncMeta.EnsureSyncID()
}

func (a *Agent) GetPrompt() []string {
	out := []string{}
	if a == nil || a.PromptJSON == "" {
		return out
	}
	_ = json.Unmarshal([]byte(a.PromptJSON), &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func (a *Agent) SetPrompt(lines []string) {
	if lines == nil {
		lines = []string{}
	}
	b, _ := json.Marshal(lines)
	a.PromptJSON = string(b)
}

func (a *Agent) GetTools() []AgentToolItem {
	out := []AgentToolItem{}
	if a == nil || a.ToolsJSON == "" {
		return out
	}
	_ = json.Unmarshal([]byte(a.ToolsJSON), &out)
	if out == nil {
		out = []AgentToolItem{}
	}
	return out
}

func (a *Agent) SetTools(items []AgentToolItem) {
	if items == nil {
		items = []AgentToolItem{}
	}
	b, _ := json.Marshal(items)
	a.ToolsJSON = string(b)
}

// ToolEnabled 报告某内置工具是否开启。
func (a *Agent) ToolEnabled(key string) bool {
	for _, it := range a.GetTools() {
		if it.Key == key {
			return it.Enabled
		}
	}
	return false
}

var allowedAvatarColors = map[string]struct{}{
	"":         {},
	"agent-1":  {},
	"agent-2":  {},
	"agent-3":  {},
	"agent-4":  {},
	"agent-5":  {},
	"agent-6":  {},
	"agent-7":  {},
	"agent-8":  {},
	"agent-9":  {},
	"agent-10": {},
	"agent-11": {},
	"agent-12": {},
	"agent-13": {},
	"agent-14": {},
	"agent-15": {},
	"agent-16": {},
	"neutral":  {},
}

// Check 字段校验。
func (a *Agent) Check(ctx context.Context) error {
	if a == nil {
		return i18n.NewError(ctx, code.AgentNotFound)
	}
	if strings.TrimSpace(a.Name) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if _, ok := allowedAvatarColors[a.AvatarColor]; !ok {
		return i18n.NewError(ctx, code.AgentInvalidColor)
	}
	if len(a.AvatarIcon) > 32 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}

	if a.IsSystem() {
		if a.DepartmentID != 0 || a.ParentAgentID != 0 {
			return i18n.NewError(ctx, code.AgentSystemImmutable)
		}
	} else {
		hasDepartment := a.DepartmentID > 0
		hasParentAgent := a.ParentAgentID > 0
		if !hasDepartment && !hasParentAgent {
			return i18n.NewError(ctx, code.AgentDepartmentRequired)
		}
		if hasDepartment && hasParentAgent {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	}

	if !isValidJSONArray(a.PromptJSON) {
		return i18n.NewError(ctx, code.AgentInvalidPayload)
	}
	if !isValidJSONArray(a.ToolsJSON) {
		return i18n.NewError(ctx, code.AgentInvalidPayload)
	}
	return nil
}

func isValidJSONArray(s string) bool {
	if s == "" {
		return true
	}
	var v []json.RawMessage
	return json.Unmarshal([]byte(s), &v) == nil
}
