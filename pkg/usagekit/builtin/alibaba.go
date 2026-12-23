package builtin

func alibaba() []Entry {
	const v = "alibaba"
	const docs = "https://www.alibabacloud.com/help/en/model-studio/"
	const pricing = docs + "model-pricing"
	// 取国际站(新加坡)最低输入档;官网没给出缓存价的具体数字,留空。
	out := []Entry{
		entry(v, "qwen-max", 32_768, docs+"qwen-max", usd(checkedOn, pricing, 1.6, 6.4, none, none, none)),
		entry(v, "qwen3-vl-plus", 262_144, thirdPartyURL, usd(checkedOn, pricing, .2, 1.6, none, none, none)),
	}
	out = append(out, contextOnly(v, 262_144, thirdPartyURL, "qwen3-max", "qwen-vl-plus")...)
	return append(out, contextOnly(v, 1_000_000, thirdPartyURL, "qwen3-coder-plus", "qwen-coder-plus")...)
}
