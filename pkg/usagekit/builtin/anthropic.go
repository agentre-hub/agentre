package builtin

const (
	anthropicPricing = "https://platform.claude.com/docs/en/about-claude/pricing"
	anthropicModels  = "https://platform.claude.com/docs/en/about-claude/models/overview"
	claudeCodeModels = "https://code.claude.com/docs/en/model-config"
)

func anthropic() []Entry {
	const v = "anthropic"
	// 生效日取发布说明里的发布日。
	model := func(name string, length int, from string, in, out, read, w5, w1 float64) Entry {
		return entry(v, name, length, anthropicModels, usd(from, anthropicPricing, in, out, read, w5, w1))
	}
	// Claude Code 的短别名按 Anthropic API 当前指向的型号记(opus / sonnet → 5.6,
	// haiku → 5.5);其他云平台上的 haiku 仍指向 4.5,那里上报的是完整型号名。
	alias := func(name, from string, in, out, read, w5, w1 float64) Entry {
		return entry(v, name, 1_000_000, claudeCodeModels, usd(from, anthropicPricing, in, out, read, w5, w1))
	}
	out := []Entry{
		model("claude-fable-5-2", 1_000_000, "2026-11-09", 8, 40, .2, 10, 16),
		model("claude-mythos-5-2", 1_000_000, "2026-11-09", 8, 40, .2, 10, 16),
		model("claude-fable-5-1", 1_000_000, "2026-09-01", 10, 50, .25, 12.5, 20),
		model("claude-mythos-5-1", 1_000_000, "2026-09-01", 10, 50, .25, 12.5, 20),
		model("claude-fable-5", 1_000_000, "2026-06-09", 10, 50, 1, 12.5, 20),
		model("claude-mythos-5", 1_000_000, "2026-06-09", 10, 50, 1, 12.5, 20),
		model("claude-opus-5-6", 1_000_000, "2026-12-21", 4, 20, .2, 5, 8),
		model("claude-opus-5-5", 1_000_000, "2026-09-22", 4, 20, .2, 5, 8),
		model("claude-opus-5", 1_000_000, "2026-07-24", 5, 25, .5, 6.25, 10),
		model("claude-opus-4-8", 1_000_000, "2026-05-28", 5, 25, .5, 6.25, 10),
		model("claude-opus-4-7", 1_000_000, "2026-04-16", 5, 25, .5, 6.25, 10),
		model("claude-opus-4-6", 1_000_000, "2026-02-05", 5, 25, .5, 6.25, 10),
		model("claude-opus-4-5", 200_000, "2025-11-24", 5, 25, .5, 6.25, 10),
		model("claude-opus-4-1", 200_000, "2025-08-05", 15, 75, 1.5, 18.75, 30),
		model("claude-opus-4", 200_000, "2025-05-22", 15, 75, 1.5, 18.75, 30),
		model("claude-sonnet-5-6", 1_000_000, "2026-12-21", 2, 10, .1, 2.5, 4),
		model("claude-sonnet-5-5", 1_000_000, "2026-09-28", 2, 10, .1, 2.5, 4),
		model("claude-sonnet-5", 1_000_000, "2026-06-30", 2, 10, .2, 2.5, 4),
		model("claude-sonnet-4-6", 1_000_000, "2026-02-17", 3, 15, .3, 3.75, 6),
		model("claude-sonnet-4-5", 200_000, "2025-09-29", 3, 15, .3, 3.75, 6),
		model("claude-sonnet-4", 200_000, "2025-05-22", 3, 15, .3, 3.75, 6),
		// 超过 100k 的长上下文价不计。
		model("claude-haiku-5-5", 1_000_000, "2026-10-07", .1, .5, .01, .125, .2),
		model("claude-haiku-4-5", 200_000, "2025-10-15", 1, 5, .1, 1.25, 2),
		alias("opus", "2026-12-21", 4, 20, .2, 5, 8),
		alias("sonnet", "2026-12-21", 2, 10, .1, 2.5, 4),
		alias("haiku", "2026-10-07", .1, .5, .01, .125, .2),
		// 系列:只覆盖现有同价的兄弟型号(5 本身、4.x 与 Fable、Haiku 各代价格不同)。
		model("claude-opus-5-*", 1_000_000, "2026-09-22", 4, 20, .2, 5, 8),
		model("claude-sonnet-5-*", 1_000_000, "2026-09-28", 2, 10, .1, 2.5, 4),
	}
	// 点号写法不是官方型号名,只沿用上下文长度。
	out = append(out, contextOnly(v, 1_000_000, thirdPartyURL,
		"claude-fable-5.1", "claude-mythos-5.1", "claude-opus-5.5",
		"claude-opus-4.8", "claude-opus-4.7", "claude-opus-4.6", "claude-sonnet-4.6")...)
	return append(out, contextOnly(v, 200_000, thirdPartyURL, "claude-haiku-4.5")...)
}
