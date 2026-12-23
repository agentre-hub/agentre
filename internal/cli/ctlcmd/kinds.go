package ctlcmd

import (
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// kindSpec 描述一类资源在命令行上的样子：名字、写入 flag、删除 flag、列表过滤 flag。
type kindSpec struct {
	kind   agentrewire.CtlKind
	name   string   // 单数，用于 get/create/update/delete 与输出
	plural string   // list 用的复数
	short  []string // 短名，如 dept、proj
	// hierarchical 为 true：名字只在同级内唯一，可用 父/子 路径定位。
	hierarchical bool
	// createFlags / updateFlags 是写入 flag；它们的 field 进 CtlWriteRequest.fields。
	createFlags []*flagDef
	updateFlags []*flagDef
	// createRejects 只在 create 时解析，用来给出比「unknown flag」更具体的用法错误（不进 help）。
	createRejects []*flagDef
	// required 是 create 必须给出的 flag。
	required []string
	// createCheck 在 create 的 flag 读完之后再做一次与值无关的检查（自动化的提示词）。
	createCheck func(w *writeCtx) error
	// createDefaults 在 create 写入之前补上该资源的默认值。
	createDefaults func(w *writeCtx) error
	// deleteFlags 是 delete 接受的 flag（--cascade / --force）。
	deleteFlags []*flagDef
	// filters 是 list 的过滤 flag。
	filters []*flagDef
	// examples 进 help。
	examples []string
	// secrets 描述该资源的密钥 flag（help 用）。
	secretHelp string
	// notes 是 help 里该资源的规则说明（记忆的层与记录规则）。
	notes string
}

var (
	kindAgent      = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_AGENT, name: "agent", plural: "agents"}
	kindDepartment = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_DEPARTMENT, name: "department", plural: "departments", short: []string{"dept", "depts"}, hierarchical: true}
	kindProject    = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_PROJECT, name: "project", plural: "projects", short: []string{"proj", "projs"}, hierarchical: true}
	kindProvider   = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_PROVIDER, name: "provider", plural: "providers"}
	kindModel      = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_MODEL, name: "model", plural: "models"}
	kindEngine     = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_ENGINE, name: "engine", plural: "engines"}
	kindMemory     = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_MEMORY, name: "memory", plural: "memories"}
	kindApp        = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_APP, name: "app", plural: "apps"}
	kindAutomation = &kindSpec{kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION, name: "automation", plural: "automations"}

	allKinds = []*kindSpec{kindAgent, kindDepartment, kindProject, kindProvider, kindModel, kindEngine, kindMemory, kindApp, kindAutomation}
)

// lookupKind 接受单数、复数与短名。
func lookupKind(word string) *kindSpec {
	w := strings.ToLower(word)
	for _, k := range allKinds {
		if w == k.name || w == k.plural {
			return k
		}
		for _, s := range k.short {
			if w == s {
				return k
			}
		}
	}
	return nil
}

func kindNames() string {
	names := make([]string, 0, len(allKinds))
	for _, k := range allKinds {
		names = append(names, k.name)
	}
	return strings.Join(names, ", ")
}

func init() {
	initAgentFlags()
	initDepartmentFlags()
	initProjectFlags()
	initProviderFlags()
	initModelFlags()
	initEngineFlags()
	initMemoryFlags()
	initAppFlags()
	initAutomationFlags()
}

// strField 生成一个写字符串字段的 flag。
func strField(name, value, field, usage string, set func(w *writeCtx, v string)) *flagDef {
	return &flagDef{name: name, value: value, field: field, usage: usage, apply: func(w *writeCtx, v string) error {
		set(w, v)
		return nil
	}}
}

// refField 生成一个按名字或 id 引用其它资源的 flag；空值表示清空引用。
func refField(name string, target *kindSpec, field, usage string, set func(w *writeCtx, id int64)) *flagDef {
	return &flagDef{name: name, value: "<" + target.name + ">", field: field, usage: usage, apply: func(w *writeCtx, v string) error {
		id, err := w.ref(target, v)
		if err != nil {
			return err
		}
		set(w, id)
		return nil
	}}
}

// boolField 生成一个把布尔字段置为 val 的开关 flag（--enable / --disable 这类）。
func boolField(name, field, usage string, val bool, set func(w *writeCtx, v bool)) *flagDef {
	return &flagDef{name: name, field: field, usage: usage, apply: func(w *writeCtx, v string) error {
		set(w, (v == "true") == val)
		return nil
	}}
}

