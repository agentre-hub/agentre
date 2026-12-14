package ctlskill

import (
	_ "embed"
	"strings"
)

// 嵌入的插件源码树。两种落地形态（Claude Code 插件 / 通用 ~/.agents/skills 目录）
// 都从这一份源展开，SKILL.md 与 references 因此永远一致。
var (
	//go:embed assets/plugin/.claude-plugin/plugin.json
	pluginJSONSource string
	//go:embed assets/marketplace/.claude-plugin/marketplace.json
	marketplaceJSONSource string
	//go:embed assets/plugin/skills/agrctl/SKILL.md
	skillMDSource string
	//go:embed assets/plugin/skills/agrctl/references/commands.md
	commandsMDSource string
	//go:embed assets/plugin/skills/agentre-visualize/SKILL.md
	visualizeSkillMDSource string
	//go:embed assets/plugin/skills/agentre-app/SKILL.md
	appSkillMDSource string
)

// 渲染占位符：安装时注入 agrctl 的绝对路径与当前应用版本。
const (
	agrctlPlaceholder  = "{{AGRCTL_PATH}}"
	versionPlaceholder = "{{VERSION}}"
)

func assetPluginJSON() string      { return pluginJSONSource }
func assetMarketplaceJSON() string { return marketplaceJSONSource }
func assetSkillMD() string         { return skillMDSource }
func assetCommandsMD() string      { return commandsMDSource }
func assetAppSkillMD() string      { return appSkillMDSource }

// 只在「技能目录全局可见」的 CLI 上才需要的段落，用这对标记围住。
const (
	outsideAgentreBegin = "<!-- outside-agentre:begin -->\n"
	outsideAgentreEnd   = "<!-- outside-agentre:end -->\n"
)

// assetVisualizeSkillMD 返回画卡片技能的正文。agentreOnly 表示这份只有 Agentre 启动的会话看得到
// （Claude Code 插件形态），此时去掉「先查标记」一段：那条命令在默认权限模式下要先审批。
func assetVisualizeSkillMD(agentreOnly bool) string {
	before, rest, found := strings.Cut(visualizeSkillMDSource, outsideAgentreBegin)
	section, after, closed := strings.Cut(rest, outsideAgentreEnd)
	if !found || !closed {
		return visualizeSkillMDSource
	}
	if agentreOnly {
		return before + after
	}
	return before + section + after
}

// render 把源文件里的占位符换成本机的真实值。
func render(source, agrctlPath, version string) string {
	return strings.NewReplacer(
		agrctlPlaceholder, agrctlPath,
		versionPlaceholder, version,
	).Replace(source)
}
