package ctlcmd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// runList：`list <资源> [过滤 flag] [-o json]`。
func runList(args []string, s *sys) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageErrorf("list needs a resource: %s", kindNames())
	}
	if isSessionResource(args[0]) {
		return runListSessions(args[1:], s)
	}
	if isReviewResource(args[0]) {
		return runListReviews(args[1:], s)
	}
	spec := lookupKind(args[0])
	if spec == nil {
		return usageErrorf("unknown resource %q (one of: %s)", args[0], kindNames())
	}
	p, err := parseArgs(args[1:], append(append([]*flagDef{}, spec.filters...), outputFlagNames...))
	if err != nil {
		return err
	}
	if len(p.positional) > 0 {
		return usageErrorf("unexpected argument %q", p.positional[0])
	}
	asJSON, err := wantJSON(p)
	if err != nil {
		return err
	}
	cat, err := connect(s, append([]string{"list"}, args...))
	if err != nil {
		return err
	}
	if err := cat.supports(spec); err != nil {
		return err
	}
	items, err := cat.list(spec.kind)
	if err != nil {
		return codedErr(err, asJSON)
	}
	keep, err := listFilter(cat, spec, p)
	if err != nil {
		return err
	}
	var views []any
	var rows [][]string
	for _, it := range items {
		if !keep(it) {
			continue
		}
		v := cat.view(it, false)
		views = append(views, v)
		rows = append(rows, cat.row(it))
	}
	if asJSON {
		if views == nil {
			views = []any{}
		}
		return printJSON(s.stdout, views)
	}
	return printTable(s.stdout, tableHeader(spec.kind), rows)
}

// listFilter 把过滤 flag 翻译成谓词；引用按名字 / 路径 / id 解析。
func listFilter(cat *catalog, spec *kindSpec, p parsedArgs) (func(*agentrewire.CtlResource) bool, error) {
	if spec == kindMemory {
		return memoryFilter(p)
	}
	keep := func(*agentrewire.CtlResource) bool { return true }
	for _, o := range p.flags {
		switch {
		case spec == kindAgent && o.def.name == "department":
			id, err := refID(cat.from(o.at), kindDepartment, o.value)
			if err != nil {
				return nil, err
			}
			keep = func(r *agentrewire.CtlResource) bool { return r.GetAgent().GetDepartmentId() == id }
		case spec == kindProject && o.def.name == "parent":
			id, err := refID(cat.from(o.at), kindProject, o.value)
			if err != nil {
				return nil, err
			}
			keep = func(r *agentrewire.CtlResource) bool { return r.GetProject().GetParentId() == id }
		case spec == kindModel && o.def.name == "provider":
			id, err := refID(cat.from(o.at), kindProvider, o.value)
			if err != nil {
				return nil, err
			}
			keep = func(r *agentrewire.CtlResource) bool { return r.GetModel().GetProviderId() == id }
		case spec == kindEngine && o.def.name == "type":
			if lookupEngineType(o.value) == nil {
				return nil, usageErrorf("unknown engine type %q (one of: %s)", o.value, engineTypeNames())
			}
			t := o.value
			keep = func(r *agentrewire.CtlResource) bool { return r.GetEngine().GetType() == t }
		}
	}
	return keep, nil
}

func refID(cat *catalog, spec *kindSpec, v string) (int64, error) {
	it, err := cat.locate(spec, v)
	if err != nil {
		return 0, err
	}
	return docOf(it).id, nil
}