func initAgentFlags() {
	a := func(w *writeCtx) *agentrewire.CtlAgent { return w.doc.GetAgent() }
	common := []*flagDef{
		strField("name", "<name>", "name", "agent name (unique)", func(w *writeCtx, v string) { a(w).Name = v }),
		strField("description", "<text>", "description", "what the agent does", func(w *writeCtx, v string) { a(w).Description = v }),
		refField("department", kindDepartment, "departmentId", "department (name, path or id; empty = none)", func(w *writeCtx, id int64) { a(w).DepartmentId = id }),
		boolField("pinned", "pinned", "pin in the sidebar (--pinned=false to unpin)", true, func(w *writeCtx, v bool) { a(w).Pinned = v }),
		strField("color", "<color>", "avatarColor", "avatar color", func(w *writeCtx, v string) { a(w).AvatarColor = v }),
		strField("icon", "<icon>", "avatarIcon", "avatar icon", func(w *writeCtx, v string) { a(w).AvatarIcon = v }),
	}
	// 模型与力度覆盖只在 update：新成员的生效引擎配置要等它落进部门之后才定。
	kindAgent.createFlags = common
	kindAgent.updateFlags = append(append([]*flagDef{}, common...), memberOverrideFlags()...)
	kindAgent.required = []string{"name"}
	kindAgent.notes = memberOverrideNotes
	kindAgent.filters = []*flagDef{{name: "department", value: "<department>", usage: "only agents of this department"}}
	kindAgent.examples = []string{
		"agrctl create agent --name reviewer --department 研发部 --description \"reviews diffs\"",
		"agrctl update agent reviewer --department 质量部",
		"agrctl update agent reviewer --model openai/gpt-5.1-mini --effort high",
		"agrctl update agent architect --cli-model opus --effort follow",
		"agrctl delete agent reviewer",
	}
}

func initDepartmentFlags() {
	d := func(w *writeCtx) *agentrewire.CtlDepartment { return w.doc.GetDepartment() }
	common := []*flagDef{
		strField("name", "<name>", "name", "department name (unique among siblings)", func(w *writeCtx, v string) { d(w).Name = v }),
		strField("description", "<text>", "description", "description", func(w *writeCtx, v string) { d(w).Description = v }),
		strField("icon", "<icon>", "icon", "icon", func(w *writeCtx, v string) { d(w).Icon = v }),
		strField("color", "<color>", "accentColor", "accent color: agent-1 … agent-16, or neutral", func(w *writeCtx, v string) { d(w).AccentColor = v }),
		refField("parent", kindDepartment, "parentId", "parent department (empty = top level)", func(w *writeCtx, id int64) { d(w).ParentId = id }),
		refField("lead", kindAgent, "leadAgentId", "lead agent (empty = none)", func(w *writeCtx, id int64) { d(w).LeadAgentId = id }),
	}
	kindDepartment.createFlags, kindDepartment.updateFlags = common, common
	kindDepartment.required = []string{"name"}
	kindDepartment.deleteFlags = []*flagDef{{name: "cascade", usage: "also delete sub-departments and their agents (default: move them up to the parent)"}}
	kindDepartment.examples = []string{
		"agrctl create department --name 研发部 --parent 总部 --lead architect",
		"agrctl update department 总部/研发部 --color agent-3",
		"agrctl delete department 临时小组 --cascade",
	}
}

