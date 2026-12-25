// Package app_setting_entity 维护 App 全局 key-value 设置项的充血实体。
//
// 服务侧设置持久化到 SQLite；纯前端体验偏好（主题、窗口尺寸等）继续走 localStorage。
package app_setting_entity

import (
	"context"
	"net"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// 预定义的 key 常量。新增 key 时在这里登记，避免 service 层散写魔法字符串。
const (
	KeyProxyListenHost = "proxy.listen_host"
	KeyProxyListenPort = "proxy.listen_port"

	// KeyDownloadMirror 下载镜像前缀；空串表示直连 GitHub。
	KeyDownloadMirror = "update.download_mirror"
	// KeyLastUpdateCheck 上次"检查更新"的 Unix 时间戳，启动自动检查用它做 24h 节流。
	KeyLastUpdateCheck = "update.last_check"
	// KeySkippedUpdateVersion 用户点「跳过此版本」的版本号；空串表示没有跳过任何版本。
	// 只压制到达提示与设置入口红点，不影响状态栏常驻的「有新版本」陈述。
	KeySkippedUpdateVersion = "update.skipped_version"

	// KeyDeviceLocalFirst 「在这台电脑上，本机始终排第一」（"true"/"false"）；缺省开启。
	// 只存在这台桌面端上，不随账号同步（spec 2026-11-25 决策 5）。
	KeyDeviceLocalFirst = "device.local_first"

	// KeyConsoleTerminalAllowed 是否允许控制台在这台电脑上开终端（"true"/"false"）；缺省不允许。
	// 只存本机、不参与同步。由「设置 → 设备」的开关写入（spec 2026-12-22-app-panels 决策 13）。
	KeyConsoleTerminalAllowed = "device.console_terminal"

	// KeyDebugLogging 是否开启 debug 级别日志（"true"/"false"）；缺省关闭。
	// 由「设置 → 版本 & 更新」开关写入。
	KeyDebugLogging = "logger.debug_enabled"

	// 通知设置。bool 型存 "true"/"false"。
	KeyNotifyEnabled           = "notify.enabled"             // 通知总开关
	KeyNotifyOnlyWhenUnfocused = "notify.only_when_unfocused" // 仅窗口未激活时通知
	KeyNotifySystem            = "notify.system"              // 系统原生通知
	KeyNotifyToast             = "notify.toast"               // 应用内 toast

	// KeyFilesOpenAction 单击一个文件时的去向："preview"（app 内预览）/ "external"
	// （交给系统默认应用）。缺省 preview —— 键不存在时由前端兜底，服务端不写入缺省值。
	KeyFilesOpenAction = "files.open_action"

	// KeyTabsGroupNewByProject 新建对话的标签页是否插到同一顶层项目族最后一个标签页右侧
	// （"true"/"false"）；缺省关闭——键不存在时由前端兜底。只存本机、不参与同步。
	// 由「设置 → 外观 → 标签页」开关写入（spec 2026-11-17-group-new-tabs-by-project）。
	KeyTabsGroupNewByProject = "tabs.group_new_by_project"

	// KeyClaudeNativeMemory 是否保留 Claude Code 自带的 auto-memory（"true"/"false"）；
	// 缺省保留。只存本机、不参与同步；关闭后仅本机新启动的 Claude Code 进程在
	// --settings 里带 autoMemoryEnabled:false。
	KeyClaudeNativeMemory = "memory.claude_native"

	// KeyUILanguage 界面当前语言（UILanguageZhCN / UILanguageEn），由前端在启动与切换
	// 语言时上报；注入会话的记忆段落里的固定文字跟随它（spec 2026-11-11 决策 16）。
	// 只存本机、不参与同步，不走 Update 的白名单（经 SetUILanguage 写）。
	KeyUILanguage = "ui.language"

	// KeyCtlSkillDeclined 用户是否在设置页主动卸载过 ctl 控制通道技能包（"true"/"false"）；
	// 缺省未拒绝。卸载时置真、（重新）安装时清除；启动期把它当第一道闸——为真则整段跳过
	// 自动安装。不走 app_settings_svc.Update 的白名单，直接经 app_setting_repo 读写，
	// 参见 internal/bootstrap/debug_logging.go 与 internal/pkg/ctlskill。
	KeyCtlSkillDeclined = "ctlskill.declined"
)

// DefaultProxyListenHost 缺省监听地址 —— loopback，只允许本机访问。
const DefaultProxyListenHost = "127.0.0.1"

// DefaultProxyListenPort 缺省监听端口。
// 选 52401 是为了避开常见服务端口段。
const DefaultProxyListenPort = 52401

// AppSetting 一行 key-value 设置项记录。
type AppSetting struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// Key 是自然键，落在唯一索引上：Set 的 ON CONFLICT(key) 认的就是它。
	Key        string `gorm:"column:key;type:text;not null;uniqueIndex"`
	Value      string `gorm:"column:value;type:text;not null"`
	Updatetime int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
}