// runGet：`get <资源> <定位>`，输出 JSON 详情。
func runGet(args []string, s *sys) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageErrorf("get needs a resource: %s", kindNames())
	}
	if isSessionResource(args[0]) {
		return runGetSession(args[1:], s)
	}
	if isReviewResource(args[0]) {
		return runGetReview(args[1:], s)
	}
	if isAttachmentResource(args[0]) {
		return runGetAttachment(args[1:], s)
	}
	spec := lookupKind(args[0])
	if spec == nil {
		return usageErrorf("unknown resource %q (one of: %s)", args[0], kindNames())
	}
	p, err := parseArgs(args[1:], outputFlagNames)
	if err != nil {
		return err
	}
	if _, err := wantJSON(p); err != nil {
		return err
	}
	if len(p.positional) != 1 {
		return usageErrorf("get %s needs exactly one <id|name>", spec.name)
	}
	cat, err := connect(s, append([]string{"get"}, args...))
	if err != nil {
		return err
	}
	if err := cat.supports(spec); err != nil {
		return err
	}
	it, err := cat.from(p.positionalAt[0]).locate(spec, p.positional[0])
	if err != nil {
		return err
	}
	if spec == kindApp {
		return printJSON(s.stdout, cat.view(it, true))
	}
	detail, err := cat.get(spec.kind, docOf(it).id)
	if err != nil {
		return err
	}
	if a := detail.GetAgent(); a != nil && cat.x.kind == execAccount {
		cat.resolveCLIDefault(s, a)
	}
	return printJSON(s.stdout, cat.view(detail, true))
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printTable(w io.Writer, header []string, rows [][]string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	_, _ = fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, r := range rows {
		cells := make([]string, len(r))
		for i, c := range r {
			if c == "" {
				c = "-"
			}
			cells[i] = c
		}
		_, _ = fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

func tableHeader(kind agentrewire.CtlKind) []string {
	switch kind {
	case agentrewire.CtlKind_CTL_KIND_AGENT:
		return []string{"ID", "NAME", "DEPARTMENT", "ENGINE", "PINNED"}
	case agentrewire.CtlKind_CTL_KIND_DEPARTMENT:
		return []string{"ID", "NAME", "PARENT", "LEAD"}
	case agentrewire.CtlKind_CTL_KIND_PROJECT:
		return []string{"ID", "NAME", "PARENT", "PATH"}
	case agentrewire.CtlKind_CTL_KIND_PROVIDER:
		return []string{"ID", "NAME", "TYPE", "ENABLED", "MODELS", "DEFAULT", "API KEY"}
	case agentrewire.CtlKind_CTL_KIND_MODEL:
		return []string{"ID", "MODEL ID", "PROVIDER", "CONTEXT", "ENABLED", "DEFAULT"}
	case agentrewire.CtlKind_CTL_KIND_MEMORY:
		return []string{"ID", "LAYER", "SUMMARY", "DETAIL", "CARRIED", "UPDATED"}
	case agentrewire.CtlKind_CTL_KIND_APP:
		return []string{"ID", "NAME", "KIND", "STATE", "DIR"}
	case agentrewire.CtlKind_CTL_KIND_AUTOMATION:
		return []string{"ID", "NAME", "ENABLED", "TRIGGER", "AGENT", "DEVICE", "LAST RUN"}
	default:
		return []string{"ID", "NAME", "TYPE", "PROVIDER", "MODEL"}
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func mark(b bool, s string) string {
	if b {
		return s
	}
	return ""
}

func itoa(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

// row 是资源在表格里的一行，列与 tableHeader 对应。
func (c *catalog) row(r *agentrewire.CtlResource) []string {
	id := strconv.FormatInt(docOf(r).id, 10)
	switch d := r.GetDoc().(type) {
	case *agentrewire.CtlResource_Agent:
		a := d.Agent
		return []string{id, a.GetName(), c.label(agentrewire.CtlKind_CTL_KIND_DEPARTMENT, a.GetDepartmentId()),
			c.label(agentrewire.CtlKind_CTL_KIND_ENGINE, a.GetEngineId()), mark(a.GetPinned(), "yes")}
	case *agentrewire.CtlResource_Department:
		x := d.Department
		return []string{id, x.GetName(), c.label(agentrewire.CtlKind_CTL_KIND_DEPARTMENT, x.GetParentId()),
			c.label(agentrewire.CtlKind_CTL_KIND_AGENT, x.GetLeadAgentId())}
	case *agentrewire.CtlResource_Project:
		x := d.Project
		return []string{id, x.GetName(), c.label(agentrewire.CtlKind_CTL_KIND_PROJECT, x.GetParentId()), x.GetPath()}
	case *agentrewire.CtlResource_Provider:
		x := d.Provider
		return []string{id, x.GetName(), x.GetType(), yesNo(x.GetEnabled()), strconv.Itoa(len(c.modelsOf(x.GetId()))),
			c.defaultModelID(x), mark(x.GetApiKeySet(), "set")}
	case *agentrewire.CtlResource_Model:
		x := d.Model
		return []string{id, x.GetModelId(), c.label(agentrewire.CtlKind_CTL_KIND_PROVIDER, x.GetProviderId()),
			itoa(contextWindowOf(x)), yesNo(x.GetEnabled()), mark(x.GetIsDefault(), "*")}
	case *agentrewire.CtlResource_Engine:
		x := d.Engine
		return []string{id, x.GetName(), x.GetType(), c.label(agentrewire.CtlKind_CTL_KIND_PROVIDER, x.GetProviderId()),
			c.label(agentrewire.CtlKind_CTL_KIND_MODEL, x.GetModelId())}
	case *agentrewire.CtlResource_Memory:
		return c.memoryRow(d.Memory)
	case *agentrewire.CtlResource_App:
		return appRow(d.App)
	case *agentrewire.CtlResource_Automation:
		x := d.Automation
		return []string{id, x.GetName(), yesNo(x.GetEnabled()), automationTrigger(x),
			c.label(agentrewire.CtlKind_CTL_KIND_AGENT, x.GetAgentId()), automationDeviceName(x), automationLastRun(x)}
	}
	return []string{id}
}

func (c *catalog) paths(kind agentrewire.CtlKind, ids []int64) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, c.path(kind, id))
	}
	return out
}

func (c *catalog) modelsOf(providerID int64) []*agentrewire.CtlModel {
	items, err := c.list(agentrewire.CtlKind_CTL_KIND_MODEL)
	if err != nil {
		return nil
	}
	var out []*agentrewire.CtlModel
	for _, it := range items {
		if m := it.GetModel(); m.GetProviderId() == providerID {
			out = append(out, m)
		}
	}
	return out
}

// defaultModelID 是提供方默认模型的 ModelID（默认模型以 ModelKey 记在提供方上）。
func (c *catalog) defaultModelID(p *agentrewire.CtlProvider) string {
	for _, m := range c.modelsOf(p.GetId()) {
		if m.GetKey() == p.GetDefaultModelKey() {
			return m.GetModelId()
		}
	}
	return p.GetDefaultModelKey()
}

func (c *catalog) modelPath(id int64) string {
	if id == 0 {
		return ""
	}
	return c.path(agentrewire.CtlKind_CTL_KIND_MODEL, id)
}

// ─── JSON views：字段名与 create/update 的 flag 对应，引用显示为名字 / 路径 ───

// references 计数引用这个资源的引擎配置(线上字段仍叫 backend_refs)。
type references struct {
	EngineProfiles int32 `json:"engineProfiles"`
}

type agentView struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Department  string `json:"department"`
	// Engine 是生效的引擎配置；EngineFollows = 它继承自部门链或账号默认，成员自己没有指定。
	Engine        string `json:"engine"`
	EngineFollows bool   `json:"engineFollows"`
	// Model / ReasoningEffort 只在 get 里：成员这一层之后实际跑的值与来源（见 memberSettings）。
	Model           *settingView `json:"model,omitempty"`
	ReasoningEffort *settingView `json:"reasoningEffort,omitempty"`
	Pinned          bool         `json:"pinned"`
	Color           string       `json:"color,omitempty"`
	Icon            string       `json:"icon,omitempty"`
	System          string       `json:"system,omitempty"`
}

type departmentView struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Icon        string `json:"icon,omitempty"`
	Color       string `json:"color,omitempty"`
	Parent      string `json:"parent"`
	Lead        string `json:"lead"`
}

