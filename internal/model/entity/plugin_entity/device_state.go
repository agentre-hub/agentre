package plugin_entity

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// DeviceState 是一个插件只属于这台设备、不随账号同步的状态，记的是它并入账号的进度。
type DeviceState struct {
	// RefusedReason 是账号 RefusedBy 的 server 装不了它的原因码，它因此只在这台设备上使用。
	RefusedReason string `json:"refused_reason,omitempty"`
	RefusedBy     int64  `json:"refused_by,omitempty"`
	// RequestedFor 是已经请求过以本机标识安装它的账号。应答可能丢失：账号里随后出现这个标识，
	// 就是这一次装上的，设置以本机为准。
	RequestedFor int64 `json:"requested_for,omitempty"`
	// CarryFrom 是并入账号之前的本机标识：那个标识名下的密钥与数据目录还没有搬过来。
	CarryFrom string `json:"carry_from,omitempty"`
	// Withdrawn 表示账号里没有它而从本机移除，不是用户卸载的；账号里再出现时仍按本机的可用设置合并。
	Withdrawn bool `json:"withdrawn,omitempty"`
}

func (p *Plugin) GetDeviceState() (DeviceState, error) {
	var out DeviceState
	if p == nil || strings.TrimSpace(p.DeviceStateJSON) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(p.DeviceStateJSON), &out); err != nil {
		return DeviceState{}, fmt.Errorf("device_state_json: %w: %w", ErrInvalidJSON, err)
	}
	return out, nil
}

func (p *Plugin) SetDeviceState(st DeviceState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	p.DeviceStateJSON = string(raw)
	return nil
}

// HasUI 报告插件有没有界面部分。
func (p *Plugin) HasUI() bool {
	manifest, _ := p.GetManifest()
	return manifest.UI != nil
}

// IsDirectory 报告插件是不是装自本机目录。
func (p *Plugin) IsDirectory() bool {
	if p == nil {
		return false
	}
	src, _ := p.GetSource()
	return src.Type == SourceDirectory
}

// InAccount 报告插件是不是账号 accountID 里的那一份。
func (p *Plugin) InAccount(accountID int64) bool {
	return accountID != 0 && p.SyncAccountID == accountID && p.SyncVersion > 0
}

// OnlyOnDevice 报告这是一个从没进过任何账号的界面插件：退出或切换账号都不影响它。
func (p *Plugin) OnlyOnDevice() bool {
	return p.SyncAccountID == 0 && !p.IsDirectory() && p.HasUI()
}

// AwaitsAccount 报告这是一个要由账号 accountID 收下、而它还不认识的界面插件。带界面的插件只能经
// server 的接口新增，所以它不上行。别的账号留下的不算：不把一个账号的插件搬进另一个账号。
func (p *Plugin) AwaitsAccount(accountID int64) bool {
	return p.SyncVersion == 0 && (p.SyncAccountID == 0 || p.SyncAccountID == accountID) &&
		!p.IsDirectory() && p.HasUI()
}

// SameOrigin 报告两个来源是不是同一处，版本可以不同。
func SameOrigin(a, b Source) bool {
	return a.Type == b.Type && originURL(a.URL) == originURL(b.URL) &&
		strings.Trim(a.Path, "/") == strings.Trim(b.Path, "/")
}

// originURL 只抹平不改变指向的写法：主机名不分大小写，末尾的 / 与 .git 可有可无。
func originURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil {
		u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
		raw = u.String()
	}
	return strings.TrimSuffix(strings.TrimRight(raw, "/"), ".git")
}

// KeepDeclaredConfig 去掉清单没有声明为普通项的配置。
func (p *Plugin) KeepDeclaredConfig() error {
	cfg, err := p.GetConfig()
	if err != nil {
		return err
	}
	manifest, err := p.GetManifest()
	if err != nil {
		return err
	}
	out := make(map[string]string, len(cfg))
	for _, item := range manifest.Config {
		if value, ok := cfg[item.Key]; ok && !item.Secret {
			out[item.Key] = value
		}
	}
	return p.SetConfig(out)
}

// KeepLocalChoice 把用户在这台设备上对 local 做过的选择并进账号这一份，返回有没有改动。
//
// 账号里从没有人选择过的那一份（预装的默认值）不算用户的选择：本机停用或卸载过它的，跟着停用。用户在
// 本机选择它的时间更晚的，沿用那个时间。
func (p *Plugin) KeepLocalChoice(local *Plugin) bool {
	if !p.Enabled {
		return false
	}
	state, _ := local.GetDeviceState()
	removed := !local.IsActive() && !state.Withdrawn
	if p.ClaimedAt == 0 && (removed || !local.Enabled) {
		p.Enabled = false
		return true
	}
	if removed || !local.Enabled || local.ClaimedAt <= p.ClaimedAt {
		return false
	}
	p.ClaimedAt = local.ClaimedAt
	return true
}

// MergeAvailability 把本机那一份 local 的可用设置并进账号这一份，返回有没有改动。
//
// live 是现有的全部 agent，brought 是其中由这台设备带进账号的。用户逐个勾选或取消的，对现有的都
// 算数；只由 local 的开关得出的，只对 brought 算数——账号原有的 agent 由账号自己的设置决定，不因为
// 某台设备登录而变宽或变窄。
func (p *Plugin) MergeAvailability(local *Plugin, live, brought []string) (bool, error) {
	agents, err := p.GetAgentSyncIDs()
	if err != nil {
		return false, err
	}
	excluded, err := p.GetExcludedAgentSyncIDs()
	if err != nil {
		return false, err
	}
	localAgents, err := local.GetAgentSyncIDs()
	if err != nil {
		return false, err
	}
	localExcluded, err := local.GetExcludedAgentSyncIDs()
	if err != nil {
		return false, err
	}
	chosen := localAgents
	if local.AutoGrant {
		chosen = localExcluded
	}

	changed := false
	for _, id := range live {
		if !slices.Contains(chosen, id) && !slices.Contains(brought, id) {
			continue
		}
		usable := syncwire.IsPluginGrantedToAgent(local.AutoGrant, localAgents, localExcluded, id)
		switch {
		case p.AutoGrant && usable == slices.Contains(excluded, id):
			if usable {
				excluded, _ = filterOutString(excluded, id)
			} else {
				excluded = append(excluded, id)
			}
			changed = true
		case !p.AutoGrant && usable && !slices.Contains(agents, id):
			agents = append(agents, id)
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	if err := p.SetAgentSyncIDs(agents); err != nil {
		return false, err
	}
	return true, p.SetExcludedAgentSyncIDs(excluded)
}
