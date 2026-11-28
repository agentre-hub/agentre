package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202611290202 删掉旧执行模型的表与列（spec 2026-11-25「迁移」：执行目标与按设备的
// 后端不复存在）。它们的内容已由 202611280101（后端 → 引擎配置、成员执行目标 → 引擎引用 /
// 约束 / 技能、会话与任务的后端引用 → 引擎配置）、202611280103（CLI 路径覆盖 → device_cli_paths、
// 设备顺序）与 202611290201（会话钉住的设备）转换完，此后没有任何代码读写它们。
//
// 删除（不可逆，项目未发布，按 docs/develop.md「When Touching Persistent Data」第 5 条硬删）：
//
//   - 表 agent_backends（按设备的后端）、agent_backend_cli_overlays（按后端 × 设备的 CLI 路径）、
//     agent_exec_targets（成员的有序执行目标）、agent_exec_target_overrides（本端执行目标顺序覆盖）；
//   - 列 chat_sessions.exec_agent_backend_id（会话钉住的执行目标档）、issues.agent_backend_id
//     （任务的执行后端）；
//   - 同步队列里这三种已删除对象类型的行（sync_outbound_queue / sync_inbound_queue /
//     sync_lost_changes 的 entity_type = agent_backend / agent_backend_cli / agent_exec_target）：
//     暂缓区里的这类行永远落不了地，30 天后会被当成「丢失的改动」报给用户；
//   - app_settings 里旧「后端配置补传」的一次性标记（sync.backend_config_requeue.<账号>）。
//
// 没有 Rollback：被删的表与列不再有读者，回滚只能建回空壳。
func migration202611290202() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611290202",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`DELETE FROM sync_outbound_queue WHERE entity_type IN ('agent_backend', 'agent_backend_cli', 'agent_exec_target')`,
				`DELETE FROM sync_inbound_queue WHERE entity_type IN ('agent_backend', 'agent_backend_cli', 'agent_exec_target')`,
				`DELETE FROM sync_lost_changes WHERE entity_type IN ('agent_backend', 'agent_backend_cli', 'agent_exec_target')`,
				`DELETE FROM app_settings WHERE key LIKE 'sync.backend_config_requeue.%'`,
				`DROP TABLE IF EXISTS agent_exec_target_overrides`,
				`DROP TABLE IF EXISTS agent_exec_targets`,
				`DROP TABLE IF EXISTS agent_backend_cli_overlays`,
				`DROP TABLE IF EXISTS agent_backends`,
				`ALTER TABLE chat_sessions DROP COLUMN exec_agent_backend_id`,
				`ALTER TABLE issues DROP COLUMN agent_backend_id`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
