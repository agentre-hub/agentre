package builtin

const openaiDocs = "https://developers.openai.com/api/docs/"

func openai() []Entry {
	const v = "openai"
	// 生效日取更新日志的发布日或模型页的快照日期,都没有的取核对日。
	// OpenAI 的缓存写分 30 分钟(默认)与 12 小时两档:30 分钟价记在「5 分钟写」格,
	// 「1 小时写」没有对应档位,留空。没有缓存写价的型号两格都留空(按输入价计)。
	model := func(name string, length int, from string, in, out, read, write float64) Entry {
		page := openaiDocs + "models/" + name
		return entry(v, name, length, page, usd(from, page, in, out, read, write, none))
	}
	sol61 := model("gpt-6.1-sol", 1_050_000, "2026-09-29", 2, 10, .1, 2.5)
	sol62 := model("gpt-6.2-sol", 1_050_000, "2026-11-17", 2, 10, .1, 2.5)
	astra62 := model("gpt-6.2-astra", 1_050_000, "2026-11-17", 8, 40, .4, 10)
	astra63 := model("gpt-6.3-astra", 1_050_000, "2026-12-11", 8, 40, .4, 10)
	// 系列:6.x 的 sol 与 astra 各自同价;6-sol、6-astra 价格不同,写法里的「.」把它们排除在外。
	series := func(name string, from string, sibling Entry) Entry {
		page := openaiDocs + "pricing"
		p := sibling.Prices[0]
		p.EffectiveFrom, p.SourceURL = from, page
		return entry(v, name, sibling.ContextLength, page, p)
	}
	// gpt-5.6 是官方别名,指向 gpt-5.6-sol。
	alias56 := model("gpt-5.6-sol", 1_050_000, "2026-07-09", 5, 30, .5, 6.25)
	alias56.Name = "gpt-5.6"

	out := []Entry{
		astra63, astra62, sol62, sol61,
		series("gpt-6.*-sol", "2026-09-29", sol61),
		series("gpt-6.*-astra", "2026-11-17", astra62),
		model("gpt-6.1-terra", 1_050_000, "2026-10-26", 1, 5, .05, 1.25),
		model("gpt-6-astra", 1_050_000, "2026-09-03", 10, 50, 1, 12.5),
		model("gpt-6-sol", 1_050_000, "2026-09-22", 2, 10, .2, 2.5),
		model("gpt-6-luna", 1_050_000, "2026-09-22", .1, .5, .01, .125),
		model("gpt-5.6-sol", 1_050_000, "2026-07-09", 5, 30, .5, 6.25),
		alias56,
		model("gpt-5.6-terra", 1_050_000, "2026-07-09", 2, 12, .2, 2.5),
		model("gpt-5.6-luna", 1_050_000, "2026-07-09", .2, 1.2, .02, .25),
		model("gpt-5.5", 1_050_000, "2026-04-24", 5, 30, .5, none),
		model("gpt-5.4", 1_050_000, "2026-03-05", 2.5, 15, .25, none),
		model("gpt-5.4-mini", 400_000, "2026-03-17", .75, 4.5, .075, none),
		model("gpt-5.4-nano", 400_000, "2026-03-17", .2, 1.25, .02, none),
		model("gpt-5.3-codex", 400_000, checkedOn, 1.75, 14, .175, none),
		model("gpt-5.2", 400_000, "2025-12-11", 1.75, 14, .175, none),
		model("gpt-5.1", 400_000, "2025-11-13", 1.25, 10, .125, none),
		model("gpt-5", 400_000, "2025-08-07", 1.25, 10, .125, none),
		model("gpt-5-codex", 400_000, checkedOn, 1.25, 10, .125, none),
	}
	// 以下名字官网没有对应页面,只沿用上下文长度。
	out = append(out, contextOnly(v, 1_050_000, thirdPartyURL,
		"gpt-6", "gpt-5-6", "gpt-5-6-sol", "gpt-5-6-terra", "gpt-5-6-luna", "gpt-5-5", "gpt-5-4")...)
	return append(out, contextOnly(v, 400_000, thirdPartyURL, "gpt-5.3", "gpt-5-3", "gpt-5-3-codex")...)
}
