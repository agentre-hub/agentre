// Package usage_view_svc 把用量账本汇总成「设置 → 用量」页看的数字。记账是 usage_svc 的事,
// 这里只读。
package usage_view_svc

import "github.com/agentre-hub/agentre/pkg/usagekit"

// ChangedEvent 是有新用量记下时推给前端的事件,没有载荷。
const ChangedEvent = "usage:changed"

// Range 是时间范围;它作用于数字、趋势和排行,热力图固定看最近一年。
type Range string

const (
	Range7Days  Range = "7d"
	Range30Days Range = "30d"
	RangeAll    Range = "all"
)

// OverviewRequest 查「本机」的 token 用量。
type OverviewRequest struct {
	Range Range `json:"range"`
}

// Tokens 是界面上的四格;两档缓存写入合成一格,总量是四格之和。
type Tokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
}

func (t Tokens) add(o Tokens) Tokens {
	return Tokens{t.Input + o.Input, t.Output + o.Output, t.CacheRead + o.CacheRead, t.CacheWrite + o.CacheWrite}
}

func (t Tokens) total() int64 { return t.Input + t.Output + t.CacheRead + t.CacheWrite }

func tokensOf(t usagekit.Tokens) Tokens {
	return Tokens{t.Input, t.Output, t.CacheRead, t.CacheWrite5m + t.CacheWrite1h}
}

// Day 是某一天的用量,主线与子代理分开。
type Day struct {
	// Day 是本机时区的 YYYY-MM-DD。
	Day      string `json:"day"`
	Main     Tokens `json:"main"`
	Subagent Tokens `json:"subagent"`
}

// Kind 说明一行排行不是某个具名对象,而是折在一起的一类。文案由界面给。
type Kind string

const (
	// KindNone 是没有项目 / 没有模型名 / 没绑定供应商的。
	KindNone Kind = "none"
	// KindDeleted 是已删除的 Agent、项目或供应商。
	KindDeleted Kind = "deleted"
)

// Rank 是排行里的一行。
type Rank struct {
	// Key 在同一个排行里唯一:Agent 的同步标识、本机项目主键、整理后的模型名,或 Kind。
	Key  string `json:"key"`
	Kind Kind   `json:"kind"`
	Name string `json:"name"`
	// 头像三项只有 Agent 排行填。
	AvatarColor   string `json:"avatarColor"`
	AvatarIcon    string `json:"avatarIcon"`
	AvatarDataURL string `json:"avatarDataUrl"`
	// Device 只有设备排行填。
	Device *DeviceReport `json:"device,omitempty"`
	Tokens Tokens        `json:"tokens"`
}

// DeviceReport 是一台设备向账号上报的进度。
type DeviceReport struct {
	// Kind 是设备类型(desktop / agentred),界面在同名时用它区分。
	Kind   string `json:"kind"`
	Online bool   `json:"online"`
	// ReportedThrough 是上报到哪一天,YYYY-MM-DD。
	ReportedThrough string `json:"reportedThrough"`
}

// Overview 是一个范围的 token 用量。三个排行各自的合计,以及 Days 的合计,都等于同一个数。
type Overview struct {
	// Empty 表示从来没有记过用量。
	Empty bool `json:"empty"`
	// Today 是今天,From 是所选范围的第一天(全部 = 最早有用量的那天)。
	Today string `json:"today"`
	From  string `json:"from"`
	// Heatmap 与 Days 都按日升序,没有用量的日子不列。
	Heatmap  []Day  `json:"heatmap"`
	Days     []Day  `json:"days"`
	Agents   []Rank `json:"agents"`
	Projects []Rank `json:"projects"`
	Models   []Rank `json:"models"`
	// Devices 只有看整个账号时有,看本机时为 nil。
	Devices []Rank `json:"devices"`
}

// AccountOverview 是整个账号的 token 用量。
type AccountOverview struct {
	// NotEnabled 表示账号没有开启活跃统计:server 没有数字可给,Overview 为空。
	NotEnabled bool      `json:"notEnabled"`
	Overview   *Overview `json:"overview"`
}

// Money 是一个金额。界面显示 Cents 与 UnderOneCent,画图与比较大小用 USD;舍入只在这里做一次。
type Money struct {
	// USD 是不丢精度的美元小数。
	USD string `json:"usd"`
	// Cents 是四舍五入到分的金额。
	Cents int64 `json:"cents"`
	// UnderOneCent 表示大于 0 但不足 1 分,显示为「<$0.01」。
	UnderOneCent bool `json:"underOneCent"`
}

func moneyOf(a usagekit.Amount) Money {
	return Money{USD: a.String(), Cents: a.Cents(), UnderOneCent: a.UnderOneCent()}
}

// Provider 是账单与单价里的一组。没绑定供应商的用量是独立的一组:Kind 为 KindNone、Key 为空。
// 已删除的供应商各自一组:单价按供应商定,合成一组就分不清哪个模型是哪个价。
type Provider struct {
	Key  string `json:"key"`
	Kind Kind   `json:"kind"`
	Name string `json:"name"`
}

