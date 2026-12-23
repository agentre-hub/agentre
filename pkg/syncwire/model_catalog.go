package syncwire

// ── 模型资料下发(server → 桌面端 / agentred)──────────────────────────────────
//
// 模型资料是官方价与上下文长度的一张表,不含账号数据。server 交出的是**合并好的整张表**
// (内置资料加管理员的调整),客户端拿到一份就整张换掉,不在本地合并。
//
// GET PathModelCatalog,用设备自己的账号凭据认证,带同步契约版本头;账号下的桌面端与
// agentred 可读,CLI 设备与个人令牌 403。应答走通用信封,data 是 ModelCatalog。
//
// 条件取:客户端带上手里那份的 Revision(查询参数 ModelCatalogRevisionParam),和当前的
// 相同时 server 只答 {revision, unchanged:true}。Revision 是内容的版本号:表里任何一处变了
// 它就变,各副本对同一份内容给同一个值。
//
// 客户端对整份应答一票否决:解析不了、带未知字段、整表为空、任何一项不合 pkg/usagekit 的
// 校验,都当没取到,继续用已有的。所以这里加字段要连同 ContractVersion 一起升。

const (
	// PathModelCatalog 是读当前模型资料的 server 端点。
	PathModelCatalog = "/v1/model-catalog"
	// ModelCatalogRevisionParam 是带上本机版本号的查询参数,没有本机版本时不带。
	ModelCatalogRevisionParam = "revision"
)

// ModelCatalog 是一次读取的应答。Unchanged 为 true 时只有 Revision;否则 Models 是整张表,
// 不为空。
type ModelCatalog struct {
	Revision  string              `json:"revision"`
	Unchanged bool                `json:"unchanged,omitempty"`
	Models    []ModelCatalogEntry `json:"models,omitempty"`
}

// ModelCatalogEntry 是表里的一项:完整模型名或带 * 的系列写法,至少有上下文长度与官方价
// 之一。
type ModelCatalogEntry struct {
	Name string `json:"name"`
	// ContextLength 缺席表示不知道。
	ContextLength int                 `json:"context_length,omitempty"`
	Prices        []ModelCatalogPrice `json:"prices,omitempty"`
}

// ModelCatalogPrice 是一条带生效日的官方价,美元 / 百万 token,至多 6 位小数;以 JSON 数的
// 最短十进制写法传输,与 usagekit.Rate 的编码一致。输入与输出必填,缓存三格缺席表示按
// 输入价计。
type ModelCatalogPrice struct {
	// EffectiveFrom 是生效日 YYYY-MM-DD,含当天。
	EffectiveFrom string   `json:"effective_from"`
	Input         *float64 `json:"input"`
	Output        *float64 `json:"output"`
	CacheRead     *float64 `json:"cache_read,omitempty"`
	CacheWrite5m  *float64 `json:"cache_write_5m,omitempty"`
	CacheWrite1h  *float64 `json:"cache_write_1h,omitempty"`
}
