package syncwire

import "fmt"

// ── 账号用量与账单(server → 桌面端「整个账号」与控制台)────────────────────────
//
// 两条只读端点,答的是**整个账号**:全部设备(含已撤销的)上报过的用量。
//
//	GET PathUsageOverview?range=7d|30d|all   → data 是 UsageOverviewAnswer
//	GET PathUsageBill?month=YYYY-MM          → data 是 UsageBillAnswer;不带 month = 本月
//
// 谁能读:控制台的浏览器会话,以及账号下桌面端自己的设备凭据;agentred、CLI 设备与个人令牌
// 403。桌面端带同步契约版本头,不一致答 426 + CodeVersionMismatch;浏览器会话不带也不查。
//
// 其余状态码:range 缺席或认不出、month 不是 YYYY-MM 或晚于本月,答 400;没登录 401;算不出来
// 答 5xx,不拿零或旧数字充数。没开启活跃统计**不是错误**:200 + UsageNotEnabled,不带任何
// 数字 —— 全零的意思是「开着,但没有用量」。早于最早有用量那个月的 month 是一份空账单。
//
// 读一次就是「有人在看」:server 立刻用已有的数字作答,同时在后台向在线的机器拉一轮用量,每个
// 账号每分钟最多一轮(各副本合计)。拉到新数据后经账号通道发 AccountUsageUpdated,收到的一端
// 重新来读。页面开着且看得见时客户端每分钟读一次,藏起来就不读。
//
// 数字由 server 算完,客户端不再加总、排序、取价或舍入:
//   - 日子一律按 server 的时区切分,是 YYYY-MM-DD;今天之后的用量到那天才算。
//   - 同一份答复里,每个排行的合计、days 的合计都等于同一个数;账单的合计 = 供应商费用 + 未绑定,
//     也等于明细小计之和与各排行之和(按精确值;各自舍入到分之后可能差几分)。
//   - 名字也由 server 给,两个宿主因此显示相同:现存的用现在的名字;已删除的 Agent、项目合为
//     Kind = UsageKindDeleted 一行(没有 Agent 标识的也算在内);没有项目、没有模型名的是
//     UsageKindNone 一行。已删除的供应商各自一组,未绑定的自成一组。设备不折叠,撤销后仍用
//     原来的名字。折叠行没有名字,文案归界面。
//   - 模型按 usagekit.Normalize 整理后的名字合并。
//   - 金额是 usagekit.Bill 逐格(天 × 供应商 × 模型)算出再按 usagekit.Amount 精确相加的结果,
//     单价取自当前模型资料加账号里已同步的自定义单价(KindModelPrice)。桌面端用同一批用量算
//     「本机」时走同一套规则,所以同一批用量、同一个月份,两边的金额一分不差;
//     syncwiretest.UsageCase 把这一条钉成两端都要通过的样例。
//
// 数组可以为空,但不会是 null。次序就是显示的次序:日子升序;排行与明细从高到低,并列时按名字、
// 再按 Key(明细里费用相同的模型先按 token 总量);未绑定供应商的那一组排在最后。

const (
	// PathUsageOverview 是读账号 token 用量的 server 端点。
	PathUsageOverview = "/v1/usage/overview"
	// PathUsageBill 是读账号某个自然月账单的 server 端点。
	PathUsageBill = "/v1/usage/bill"
	// UsageRangeParam 是时间范围的查询参数,取值 UsageRange*。
	UsageRangeParam = "range"
	// UsageMonthParam 是账单月份的查询参数。
	UsageMonthParam = "month"
)

// 时间范围。作用于 Days 与各排行;Heatmap 固定是最近 53 周(371 天)。
const (
	UsageRange7Days  = "7d"
	UsageRange30Days = "30d"
	UsageRangeAll    = "all"
)

// UsageStatus 说明一份答复是数据,还是「没开启活跃统计」。必填:缺席是坏答复,不当成没开启。
type UsageStatus string

// 答复的两种状态。
const (
	UsageReady      UsageStatus = "ready"
	UsageNotEnabled UsageStatus = "not_enabled"
)

// UsageOverviewAnswer 是 PathUsageOverview 的 data。
type UsageOverviewAnswer struct {
	Status UsageStatus `json:"status"`
	// Overview 只在 UsageReady 时有。
	Overview *UsageOverview `json:"overview,omitempty"`
}

// Check 报告这份答复是否说得通;客户端用它把坏答复当成失败。
func (a UsageOverviewAnswer) Check() error { return checkUsageAnswer(a.Status, a.Overview != nil) }

// UsageBillAnswer 是 PathUsageBill 的 data。
type UsageBillAnswer struct {
	Status UsageStatus `json:"status"`
	// Bill 只在 UsageReady 时有。
	Bill *UsageBill `json:"bill,omitempty"`
}

// Check 见 UsageOverviewAnswer.Check。
func (a UsageBillAnswer) Check() error { return checkUsageAnswer(a.Status, a.Bill != nil) }

func checkUsageAnswer(status UsageStatus, hasData bool) error {
	if status == UsageReady && hasData || status == UsageNotEnabled && !hasData {
		return nil
	}
	return fmt.Errorf("usage answer: status %q with data=%t", status, hasData)
}

// UsageTokens 是四格 token;两档缓存写入合成一格,总量是四格之和。
type UsageTokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// UsageDay 是某一天的用量。
type UsageDay struct {
	Day      string      `json:"day"`
	Main     UsageTokens `json:"main"`
	Subagent UsageTokens `json:"subagent"`
}