// TableName 绑定表名。
func (*AppSetting) TableName() string { return "app_settings" }

// IsProxyKey 判断当前 key 是否属于本地 HTTP 代理段，service 层用它决定是否触发 Restart。
func (s *AppSetting) IsProxyKey() bool {
	if s == nil {
		return false
	}
	return strings.HasPrefix(s.Key, "proxy.")
}

// ValidateProxyHost 校验 proxy.listen_host 取值是否为合法 IP。
// 空字符串视为非法（service 层调用前已 TrimSpace）。
func ValidateProxyHost(ctx context.Context, v string) error {
	t := strings.TrimSpace(v)
	if t == "" {
		return i18n.NewError(ctx, code.AppSettingInvalidHost)
	}
	if net.ParseIP(t) == nil {
		return i18n.NewError(ctx, code.AppSettingInvalidHost)
	}
	return nil
}

// ValidateProxyPort 校验 proxy.listen_port 取值是否为 [0, 65535] 的整数。
// 0 表示随机分配。
func ValidateProxyPort(ctx context.Context, v string) error {
	t := strings.TrimSpace(v)
	if t == "" {
		return i18n.NewError(ctx, code.AppSettingInvalidPort)
	}
	n, err := strconv.Atoi(t)
	if err != nil {
		return i18n.NewError(ctx, code.AppSettingInvalidPort)
	}
	if n < 0 || n > 65535 {
		return i18n.NewError(ctx, code.AppSettingInvalidPort)
	}
	return nil
}

// ParseProxyPort 帮助 bootstrap / svc 从 raw value 解析端口；解析失败返回 0。
func ParseProxyPort(v string) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > 65535 {
		return 0
	}
	return n
}

// ParseDebugLogging 解析 logger.debug_enabled 取值；"true"/"1"/"yes"/"on"（忽略大小写、
// 前后空白）视为开启，其余一律关闭。给 bootstrap 启动恢复开关时复用。
func ParseDebugLogging(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}

// ValidateFileOpenAction 校验 files.open_action 取值（service 层调用前已 TrimSpace）。
// 空串同样非法：这个键没有「撤销」语义，读不到键才是缺省。
func ValidateFileOpenAction(ctx context.Context, v string) error {
	switch strings.TrimSpace(v) {
	case "preview", "external":
		return nil
	}
	return i18n.NewError(ctx, code.InvalidParameter)
}

// ValidateBoolSetting 校验布尔型设置项取值，仅接受 "true"/"false"（service 层调用前已 TrimSpace）。
func ValidateBoolSetting(ctx context.Context, v string) error {
	switch strings.TrimSpace(v) {
	case "true", "false":
		return nil
	}
	return i18n.NewError(ctx, code.AppSettingInvalidBool)
}

// ParseBoolSetting 解析布尔型设置项；仅 "true" 视为开启，其余（含空）关闭。
func ParseBoolSetting(v string) bool {
	return strings.TrimSpace(v) == "true"
}

// 界面语言：与前端 i18n 的 SupportedLanguage 一一对应。
const (
	UILanguageZhCN = "zh-CN"
	UILanguageEn   = "en"
)

// ParseUILanguage 把上报的界面语言规范成 UILanguageZhCN / UILanguageEn；不认识的返回 ok=false。
func ParseUILanguage(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "zh-cn":
		return UILanguageZhCN, true
	case "en":
		return UILanguageEn, true
	}
	return "", false
}
