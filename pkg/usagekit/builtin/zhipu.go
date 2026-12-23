package builtin

func zhipu() []Entry {
	const v = "zhipu"
	const pricing = "https://docs.z.ai/guides/overview/pricing"
	const guides = "https://docs.z.ai/guides/"
	// 缓存存储限时免费、写入不另收费(按输入价计),两格留空。
	model := func(name string, length int, guide, from string, in, out, read float64) Entry {
		return entry(v, name, length, guides+guide, usd(from, pricing, in, out, read, none, none))
	}
	// 各型号价格与长度差异大,且有 -flash / -air 一类便宜得多的变体,不设系列。
	out := []Entry{
		model("glm-5.4", 1_000_000, "llm/glm-5.4", checkedOn, 1.4, 4.4, .26),
		model("glm-5.3", 1_000_000, "llm/glm-5.3", "2026-08-18", 1.4, 4.4, .26),
		model("glm-5.3-flash", 1_000_000, "vlm/glm-5.3-flash", "2026-08-26", .15, .5, .03),
		model("glm-5.3-flashx", 1_000_000, "vlm/glm-5.3-flash", "2026-08-26", .37, 1.25, .075),
		model("glm-5.2", 1_000_000, "llm/glm-5.2", "2026-06-16", 1.4, 4.4, .26),
		model("glm-5.1", 200_000, "llm/glm-5.1", "2026-04-07", 1.4, 4.4, .26),
		model("glm-5", 200_000, "llm/glm-5", "2026-02-12", 1, 3.2, .2),
		model("glm-4.7", 200_000, "llm/glm-4.7", "2025-12-22", .6, 2.2, .11),
		model("glm-4.6", 200_000, "llm/glm-4.6", "2025-09-30", .6, 2.2, .11),
		model("glm-4.5", 128_000, "llm/glm-4.5", checkedOn, .6, 2.2, .11),
		model("glm-4.5-air", 128_000, "llm/glm-4.5", checkedOn, .2, 1.1, .03),
		// 价格页没有列出这两个型号的价格。
		entry(v, "glm-5-turbo", 200_000, guides+"llm/glm-5-turbo"),
		entry(v, "glm-5v-turbo", 200_000, guides+"vlm/glm-5v-turbo"),
	}
	out = append(out, contextOnly(v, 200_000, thirdPartyURL, "glm-5v")...)
	// 旧目录的别名写法,长度随所指型号的官方页面。
	out = append(out, contextOnly(v, 200_000, guides+"llm/glm-5", "glm-5.0", "glm-5-0")...)
	return append(out, contextOnly(v, 200_000, guides+"llm/glm-5.1", "glm-5-1")...)
}
