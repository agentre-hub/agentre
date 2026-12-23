package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612220104 清空 Claude Code 会话存着的上下文长度(spec 2026-12-22-token-usage
// 「上下文长度」)。chat_sessions.context_window 只放后端实测,而 Claude Code 从不上报窗口:以前
// 存进去的是按模型名查表得来的数字,留着会一直压过用户填的与模型资料。CLI 按自己的设置压缩的那种
// 真数字,下一轮启动时会重新报上来。
//
// 引擎类型取会话钉住的引擎配置(已删的配置行还在,照样认得)。查不到配置行的会话按只有 Claude
// Code 才留得下的痕迹认:启动时的权限模式是 acceptEdits / bypassPermissions(Codex 只有 default
// 与 plan,其余后端不记),或记过启动模式且回复出自 claude 模型。两样都没有就分不出是哪个后端,
// 保留原值,不清别的后端的实测。
func migration202612220104() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612220104",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`UPDATE chat_sessions SET context_window = 0
WHERE context_window > 0
  AND engine_profile_id IN (SELECT id FROM engine_profiles WHERE type = 'claudecode')`,
				`UPDATE chat_sessions SET context_window = 0
WHERE context_window > 0
  AND engine_profile_id NOT IN (SELECT id FROM engine_profiles)
  AND (permission_mode_at_launch IN ('acceptEdits', 'bypassPermissions')
    OR (permission_mode_at_launch != '' AND EXISTS (
      SELECT 1 FROM chat_messages m
      WHERE m.session_id = chat_sessions.id AND m.role = 'assistant' AND m.model LIKE 'claude%')))`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
