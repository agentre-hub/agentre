package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202611290301 补 202611280104 漏掉的一处明文：「没能同步的改动」(sync_lost_changes)
// 里 kind=llm_provider 的那一版正文原样带着供应商的 api_key。202611280104 起 key 只存钥匙串,
// sync_svc 记新的留存记录时已去掉它(lostchange_key.go),恢复 / 按它新建时补上供应商现在的
// key;这里把迁移之前记下的那些行同样去掉。
//
//   - 合法 JSON 且带顶层 api_key 的行:json_remove 去掉这一个字段,其余正文不动;
//   - 不是合法 JSON 的行:正文清空(与 withoutProviderKey 同一判据 —— 解不开就可能仍带着 key)。
//
// 影响的数据:只动 entity_type = 'llm_provider' 的 sync_lost_changes.payload_json。幂等:去掉
// 之后的行不再被选中。不可逆:去掉的 key 不写回(钥匙串里的才是现值),没有 Rollback。
func migration202611290301() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611290301",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`UPDATE sync_lost_changes SET payload_json = ''
WHERE entity_type = 'llm_provider' AND payload_json <> '' AND NOT json_valid(payload_json)`,
				`UPDATE sync_lost_changes SET payload_json = json_remove(payload_json, '$.api_key')
WHERE entity_type = 'llm_provider' AND payload_json <> '' AND json_type(payload_json, '$.api_key') IS NOT NULL`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