// UsageKind 说明一行不是某个具名对象,而是折在一起的一类。
type UsageKind string

// 折叠的几类;具名对象是空串。
const (
	UsageKindNone    UsageKind = "none"
	UsageKindDeleted UsageKind = "deleted"
)

// UsageRank 是排行里一行的身份。
type UsageRank struct {
	// Key 与 Kind 一起在同一个排行里唯一:Agent 与项目的同步标识、整理后的模型名;设备的
	// 是不透明的标识。折叠行就是 Kind。
	Key  string    `json:"key"`
	Kind UsageKind `json:"kind"`
	Name string    `json:"name"`
	// 头像三项只有 Agent 排行填,含义同 AgentPayload。
	AvatarColor string `json:"avatar_color,omitempty"`
	AvatarIcon  string `json:"avatar_icon,omitempty"`
	AvatarHash  string `json:"avatar_hash,omitempty"`
	// Device 只有设备排行填。
	Device *UsageDevice `json:"device,omitempty"`
}

// UsageDevice 是一台设备的上报进度。
type UsageDevice struct {
	// Kind 是设备类型(desktop / agentred),界面在同名时用它区分。
	Kind string `json:"kind"`
	// Online 为 false 包括已撤销的。
	Online bool `json:"online"`
	// ReportedThrough 是最近一次成功拉取那天,这一天可能还不完整。排行里的设备都上报过,
	// 所以总是有。
	ReportedThrough string `json:"reported_through"`
}

// UsageTokenRank 是 token 排行里的一行。
type UsageTokenRank struct {
	UsageRank
	Tokens UsageTokens `json:"tokens"`
}

// UsageOverview 是一个范围的 token 用量。没有用量的日子与对象不列。
type UsageOverview struct {
	// Empty 表示账号从来没有过用量(不只是所选范围内没有)。
	Empty bool   `json:"empty"`
	Today string `json:"today"`
	// From 是所选范围的第一天;全部 = 最早有用量的那天,还没有用量时是今天。
	From     string           `json:"from"`
	Heatmap  []UsageDay       `json:"heatmap"`
	Days     []UsageDay       `json:"days"`
	Agents   []UsageTokenRank `json:"agents"`
	Projects []UsageTokenRank `json:"projects"`
	Models   []UsageTokenRank `json:"models"`
	Devices  []UsageTokenRank `json:"devices"`
}

// UsageMoney 是一个金额,三项都由 usagekit.Amount 给出。
type UsageMoney struct {
	// USD 是不丢精度的美元小数(Amount.String)。
	USD string `json:"usd"`
	// Cents 是四舍五入到分的金额。
	Cents int64 `json:"cents"`
	// UnderOneCent 表示大于 0 但不足 1 分。
	UnderOneCent bool `json:"under_one_cent"`
}

// UsageCostRank 是费用排行里的一行。费用为 0 的也列,界面自己决定显不显示。
type UsageCostRank struct {
	UsageRank
	Cost UsageMoney `json:"cost"`
}

// UsageBill 是一个自然月的账单。月份都是 YYYY-MM。
type UsageBill struct {
	Month     string `json:"month"`
	ThisMonth string `json:"this_month"`
	// FirstMonth 是最早有用量的那个月,还没有用量时等于 ThisMonth;能翻的月份就是这两者之间。
	FirstMonth string `json:"first_month"`
	// From、To 是图上的第一天与最后一天;本月只到今天。
	From string `json:"from"`
	To   string `json:"to"`

	Total     UsageMoney `json:"total"`
	Providers UsageMoney `json:"providers"`
	Unbound   UsageMoney `json:"unbound"`

	Days []UsageBillDay `json:"days"`
	// Groups 为空 = 这个月没有用量。
	Groups   []UsageBillGroup `json:"groups"`
	Agents   []UsageCostRank  `json:"agents"`
	Projects []UsageCostRank  `json:"projects"`
	Devices  []UsageCostRank  `json:"devices"`
}

// UsageBillDay 是某一天的费用。
type UsageBillDay struct {
	Day       string     `json:"day"`
	Providers UsageMoney `json:"providers"`
	Unbound   UsageMoney `json:"unbound"`
}

// UsageProvider 是账单里的一组。Key 是 provider_key,未绑定供应商的为空、Kind 是 UsageKindNone。
type UsageProvider struct {
	Key  string    `json:"key"`
	Kind UsageKind `json:"kind"`
	Name string    `json:"name"`
}

// UsageBillGroup 是明细里的一家供应商。
type UsageBillGroup struct {
	Provider UsageProvider  `json:"provider"`
	Cost     UsageMoney     `json:"cost"`
	Rows     []UsageBillRow `json:"rows"`
}

// UsageBillRow 是明细里的一个模型。
type UsageBillRow struct {
	// Model 是整理后的模型名,空 = 后端没报模型。
	Model  string      `json:"model"`
	Tokens UsageTokens `json:"tokens"`
	Cost   UsageMoney  `json:"cost"`
	// Source 是单价来源,取值同 usagekit.Source:custom / official / unpriced。未定价的不计入
	// 任何金额。
	Source string `json:"source"`
	// Series 是按系列计价时那条系列的写法。月中换过价的,Source 与 Series 说的是最近一天。
	Series string `json:"series"`
}