func initProjectFlags() {
	p := func(w *writeCtx) *agentrewire.CtlProject { return w.doc.GetProject() }
	common := []*flagDef{
		strField("name", "<name>", "name", "project name (unique among siblings)", func(w *writeCtx, v string) { p(w).Name = v }),
		strField("description", "<text>", "description", "description", func(w *writeCtx, v string) { p(w).Description = v }),
		strField("icon", "<icon>", "icon", "icon", func(w *writeCtx, v string) { p(w).Icon = v }),
		strField("color", "<color>", "color", "color: agent-1 … agent-16, or neutral", func(w *writeCtx, v string) { p(w).Color = v }),
		strField("path", "<dir>", "path", "directory on the executor's machine", func(w *writeCtx, v string) { p(w).Path = v }),
		refField("parent", kindProject, "parentId", "parent project (empty = top level)", func(w *writeCtx, id int64) { p(w).ParentId = id }),
	}
	addMemberCreate := &flagDef{name: "add-member", value: "<agent>", field: "memberAgentIds", repeat: true, usage: "add a member agent; repeatable",
		apply: func(w *writeCtx, v string) error {
			id, err := w.memberRef(kindAgent, v)
			if err == nil {
				p(w).MemberAgentIds = append(p(w).MemberAgentIds, id)
			}
			return err
		}}
	addMemberUpdate := &flagDef{name: "add-member", value: "<agent>", repeat: true, usage: "add a member agent; repeatable",
		apply: func(w *writeCtx, v string) error {
			id, err := w.memberRef(kindAgent, v)
			if err == nil {
				w.req.AddMemberAgentIds = append(w.req.AddMemberAgentIds, id)
			}
			return err
		}}
	removeMember := &flagDef{name: "remove-member", value: "<agent>", repeat: true, usage: "remove a member agent; repeatable",
		apply: func(w *writeCtx, v string) error {
			id, err := w.memberRef(kindAgent, v)
			if err == nil {
				w.req.RemoveMemberAgentIds = append(w.req.RemoveMemberAgentIds, id)
			}
			return err
		}}
	kindProject.createFlags = append(append([]*flagDef{}, common...), addMemberCreate)
	kindProject.updateFlags = append(append([]*flagDef{}, common...), addMemberUpdate, removeMember)
	kindProject.required = []string{"name"}
	kindProject.filters = []*flagDef{{name: "parent", value: "<project>", usage: "only direct children of this project"}}
	kindProject.examples = []string{
		"agrctl create project --name docs --parent agentre --path ~/Code/agentre/docs",
		"agrctl update project agentre --add-member reviewer --color agent-3",
		"agrctl delete project agentre/docs",
	}
}

func initProviderFlags() {
	p := func(w *writeCtx) *agentrewire.CtlProvider { return w.doc.GetProvider() }
	common := []*flagDef{
		strField("name", "<name>", "name", "provider name (unique)", func(w *writeCtx, v string) { p(w).Name = v }),
		strField("base-url", "<url>", "baseUrl", "API base URL", func(w *writeCtx, v string) { p(w).BaseUrl = v }),
		// API key 不能置空（spec「Executors」）；不写这个 flag 才是保留原值。
		{name: "api-key", secret: true, notEmpty: true, field: "apiKey", usage: "API key (secret, see below)",
			apply: func(w *writeCtx, v string) error {
				p(w).ApiKey = v
				return nil
			}},
		boolField("enable", "enabled", "enable the provider", true, func(w *writeCtx, v bool) { p(w).Enabled = v }),
		boolField("disable", "enabled", "disable the provider", false, func(w *writeCtx, v bool) { p(w).Enabled = v }),
	}
	defaultModel := &flagDef{name: "default-model", value: "<model id>", field: "defaultModelKey", usage: "default model, by its model id under this provider (or its numeric id)",
		apply: func(w *writeCtx, v string) error {
			key, err := w.providerModelKey(v)
			if err == nil {
				p(w).DefaultModelKey = key
			}
			return err
		}}
	typeFlag := strField("type", "<type>", "type", "anthropic | openai-chat | openai-response | gemini (create only)", func(w *writeCtx, v string) { p(w).Type = v })
	// 新供应商还没有模型，创建时不能启用；--enable 只留给 update。--disable 继续接受，
	// 新供应商本来就是停用的。
	createFlags := make([]*flagDef, 0, len(common))
	for _, d := range common {
		if d.name == "enable" {
			kindProvider.createRejects = []*flagDef{d}
			continue
		}
		createFlags = append(createFlags, d)
	}
	kindProvider.createFlags = append([]*flagDef{typeFlag}, createFlags...)
	kindProvider.updateFlags = append(append([]*flagDef{}, common...), defaultModel)
	kindProvider.required = []string{"name", "type"}
	kindProvider.deleteFlags = []*flagDef{forceFlag("provider")}
	kindProvider.secretHelp = "--api-key        bare: typed in without echo (needs a terminal).\n" +
		"                 --api-key=<value> also works, but the key stays in your shell history."
	kindProvider.examples = []string{
		"agrctl create provider --type openai-chat --name openrouter --base-url https://openrouter.ai/api/v1 --api-key",
		"agrctl update provider openrouter --api-key",
		"agrctl delete provider openrouter --force",
	}
}

