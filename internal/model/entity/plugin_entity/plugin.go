// Package plugin_entity 维护插件与自定义市场来源的充血实体。
package plugin_entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// SourceDirectory 是仅此设备插件使用的本地目录来源类型，不进入账号同步。
const SourceDirectory = "directory"

// ToolMode 是插件单个工具的权限档位。
type ToolMode string

const (
	ToolModeAllow ToolMode = "allow"
	ToolModeAsk   ToolMode = "ask"
	ToolModeOff   ToolMode = "off"
)

// ToolModes 记录插件各工具的权限档位，未列出的工具按每次询问（ask）处理。
type ToolModes map[string]ToolMode

// ModeOf 返回指定工具生效的权限档位；未配置时缺省为 ask。
func (m ToolModes) ModeOf(tool string) ToolMode {
	if mode, ok := m[tool]; ok && mode != "" {
		return mode
	}
	return ToolModeAsk
}

// Check 校验全部工具档位取值合法。
func (m ToolModes) Check() error {
	for tool, mode := range m {
		if strings.TrimSpace(tool) == "" {
			return fmt.Errorf("empty tool name: %w", ErrInvalidToolMode)
		}
		switch mode {
		case ToolModeAllow, ToolModeAsk, ToolModeOff:
		default:
			return fmt.Errorf("tool %q has mode %q: %w", tool, mode, ErrInvalidToolMode)
		}
	}
	return nil
}

// ToWire 转换为同步载荷使用的 map[string]string；空表返回 nil 以配合 omitempty。
func (m ToolModes) ToWire() map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = string(v)
	}
	return out
}

// ToolModesFromWire 从同步载荷的 map[string]string 还原工具档位。
func ToolModesFromWire(in map[string]string) ToolModes {
	if len(in) == 0 {
		return ToolModes{}
	}
	out := make(ToolModes, len(in))
	for k, v := range in {
		out[k] = ToolMode(v)
	}
	return out
}

// 复用同步契约中的结构化类型，使本机列 JSON 与同步载荷共用同一份字段定义，避免两处漂移。
type (
	Source           = syncwire.PluginSourceRef
	Manifest         = syncwire.PluginManifest
	Placement        = syncwire.PluginPlacement
	Link             = syncwire.PluginLink
	LinkCapabilities = syncwire.PluginLinkCapabilities
	BoundPerson      = syncwire.PluginBoundPerson
)

var (
	ErrInvalidKey          = errors.New("plugin: invalid key")
	ErrInvalidName         = errors.New("plugin: name is required")
	ErrInvalidURL          = errors.New("plugin source: url is required")
	ErrInvalidSource       = errors.New("plugin: invalid source")
	ErrInvalidPlacement    = errors.New("plugin: invalid placement")
	ErrInvalidToolMode     = errors.New("plugin: invalid tool mode")
	ErrInvalidLink         = errors.New("plugin: invalid link")
	ErrSecretInConfig      = errors.New("plugin: secret config key cannot be persisted in config")
	ErrUndeclaredConfigKey = errors.New("plugin: undeclared config key")
	ErrInvalidJSON         = errors.New("plugin: invalid json field")
)

var pluginKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// Plugin 一条已安装插件的持久化记录。密钥类配置绝不落入 ConfigJSON。
type Plugin struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Key         string `gorm:"column:key;type:text;not null"`
	Name        string `gorm:"column:name;type:text;not null"`
	Version     string `gorm:"column:version;type:text;not null;default:''"`
	Description string `gorm:"column:description;type:text;not null;default:''"`
	Icon        string `gorm:"column:icon;type:text;not null;default:''"`
	// 不带 default 标注：gorm 会把零值 false 当成未填并写回默认值 1，导致停用插件被写回启用。
	Enabled bool `gorm:"column:enabled;type:boolean;not null"`
	// ClaimedAt 见 syncwire.PluginPayload.ClaimedAt。
	ClaimedAt        int64  `gorm:"column:claimed_at;type:bigint;not null;default:0"`
	SourceJSON       string `gorm:"column:source_json;type:text;not null;default:'{}'"`
	ManifestJSON     string `gorm:"column:manifest_json;type:text;not null;default:'{}'"`
	ConfigJSON       string `gorm:"column:config_json;type:text;not null;default:'{}'"`
	PlacementJSON    string `gorm:"column:placement_json;type:text;not null;default:'{}'"`
	ToolModesJSON    string `gorm:"column:tool_modes_json;type:text;not null;default:'{}'"`
	AgentSyncIDsJSON string `gorm:"column:agent_sync_ids_json;type:text;not null;default:'[]'"`
	// 不带 default 标注：gorm 会把零值 false 当成未填并写回默认值，与 Enabled 保持一致。
	AutoGrant                bool   `gorm:"column:auto_grant;type:boolean;not null"`
	ExcludedAgentSyncIDsJSON string `gorm:"column:excluded_agent_sync_ids_json;type:text;not null;default:'[]'"`
	LinkJSON                 string `gorm:"column:link_json;type:text;not null;default:''"`
	// LocalOnly 标记「仅此设备」插件：永不进入同步上行，也不受账号退出或切换影响。
	LocalOnly bool   `gorm:"column:local_only;type:boolean;not null;default:0"`
	LocalDir  string `gorm:"column:local_dir;type:text;not null;default:''"`
	// DeviceStateJSON 是 DeviceState，不进同步。
	DeviceStateJSON          string `gorm:"column:device_state_json;type:text;not null;default:'{}'"`
	Status                   int    `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Plugin) TableName() string { return "plugins" }

func (p *Plugin) IsActive() bool { return p != nil && p.Status == consts.ACTIVE }

func (p *Plugin) GetSource() (Source, error) {
	var out Source
	if p == nil || strings.TrimSpace(p.SourceJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(p.SourceJSON), &out); err != nil {
		return Source{}, fmt.Errorf("source_json: %w: %w", ErrInvalidJSON, err)
	}
	return out, nil
}

func (p *Plugin) SetSource(src Source) error {
	raw, err := json.Marshal(src)
	if err != nil {
		return err
	}
	p.SourceJSON = string(raw)
	return nil
}

func (p *Plugin) GetManifest() (Manifest, error) {
	var out Manifest
	if p == nil || strings.TrimSpace(p.ManifestJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(p.ManifestJSON), &out); err != nil {
		return Manifest{}, fmt.Errorf("manifest_json: %w: %w", ErrInvalidJSON, err)
	}
	return out, nil
}

func (p *Plugin) SetManifest(m Manifest) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p.ManifestJSON = string(raw)
	return nil
}

func (p *Plugin) GetConfig() (map[string]string, error) {
	out := map[string]string{}
	if p == nil || strings.TrimSpace(p.ConfigJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(p.ConfigJSON), &out); err != nil {
		return nil, fmt.Errorf("config_json: %w: %w", ErrInvalidJSON, err)
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

func (p *Plugin) SetConfig(cfg map[string]string) error {
	if cfg == nil {
		cfg = map[string]string{}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	p.ConfigJSON = string(raw)
	return nil
}

func (p *Plugin) GetPlacement() (Placement, error) {
	out := Placement{Mode: syncwire.PluginPlacementSession}
	if p == nil || strings.TrimSpace(p.PlacementJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(p.PlacementJSON), &out); err != nil {
		return Placement{}, fmt.Errorf("placement_json: %w: %w", ErrInvalidJSON, err)
	}
	if out.Mode == "" {
		out.Mode = syncwire.PluginPlacementSession
	}
	return out, nil
}

func (p *Plugin) SetPlacement(pl Placement) error {
	if pl.Mode == "" {
		pl.Mode = syncwire.PluginPlacementSession
	}
	raw, err := json.Marshal(pl)
	if err != nil {
		return err
	}
	p.PlacementJSON = string(raw)
	return nil
}

func (p *Plugin) GetToolModes() (ToolModes, error) {
	out := ToolModes{}
	if p == nil || strings.TrimSpace(p.ToolModesJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(p.ToolModesJSON), &out); err != nil {
		return nil, fmt.Errorf("tool_modes_json: %w: %w", ErrInvalidJSON, err)
	}
	if out == nil {
		out = ToolModes{}
	}
	return out, nil
}

func (p *Plugin) SetToolModes(modes ToolModes) error {
	if modes == nil {
		modes = ToolModes{}
	}
	raw, err := json.Marshal(modes)
	if err != nil {
		return err
	}
	p.ToolModesJSON = string(raw)
	return nil
}

func (p *Plugin) GetAgentSyncIDs() ([]string, error) {
	out := []string{}
	if p == nil || strings.TrimSpace(p.AgentSyncIDsJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(p.AgentSyncIDsJSON), &out); err != nil {
		return nil, fmt.Errorf("agent_sync_ids_json: %w: %w", ErrInvalidJSON, err)
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

func (p *Plugin) SetAgentSyncIDs(ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	p.AgentSyncIDsJSON = string(raw)
	return nil
}

func (p *Plugin) GetExcludedAgentSyncIDs() ([]string, error) {
	out := []string{}
	if p == nil || strings.TrimSpace(p.ExcludedAgentSyncIDsJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(p.ExcludedAgentSyncIDsJSON), &out); err != nil {
		return nil, fmt.Errorf("excluded_agent_sync_ids_json: %w: %w", ErrInvalidJSON, err)
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

func (p *Plugin) SetExcludedAgentSyncIDs(ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	p.ExcludedAgentSyncIDsJSON = string(raw)
	return nil
}

func (p *Plugin) GetLink() (*Link, error) {
	if p == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(p.LinkJSON)
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var out Link
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, fmt.Errorf("link_json: %w: %w", ErrInvalidJSON, err)
	}
	return &out, nil
}

func (p *Plugin) SetLink(link *Link) error {
	if link == nil {
		p.LinkJSON = ""
		return nil
	}
	raw, err := json.Marshal(link)
	if err != nil {
		return err
	}
	p.LinkJSON = string(raw)
	return nil
}

// Check 校验插件标识、来源、放置、工具档位与配置项；清单标为 secret 的键绝不允许落入普通配置。
func (p *Plugin) Check() error {
	if p == nil {
		return ErrInvalidName
	}
	if !pluginKeyPattern.MatchString(p.Key) {
		return fmt.Errorf("key %q: %w", p.Key, ErrInvalidKey)
	}
	if strings.TrimSpace(p.Name) == "" {
		return ErrInvalidName
	}
	src, err := p.GetSource()
	if err != nil {
		return err
	}
	if err := checkSource(src, p.LocalOnly); err != nil {
		return err
	}
	manifest, err := p.GetManifest()
	if err != nil {
		return err
	}
	cfg, err := p.GetConfig()
	if err != nil {
		return err
	}
	if err := checkConfigAgainstManifest(cfg, manifest); err != nil {
		return err
	}
	placement, err := p.GetPlacement()
	if err != nil {
		return err
	}
	switch placement.Mode {
	case syncwire.PluginPlacementSession:
	case syncwire.PluginPlacementDevice:
		if strings.TrimSpace(placement.DeviceFingerprint) == "" {
			return fmt.Errorf("device placement requires device_fingerprint: %w", ErrInvalidPlacement)
		}
	default:
		return fmt.Errorf("mode %q: %w", placement.Mode, ErrInvalidPlacement)
	}
	modes, err := p.GetToolModes()
	if err != nil {
		return err
	}
	if err := modes.Check(); err != nil {
		return err
	}
	if _, err := p.GetAgentSyncIDs(); err != nil {
		return err
	}
	if _, err := p.GetExcludedAgentSyncIDs(); err != nil {
		return err
	}
	link, err := p.GetLink()
	if err != nil {
		return err
	}
	if err := checkLink(link); err != nil {
		return err
	}
	return nil
}

func checkLink(link *Link) error {
	if link == nil || !link.Can.Create {
		return nil
	}
	defaultID := strings.TrimSpace(link.DefaultAgentSyncID)
	if defaultID == "" {
		return fmt.Errorf("default_agent_sync_id is required when can.create is enabled: %w", ErrInvalidLink)
	}
	if !slices.Contains(link.CreateAgentSyncIDs, defaultID) {
		return fmt.Errorf("default_agent_sync_id %q must be in create_agent_sync_ids: %w", defaultID, ErrInvalidLink)
	}
	return nil
}

func checkSource(src Source, localOnly bool) error {
	switch src.Type {
	case syncwire.PluginSourceRemote, syncwire.PluginSourceCommand, syncwire.PluginSourceGit, syncwire.PluginSourceIndex:
		return nil
	case SourceDirectory:
		if !localOnly {
			return fmt.Errorf("directory source requires local_only: %w", ErrInvalidSource)
		}
		return nil
	default:
		return fmt.Errorf("source type %q: %w", src.Type, ErrInvalidSource)
	}
}

func checkConfigAgainstManifest(cfg map[string]string, manifest Manifest) error {
	if len(cfg) == 0 {
		return nil
	}
	declared := make(map[string]bool, len(manifest.Config))
	for _, item := range manifest.Config {
		if item.Key == "" {
			continue
		}
		declared[item.Key] = declared[item.Key] || item.Secret
	}
	for k := range cfg {
		isSecret, ok := declared[k]
		if !ok {
			return fmt.Errorf("config key %q: %w", k, ErrUndeclaredConfigKey)
		}
		if isSecret {
			// 错误消息只记键名，绝不带配置值。
			return fmt.Errorf("config key %q: %w", k, ErrSecretInConfig)
		}
	}
	return nil
}

// RemoveAgentSyncID 从插件的 agent 授权列表、排除列表以及 link.create_agent_sync_ids 中摘除指定
// Agent 的同步标识；任一列表发生变化返回 true。
func (p *Plugin) RemoveAgentSyncID(agentSyncID string) (bool, error) {
	if p == nil || agentSyncID == "" {
		return false, nil
	}
	changed := false

	agents, err := p.GetAgentSyncIDs()
	if err != nil {
		return false, err
	}
	filteredAgents, removed := filterOutString(agents, agentSyncID)
	if removed {
		if err := p.SetAgentSyncIDs(filteredAgents); err != nil {
			return false, err
		}
		changed = true
	}

	excluded, err := p.GetExcludedAgentSyncIDs()
	if err != nil {
		return false, err
	}
	filteredExcluded, excludedRemoved := filterOutString(excluded, agentSyncID)
	if excludedRemoved {
		if err := p.SetExcludedAgentSyncIDs(filteredExcluded); err != nil {
			return false, err
		}
		changed = true
	}

	link, err := p.GetLink()
	if err != nil {
		return false, err
	}
	if link != nil {
		linkChanged := false
		filteredCreate, linkRemoved := filterOutString(link.CreateAgentSyncIDs, agentSyncID)
		if linkRemoved {
			link.CreateAgentSyncIDs = filteredCreate
			linkChanged = true
		}
		if link.DefaultAgentSyncID == agentSyncID {
			// 没有默认 agent 就不能再开新会话,否则这条定义过不了 Check、再也存不回去。
			link.DefaultAgentSyncID = ""
			link.Can.Create = false
			linkChanged = true
		}
		if linkChanged {
			if err := p.SetLink(link); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

func filterOutString(items []string, target string) ([]string, bool) {
	if len(items) == 0 {
		return items, false
	}
	out := make([]string, 0, len(items))
	removed := false
	for _, item := range items {
		if item == target {
			removed = true
			continue
		}
		out = append(out, item)
	}
	if !removed {
		return items, false
	}
	return out, true
}
