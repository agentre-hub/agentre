// Package model_price_entity 是自定义单价的实体（spec 2026-12-22-token-usage「计价规则」）。
package model_price_entity

import (
	"strings"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// ModelPrice 是用户给「一家供应商 + 一个完整模型名或系列」定的单价，对全部日期生效。
//
// 它只按 ProviderKey 这个值与用量对上，不引用供应商那一行：供应商删掉之后单价还在，旧账
// 不变。清除单价是软删；再自定义同一个模型是新的一行、新的同步标识。
type ModelPrice struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// ProviderKey 与 usage_entity.Record.ProviderKey 是同一个值；空 = 未绑定供应商。
	ProviderKey string `gorm:"column:provider_key;type:text;not null;default:''"`
	// Name 是用户写下的完整模型名，或带 * 的系列。
	Name string `gorm:"column:name;type:text;not null;default:''"`
	// NameKey 是整理后的 Name。同一家供应商下它在存活的行里唯一。
	NameKey    string        `gorm:"column:name_key;type:text;not null;default:''"`
	InputRate  usagekit.Rate `gorm:"column:input_rate;type:bigint;not null;default:0"`
	OutputRate usagekit.Rate `gorm:"column:output_rate;type:bigint;not null;default:0"`
	// 缓存三格为 NULL = 没填，按输入价计；0 是「免费」，两者不同。
	CacheReadRate    *usagekit.Rate `gorm:"column:cache_read_rate;type:bigint"`
	CacheWrite5mRate *usagekit.Rate `gorm:"column:cache_write_5m_rate;type:bigint"`
	CacheWrite1hRate *usagekit.Rate `gorm:"column:cache_write_1h_rate;type:bigint"`

	Status     int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`

	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

// TableName 固定表名。
func (*ModelPrice) TableName() string { return "model_prices" }

// IsActive 报告这一行还没被清除。
func (p *ModelPrice) IsActive() bool { return p != nil && p.Status == consts.ACTIVE }

// New 校验一条单价并建成行。本机保存与同步落地走的是同一份规则；不合法时返回
// *usagekit.FieldError，指出是哪个字段。
func New(providerKey, name string, draft usagekit.PriceDraft) (*ModelPrice, error) {
	name = strings.TrimSpace(name)
	key := usagekit.Normalize(name)
	if key == "" {
		return nil, &usagekit.FieldError{Field: usagekit.FieldName, Reason: usagekit.ReasonRequired}
	}
	if strings.Contains(key, "*") {
		if err := usagekit.ValidatePattern(name); err != nil {
			return nil, err
		}
	}
	price, err := usagekit.ValidatePrice(draft)
	if err != nil {
		return nil, err
	}
	return &ModelPrice{
		ProviderKey: strings.TrimSpace(providerKey), Name: name, NameKey: key,
		InputRate: price.Input, OutputRate: price.Output,
		CacheReadRate: price.CacheRead, CacheWrite5mRate: price.CacheWrite5m, CacheWrite1hRate: price.CacheWrite1h,
		Status: consts.ACTIVE,
	}, nil
}

// Custom 是交给取价规则的那一份。
func (p *ModelPrice) Custom() usagekit.CustomPrice {
	return usagekit.CustomPrice{
		ProviderKey: p.ProviderKey, Name: p.Name,
		Price: usagekit.Price{
			Input: p.InputRate, Output: p.OutputRate,
			CacheRead: p.CacheReadRate, CacheWrite5m: p.CacheWrite5mRate, CacheWrite1h: p.CacheWrite1hRate,
		},
	}
}