type locationView struct {
	Device string `json:"device"`
	Path   string `json:"path"`
}

type projectView struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Parent      string         `json:"parent"`
	Description string         `json:"description"`
	Icon        string         `json:"icon,omitempty"`
	Color       string         `json:"color,omitempty"`
	Path        string         `json:"path"`
	Members     []string       `json:"members"`
	Locations   []locationView `json:"locations,omitempty"`
}

type providerModelView struct {
	ModelID       string `json:"modelId"`
	ContextWindow int64  `json:"contextWindow,omitempty"`
	Enabled       bool   `json:"enabled"`
}

type providerView struct {
	ID           int64               `json:"id"`
	Name         string              `json:"name"`
	Type         string              `json:"type"`
	BaseURL      string              `json:"baseUrl"`
	Enabled      bool                `json:"enabled"`
	APIKeySet    bool                `json:"apiKeySet"`
	DefaultModel string              `json:"defaultModel"`
	Models       []providerModelView `json:"models"`
	References   references          `json:"references"`
}

type modelView struct {
	ID       int64  `json:"id"`
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
	// Key 是服务生成的 ModelKey，只在 get 里展示。
	Key           string `json:"key,omitempty"`
	Name          string `json:"name,omitempty"`
	ContextWindow int64  `json:"contextWindow,omitempty"`
	MaxOutput     int64  `json:"maxOutput,omitempty"`
	// ImageInput 恒出现在 JSON 里：模型文档只存「仅文本」，这里反过来说能看懂的话。
	ImageInput bool       `json:"imageInput"`
	Enabled    bool       `json:"enabled"`
	Default    bool       `json:"default"`
	References references `json:"references"`
}

