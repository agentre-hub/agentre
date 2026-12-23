package builtin

func minimax() []Entry {
	const v = "minimax"
	const pricing = "https://platform.minimax.io/docs/guides/pricing-paygo"
	const matrix = "https://platform.minimax.io/docs/guides/text-models-matrix"
	// 价格表只有缓存读价,缓存写两格留空。
	model := func(name, from string, in, out, read float64) Entry {
		return entry(v, name, 1_000_000, matrix, usd(from, pricing, in, out, read, none, none))
	}
	out := []Entry{
		model("minimax-m4", "2026-12-03", .8, 3.1, .05),
		model("minimax-m4-highspeed", "2026-12-03", 1.6, 6.2, .1),
		model("minimax-m3.1-flash", "2026-10-19", .15, .6, .015),
		// 官网标注「永久五折」后的现价;超过 512k 的价不计。
		model("minimax-m3", "2026-06-01", .3, 1.2, .06),
	}
	// M2.7 已退役,官网不再给数字。
	return append(out, contextOnly(v, 205_000, thirdPartyURL, "minimax-m2.7", "minimax-2.7")...)
}
