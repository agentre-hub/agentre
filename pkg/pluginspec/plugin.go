package pluginspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	ExtensionNamespace = "com.agentrehub"

	PlacementSession = "session"
	PlacementDevice  = "device"

	ServerTypeStdio = "stdio"
	ServerTypeHTTP  = "http"

	EventTurnEnded      = "turn.ended"
	EventSessionWaiting = "session.waiting"
	EventSessionFailed  = "session.failed"
	EventAppStopped     = "app.stopped"

	CallbackReply   = "reply"
	CallbackApprove = "approve"
	CallbackCreate  = "create"
)

var (
	varRefPattern = regexp.MustCompile(`\$\{([^}]*)\}`)

	allowedPluginTopFields = map[string]struct{}{
		"$schema":     {},
		"name":        {},
		"version":     {},
		"description": {},
		"author":      {},
		"homepage":    {},
		"repository":  {},
		"license":     {},
		"keywords":    {},
		"extensions":  {},
	}

	validEvents = map[string]struct{}{
		EventTurnEnded:      {},
		EventSessionWaiting: {},
		EventSessionFailed:  {},
		EventAppStopped:     {},
	}

	validCallbacks = map[string]struct{}{
		CallbackReply:   {},
		CallbackApprove: {},
		CallbackCreate:  {},
	}
)

// Author 支持 plugin.json 中字符串或对象 {name, url, email} 两种写法。
type Author struct {
	Name  string `json:"name,omitempty"`
	URL   string `json:"url,omitempty"`
	Email string `json:"email,omitempty"`
}

func (a *Author) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var name string
		if err := json.Unmarshal(trimmed, &name); err != nil {
			return err
		}
		a.Name = name
		return nil
	}
	type authorAlias Author
	var obj authorAlias
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return err
	}
	*a = Author(obj)
	return nil
}

// AgentreExtension 对应 plugin.json 中的 extensions["com.agentrehub"]。
type AgentreExtension struct {
	DisplayName string        `json:"displayName,omitempty"`
	Icon        string        `json:"icon,omitempty"`
	Publisher   string        `json:"publisher,omitempty"`
	Categories  []string      `json:"categories,omitempty"`
	Placement   string        `json:"placement,omitempty"`
	Permissions []string      `json:"permissions,omitempty"`
	Domains     []string      `json:"domains,omitempty"`
	Config      []ConfigField `json:"config,omitempty"`
	Events      []string      `json:"events,omitempty"`
	EventBody   bool          `json:"eventBody,omitempty"`
	Callbacks   []string      `json:"callbacks,omitempty"`
	// UI 是规范化后的界面部分；nil 表示插件没有界面。
	UI *syncwire.PluginManifestUI `json:"ui,omitempty"`
}