type engineView struct {
	ID              int64             `json:"id"`
	Name            string            `json:"name"`
	Type            string            `json:"type"`
	Provider        string            `json:"provider"`
	Model           string            `json:"model"`
	ReasoningEffort string            `json:"reasoningEffort,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	Config          json.RawMessage   `json:"config,omitempty"`
}

// view 是资源的 JSON 视图：list -o json 与 get 共用；get 的关联信息（成员路径、
// 引用计数）来自执行者的详情响应。detail 为 true（get）时才带模型的 ModelKey。
func (c *catalog) view(r *agentrewire.CtlResource, detail bool) any {
	switch d := r.GetDoc().(type) {
	case *agentrewire.CtlResource_Agent:
		a := d.Agent
		v := agentView{ID: a.GetId(), Name: a.GetName(), Description: a.GetDescription(),
			Department: c.path(agentrewire.CtlKind_CTL_KIND_DEPARTMENT, a.GetDepartmentId()),
			Engine:     c.path(agentrewire.CtlKind_CTL_KIND_ENGINE, a.GetEngineId()), EngineFollows: a.GetEngineFollows(),
			Pinned: a.GetPinned(), Color: a.GetAvatarColor(), Icon: a.GetAvatarIcon(), System: a.GetSystemBadge()}
		if detail {
			v.Model, v.ReasoningEffort = c.memberSettings(a)
		}
		return v
	case *agentrewire.CtlResource_Department:
		x := d.Department
		return departmentView{ID: x.GetId(), Name: x.GetName(), Description: x.GetDescription(), Icon: x.GetIcon(),
			Color: x.GetAccentColor(), Parent: c.path(agentrewire.CtlKind_CTL_KIND_DEPARTMENT, x.GetParentId()),
			Lead: c.path(agentrewire.CtlKind_CTL_KIND_AGENT, x.GetLeadAgentId())}
	case *agentrewire.CtlResource_Project:
		x := d.Project
		v := projectView{ID: x.GetId(), Name: x.GetName(), Parent: c.path(agentrewire.CtlKind_CTL_KIND_PROJECT, x.GetParentId()),
			Description: x.GetDescription(), Icon: x.GetIcon(), Color: x.GetColor(), Path: x.GetPath(),
			Members: c.paths(agentrewire.CtlKind_CTL_KIND_AGENT, x.GetMemberAgentIds())}
		for _, l := range x.GetLocations() {
			dev := l.GetDeviceName()
			if dev == "" {
				dev = l.GetDeviceId()
			}
			v.Locations = append(v.Locations, locationView{Device: dev, Path: l.GetPath()})
		}
		return v
	case *agentrewire.CtlResource_Provider:
		x := d.Provider
		v := providerView{ID: x.GetId(), Name: x.GetName(), Type: x.GetType(), BaseURL: x.GetBaseUrl(), Enabled: x.GetEnabled(),
			APIKeySet: x.GetApiKeySet(), DefaultModel: c.defaultModelID(x), Models: []providerModelView{},
			References: references{EngineProfiles: x.GetBackendRefs()}}
		for _, m := range c.modelsOf(x.GetId()) {
			v.Models = append(v.Models, providerModelView{ModelID: m.GetModelId(), ContextWindow: contextWindowOf(m), Enabled: m.GetEnabled()})
		}
		return v
	case *agentrewire.CtlResource_Model:
		x := d.Model
		v := modelView{ID: x.GetId(), Provider: c.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, x.GetProviderId()),
			ModelID: x.GetModelId(), Name: x.GetName(), ContextWindow: contextWindowOf(x), MaxOutput: x.GetMaxOutput(),
			ImageInput: !x.GetTextOnly(),
			Enabled:    x.GetEnabled(), Default: x.GetIsDefault(), References: references{EngineProfiles: x.GetBackendRefs()}}
		if detail {
			v.Key = x.GetKey()
		}
		return v
	case *agentrewire.CtlResource_Engine:
		x := d.Engine
		v := engineView{ID: x.GetId(), Name: x.GetName(), Type: x.GetType(),
			Provider: c.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, x.GetProviderId()), Model: c.modelPath(x.GetModelId()),
			ReasoningEffort: x.GetReasoningEffort(), Env: x.GetEnv()}
		if cfg := strings.TrimSpace(x.GetConfigJson()); cfg != "" && json.Valid([]byte(cfg)) {
			v.Config = json.RawMessage(cfg)
		}
		return v
	case *agentrewire.CtlResource_Memory:
		return c.memoryView(d.Memory)
	case *agentrewire.CtlResource_App:
		return appViewOf(d.App)
	case *agentrewire.CtlResource_Automation:
		return c.automationView(d.Automation, detail)
	}
	return nil
}

// contextWindowOf 是这个模型此刻实际会用的上下文窗口;执行端没报这一项时退回用户填的那个。
func contextWindowOf(m *agentrewire.CtlModel) int64 {
	return cmp.Or(m.GetEffectiveContextWindow(), m.GetContextWindow())
}

// automationEnvView 是一个环境变量：密钥的值就是执行者交回的占位（get 里是 ********）。
type automationEnvView struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

// automationRunView 是一条运行记录摘要：状态、来源、时间、条目数与原因，另带会话。提示词不在
// 这里（spec「agrctl」：最近 5 条运行记录带原因、不带提示词）。
type automationRunView struct {
	Status         string `json:"status"`
	Trigger        string `json:"trigger,omitempty"`
	FiredAt        int64  `json:"firedAt"`
	DurationMs     int64  `json:"durationMs,omitempty"`
	Items          int32  `json:"items,omitempty"`
	Reason         string `json:"reason,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	SessionTitle   string `json:"sessionTitle,omitempty"`
}

