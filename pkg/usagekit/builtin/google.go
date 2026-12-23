package builtin

import "github.com/agentre-hub/agentre/pkg/usagekit"

const googleDocs = "https://ai.google.dev/gemini-api/docs/"

func google() []Entry {
	const v = "google"
	const pricing = googleDocs + "pricing"
	// 缓存写不另收费(按输入价计),两格留空;按小时计的缓存存储费不属于本表。
	price := func(from string, in, out, read float64) usagekit.DatedPrice {
		return usd(from, pricing, in, out, read, none, none)
	}
	const length = 1_048_576 // 各型号文档页的 Input token limit 都是这个数
	model := func(name string, prices ...usagekit.DatedPrice) Entry {
		return entry(v, name, length, googleDocs+"models/"+name, prices...)
	}
	// 自 2027-01-12 起 Gemini 4 的缓存写按输入价的 1.25 倍收费(缓存至少保留 5 分钟)。
	gemini4 := func(name, from string, in, out, read float64) Entry {
		return model(name, price(from, in, out, read),
			usd("2027-01-12", pricing, in, out, read, in*1.25, none))
	}
	// 3.6 / 3.8 Flash 自 2027-01-01 起调价。
	flash := func(name, from string) Entry {
		return model(name, price(from, .75, 3.75, .075), price("2027-01-01", 1.5, 7.5, .15))
	}
	out := []Entry{
		gemini4("gemini-4-carbon", "2026-12-01", 4, 20, .2),
		gemini4("gemini-4-neon", "2026-11-18", 3, 15, .15),
		gemini4("gemini-4-hydrogen", "2026-11-12", 1.5, 7.5, .075),
		model("gemini-helium", price("2026-12-18", 1.5, 7.5, .075)),
		flash("gemini-3.8-flash", "2026-09-02"),
		flash("gemini-3.6-flash", "2026-07-21"),
		// 已停用并转到 3.6 Flash,官网不再列它的价格。
		model("gemini-3.5-flash"),
		model("gemini-3.5-flash-lite", price("2026-07-21", .3, 2.5, .03)),
		model("gemini-3.1-flash-lite", price("2026-05-07", .25, 1.5, .025)),
		// 超过 200k 的长上下文价不计。
		model("gemini-3.1-pro-preview", price("2026-02-19", 2, 12, .2)),
		// 同一个模型、另一套工具侧重,单独一个 ID;没有自己的文档页。
		entry(v, "gemini-3.1-pro-preview-customtools", length, googleDocs+"models/gemini-3.1-pro-preview",
			price("2026-02-19", 2, 12, .2)),
		model("gemini-3-flash-preview", price("2025-12-17", .5, 3, .05)),
		model("gemini-3-pro-preview"), // 已下线
		model("gemini-2.5-flash-lite", price("2025-07-22", .1, .4, .01)),
	}
	// 不带 -preview 的写法,官网转到对应的 preview 页面。
	alias := func(page string, names ...string) {
		out = append(out, contextOnly(v, length, googleDocs+"models/"+page, names...)...)
	}
	alias("gemini-3.1-pro-preview", "gemini-3.1-pro", "gemini-3-1-pro")
	alias("gemini-3-pro-preview", "gemini-3-pro")
	alias("gemini-3-flash-preview", "gemini-3-flash")
	return append(out, contextOnly(v, 1_000_000, thirdPartyURL, "gemini-3")...)
}