func forceFlag(what string) *flagDef {
	return &flagDef{name: "force", usage: "delete even though backends still reference this " + what}
}

func initModelFlags() {
	m := func(w *writeCtx) *agentrewire.CtlModel { return w.doc.GetModel() }
	common := []*flagDef{
		strField("model-id", "<id>", "modelId", "model id sent to the API; locates the model as <provider>/<model id>", func(w *writeCtx, v string) { m(w).ModelId = v }),
		strField("name", "<name>", "name", "display name", func(w *writeCtx, v string) { m(w).Name = v }),
		intField("context-window", "contextWindow", "context window in tokens (0 = follow the model catalog)", func(w *writeCtx, v int64) { m(w).ContextWindow = v }),
		intField("max-output", "maxOutput", "max output tokens", func(w *writeCtx, v int64) { m(w).MaxOutput = v }),
		boolField("enable", "enabled", "enable the model", true, func(w *writeCtx, v bool) { m(w).Enabled = v }),
		boolField("disable", "enabled", "disable the model", false, func(w *writeCtx, v bool) { m(w).Enabled = v }),
		boolField("default", "isDefault", "make it the provider's default model", true, func(w *writeCtx, v bool) { m(w).IsDefault = v }),
		// 能力存成「仅文本」：缺省 / 没写这个 flag 都是支持图片（既有模型的行为不变）。
		boolField("image-input", "textOnly", "the model accepts image input (the default)", true, func(w *writeCtx, v bool) { m(w).TextOnly = !v }),
		boolField("text-only", "textOnly", "the model accepts text only, no images", true, func(w *writeCtx, v bool) { m(w).TextOnly = v }),
	}
	providerFlag := refField("provider", kindProvider, "providerId", "owning provider (create only)", func(w *writeCtx, id int64) { m(w).ProviderId = id })
	kindModel.createFlags = append([]*flagDef{providerFlag}, common...)
	kindModel.updateFlags = common
	kindModel.required = []string{"provider", "model-id"}
	kindModel.deleteFlags = []*flagDef{forceFlag("model")}
	kindModel.filters = []*flagDef{{name: "provider", value: "<provider>", usage: "only models of this provider"}}
	kindModel.examples = []string{
		"agrctl create model --provider openrouter --model-id qwen/qwen3-coder",
		"agrctl update model openrouter/qwen/qwen3-coder --default",
		"agrctl delete model openrouter/qwen/qwen3-coder",
	}
}

func intField(name, field, usage string, set func(w *writeCtx, v int64)) *flagDef {
	return &flagDef{name: name, value: "<n>", field: field, usage: usage, apply: func(w *writeCtx, v string) error {
		n, err := parseInt(v)
		if err != nil {
			return usageErrorf("--%s: %v", name, err)
		}
		set(w, n)
		return nil
	}}
}

