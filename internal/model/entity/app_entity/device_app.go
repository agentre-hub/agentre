package app_entity

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// DeviceAppSource 记录本机应用的安装来源，用于更新与卸载判断。
type DeviceAppSource struct {
	Type         string `json:"type,omitempty"`
	URL          string `json:"url,omitempty"`
	Ref          string `json:"ref,omitempty"`
	Commit       string `json:"commit,omitempty"`
	Path         string `json:"path,omitempty"`
	Archive      string `json:"archive,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	SourceSyncID string `json:"source_sync_id,omitempty"`
}

// DeviceAppAgentAccess 记录本机应用调用 Agent 的持久化授权与拒绝冷却时间（Unix 毫秒）。
type DeviceAppAgentAccess struct {
	Enabled      bool     `json:"enabled"`
	AgentSyncIDs []string `json:"agent_sync_ids,omitempty"`
	Decided      bool     `json:"decided,omitempty"`
	DeniedUntil  int64    `json:"denied_until,omitempty"`
}

// DeviceApp 一台设备上安装的本机应用记录；属于设备本地数据，不进入账号同步。
type DeviceApp struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	AppID       string `gorm:"column:app_id;type:text;not null"`
	Name        string `gorm:"column:name;type:text;not null"`
	Description string `gorm:"column:description;type:text;not null;default:''"`
	Icon        string `gorm:"column:icon;type:text;not null;default:''"`
	Version     string `gorm:"column:version;type:text;not null;default:''"`
	Kind        string `gorm:"column:kind;type:text;not null;default:'program'"`
	State       string `gorm:"column:state;type:text;not null;default:'stopped'"`
	Reason      string `gorm:"column:reason;type:text;not null;default:''"`
	Source      string `gorm:"column:source;type:text;not null;default:''"`
	SourceJSON  string `gorm:"column:source_json;type:text;not null;default:'{}'"`
	Dir         string `gorm:"column:dir;type:text;not null;default:''"`
	// Managed 为真表示目录由 Agentre 管理（删除时一并清理）；用户登记的本地目录为假。
	Managed         bool   `gorm:"column:managed;type:boolean;not null;default:0"`
	Autostart       bool   `gorm:"column:autostart;type:boolean;not null;default:0"`
	UsesAgents      bool   `gorm:"column:uses_agents;type:boolean;not null;default:0"`
	VisitorAware    bool   `gorm:"column:visitor_aware;type:boolean;not null;default:0"`
	Entry           string `gorm:"column:entry;type:text;not null;default:'/'"`
	LastPort        int    `gorm:"column:last_port;type:integer;not null;default:0"`
	ConfigJSON      string `gorm:"column:config_json;type:text;not null;default:'{}'"`
	AgentAccessJSON string `gorm:"column:agent_access_json;type:text;not null;default:'{}'"`
	Createtime      int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime      int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
}

func (*DeviceApp) TableName() string { return "device_apps" }

func (d *DeviceApp) GetSourceRef() (DeviceAppSource, error) {
	var out DeviceAppSource
	if d == nil || strings.TrimSpace(d.SourceJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(d.SourceJSON), &out); err != nil {
		return DeviceAppSource{}, fmt.Errorf("source_json: %w: %w", ErrInvalidJSON, err)
	}
	return out, nil
}

func (d *DeviceApp) SetSourceRef(src DeviceAppSource) error {
	raw, err := json.Marshal(src)
	if err != nil {
		return err
	}
	d.SourceJSON = string(raw)
	return nil
}

func (d *DeviceApp) GetConfig() (map[string]string, error) {
	out := map[string]string{}
	if d == nil || strings.TrimSpace(d.ConfigJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(d.ConfigJSON), &out); err != nil {
		return nil, fmt.Errorf("config_json: %w: %w", ErrInvalidJSON, err)
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

func (d *DeviceApp) SetConfig(cfg map[string]string) error {
	if cfg == nil {
		cfg = map[string]string{}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	d.ConfigJSON = string(raw)
	return nil
}

func (d *DeviceApp) GetAgentAccess() (DeviceAppAgentAccess, error) {
	var out DeviceAppAgentAccess
	if d == nil || strings.TrimSpace(d.AgentAccessJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(d.AgentAccessJSON), &out); err != nil {
		return DeviceAppAgentAccess{}, fmt.Errorf("agent_access_json: %w: %w", ErrInvalidJSON, err)
	}
	return out, nil
}

func (d *DeviceApp) SetAgentAccess(access DeviceAppAgentAccess) error {
	raw, err := json.Marshal(access)
	if err != nil {
		return err
	}
	d.AgentAccessJSON = string(raw)
	return nil
}

// RemoveAgentSyncID 从本机应用的 Agent 授权列表中移除已删除 Agent 的同步标识。
func (d *DeviceApp) RemoveAgentSyncID(agentSyncID string) (bool, error) {
	if d == nil || agentSyncID == "" {
		return false, nil
	}
	access, err := d.GetAgentAccess()
	if err != nil || len(access.AgentSyncIDs) == 0 {
		return false, err
	}
	out := make([]string, 0, len(access.AgentSyncIDs))
	removed := false
	for _, id := range access.AgentSyncIDs {
		if id == agentSyncID {
			removed = true
			continue
		}
		out = append(out, id)
	}
	if !removed {
		return false, nil
	}
	access.AgentSyncIDs = out
	if err := d.SetAgentAccess(access); err != nil {
		return false, err
	}
	return true, nil
}

// Check 校验本机应用的基本字段与结构化 JSON 格式。
func (d *DeviceApp) Check() error {
	if d == nil || strings.TrimSpace(d.AppID) == "" {
		return ErrInvalidAppID
	}
	if strings.TrimSpace(d.Name) == "" {
		return ErrInvalidName
	}
	switch d.Kind {
	case syncwire.AppKindProgram, syncwire.AppKindWeb:
	default:
		return fmt.Errorf("kind %q: %w", d.Kind, ErrInvalidKind)
	}
	if _, err := d.GetSourceRef(); err != nil {
		return err
	}
	if _, err := d.GetConfig(); err != nil {
		return err
	}
	if _, err := d.GetAgentAccess(); err != nil {
		return err
	}
	return nil
}

// CheckConfigSecrets 校验 ConfigJSON 中不包含清单声明为密钥的配置键；错误绝不泄露配置值。
func (d *DeviceApp) CheckConfigSecrets(secretKeys map[string]bool) error {
	if len(secretKeys) == 0 {
		return nil
	}
	cfg, err := d.GetConfig()
	if err != nil {
		return err
	}
	for k := range cfg {
		if secretKeys[k] {
			return fmt.Errorf("config key %q: %w", k, ErrSecretInConfig)
		}
	}
	return nil
}
