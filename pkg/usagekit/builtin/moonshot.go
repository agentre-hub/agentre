package builtin

func moonshot() []Entry {
	const v = "moonshot"
	const pricing = "https://platform.kimi.ai/docs/pricing/chat"
	// K3 系列缓存写按 TTL 单独收费;K2 系列只有缓存读价。
	model := func(name string, length int, in, out, read, w5, w1 float64) Entry {
		return entry(v, name, length, pricing, usd(checkedOn, pricing, in, out, read, w5, w1))
	}
	out := []Entry{
		model("kimi-k3.1-pro", 1_048_576, 2, 10, .2, 2, 4),
		model("kimi-k3.1-pro-highspeed", 1_048_576, 4, 20, .2, 4, 8),
		model("kimi-k3", 1_048_576, 3, 15, .3, 3, 6),
		model("kimi-k2.7-code", 262_144, .95, 4, .19, none, none),
		model("kimi-k2.7-code-highspeed", 262_144, 1.9, 8, .38, none, none),
		model("kimi-k2.6", 262_144, .95, 4, .16, none, none),
	}
	out = append(out, contextOnly(v, 262_144, pricing, "kimi-k2", "kimi-k2-6")...)
	// 即时版不在官网列表里。
	return append(out, contextOnly(v, 256_000, thirdPartyURL,
		"kimi-k2.6-instant", "kimi-k2-6-instant", "kimi-k2-instant")...)
}
