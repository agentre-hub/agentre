package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612100101 给 agents 加成员在引擎配置之上的模型 / 力度覆盖列
// (spec docs/specs/2026-12-10-member-model-override.md):模型覆盖的来源、供应商来源的
// provider_key / model_key、CLI 来源的运行时类型与 CLI 模型,以及力度覆盖。
//
// 六列都是执行设置,只由 agent_repo.UpdateEngineSettings 这一个窄写口写(整行回写一律
// Omit),与 engine_profile_id / exec_constraint_json / skill_grants_* 同一类。存量成员
// 一律零值 = 没有覆盖,行为不变,不需要回填。
func migration202612100101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612100101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`ALTER TABLE agents ADD COLUMN model_override_source TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE agents ADD COLUMN model_override_provider_key TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE agents ADD COLUMN model_override_model_key TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE agents ADD COLUMN model_override_runtime TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE agents ADD COLUMN model_override_cli_model TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE agents ADD COLUMN reasoning_effort_override TEXT NOT NULL DEFAULT ''`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
