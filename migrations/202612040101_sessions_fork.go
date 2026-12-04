package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612040101 给 chat_sessions 加分叉来源与待派生两对列
// (spec docs/specs/2026-12-04-chat-fork-branch.md):分支会话记住它是从哪条会话的哪条
// 回复分出来的、分叉那一刻的来源标题,以及首轮要从原 CLI 会话的哪个位置派生出新会话。
//
// 四列都是「只在建档时写一次」的来源 / 待办,不是可整行回写的配置列 —— 与 cwd /
// engine_profile_id / exec_* / event_cursor 同一类,因此不在 sessionUpdateWhitelist 里。
// 存量会话一律零值 = 不是分支、没有待派生,不需要回填。
func migration202612040101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612040101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`ALTER TABLE chat_sessions ADD COLUMN forked_from_session_id BIGINT NOT NULL DEFAULT 0`,
				`ALTER TABLE chat_sessions ADD COLUMN forked_from_message_id BIGINT NOT NULL DEFAULT 0`,
				`ALTER TABLE chat_sessions ADD COLUMN forked_from_title TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE chat_sessions ADD COLUMN pending_fork_provider_session_id TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE chat_sessions ADD COLUMN pending_fork_anchor TEXT NOT NULL DEFAULT ''`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
