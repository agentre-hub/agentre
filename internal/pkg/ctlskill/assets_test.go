package ctlskill

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestAssets_ManifestsMatchConstants 守卫：嵌入的两份清单是合法 JSON，且其中的名字
// 与注册用的 Go 常量同源——名字漂了，`claude plugin list` 就报不出 agentre@agentre。
func TestAssets_ManifestsMatchConstants(t *testing.T) {
	if PluginID != "agentre@agentre" {
		t.Fatalf("PluginID = %q, want %q", PluginID, "agentre@agentre")
	}
	if LegacyPluginID != "agrctl@agentre" {
		t.Fatalf("LegacyPluginID = %q, want %q", LegacyPluginID, "agrctl@agentre")
	}
	var plugin struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(assetPluginJSON()), &plugin); err != nil {
		t.Fatalf("plugin.json is not valid JSON: %v", err)
	}
	if plugin.Name != pluginName {
		t.Fatalf("plugin.json name = %q, want %q", plugin.Name, pluginName)
	}
	if plugin.Version != versionPlaceholder {
		t.Fatalf("plugin.json version = %q, want the %q placeholder", plugin.Version, versionPlaceholder)
	}

	var marketplace struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name    string `json:"name"`
			Source  string `json:"source"`
			Version string `json:"version"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal([]byte(assetMarketplaceJSON()), &marketplace); err != nil {
		t.Fatalf("marketplace.json is not valid JSON: %v", err)
	}
	if marketplace.Name != marketplaceName {
		t.Fatalf("marketplace.json name = %q, want %q", marketplace.Name, marketplaceName)
	}
	if len(marketplace.Plugins) != 1 {
		t.Fatalf("marketplace.json declares %d plugins, want exactly 1", len(marketplace.Plugins))
	}
	if marketplace.Plugins[0].Name != pluginName {
		t.Fatalf("marketplace plugin name = %q, want %q", marketplace.Plugins[0].Name, pluginName)
	}
	if want := "./" + pluginName; marketplace.Plugins[0].Source != want {
		t.Fatalf("marketplace plugin source = %q, want %q", marketplace.Plugins[0].Source, want)
	}
}

// TestAssets_RenderSubstitutesEveryPlaceholder 守卫：占位符存在于源文件、且渲染后不残留。
func TestAssets_RenderSubstitutesEveryPlaceholder(t *testing.T) {
	sources := map[string]string{
		"plugin.json":      assetPluginJSON(),
		"marketplace.json": assetMarketplaceJSON(),
		"SKILL.md":         assetSkillMD(),
		"commands.md":      assetCommandsMD(),
	}
	if !strings.Contains(sources["SKILL.md"], agrctlPlaceholder) {
		t.Fatalf("SKILL.md carries no %s placeholder", agrctlPlaceholder)
	}
	if !strings.Contains(sources["commands.md"], agrctlPlaceholder) {
		t.Fatalf("commands.md carries no %s placeholder", agrctlPlaceholder)
	}
	for name, source := range sources {
		rendered := render(source, "/data/bin/agrctl", "v9")
		if strings.Contains(rendered, "{{") {
			t.Fatalf("%s still carries a placeholder after render:\n%s", name, rendered)
		}
	}
	skill := render(sources["SKILL.md"], "/data/bin/agrctl", "v9")
	if !strings.Contains(skill, "/data/bin/agrctl") {
		t.Fatalf("rendered SKILL.md lost the agrctl path:\n%s", skill)
	}
}

// 新建供应商还没有模型：技能文档必须说明 create 不能带 --enable，以及下一步命令。
func TestAssets_CreateProviderCannotEnable(t *testing.T) {
	commands := assetCommandsMD()
	for _, want := range []string{"`create provider` always creates it disabled", "`update provider <name> --enable`"} {
		if !strings.Contains(commands, want) {
			t.Fatalf("commands.md does not document %q", want)
		}
	}
}

// TestAssets_SkillDocumentsTheContract 守卫 spec「SKILL.md 的行为承诺」一节。
func TestAssets_SkillDocumentsTheContract(t *testing.T) {
	skill := assetSkillMD() + assetCommandsMD()
	for _, want := range []string{
		"list <resource>", "help <resource>", "send --agent",
		"--agent", "--agent-id", "--project", "--wait", "--isolated",
		"control endpoint not found — is the desktop app running?",
	} {
		if !strings.Contains(skill, want) {
			t.Fatalf("skill content does not document %q", want)
		}
	}
}

// TestAssets_SkillLeaksNoCredential 守卫：技能里既不出现凭据也不出现端点 URL，
// 两者都由 agrctl 自己从握手文件解析。
func TestAssets_SkillLeaksNoCredential(t *testing.T) {
	for name, source := range map[string]string{"SKILL.md": assetSkillMD(), "commands.md": assetCommandsMD()} {
		lower := strings.ToLower(source)
		for _, banned := range []string{"token", "http://", "https://", "localhost:", "127.0.0.1"} {
			if strings.Contains(lower, banned) {
				t.Fatalf("%s mentions %q; credentials and endpoints must stay out of the skill", name, banned)
			}
		}
	}
}

// TestAssets_SkillAdvisesBackgroundShellForLongWait：前台 shell 调用有超时，长任务的
// send --wait 要改用后台 shell 执行；两份技能文档都要说到。
func TestAssets_SkillAdvisesBackgroundShellForLongWait(t *testing.T) {
	for name, source := range map[string]string{"SKILL.md": assetSkillMD(), "commands.md": assetCommandsMD()} {
		if !strings.Contains(source, "as a background shell command") {
			t.Fatalf("%s does not advise a background shell command for a long --wait", name)
		}
	}
}

// 同名设备：`--device` 的名字对上多台时列出手指让用户改用指纹，技能文档说清这一点。
func TestAssets_DeviceNameSharedByMoreThanOneDevice(t *testing.T) {
	for name, source := range map[string]string{"SKILL.md": assetSkillMD(), "commands.md": assetCommandsMD()} {
		if !strings.Contains(source, "shared by more than one device") {
			t.Fatalf("%s does not describe a device name shared by more than one device", name)
		}
		if !strings.Contains(source, "fingerprint") {
			t.Fatalf("%s does not say to use a fingerprint", name)
		}
	}
}

// TestAssets_SkillSaysOneSendPerShellCommand：会话里一条 shell 命令只有第一个 send 出子代理卡，
// 两份技能文档都要提醒一条命令只放一个 send，--session 续写没有卡。
func TestAssets_SkillSaysOneSendPerShellCommand(t *testing.T) {
	for name, source := range map[string]string{"SKILL.md": assetSkillMD(), "commands.md": assetCommandsMD()} {
		flat := strings.Join(strings.Fields(source), " ")
		for _, want := range []string{
			"as a subagent card",
			"only the first `send` in one shell command gets a card",
			"one send per shell command",
			"`--session` continuation gets no card",
		} {
			if !strings.Contains(flat, want) {
				t.Fatalf("%s does not say %q", name, want)
			}
		}
	}
}

// TestAssets_SkillDocumentsMemberModelOverrides 守卫 spec 2026-12-10「agrctl」：update agent
// 的三个覆盖参数（含 follow / provider-default / cli-default）、它们的用法错误，以及 get agent
// 里模型与力度的来源标记，都写进了技能。
func TestAssets_SkillDocumentsMemberModelOverrides(t *testing.T) {
	skill := strings.Join(strings.Fields(assetSkillMD()), " ")
	for _, want := range []string{
		"`--model <model id | provider-default | follow>`",
		"`--cli-model <model | cli-default | follow>`",
		"`--effort <low|medium|high|xhigh|max|follow>`",
		"`follow` clears the override",
	} {
		if !strings.Contains(skill, want) {
			t.Fatalf("SKILL.md does not document %q", want)
		}
	}
	commands := strings.Join(strings.Fields(assetCommandsMD()), " ")
	// 解释器的取值只有注册表里那几个：python3 / zsh 都不是，文档里出现会让人写出跑不了的脚本。
	for _, banned := range []string{"python3", "zsh"} {
		if strings.Contains(skill, banned) || strings.Contains(commands, banned) {
			t.Fatalf("the skill mentions %q, which is not an interpreter key", banned)
		}
	}
	for _, want := range []string{
		"update agent reviewer --model openai/gpt-5.1-mini --effort high",
		"update agent coder --cli-model sonnet",
		"update agent reviewer --model follow --effort follow",
		"`--model` with `--cli-model`",
		"usage error (exit `2`)",
		"`source` is `member`",
		"`engine`",
		"`not-applicable`",
		"`member (target unavailable)`",
		"`follow` always works and clears the override",
	} {
		if !strings.Contains(commands, want) {
			t.Fatalf("commands.md does not document %q", want)
		}
	}
}

// TestAssets_SkillDocumentsTheResolvedCLIDefault 守卫 V33（spec 2026-12-10 :116）：get agent 对
// 跟随 CLI 默认的成员写出实际型号（标 `(CLI default)`），解析不出时写 CLI default 与原因。
func TestAssets_SkillDocumentsTheResolvedCLIDefault(t *testing.T) {
	commands := strings.Join(strings.Fields(assetCommandsMD()), " ")
	for _, want := range []string{
		"marked `(CLI default)`",
		"`CLI default (model not resolved: <reason>)`",
	} {
		if !strings.Contains(commands, want) {
			t.Fatalf("commands.md does not document %q", want)
		}
	}
}

// TestAssets_SkillDocumentsReviews 守卫审阅命令、无代码交付、完成清单、附件与 --ready 的技能说明。
func TestAssets_SkillDocumentsReviews(t *testing.T) {
	skill := strings.Join(strings.Fields(assetSkillMD()), " ")
	for _, want := range []string{
		"## Reviews",
		"`create review`",
		"`--no-code`",
		"`--checklist`",
		"`--attach`",
		"`--reply`",
		"`--ready`",
		"`get attachment <id> -o <path|->`",
	} {
		if !strings.Contains(skill, want) {
			t.Fatalf("SKILL.md does not document %q", want)
		}
	}
	commands := strings.Join(strings.Fields(assetCommandsMD()), " ")
	for _, want := range []string{
		"## Reviews",
		"list reviews",
		"get review",
		"get attachment",
		"create review",
		"update review",
		"--ready",
	} {
		if !strings.Contains(commands, want) {
			t.Fatalf("commands.md does not document %q", want)
		}
	}
}

// TestAssets_SkillDocumentsAutomations 守卫 spec 2026-12-10「agrctl」：automation 资源的
// 增删改查、触发摘要与设备列、密钥环境变量只在终端里取值、Webhook 只在界面管理，都写进了技能。
func TestAssets_SkillDocumentsAutomations(t *testing.T) {
	skill := strings.Join(strings.Fields(assetSkillMD()), " ")
	for _, want := range []string{
		"`list automations`",
		"get automation <name|id>",
		"create automation --name",
		"`--secret-env KEY`",
		"managed in the automation editor",
		"written in double braces",
		"`--interpreter` takes `bash`, `sh`, `node`, `python`, `pwsh`, `powershell` or `cmd`",
		"`--script-file` defaults it to `bash`",
	} {
		if !strings.Contains(skill, want) {
			t.Fatalf("SKILL.md does not document %q", want)
		}
	}
	commands := strings.Join(strings.Fields(assetCommandsMD()), " ")
	// 解释器的取值只有注册表里那几个：python3 / zsh 都不是，文档里出现会让人写出跑不了的脚本。
	for _, banned := range []string{"python3", "zsh"} {
		if strings.Contains(skill, banned) || strings.Contains(commands, banned) {
			t.Fatalf("the skill mentions %q, which is not an interpreter key", banned)
		}
	}
	for _, want := range []string{
		"| `automation` | id or name (unique) |",
		"`ID`, `NAME`, `ENABLED`, `TRIGGER`, `AGENT`, `DEVICE`, `LAST RUN`",
		"`this device` when it is the machine you are on",
		"the last 5 runs, which carry the reason but never the prompt",
		"a new automation is enabled unless `--disable` is given",
		"There is no `--secret-env KEY=VALUE` form",
		"`--interpreter` takes `bash`, `sh`, `node`, `python`, `pwsh`, `powershell` or `cmd`",
		"`--script-file` defaults it to `bash`",
		"this computer's IANA time zone",
		"an unknown or ambiguous name is a usage error",
		"writing `webhookEnabled` fails with a message saying so",
	} {
		if !strings.Contains(commands, want) {
			t.Fatalf("commands.md does not document %q", want)
		}
	}
}

// TestAssets_VisualizeSkillMatchesFinalPrompt 守卫：agentre-visualize 技能的 name、description、
// 大小上限（≤ 6 KB）与卡片写法，并检查 AGENTRE_UI 标记且不再残留旧 HTML 语法。
func TestAssets_VisualizeSkillMatchesFinalPrompt(t *testing.T) {
	got := assetVisualizeSkillMD(false)
	wantFrontmatter := strings.Join([]string{
		"---",
		"name: agentre-visualize",
		`description: "Answer format for Agentre chat: how to put an interactive card inside a reply. Load this BEFORE writing the answer whenever the user asks to compare options, estimate cost/capacity/loan/time, judge whether a change pays off, look at a series of numbers for a trend or anomaly, break down a bill, recap an incident or schedule as a timeline, explain how states or steps evolve, or needs to fill in or choose several things before you continue - even if they did not ask for a chart, form or card. Skip for one-line answers, translation, code edits, debugging and command execution."`,
		"---",
	}, "\n")
	if !strings.HasPrefix(got, wantFrontmatter) {
		t.Fatalf("agentre-visualize SKILL.md frontmatter mismatch:\ngot:\n%s", got)
	}
	if len(got) > 6*1024 {
		t.Fatalf("agentre-visualize SKILL.md is %d bytes, want <= 6144", len(got))
	}
	for _, want := range []string{
		"AGENTRE_UI",
		"<card",
		"<slider",
		"<calc",
		"<when",
		"<steps",
		"<tabs",
		"<checklist",
		"<rating",
		"<carousel",
		"<collage",
		`layout="grid"`,
		`mode="range"`,
		"<flashcards",
		"paged",
		"value-sub",
		"value-tone",
		"controls",
		"badge-tone",
		"agentre-app",
		"纯展示",
		"连写",
		// 卡片库的 && || 只得真/假、不返回原值；不写明时 agent 会照 JS 写 (x||10) 兜底，结果恒为 1×…
		"`&& || !`（得真/假）",
		"密码",
		"500",
		"200",
		"结论由算式从原始数据算出",
		"示例",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("agentre-visualize SKILL.md missing %q", want)
		}
	}
	for _, banned := range []string{"```agentre-ui", "<ui-chart", "ui.sendMessage"} {
		if strings.Contains(got, banned) {
			t.Fatalf("agentre-visualize SKILL.md still contains legacy HTML syntax %q", banned)
		}
	}
}

