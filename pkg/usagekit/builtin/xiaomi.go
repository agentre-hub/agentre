package builtin

func xiaomi() []Entry {
	const v = "xiaomi"
	const pricing = "https://mimo.mi.com/docs/en-US/price/pay-as-you-go"
	const models = "https://mimo.mi.com/docs/en-US/quick-start/summary/model"
	// 官网写明缓存写「限时免费」:记 0,不能留空(留空会按输入价计)。
	model := func(name string, in, out, read float64) Entry {
		return entry(v, name, 1_000_000, models, usd(checkedOn, pricing, in, out, read, 0, 0))
	}
	out := []Entry{
		model("mimo-v2.6-pro", .435, .87, .0036),
		model("mimo-v2.6-flash", .14, .28, .0028),
		model("mimo-v2.6-pro-ultraspeed", 4.35, 8.7, .036),
	}
	// 短横写法与已退役的 V2.5 只沿用上下文长度。
	return append(out, contextOnly(v, 1_000_000, thirdPartyURL,
		"mimo-v2-6-pro", "mimo-v2-6-flash", "mimo-v2-6-pro-ultraspeed", "mimo-v2.5", "mimo-v2-5", "mimo-2.5")...)
}