func initAutomationFlags() {
	a := func(w *writeCtx) *agentrewire.CtlAutomation { return w.doc.GetAutomation() }
	// --cron 同时打开定时：写了表达式却还留着「定时关闭」几乎不会是本意。
	cron := &flagDef{name: "cron", value: "<expr>", field: "cron",
		usage: "5-field cron expression; also turns the schedule on",
		apply: func(w *writeCtx, v string) error {
			if strings.TrimSpace(v) == "" {
				return usageErrorf("--cron cannot be empty (use --no-schedule to turn the schedule off)")
			}
			a(w).Cron, a(w).ScheduleEnabled = v, true
			return w.claim("scheduleEnabled", "cron")
		}}
	scriptFile := &flagDef{name: "script-file", value: "<path>", field: "script",
		usage: "data-source script from a file (- = stdin); also turns the data source on",
		apply: func(w *writeCtx, v string) error {
			raw, err := w.readInput("script-file", v)
			if err != nil {
				return err
			}
			a(w).Script, a(w).SourceEnabled = string(raw), true
			if err := w.claim("sourceEnabled", "script-file"); err != nil {
				return err
			}
			// 打开数据源却没说用什么解释器且目标原来也没有解释器时按界面的默认来（bash）：
			// 否则服务层会因为「启用了数据源却没有解释器」拒绝，报错还看不出是哪一步；
			// 目标已有解释器（如 python）时保留原值，不悄悄改回 bash。
			if w.requested["interpreter"] || strings.TrimSpace(w.target.GetAutomation().GetInterpreter()) != "" {
				return nil
			}
			a(w).Interpreter = defaultInterpreter
			return w.claim("interpreter", "script-file")
		}}
	promptFile := &flagDef{name: "prompt-file", value: "<path>", field: "prompt",
		usage: "same as --prompt, read from a file (- = stdin)",
		apply: func(w *writeCtx, v string) error {
			raw, err := w.readInput("prompt-file", v)
			if err != nil {
				return err
			}
			a(w).Prompt = string(raw)
			return nil
		}}
	// deviceFlag 生成 --exec-device / --device：写法一样，落到的字段不同。值原样交上去——名字
	// 对哪台设备由执行者按它手里的设备清单解析（第一台新设备也要能写进去），不认识的写法在那
	// 里就是 422。
	deviceFlag := func(name, field, usage string, set func(a *agentrewire.CtlAutomation, ref string)) *flagDef {
		return &flagDef{name: name, value: "<device>", field: field, usage: usage,
			apply: func(w *writeCtx, v string) error {
				set(a(w), strings.TrimSpace(v))
				return nil
			}}
	}
	common := []*flagDef{
		strField("name", "<name>", "name", "automation name (unique)", func(w *writeCtx, v string) { a(w).Name = v }),
		boolField("enable", "enabled", "enable the automation (new automations are enabled already)", true,
			func(w *writeCtx, v bool) { a(w).Enabled = v }),
		boolField("disable", "enabled", "disable the automation", false, func(w *writeCtx, v bool) { a(w).Enabled = v }),
		deviceFlag("exec-device", "executionDevice",
			"the device that runs it (name, full fingerprint, or local = this desktop; empty = this desktop)",
			func(x *agentrewire.CtlAutomation, ref string) { x.ExecutionDevice = ref }),
		cron,
		boolField("no-schedule", "scheduleEnabled", "turn the schedule off", false,
			func(w *writeCtx, v bool) { a(w).ScheduleEnabled = v }),
		strField("timezone", "<zone>", "timezone", "IANA timezone the cron is read in (default: this computer's time zone; Asia/Shanghai if it has none)",
			func(w *writeCtx, v string) { a(w).Timezone = v }),
		scriptFile,
		boolField("no-source", "sourceEnabled", "turn the data source off (the agent is then called on every trigger)", false,
			func(w *writeCtx, v bool) { a(w).SourceEnabled = v }),
		strField("interpreter", "<name>", "interpreter", "data-source interpreter: "+interpreterKeys+"; default bash",
			func(w *writeCtx, v string) { a(w).Interpreter = v }),
		strField("interpreter-path", "<path>", "interpreterPath", "interpreter binary path (empty = the default one)",
			func(w *writeCtx, v string) { a(w).InterpreterPath = v }),
		{name: "env", value: "KEY=VALUE", repeat: true,
			usage: "plain environment variable for the script; repeatable",
			apply: func(w *writeCtx, v string) error {
				key, value, ok := strings.Cut(v, "=")
				if !ok || strings.TrimSpace(key) == "" {
					return usageErrorf("--env wants KEY=VALUE, got %q", v)
				}
				return w.setAutomationEnv(key, value, false)
			}},
		{name: "secret-env", value: "<KEY>", repeat: true,
			usage: "secret environment variable; the value is typed in without echo (needs a terminal)",
			apply: func(w *writeCtx, v string) error {
				key := strings.TrimSpace(v)
				switch {
				case key == "":
					return usageErrorf("--secret-env wants a variable name")
				case strings.ContainsRune(key, '='):
					return usageErrorf("--secret-env takes the variable name only: the value is read from the terminal, never from the command line")
				case !w.s.stdinIsTTY:
					return needsTTY("secret-env")
				}
				value, err := w.s.readSecret("Value for " + key + " (input hidden): ")
				if err != nil {
					return fmt.Errorf("read --secret-env %s: %w", key, err)
				}
				if strings.TrimSpace(value) == "" {
					return usageErrorf("--secret-env %s: no value entered", key)
				}
				return w.setAutomationEnv(key, value, true)
			}},
		{name: "unset-env", value: "<KEY>", repeat: true,
			usage: "remove an environment variable; repeatable",
			apply: func(w *writeCtx, v string) error { return w.unsetAutomationEnv(v) }},
		refField("project", kindProject, "projectId", "project the session runs in (empty = none)",
			func(w *writeCtx, id int64) { a(w).ProjectId = id }),
		refField("agent", kindAgent, "agentId", "agent to call (required)",
			func(w *writeCtx, id int64) { a(w).AgentId = id }),
		refField("engine", kindEngine, "engineId", "engine profile (empty = the agent's own)",
			func(w *writeCtx, id int64) { a(w).EngineId = id }),
		deviceFlag("device", "device",
			"device the session runs on (name, fingerprint, or local; empty = the dispatch rule picks)",
			func(x *agentrewire.CtlAutomation, ref string) { x.Device = ref }),
		{name: "model", value: "<model>", field: "modelId",
			usage: "model: <provider>/<model id> or a numeric id (empty or follow = follow the engine profile)",
			apply: func(w *writeCtx, v string) error {
				if v = strings.TrimSpace(v); v == "" || v == "follow" {
					a(w).ModelId, a(w).ProviderId = 0, 0
					return w.claim("providerId", "model")
				}
				it, err := w.cat.locate(kindModel, v)
				if err != nil {
					return err
				}
				a(w).ModelId, a(w).ProviderId = docOf(it).id, it.GetModel().GetProviderId()
				return w.claim("providerId", "model")
			}},
		strField("permission-mode", "<mode>", "permissionMode",
			"permission mode: default | acceptEdits | plan | bypassPermissions (empty = the engine profile's default)",
			func(w *writeCtx, v string) { a(w).PermissionMode = v }),
		strField("prompt", "<text>", "prompt",
			"prompt sent to the agent; {{items}}, {{itemCount}} and {{date}} are substituted",
			func(w *writeCtx, v string) { a(w).Prompt = v }),
		promptFile,
	}
	kindAutomation.createFlags, kindAutomation.updateFlags = common, common
	kindAutomation.required = []string{"name", "agent"}
	kindAutomation.createCheck = automationCreateCheck
	kindAutomation.createDefaults = automationCreateDefaults
	kindAutomation.notes = automationNotes
	kindAutomation.secretHelp = "--secret-env     naked: the value of that variable is typed in without echo (needs a terminal).\n" +
		"                 A secret value never goes on the command line; get prints it as the\n" +
		"                 placeholder ******** and the approval card shows ***."
	kindAutomation.examples = []string{
		"agrctl create automation --name 每早审查 --agent reviewer --cron '0 9 * * 1-5' --prompt '审一遍待我审查的 PR：{{items}}'",
		"agrctl update automation 每早审查 --script-file ./scan.sh --interpreter python --env BRANCH=main",
		"agrctl update automation 每早审查 --secret-env GITHUB_TOKEN --unset-env OLD_TOKEN",
		"agrctl update automation 每早审查 --model anthropic/claude-opus-5 --permission-mode plan",
		"agrctl delete automation 每早审查",
	}
}

// automationNotes 是 help 里自动化的规则说明。
const automationNotes = `An automation calls an agent in a new session when its schedule or a webhook fires, or when it
is run by hand: project + agent + engine profile + device + model are the same execution choice
a task card makes (empty = follow). With a data source, the script runs first and the agent is
called only when there are new items. Only its execution device runs it; that is this desktop
unless --exec-device says otherwise, and there an account login is needed.
--cron turns the schedule on, --script-file turns the data source on, --no-schedule and
--no-source turn them off. New automations are enabled unless --disable is given.
--script-file defaults the interpreter to bash (what the editor picks) unless --interpreter says
otherwise; --interpreter takes bash, sh, node, python, pwsh, powershell or cmd.
Without --timezone a new schedule is read in this computer's IANA time zone, or in Asia/Shanghai
when the machine has none.
--exec-device / --device take a device name, a full fingerprint, or local (this desktop). The
executor resolves a name against the devices it can see (this desktop, the account's desktops,
paired agentreds); an unknown or ambiguous name is a usage error (exit 2) listing them.
The webhook switch and its address are managed in the automation editor (the Agentre desktop
or the web console), not by agrctl: writing webhookEnabled is an error.
get automation also prints the last 5 runs (status, reason, and the session) — never the prompts.`