// TestAssets_AppSkillFrontmatterAndBody 守卫：agentre-app 技能保留验证通过的 name 与 description，
// 正文涵盖程序应用与单文件网页应用的 app.json 必填字段、PORT、AGENTRE_APP_DATA、30 秒启动时限、
// config、usesAgents 与 agrctl send --agent … --wait。
func TestAssets_AppSkillFrontmatterAndBody(t *testing.T) {
	got := assetAppSkillMD()
	wantFrontmatter := strings.Join([]string{
		"---",
		"name: agentre-app",
		`description: "Build a small program or web page that keeps running on the user's device and register it as an app in Agentre. Use when the user wants a tool to open again later, something that keeps watching or running in the background, or a page to share with others. Not for a one-off answer, a script to run once, or changes to an existing project."`,
		"---",
	}, "\n")
	if !strings.HasPrefix(got, wantFrontmatter) {
		t.Fatalf("agentre-app SKILL.md frontmatter mismatch:\ngot:\n%s", got)
	}
	for _, want := range []string{
		"AGENTRE_CTL_ENDPOINT",
		"id",
		"version",
		"kind",
		"program",
		"web",
		"html",
		"网页应用",
		"PORT",
		"AGENTRE_APP_DATA",
		"30",
		"数据目录",
		"config",
		"usesAgents",
		"agrctl send --agent",
		"--wait",
		"agrctl create app --dir",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("agentre-app SKILL.md missing %q", want)
		}
	}
}

// TestAssets_SkillDocumentsModelImageInput 守卫 spec「agrctl」：模型的图片能力是一对参数，
// 两份技能文档都要说明，commands.md 带一个例子，并说清 get 里的字段名。
func TestAssets_SkillDocumentsModelImageInput(t *testing.T) {
	for name, source := range map[string]string{"SKILL.md": assetSkillMD(), "commands.md": assetCommandsMD()} {
		flat := strings.Join(strings.Fields(source), " ")
		for _, want := range []string{"`--text-only`", "`--image-input`"} {
			if !strings.Contains(flat, want) {
				t.Fatalf("%s does not document %q", name, want)
			}
		}
	}
	commands := strings.Join(strings.Fields(assetCommandsMD()), " ")
	for _, want := range []string{
		"update model openrouter/qwen/qwen3-coder --text-only",
		"`imageInput`",
	} {
		if !strings.Contains(commands, want) {
			t.Fatalf("commands.md does not document %q", want)
		}
	}
}