// BillRequest 查某个自然月的账单。
type BillRequest struct {
	// Month 是本机时区的 YYYY-MM;空 = 本月。
	Month string `json:"month"`
}

// Bill 是一个自然月的账单。合计 = 供应商费用 + 未绑定供应商;每日、明细小计、两个排行各自的
// 合计都等于它(按精确值;各自舍入到分之后可能差几分)。
type Bill struct {
	Month     string `json:"month"`
	ThisMonth string `json:"thisMonth"`
	// FirstMonth 是最早有用量的那个月,还没有用量时等于 ThisMonth。
	FirstMonth string `json:"firstMonth"`
	// From、To 是图上的第一天与最后一天;本月只画到今天。
	From string `json:"from"`
	To   string `json:"to"`

	Total     Money `json:"total"`
	Providers Money `json:"providers"`
	Unbound   Money `json:"unbound"`

	// Days 按日升序,没有用量的日子不列。
	Days []BillDay `json:"days"`
	// Groups 为空 = 这个月没有用量。
	Groups   []BillGroup `json:"groups"`
	Agents   []CostRank  `json:"agents"`
	Projects []CostRank  `json:"projects"`
	// Devices 只有看整个账号时有,看本机时为 nil。
	Devices []CostRank `json:"devices"`
}

// AccountBill 是整个账号某个自然月的账单。
type AccountBill struct {
	// NotEnabled 见 AccountOverview。
	NotEnabled bool  `json:"notEnabled"`
	Bill       *Bill `json:"bill"`
}

// BillDay 是某一天的费用。
type BillDay struct {
	Day       string `json:"day"`
	Providers Money  `json:"providers"`
	Unbound   Money  `json:"unbound"`
}

// BillGroup 是明细里的一家供应商。
type BillGroup struct {
	Provider Provider  `json:"provider"`
	Cost     Money     `json:"cost"`
	Rows     []BillRow `json:"rows"`
}

// BillRow 是明细里的一个模型。
type BillRow struct {
	// Model 是整理后的模型名,空 = 后端没报模型。
	Model  string          `json:"model"`
	Tokens Tokens          `json:"tokens"`
	Cost   Money           `json:"cost"`
	Source usagekit.Source `json:"source"`
	// Series 是按系列计价时那条系列的写法。月中换过价的,Source 与 Series 说的是最近一天。
	Series string `json:"series"`
}

// CostRank 是费用排行里的一行,身份各项同 Rank。
type CostRank struct {
	Key           string        `json:"key"`
	Kind          Kind          `json:"kind"`
	Name          string        `json:"name"`
	AvatarColor   string        `json:"avatarColor"`
	AvatarIcon    string        `json:"avatarIcon"`
	AvatarDataURL string        `json:"avatarDataUrl"`
	Device        *DeviceReport `json:"device,omitempty"`
	Cost          Money         `json:"cost"`
}

// PriceList 是「单价」视图。
type PriceList struct {
	Groups []PriceGroup `json:"groups"`
}

// PriceGroup 是一家供应商的单价:自定义的系列在前,其后是模型。
type PriceGroup struct {
	Provider Provider   `json:"provider"`
	Rows     []PriceRow `json:"rows"`
}

// PriceRow 是单价里的一行:一个模型,或一条自定义的系列价。
type PriceRow struct {
	// Name 是整理后的模型名,或系列的写法;保存与清除都用它。
	Name   string `json:"name"`
	Series bool   `json:"series"`
	// Covers 是本组按这条系列计价的模型数,只有系列行填。
	Covers int             `json:"covers"`
	Source usagekit.Source `json:"source"`
	// PricedBy 是模型按系列计价时那条系列的写法。
	PricedBy string `json:"pricedBy"`
	// Price 是今天生效的单价,没有定价时为空。
	Price *usagekit.Price `json:"price"`
	// Clearable 表示这一行自己就是一条自定义单价,可以清除。
	Clearable bool `json:"clearable"`
	// AfterClear 是模型行清除之后落到哪一种来源。
	AfterClear usagekit.Source `json:"afterClear"`
}

// SeriesPreviewRequest 问一个还没保存的系列写法会管到谁。
type SeriesPreviewRequest struct {
	ProviderKey string `json:"providerKey"`
	Pattern     string `json:"pattern"`
	// Model 是正在编辑的那个模型。它可能只在别的设备上用过,也要算进本组。
	Model string `json:"model"`
}

// SeriesPreview 是预览的结果。三个名单都只含本组的模型。
type SeriesPreview struct {
	// Problem 是不能保存的原因,空 = 可以。
	Problem usagekit.Reason `json:"problem"`
	// Applies 会用上这个价格。
	Applies []string `json:"applies"`
	// OwnPriced 符合写法,但单独定过价。
	OwnPriced []string `json:"ownPriced"`
	// OtherSeries 符合写法,但按另一条更具体的系列计价。
	OtherSeries []string `json:"otherSeries"`
}
