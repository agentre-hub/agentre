package builtin

func deepseek() []Entry {
	const v = "deepseek"
	const pricing = "https://api-docs.deepseek.com/quick_start/pricing"
	// 官网分峰谷:非峰时段是峰时价的一半。按时段打折不属于标准档,这里记峰时价。
	// 缓存写不另收费,两格留空。
	flash := func(name string) Entry {
		return entry(v, name, 1_000_000, pricing, usd("2026-09-10", pricing, .3, 1.2, .006, none, none))
	}
	out := []Entry{
		flash("deepseek-flash"),
		flash("deepseek-v4.1-flash"),
		// 已退役的旧名,官方仍接受并按 Flash 计价。
		flash("deepseek-v4-flash"),
		entry(v, "deepseek-v4-pro", 1_000_000, pricing, usd("2026-04-24", pricing, 1.32, 3.96, .044, none, none)),
	}
	// deepseek-chat / deepseek-reasoner 已停用,其余是别名写法:只沿用上下文长度。
	return append(out, contextOnly(v, 1_000_000, thirdPartyURL,
		"deepseek-v4-1-flash", "deepseek-v4", "deepseek-reasoner", "deepseek-chat")...)
}