// automationView 是一条自动化：列表给扫一眼的那几列，get 再补完整定义（脚本、环境变量、提示词）
// 与最近运行记录。引用一律写名字 / 路径而不是 id。
type automationView struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Enabled         bool   `json:"enabled"`
	Trigger         string `json:"trigger"`
	Agent           string `json:"agent"`
	ExecutionDevice string `json:"executionDevice"`
	ScheduleEnabled bool   `json:"scheduleEnabled"`
	Cron            string `json:"cron,omitempty"`
	Timezone        string `json:"timezone,omitempty"`
	WebhookEnabled  bool   `json:"webhookEnabled"`
	SourceEnabled   bool   `json:"sourceEnabled"`
	// 以下只在 get 里。
	Interpreter     string `json:"interpreter,omitempty"`
	InterpreterPath string `json:"interpreterPath,omitempty"`
	// Script / Prompt 用指针：空脚本与「没给」在定义里是两件事。
	Script         *string             `json:"script,omitempty"`
	Env            []automationEnvView `json:"env,omitempty"`
	Project        string              `json:"project,omitempty"`
	Engine         string              `json:"engine,omitempty"`
	Device         string              `json:"device,omitempty"`
	Provider       string              `json:"provider,omitempty"`
	Model          string              `json:"model,omitempty"`
	PermissionMode string              `json:"permissionMode,omitempty"`
	Prompt         *string             `json:"prompt,omitempty"`
	NextRunAt      int64               `json:"nextRunAt,omitempty"`
	LastCheckedAt  int64               `json:"lastCheckedAt,omitempty"`
	LastRunStatus  string              `json:"lastRunStatus,omitempty"`
	LastRunAt      int64               `json:"lastRunAt,omitempty"`
	RecentRuns     []automationRunView `json:"recentRuns,omitempty"`
}

