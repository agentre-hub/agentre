package pluginspec

import (
	"slices"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Normalize 把解析后的 Plugin 转为可同步的 syncwire.PluginManifest（不含任何密钥或 env/header 值，保留作者配置顺序）。
func Normalize(p *Plugin) syncwire.PluginManifest {
	if p == nil {
		return syncwire.PluginManifest{}
	}
	m := syncwire.PluginManifest{
		Events:      sortedUnique(p.Agentre.Events),
		EventBody:   p.Agentre.EventBody,
		Callbacks:   sortedUnique(p.Agentre.Callbacks),
		Domains:     sortedUnique(p.Agentre.Domains),
		Permissions: sortedUnique(p.Agentre.Permissions),
		DisplayName: p.Agentre.DisplayName,
		Publisher:   p.Agentre.Publisher,
		Categories:  sortedUnique(p.Agentre.Categories),
		Homepage:    p.Homepage,
		Placement:   p.Agentre.Placement,
	}

	if len(p.Servers) > 0 {
		names := sortedMapKeys(p.Servers)
		m.Servers = make([]syncwire.PluginManifestServer, 0, len(names))
		for _, name := range names {
			s := p.Servers[name]
			m.Servers = append(m.Servers, syncwire.PluginManifestServer{
				Name:       name,
				Type:       s.Type,
				Command:    s.Command,
				Args:       slices.Clone(s.Args),
				URL:        s.URL,
				EnvKeys:    sortedMapKeys(s.Env),
				HeaderKeys: sortedMapKeys(s.Headers),
			})
		}
	}

	if len(p.Agentre.Config) > 0 {
		m.Config = make([]syncwire.PluginConfigItem, 0, len(p.Agentre.Config))
		for _, cf := range p.Agentre.Config {
			item := syncwire.PluginConfigItem{
				Key:         cf.Key,
				Title:       cf.Title,
				Description: cf.Description,
				Type:        cf.Type,
				Options:     slices.Clone(cf.Options),
				Secret:      cf.Secret,
				Required:    cf.Required,
				Default:     cf.Default,
			}
			if cf.Header != nil {
				item.Header = &syncwire.PluginConfigHeader{
					Name:   cf.Header.Name,
					Prefix: cf.Header.Prefix,
				}
			}
			m.Config = append(m.Config, item)
		}
	}

	if len(p.Skills) > 0 {
		skillNames := make([]string, 0, len(p.Skills))
		for _, sk := range p.Skills {
			skillNames = append(skillNames, sk.Name)
		}
		m.Skills = sortedUnique(skillNames)
	}

	return m
}

// CommandLine 从 PluginManifestServer 的 command 与 args 派生供展示用的命令行字符串。
func CommandLine(server syncwire.PluginManifestServer) string {
	if server.Command == "" {
		return ""
	}
	parts := make([]string, 0, 1+len(server.Args))
	parts = append(parts, quoteIfNeeded(server.Command))
	for _, a := range server.Args {
		parts = append(parts, quoteIfNeeded(a))
	}
	return strings.Join(parts, " ")
}

// RunLine 把 app.json 的 run 派生成供展示与审批用的命令行；网页应用没有命令，返回空串。
func (a *App) RunLine() string {
	parts := make([]string, len(a.Run))
	for i, arg := range a.Run {
		parts[i] = quoteIfNeeded(arg)
	}
	return strings.Join(parts, " ")
}

func quoteIfNeeded(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\n\"'") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	cp := slices.Clone(in)
	sort.Strings(cp)
	return slices.Compact(cp)
}

// ChangeKind 表示更新时需要用户重新确认的能力增量类别。
type ChangeKind string

const (
	ChangePermissionAdded     ChangeKind = "permission_added"
	ChangeServerChanged       ChangeKind = "server_changed"
	ChangeDomainAdded         ChangeKind = "domain_added"
	ChangeEventAdded          ChangeKind = "event_added"
	ChangeEventBodyEnabled    ChangeKind = "event_body_enabled"
	ChangeCallbackAdded       ChangeKind = "callback_added"
	ChangeRequiredConfigAdded ChangeKind = "required_config_added"
)

