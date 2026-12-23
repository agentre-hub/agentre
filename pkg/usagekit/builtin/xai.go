package builtin

func xai() []Entry {
	const v = "xai"
	const models = "https://docs.grok.com/developers/models" // docs.x.ai 跳转到这里
	// 提示达到 200k 后的长上下文价不计;缓存写不另收费,两格留空。
	model := func(name string, length int, in, out, read float64) Entry {
		return entry(v, name, length, models+"/"+name, usd(checkedOn, models, in, out, read, none, none))
	}
	// grok-4.20 是官方别名。
	alias420 := model("grok-4.20-0309-reasoning", 1_000_000, 1.25, 2.5, .2)
	alias420.Name = "grok-4.20"
	out := []Entry{
		model("grok-4.7", 500_000, 2, 6, .5),
		model("grok-4.6", 500_000, 2, 6, .5),
		model("grok-4.5", 500_000, 2, 6, .3),
		model("grok-4.3", 1_000_000, 1.25, 2.5, .2),
		model("grok-4.20-0309-reasoning", 1_000_000, 1.25, 2.5, .2),
		alias420,
	}
	out = append(out, contextOnly(v, 500_000, thirdPartyURL, "grok-4-7")...)
	return append(out, contextOnly(v, 1_000_000, models+"/grok-4.20", "grok-4-20")...)
}