// MCPServer 对应 mcp.json 中 mcpServers 的单条服务声明。
type MCPServer struct {
	Type    string            `json:"type"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// SkillRef 描述插件目录 skills/<name>/SKILL.md 中发现的技能。
type SkillRef struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
	// RequiresClaims 是这个技能教 agent 写的内容。其中有一项不由本插件显示时，不能提供它。
	RequiresClaims []syncwire.PluginUIClaim `json:"requiresClaims,omitempty"`
}

// Plugin 是解析并校验完成的插件目录表示。
type Plugin struct {
	Schema      string               `json:"$schema,omitempty"`
	Name        string               `json:"name"`
	Version     string               `json:"version"`
	Description string               `json:"description,omitempty"`
	Author      Author               `json:"author,omitempty"`
	Homepage    string               `json:"homepage,omitempty"`
	Repository  string               `json:"repository,omitempty"`
	License     string               `json:"license,omitempty"`
	Keywords    []string             `json:"keywords,omitempty"`
	Agentre     AgentreExtension     `json:"agentre,omitempty"`
	Servers     map[string]MCPServer `json:"servers,omitempty"`
	Skills      []SkillRef           `json:"skills,omitempty"`
}

// ParsePlugin 解析并校验插件目录（plugin.json、可选的 mcp.json 与 skills/）。
func ParsePlugin(dir string) (*Plugin, []Warning, error) {
	rootReal, err := resolveRootDir(dir)
	if err != nil {
		return nil, nil, err
	}
	if err := verifyNoEscapingSymlinks(rootReal); err != nil {
		return nil, nil, err
	}

	rawPlugin, err := readManifestFile(rootReal, "plugin.json")
	if err != nil {
		return nil, nil, err
	}

	var topMap map[string]json.RawMessage
	if err := json.Unmarshal(rawPlugin, &topMap); err != nil {
		return nil, nil, newSpecError(ErrInvalidJSON, "plugin.json", "", "", err)
	}
	if topMap == nil {
		return nil, nil, newSpecError(ErrInvalidJSON, "plugin.json", "", "expected object", nil)
	}

	var warnings []Warning
	var unknownFields []string
	for k := range topMap {
		if _, ok := allowedPluginTopFields[k]; !ok {
			unknownFields = append(unknownFields, k)
		}
	}
	sort.Strings(unknownFields)
	for _, k := range unknownFields {
		warnings = append(warnings, Warning{
			Field:   k,
			Path:    "plugin.json",
			Message: "unknown top-level field ignored",
		})
	}

	type rawPluginDoc struct {
		Schema      string                     `json:"$schema"`
		Name        string                     `json:"name"`
		Version     string                     `json:"version"`
		Description string                     `json:"description"`
		Author      Author                     `json:"author"`
		Homepage    string                     `json:"homepage"`
		Repository  string                     `json:"repository"`
		License     string                     `json:"license"`
		Keywords    []string                   `json:"keywords"`
		Extensions  map[string]json.RawMessage `json:"extensions"`
	}
	var doc rawPluginDoc
	if err := json.Unmarshal(rawPlugin, &doc); err != nil {
		return nil, nil, newSpecError(ErrInvalidField, "plugin.json", "", "", err)
	}
	if strings.TrimSpace(doc.Name) == "" {
		return nil, nil, newSpecError(ErrMissingField, "plugin.json", "name", "", nil)
	}
	if strings.TrimSpace(doc.Version) == "" {
		return nil, nil, newSpecError(ErrMissingField, "plugin.json", "version", "", nil)
	}

	ext, rawUISection, err := parseAgentreExtension(rootReal, doc.Extensions[ExtensionNamespace])
	if err != nil {
		return nil, nil, err
	}

	servers, err := parseMCPFile(rootReal)
	if err != nil {
		return nil, nil, err
	}

	// 回调依赖本机运行的 stdio MCP 服务，远程服务类插件不能回调。
	if len(ext.Callbacks) > 0 && !hasStdioServer(servers) {
		return nil, nil, newSpecError(ErrInvalidCapability, "plugin.json", "extensions.com.agentrehub.callbacks", "callbacks require a stdio server", nil)
	}
	// 订阅事件或使用回调时必须固定在某台设备上，避免多端重复投递。
	if len(ext.Events) > 0 || len(ext.Callbacks) > 0 {
		ext.Placement = PlacementDevice
	} else if ext.Placement == "" {
		ext.Placement = PlacementSession
	}

	skills := scanPluginSkills(rootReal)
	if ext.UI, err = parseUI(rootReal, rawUISection, len(servers) > 0, skills); err != nil {
		return nil, nil, err
	}

	return &Plugin{
		Schema:      doc.Schema,
		Name:        doc.Name,
		Version:     doc.Version,
		Description: doc.Description,
		Author:      doc.Author,
		Homepage:    doc.Homepage,
		Repository:  doc.Repository,
		License:     doc.License,
		Keywords:    doc.Keywords,
		Agentre:     ext,
		Servers:     servers,
		Skills:      skills,
	}, warnings, nil
}

// parseAgentreExtension 解析扩展字段；ui 一节要对照服务与技能校验，原样交回由 parseUI 处理。
func parseAgentreExtension(rootReal string, raw json.RawMessage) (AgentreExtension, json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return AgentreExtension{}, nil, nil
	}

	type rawExt struct {
		DisplayName string          `json:"displayName"`
		Icon        string          `json:"icon"`
		Publisher   string          `json:"publisher"`
		Categories  []string        `json:"categories"`
		Placement   string          `json:"placement"`
		Permissions []string        `json:"permissions"`
		Domains     []string        `json:"domains"`
		Config      json.RawMessage `json:"config"`
		Events      []string        `json:"events"`
		EventBody   bool            `json:"eventBody"`
		Callbacks   []string        `json:"callbacks"`
		UI          json.RawMessage `json:"ui"`
	}
	var re rawExt
	if err := json.Unmarshal(trimmed, &re); err != nil {
		return AgentreExtension{}, nil, newSpecError(ErrInvalidField, "plugin.json", "extensions.com.agentrehub", "", err)
	}

	if re.Placement != "" && re.Placement != PlacementSession && re.Placement != PlacementDevice {
		return AgentreExtension{}, nil, newSpecError(ErrInvalidField, "plugin.json", "extensions.com.agentrehub.placement", re.Placement, nil)
	}
	for _, ev := range re.Events {
		if _, ok := validEvents[ev]; !ok {
			return AgentreExtension{}, nil, newSpecError(ErrInvalidField, "plugin.json", "extensions.com.agentrehub.events", ev, nil)
		}
	}
	for _, cb := range re.Callbacks {
		if _, ok := validCallbacks[cb]; !ok {
			return AgentreExtension{}, nil, newSpecError(ErrInvalidField, "plugin.json", "extensions.com.agentrehub.callbacks", cb, nil)
		}
	}
	if re.Icon != "" {
		if err := checkIconFile(rootReal, re.Icon, "plugin.json", "extensions.com.agentrehub.icon"); err != nil {
			return AgentreExtension{}, nil, err
		}
	}
	for i, d := range re.Domains {
		if err := validateDomain(d, fmt.Sprintf("extensions.com.agentrehub.domains[%d]", i)); err != nil {
			return AgentreExtension{}, nil, err
		}
	}
	cfg, err := parseConfigList(re.Config, "plugin.json", "config")
	if err != nil {
		return AgentreExtension{}, nil, err
	}

	return AgentreExtension{
		DisplayName: re.DisplayName,
		Icon:        re.Icon,
		Publisher:   re.Publisher,
		Categories:  re.Categories,
		Placement:   re.Placement,
		Permissions: re.Permissions,
		Domains:     re.Domains,
		Config:      cfg,
		Events:      re.Events,
		EventBody:   re.EventBody,
		Callbacks:   re.Callbacks,
	}, re.UI, nil
}

func parseMCPFile(rootReal string) (map[string]MCPServer, error) {
	raw, err := readManifestFile(rootReal, "mcp.json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	type rawMCP struct {
		Schema     string               `json:"$schema"`
		MCPServers map[string]MCPServer `json:"mcpServers"`
	}
	var doc rawMCP
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, newSpecError(ErrInvalidJSON, "mcp.json", "", "", err)
	}

	// 按名称排序校验，保证错误顺序确定。
	names := make([]string, 0, len(doc.MCPServers))
	for name := range doc.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		srv := doc.MCPServers[name]
		prefix := "mcpServers." + name
		if err := validateMCPServer(srv, prefix); err != nil {
			return nil, err
		}
	}
	return doc.MCPServers, nil
}

func validateMCPServer(srv MCPServer, prefix string) error {
	if strings.TrimSpace(srv.Type) == "" {
		return newSpecError(ErrMissingField, "mcp.json", prefix+".type", "", nil)
	}
	switch srv.Type {
	case ServerTypeStdio:
		if strings.TrimSpace(srv.Command) == "" {
			return newSpecError(ErrMissingField, "mcp.json", prefix+".command", "", nil)
		}
		if varRefPattern.MatchString(srv.Command) {
			return newSpecError(ErrUnsupportedVar, "mcp.json", prefix+".command", "variable expansion not allowed in command", nil)
		}
		if filepath.IsAbs(srv.Command) || strings.HasPrefix(srv.Command, "/") || strings.HasPrefix(srv.Command, `\`) || isWindowsDrivePath(srv.Command) {
			return newSpecError(ErrPathEscape, "mcp.json", prefix+".command", srv.Command, nil)
		}
		if cleaned := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(srv.Command, `\`, "/"))); cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			return newSpecError(ErrPathEscape, "mcp.json", prefix+".command", srv.Command, nil)
		}
		for i, arg := range srv.Args {
			if err := validateAllowedVars(arg, "mcp.json", fmt.Sprintf("%s.args[%d]", prefix, i)); err != nil {
				return err
			}
		}
		envKeys := sortedMapKeys(srv.Env)
		for _, k := range envKeys {
			if err := validateAllowedVars(srv.Env[k], "mcp.json", prefix+".env."+k); err != nil {
				return err
			}
		}
		if srv.Cwd != "" {
			if err := validateAllowedVars(srv.Cwd, "mcp.json", prefix+".cwd"); err != nil {
				return err
			}
			if err := validateServerCwd(srv.Cwd, prefix+".cwd"); err != nil {
				return err
			}
		}
	case ServerTypeHTTP:
		if strings.TrimSpace(srv.URL) == "" {
			return newSpecError(ErrMissingField, "mcp.json", prefix+".url", "", nil)
		}
		u, err := url.Parse(srv.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return newSpecError(ErrInvalidField, "mcp.json", prefix+".url", srv.URL, err)
		}
	default:
		return newSpecError(ErrInvalidField, "mcp.json", prefix+".type", srv.Type, nil)
	}
	return nil
}

func validateAllowedVars(s, filePath, field string) error {
	matches := varRefPattern.FindAllStringSubmatch(s, -1)
	for _, m := range matches {
		if m[1] != "PLUGIN_ROOT" && m[1] != "PLUGIN_DATA" {
			return newSpecError(ErrUnsupportedVar, filePath, field, m[0], nil)
		}
	}
	return nil
}

// validateServerCwd 校验 cwd 留在插件目录或插件数据目录内。
func validateServerCwd(cwd, field string) error {
	for _, base := range []string{"${PLUGIN_ROOT}", "${PLUGIN_DATA}"} {
		if cwd == base {
			return nil
		}
		if strings.HasPrefix(cwd, base+"/") || strings.HasPrefix(cwd, base+`\`) {
			rest := cwd[len(base)+1:]
			if varRefPattern.MatchString(rest) {
				return newSpecError(ErrPathEscape, "mcp.json", field, cwd, nil)
			}
			_, err := validateRelativePath(rest, "mcp.json", field)
			return err
		}
	}
	if varRefPattern.MatchString(cwd) {
		return newSpecError(ErrPathEscape, "mcp.json", field, cwd, nil)
	}
	_, err := validateRelativePath(cwd, "mcp.json", field)
	return err
}

func hasStdioServer(servers map[string]MCPServer) bool {
	for _, s := range servers {
		if s.Type == ServerTypeStdio {
			return true
		}
	}
	return false
}

// Expand 展开单个 MCPServer 中允许的 ${PLUGIN_ROOT} 与 ${PLUGIN_DATA} 变量，不修改原结构。
func Expand(server MCPServer, root, data string) (MCPServer, error) {
	if varRefPattern.MatchString(server.Command) {
		return MCPServer{}, newSpecError(ErrUnsupportedVar, "", "command", "variable expansion not allowed in command", nil)
	}
	out := MCPServer{
		Type:    server.Type,
		Command: server.Command,
		URL:     server.URL,
	}
	if server.Cwd != "" {
		expanded, err := expandVars(server.Cwd, root, data, "cwd")
		if err != nil {
			return MCPServer{}, err
		}
		out.Cwd = expanded
	}
	if len(server.Args) > 0 {
		out.Args = make([]string, len(server.Args))
		for i, arg := range server.Args {
			expanded, err := expandVars(arg, root, data, "args")
			if err != nil {
				return MCPServer{}, err
			}
			out.Args[i] = expanded
		}
	}
	if len(server.Env) > 0 {
		out.Env = make(map[string]string, len(server.Env))
		for _, k := range sortedMapKeys(server.Env) {
			expanded, err := expandVars(server.Env[k], root, data, "env."+k)
			if err != nil {
				return MCPServer{}, err
			}
			out.Env[k] = expanded
		}
	}
	if len(server.Headers) > 0 {
		out.Headers = make(map[string]string, len(server.Headers))
		for k, v := range server.Headers {
			out.Headers[k] = v
		}
	}
	return out, nil
}

func expandVars(s, root, data, field string) (string, error) {
	if err := validateAllowedVars(s, "", field); err != nil {
		return "", err
	}
	replacer := strings.NewReplacer(
		"${PLUGIN_ROOT}", root,
		"${PLUGIN_DATA}", data,
	)
	return replacer.Replace(s), nil
}

// scanPluginSkills 扫描 <rootReal>/skills/<name>/SKILL.md 并提取简要描述。
func scanPluginSkills(rootReal string) []SkillRef {
	skillsDir := filepath.Join(rootReal, "skills")
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		return nil
	}
	var out []SkillRef
	for _, e := range entries {
		subDir := filepath.Join(skillsDir, e.Name())
		info, err := os.Stat(subDir)
		if err != nil || !info.IsDir() {
			continue
		}
		skillFile := filepath.Join(subDir, "SKILL.md")
		if _, err := os.Stat(skillFile); err != nil {
			continue
		}
		out = append(out, SkillRef{
			Name:        e.Name(),
			Description: readSkillDescription(skillFile),
			Path:        "skills/" + e.Name() + "/SKILL.md",
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// readSkillDescription 从 SKILL.md 顶部的 YAML frontmatter 提取 description 字段（最多读取前 64 KiB）。
func readSkillDescription(path string) string {
	f, err := os.Open(path) //nolint:gosec // G304: 路径已由 rootReal 扫描且无越界符号链接
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, MaxSkillFrontmatterBytes))
	if err != nil {
		return ""
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return ""
	}

	var fm struct {
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:endIdx], "\n")), &fm); err != nil {
		return ""
	}
	return strings.TrimSpace(fm.Description)
}

// validateDomain 校验 domains 条目必须是裸主机名或不含路径/通配符的 https origin（可选纯数字端口）。
func validateDomain(entry, field string) error {
	if entry == "" || strings.TrimSpace(entry) != entry {
		return newSpecError(ErrInvalidField, "plugin.json", field, entry, nil)
	}
	if strings.ContainsAny(entry, "*?#@ \t\r\n") {
		return newSpecError(ErrInvalidField, "plugin.json", field, entry, nil)
	}

	hostPort := entry
	if strings.Contains(entry, "://") {
		if !strings.HasPrefix(entry, "https://") {
			return newSpecError(ErrInvalidField, "plugin.json", field, entry, nil)
		}
		rest := strings.TrimPrefix(entry, "https://")
		if rest == "" || strings.Contains(rest, "/") {
			return newSpecError(ErrInvalidField, "plugin.json", field, entry, nil)
		}
		hostPort = rest
	} else if strings.Contains(entry, "/") {
		return newSpecError(ErrInvalidField, "plugin.json", field, entry, nil)
	}

	host := hostPort
	if colonIdx := strings.IndexByte(hostPort, ':'); colonIdx >= 0 {
		host = hostPort[:colonIdx]
		port := hostPort[colonIdx+1:]
		if !isValidPortDigits(port) {
			return newSpecError(ErrInvalidField, "plugin.json", field, entry, nil)
		}
	}
	if !isValidHostname(host) {
		return newSpecError(ErrInvalidField, "plugin.json", field, entry, nil)
	}
	return nil
}

func isValidPortDigits(port string) bool {
	if port == "" {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func isValidHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isAlphaNum && c != '-' {
				return false
			}
			if (i == 0 || i == len(label)-1) && !isAlphaNum {
				return false
			}
		}
	}
	return true
}

func sortedMapKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