// automationView 把文档写成 JSON 视图；detail（get）才带完整定义与运行记录。
func (c *catalog) automationView(x *agentrewire.CtlAutomation, detail bool) automationView {
	v := automationView{
		ID: x.GetId(), Name: x.GetName(), Enabled: x.GetEnabled(),
		Trigger:         automationTrigger(x),
		Agent:           c.path(agentrewire.CtlKind_CTL_KIND_AGENT, x.GetAgentId()),
		ExecutionDevice: automationDeviceName(x),
		ScheduleEnabled: x.GetScheduleEnabled(), Cron: x.GetCron(), Timezone: x.GetTimezone(),
		WebhookEnabled: x.GetWebhookEnabled(), SourceEnabled: x.GetSourceEnabled(),
		LastRunStatus: x.GetLastRunStatus(), LastRunAt: x.GetLastRunAt(),
	}
	if !detail {
		return v
	}
	v.Interpreter, v.InterpreterPath = x.GetInterpreter(), x.GetInterpreterPath()
	script, prompt := x.GetScript(), x.GetPrompt()
	v.Script, v.Prompt = &script, &prompt
	for _, e := range x.GetEnv() {
		v.Env = append(v.Env, automationEnvView{Key: e.GetKey(), Value: e.GetValue(), Secret: e.GetSecret()})
	}
	v.Project = c.path(agentrewire.CtlKind_CTL_KIND_PROJECT, x.GetProjectId())
	v.Engine = c.path(agentrewire.CtlKind_CTL_KIND_ENGINE, x.GetEngineId())
	v.Device = automationSessionDevice(x)
	v.Model = c.modelPath(x.GetModelId())
	v.Provider = c.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, x.GetProviderId())
	v.PermissionMode = x.GetPermissionMode()
	v.NextRunAt, v.LastCheckedAt = x.GetNextRunAt(), x.GetLastCheckedAt()
	for _, run := range x.GetRecentRuns() {
		v.RecentRuns = append(v.RecentRuns, automationRunView{
			Status: run.GetStatus(), Trigger: run.GetTrigger(), FiredAt: run.GetFiredAt(),
			DurationMs: run.GetDurationMs(), Items: run.GetItemCount(), Reason: run.GetReason(),
			ConversationID: run.GetConversationId(), SessionTitle: run.GetSessionTitle(),
		})
	}
	return v
}

// automationSessionDevice 是会话设备：空 = 按派发规则自动。
func automationSessionDevice(x *agentrewire.CtlAutomation) string {
	if x.GetDeviceName() != "" {
		return x.GetDeviceName()
	}
	if x.GetDevice() == "" {
		return "automatic"
	}
	return x.GetDevice()
}