// Change 描述新版本相对旧版本的一条需要重新确认的能力变化。
type Change struct {
	Kind   ChangeKind `json:"kind"`
	Target string     `json:"target,omitempty"`
	Old    string     `json:"old,omitempty"`
	New    string     `json:"new,omitempty"`
}

// Diff 仅返回需要用户重新确认的新增或扩大能力，按固定类别和字典序输出；纯配置重排不产生差异。
func Diff(oldM, newM syncwire.PluginManifest) []Change {
	var changes []Change

	for _, perm := range addedStrings(oldM.Permissions, newM.Permissions) {
		changes = append(changes, Change{Kind: ChangePermissionAdded, Target: perm})
	}

	oldServers := make(map[string]syncwire.PluginManifestServer, len(oldM.Servers))
	for _, s := range oldM.Servers {
		oldServers[s.Name] = s
	}
	newServers := slices.Clone(newM.Servers)
	sort.Slice(newServers, func(i, j int) bool { return newServers[i].Name < newServers[j].Name })
	for _, ns := range newServers {
		osrv, existed := oldServers[ns.Name]
		if !existed {
			changes = append(changes, Change{
				Kind:   ChangeServerChanged,
				Target: ns.Name,
				New:    serverEndpointSummary(ns),
			})
			continue
		}
		if serverBehaviorChanged(osrv, ns) {
			changes = append(changes, Change{
				Kind:   ChangeServerChanged,
				Target: ns.Name,
				Old:    serverEndpointSummary(osrv),
				New:    serverEndpointSummary(ns),
			})
		}
	}

	for _, domain := range addedStrings(oldM.Domains, newM.Domains) {
		changes = append(changes, Change{Kind: ChangeDomainAdded, Target: domain})
	}

	for _, ev := range addedStrings(oldM.Events, newM.Events) {
		changes = append(changes, Change{Kind: ChangeEventAdded, Target: ev})
	}

	if !oldM.EventBody && newM.EventBody {
		changes = append(changes, Change{Kind: ChangeEventBodyEnabled, Target: "event_body"})
	}

	for _, cb := range addedStrings(oldM.Callbacks, newM.Callbacks) {
		changes = append(changes, Change{Kind: ChangeCallbackAdded, Target: cb})
	}

	oldConfig := make(map[string]syncwire.PluginConfigItem, len(oldM.Config))
	for _, item := range oldM.Config {
		oldConfig[item.Key] = item
	}
	var addedRequired []string
	for _, nc := range newM.Config {
		if !nc.Required {
			continue
		}
		oc, existed := oldConfig[nc.Key]
		if !existed || !oc.Required {
			addedRequired = append(addedRequired, nc.Key)
		}
	}
	sort.Strings(addedRequired)
	for _, key := range addedRequired {
		changes = append(changes, Change{Kind: ChangeRequiredConfigAdded, Target: key})
	}

	return changes
}

func addedStrings(oldList, newList []string) []string {
	oldSet := make(map[string]struct{}, len(oldList))
	for _, v := range oldList {
		oldSet[v] = struct{}{}
	}
	var added []string
	for _, v := range sortedUnique(newList) {
		if _, ok := oldSet[v]; !ok {
			added = append(added, v)
		}
	}
	return added
}

func serverBehaviorChanged(a, b syncwire.PluginManifestServer) bool {
	if a.Type != b.Type || a.Command != b.Command || a.URL != b.URL {
		return true
	}
	return !slices.Equal(a.Args, b.Args)
}

func serverEndpointSummary(s syncwire.PluginManifestServer) string {
	if s.Type == ServerTypeHTTP {
		return s.URL
	}
	return CommandLine(s)
}
