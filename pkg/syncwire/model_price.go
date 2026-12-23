package syncwire

import (
	"crypto/sha256"
	"encoding/hex"
)

// ModelPricePayload 是 kind=model_price 的载荷:账号对「一家供应商 + 一个完整模型名或
// 系列写法」的自定义单价,美元 / 百万 token,对全部日期生效。清除单价就是删除这一行,
// 之后再自定义用新的同步标识(墓碑不会复活)。
//
// 取值规则归 pkg/usagekit(ValidatePrice / ValidatePattern),两端都用它校验,本包不重复:
// 输入与输出必填,缓存三格缺席表示按输入价计,而不是 0 元。
//
// **账号内自然键是(供应商, 整理后的名字)**,由 ModelPriceKey 算成一个值,走上行/下行项的
// ScopeSyncID 列,AgentredFingerprint 恒空。同一个键只留一行存活:两台设备各自新建时后推上来
// 的胜出,另一行落墓碑。同一个同步标识的供应商与名字(整理后)不变,换名字就是另一行。
type ModelPricePayload struct {
	// ProviderKey 是供应商的 provider_key(也是它的同步标识),与用量记录里的同一个值直接
	// 比较,不要求那家供应商还在。空串 = 未绑定供应商,它自成一个供应商,因此必须在场。
	ProviderKey string `json:"provider_key"`
	// Name 是用户写下的完整模型名,或带 * 的系列写法。
	Name         string   `json:"name"`
	Input        float64  `json:"input"`
	Output       float64  `json:"output"`
	CacheRead    *float64 `json:"cache_read,omitempty"`
	CacheWrite5m *float64 `json:"cache_write_5m,omitempty"`
	CacheWrite1h *float64 `json:"cache_write_1h,omitempty"`
}

// ModelPriceKey 是 kind=model_price 的账号内自然键,放在 ScopeSyncID 列。normalizedName 是
// usagekit.Normalize(Name) 的结果 —— 本包零外部依赖,所以由调用方整理。
//
// 用摘要而不是把两段拼起来:名字没有长度上限,而那一列最长 128;拼接还要选一个不会出现在
// 两段里、又不被排序规则忽略的分隔符。
//
// server 从载荷自己算出这个值来判重,不信任上行项带来的那一个。
func ModelPriceKey(providerKey, normalizedName string) string {
	sum := sha256.Sum256([]byte(providerKey + "\x00" + normalizedName))
	return hex.EncodeToString(sum[:])
}
