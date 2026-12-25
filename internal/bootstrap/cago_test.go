package bootstrap

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/database/db"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/session_dispatch_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/session_issue_link_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/workspace_fs_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/claudecode"
	"github.com/agentre-hub/agentre/internal/pkg/deviceidentity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/paths"
	"github.com/agentre-hub/agentre/internal/pkg/sqlitesnap"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/repository/workspace_fs_repo"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/device_pref_svc"
	"github.com/agentre-hub/agentre/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
	"github.com/agentre-hub/agentre/migrations"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func TestInitCreatesCagoRuntime(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	cfg := runtime.Config()
	if cfg == nil {
		t.Fatal("Config() returned nil")
	}
	if cfg.AppName != "agentre" {
		t.Fatalf("AppName = %q, want agentre", cfg.AppName)
	}
	if cfg.Env != configs.TEST {
		t.Fatalf("Env = %q, want %q", cfg.Env, configs.TEST)
	}
	// 默认不开 debug —— debug 日志改由 app_settings 开关控制（见 applyDebugLoggingOnBoot）。
	if cfg.Debug {
		t.Fatal("Debug = true, want false (default)")
	}
	if got := runtime.DataDir(); got != dataDir {
		t.Fatalf("DataDir = %q, want %q", got, dataDir)
	}

	var loggerCfg struct {
		Level   string
		LogFile struct {
			Filename string
		}
	}
	if err := cfg.Scan(context.Background(), "logger", &loggerCfg); err != nil {
		t.Fatalf("Scan(logger) error = %v", err)
	}
	if loggerCfg.Level != "info" {
		t.Fatalf("logger level = %q, want info", loggerCfg.Level)
	}
	wantLog := filepath.Join(dataDir, "logs", "agentre.log")
	if loggerCfg.LogFile.Filename != wantLog {
		t.Fatalf("log filename = %q, want %q", loggerCfg.LogFile.Filename, wantLog)
	}

	// SQLite 文件已被创建在 dataDir 下，且 gormigrate 跟踪表存在
	dbPath := filepath.Join(dataDir, "agentre.db")
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("sqlite file %s missing: %v", dbPath, err)
	}

	gormDB := db.Default()
	if gormDB == nil {
		t.Fatal("db.Default() returned nil")
	}
	if !gormDB.Migrator().HasTable("migrations") {
		t.Fatal("gormigrate 'migrations' tracking table not created")
	}

	if _, err := os.Stat(filepath.Join(dataDir, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("config.json should not be created, stat error = %v", err)
	}
}

// TestInitCreatesOnlyCurrentDatabaseSchema pins the database baseline: a fresh
// install creates the current model directly, without first materializing
// columns that no table carries any more.
func TestInitCreatesOnlyCurrentDatabaseSchema(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	gormDB := db.Default()
	for table, columns := range map[string][]string{
		"llm_providers":       {"default_model_key", "sync_id", "sync_origin_fingerprint", "reach_mode", "reach_devices_json"},
		"llm_provider_models": {"model_key", "model_id", "text_only"},
		"engine_profiles":     {"type", "name", "llm_provider_key", "model_key", "env_json", "reasoning_effort", "config_json", "is_account_default", "status", "sync_id", "sync_origin_fingerprint"},
		"device_prefs":        {"device_fingerprint", "labels_json", "sort_order", "status", "sync_id", "sync_origin_fingerprint"},
		"device_cli_paths":    {"runtime_type", "device_fingerprint", "cli_path", "status", "sync_id", "sync_origin_fingerprint"},
		"agents":              {"sync_origin_fingerprint", "memory_enabled", "engine_profile_id", "exec_constraint_json", "skill_grants_runtime", "skill_grants_json"},
		"departments":         {"sync_origin_fingerprint", "default_engine_profile_id"},
		"projects":            {"sync_origin_fingerprint", "default_device_fingerprint"},
		"project_agents":      {"sync_origin_fingerprint"},
		// device_id 是由指纹解析出的本地缓存(实体包注释),写入路径显式带这一列——
		// 它一旦缺席,整张表就只读不可写。
		"project_locations":   {"device_id", "device_fingerprint", "sync_origin_fingerprint"},
		"chat_sessions":       {"model_key", "engine_profile_id", "cwd", "exec_device_fingerprint", "conversation_id", "memory_snapshot", "memory_snapshot_taken"},
		"chat_messages":       {"first_token_ms", "tokens_per_sec", "device_fingerprint"},
		"chat_message_blocks": {"message_id", "idx", "type", "tool_call_id", "codec", "data"},
		// 任务并入账号级同步组，三张表各带六列同步元数据；issues 另有执行归属三列。
		"issues":         {"engine_profile_id", "device_fingerprint", "llm_provider_key", "llm_model_key", "sync_id", "sync_origin_fingerprint"},
		"labels":         {"sync_id", "sync_account_id", "sync_version", "sync_updated_at", "sync_origin_fingerprint", "sync_deleted_at"},
		"issue_labels":   {"sync_id", "sync_account_id", "sync_version", "sync_updated_at", "sync_origin_fingerprint", "sync_deleted_at"},
		"memories":       {"owner_kind", "owner_id", "summary", "prev_summary", "state", "changed_at", "sync_id", "sync_origin_fingerprint"},
		"plugin_sources": {"name", "url", "ref", "status", "sync_id", "sync_origin_fingerprint"},
		"plugins":        {"key", "name", "version", "enabled", "source_json", "manifest_json", "config_json", "placement_json", "tool_modes_json", "agent_sync_ids_json", "auto_grant", "excluded_agent_sync_ids_json", "link_json", "local_only", "local_dir", "status", "sync_id", "sync_origin_fingerprint"},
		"web_apps":       {"name", "icon", "html", "origin_conversation_id", "panel_json", "shareable", "status", "sync_id", "sync_origin_fingerprint"},
		"device_apps":    {"app_id", "name", "kind", "state", "source", "source_json", "dir", "managed", "autostart", "uses_agents", "visitor_aware", "entry", "config_json", "agent_access_json"},
		"app_sessions":   {"conversation_id", "subject_kind", "subject_id", "kind", "person", "created_at"},
		// 工作根认领集合(spec 2026-11-24「识别信号 · 认领」):重启后仍在。
		"session_work_roots": {"session_id", "path", "worktree"},
		// 附带的插件每台设备只预装一次，记录与插件行分开。
		"plugin_preinstalls": {"plugin_key", "createtime"},
		// 审阅模块 v2：五张同步表 + 仅本地的附件缓存状态表。
		"reviews":            {"reviewers_json", "human_verdict", "human_verdict_round", "sync_id", "sync_origin_fingerprint"},
		"review_activities":  {"note", "attachments_json", "checklist_json", "thread_sync_ids_json", "to_agent_id", "to_agent_sync_id", "sync_id", "sync_origin_fingerprint"},
		"review_threads":     {"anchor", "attachment_sha256", "x", "y", "item_id", "chat_reply_conversation", "chat_reply_message", "chat_reply_agent_id", "chat_reply_agent_sync_id", "chat_reply_at", "sync_id", "sync_origin_fingerprint"},
		"review_comments":    {"attachments_json", "to_agents_json", "delivered_conversation", "delivered_queue_id", "sync_id", "sync_origin_fingerprint"},
		"review_marks":       {"review_id", "round", "item_id", "actor_kind", "actor_agent_id", "actor_agent_sync_id", "mark", "draft", "sync_id", "sync_origin_fingerprint"},
		"review_attachments": {"id", "sha256", "size", "mime", "state", "upload_error", "attempts", "next_retry_at", "last_referenced_at", "createtime", "updatetime"},
		// 用量账本：独立于消息与会话，归属在记账那一刻定下。
		"usage_records": {"conversation_id", "dedupe_id", "agent_sync_id", "project_sync_id", "project_id", "backend_type", "provider_key", "model", "subagent", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens", "device_fingerprint", "createtime"},
		// 累计计数的基线:按 (conversation_id, name) 唯一。
		"usage_baselines": {"id", "conversation_id", "name", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens", "updatetime"},
		"model_prices":    {"provider_key", "name", "name_key", "input_rate", "output_rate", "cache_read_rate", "cache_write_5m_rate", "cache_write_1h_rate", "status", "createtime", "updatetime", "sync_id", "sync_account_id", "sync_version", "sync_updated_at", "sync_origin_fingerprint", "sync_deleted_at"},
		// 会话关联与派发记录按对话标识认会话，随账号同步。
		"session_issue_links": {"id", "conversation_id", "issue_id", "status", "createtime", "sync_id", "sync_account_id", "sync_version", "sync_updated_at", "sync_origin_fingerprint", "sync_deleted_at"},
		"session_dispatches":  {"id", "dispatcher_conversation_id", "dispatched_conversation_id", "method", "task", "isolated", "run_status", "reply_message_id", "createtime", "finishtime", "remote", "dispatcher_saved", "dispatched_saved", "sync_pending", "status", "sync_id", "sync_account_id", "sync_version", "sync_updated_at", "sync_origin_fingerprint", "sync_deleted_at"},
	} {
		if !gormDB.Migrator().HasTable(table) {
			t.Errorf("current table %q was not created", table)
			continue
		}
		present := realColumns(t, gormDB, table)
		for _, column := range columns {
			if !present[column] {
				t.Errorf("current column %s.%s was not created", table, column)
			}
		}
	}

	// 决策 14/16 的改名:机器指纹一律叫 device_fingerprint、同步来源一律叫
	// sync_origin_fingerprint。旧名不保留兼容列(决策 22),因此旧名在全新库上
	// 必须一个都不存在——这是编译期抓不到的那一类。
	for table, columns := range map[string][]string{
		"llm_providers": {"model", "max_output", "context_window", "sync_origin"},
		// 正文改存 chat_message_blocks 一块一行,单列形态不再存在。
		"chat_messages":     {"blocks_json", "device_id"},
		"agents":            {"sync_origin"},
		"departments":       {"sync_origin"},
		"projects":          {"sync_origin"},
		"project_agents":    {"sync_origin"},
		"project_locations": {"daemon_fingerprint", "sync_origin"},
		// 会话钉住的执行目标档随旧执行模型一起删除（spec 2026-11-25），钉住的是引擎配置。
		"chat_sessions": {"exec_daemon_fingerprint", "exec_agent_backend_id"},
		// 任务的执行后端换成了引擎配置引用。
		"issues": {"agent_backend_id"},
		// 引擎配置不带设备：设备字段与 CLI 路径都不属于它（决策 2 / 13）。
		"engine_profiles": {"device_fingerprint", "cli_path"},
		// 审阅 v2 移除的旧列：描述归入轮次动态，审阅者收进 reviewers_json，评论不再挂 activity_id。
		"reviews":         {"description", "reviewer_kind", "reviewer_agent_id", "reviewer_agent_sync_id", "reviewer_conversation", "reviewer_device_fingerprint"},
		"review_comments": {"activity_id"},
		// 会话的本机主键在别的机器上指向别的会话，关联行与派发记录不带它。
		"session_issue_links": {"session_id"},
		"session_dispatches":  {"dispatcher_session_id", "dispatched_session_id"},
	} {
		present := realColumns(t, gormDB, table)
		for _, column := range columns {
			if present[column] {
				t.Errorf("legacy column %s.%s must not exist in the fresh baseline", table, column)
			}
		}
	}

	// 旧执行模型（按设备的后端、执行目标与它的本端顺序覆盖、按后端 × 设备的 CLI 路径）
	// 被引擎配置 + 设备取代（spec 2026-11-25），全新库上一张都不该有。旧的脚本 Hook 两张表
	// 被自动化取代（spec 2026-12-10 决策 18），同样不在全新库里留下。
	for _, table := range []string{
		"agent_backends", "agent_backend_cli_overlays", "agent_exec_targets", "agent_exec_target_overrides",
		"hooks", "hook_events",
	} {
		if gormDB.Migrator().HasTable(table) {
			t.Errorf("legacy table %q must not exist in the fresh baseline", table)
		}
	}

	// 块表的三个索引(spec 2026-08-27-schema-overhaul「改动清单一」):
	// UNIQUE(message_id, idx) 决定重组顺序并按消息取块、(tool_call_id, type, message_id)
	// 是块级操作的定位键、(type, message_id) 是派生视图「按类型取块」那一路。索引缺失
	// 编译期抓不到,也不会让任何用例变红 —— 只是悄悄退回全表串扫,正是本轮要消灭的形态。
	for _, index := range []string{
		"ux_chat_message_blocks_message_idx",
		"idx_chat_message_blocks_tool_call",
		"idx_chat_message_blocks_type_message",
	} {
		if !gormDB.Migrator().HasIndex("chat_message_blocks", index) {
			t.Errorf("index %q on chat_message_blocks was not created", index)
		}
	}

	// 对话身份那一列上的唯一索引(spec 2026-08-31 决策 12):它既是「一条对话在本机
	// 只有一行」的约束,也是 conversation_id → 本地主键那一次查询的走法。索引缺失
	// 编译期抓不到,只会让反向寻址退回全表串扫、并放任重复行落库。
	if !gormDB.Migrator().HasIndex("chat_sessions", "ux_chat_sessions_conversation_id") {
		t.Error("unique index ux_chat_sessions_conversation_id on chat_sessions was not created")
	}

	// 索引**存在**证明不了它会被用上,而「按定位键点查」正是拆块表要买到的那件东西。
	// 定位键索引是部分索引且带 ORDER BY 那一列,两个条件各自都能让 SQLite 悄悄改选
	// (type, message_id) 去扫遍全库的 subagent_state 块:
	//   - 少了查询侧的 tool_call_id <> '',SQLite 证不出绑定变量满足部分索引的
	//     WHERE 子句,这个索引根本不进候选集;
	//   - 少了索引侧的第三列 message_id,它满足不了 ORDER BY message_id DESC,代价
	//     模型据此改选顺带满足排序的那一个。
	// 两处都是「用例全绿、库悄悄慢 250 倍」,所以这里对着真正的查询计划断言,而不是
	// 只数索引名。查询与 chat_repo.findSubagentStateBlock 逐字同形。
	var plan []struct {
		Detail string `gorm:"column:detail"`
	}
	if err := gormDB.Raw(
		"EXPLAIN QUERY PLAN SELECT * FROM `chat_message_blocks`"+
			" JOIN `chat_messages` ON `chat_messages`.`id` = `chat_message_blocks`.`message_id`"+
			" WHERE `chat_messages`.`session_id` = ? AND `chat_message_blocks`.`type` = ?"+
			" AND `chat_message_blocks`.`tool_call_id` = ? AND `chat_message_blocks`.`tool_call_id` <> ''"+
			" ORDER BY `chat_message_blocks`.`message_id` DESC LIMIT 1",
		1, "subagent_state", "tu-1",
	).Scan(&plan).Error; err != nil {
		t.Fatalf("explain subagent_state locator query: %v", err)
	}
	var planText string
	for _, row := range plan {
		planText += row.Detail + "\n"
	}
	if !strings.Contains(planText, "idx_chat_message_blocks_tool_call") {
		t.Errorf("subagent_state locator must be an index point lookup on idx_chat_message_blocks_tool_call, got plan:\n%s", planText)
	}

}

// TestModelPriceRoundTripOnTheRealSchema 自定义单价在真的表上走一遍：留空与 0 元分得开；清除
// 之后同一个模型能马上再自定义（唯一约束只管存活的行），用的是新的同步标识。
func TestModelPriceRoundTripOnTheRealSchema(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRE_ENV", "test")
	ctx := context.Background()
	runtime, err := Init(ctx)
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	svc := model_price_svc.Default()
	set := func(input float64) {
		t.Helper()
		output, free := 2.5, 0.0
		if err := svc.Set(ctx, &model_price_svc.SetRequest{
			ProviderKey: "deleted-provider", Name: "Claude-Opus*",
			Price: usagekit.PriceDraft{Input: &input, Output: &output, CacheRead: &free},
		}); err != nil {
			t.Fatalf("Set(%v) error = %v", input, err)
		}
	}
	set(1)
	set(1.000001)
	prices, err := svc.List(ctx)
	if err != nil || len(prices) != 1 {
		t.Fatalf("List() = %+v, %v; want one price", prices, err)
	}
	got := prices[0].Price
	if got.Input != 1_000_001 || got.Output != 2_500_000 || got.CacheRead == nil || *got.CacheRead != 0 || got.CacheWrite5m != nil {
		t.Fatalf("stored price = %+v", got)
	}

	if err := svc.Clear(ctx, "deleted-provider", "claude-opus*"); err != nil {
		t.Fatalf("Clear() error = %v", err)
	}
	set(3)
	var syncIDs []string
	if err := db.Default().Table("model_prices").Order("id").Pluck("sync_id", &syncIDs).Error; err != nil {
		t.Fatalf("read sync ids: %v", err)
	}
	if len(syncIDs) != 2 || syncIDs[0] == "" || syncIDs[0] == syncIDs[1] {
		t.Fatalf("sync ids = %q, want a new one after clearing", syncIDs)
	}
}

// TestUsageOverviewOnTheRealSchema 用量从记账到「用量」页走一遍真的表:落库即通知,派到
// agentred 上由对方上报的同样计入,合并项目后立刻算在保留的项目上。
func TestUsageOverviewOnTheRealSchema(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRE_ENV", "test")
	ctx := context.Background()
	runtime, err := Init(ctx)
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)
	notified := 0
	usage_view_svc.SetChangeEmitter(func() { notified++ })
	t.Cleanup(func() { usage_view_svc.SetChangeEmitter(nil) })
	usage_view_svc.Default().Reload() // 同一进程里别的用例可能已经汇总过另一个库

	one, err := project_svc.Default().Create(ctx, &project_svc.CreateProjectRequest{Name: "one", Path: t.TempDir()})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	two, err := project_svc.Default().Create(ctx, &project_svc.CreateProjectRequest{Name: "two", Path: t.TempDir()})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	record := func(dedupeID string, projectID int64, reportedBy devicefp.Carrier, output int64) {
		t.Helper()
		if err := usage_svc.Ledger().Record(ctx, usage_svc.Attribution{
			ConversationID: "conv-1", AgentSyncID: agent_entity.DefaultAgentSyncID, ProjectID: projectID,
			BackendType: "claudecode", ReportedBy: reportedBy,
		}, []usage.Entry{{DedupeID: dedupeID, Model: "claude-opus-5-6", Tokens: usage.Tokens{Input: 1, Output: output}}}); err != nil {
			t.Fatalf("Record(%s) error = %v", dedupeID, err)
		}
	}
	record("m1", one.ID, "", 10)
	record("m2", two.ID, "sha256:box", 32)
	if notified != 2 {
		t.Errorf("notified %d times, want 2", notified)
	}

	projects := func() map[string]int64 {
		t.Helper()
		out, err := usage_view_svc.Default().Overview(ctx, &usage_view_svc.OverviewRequest{Range: usage_view_svc.Range7Days})
		if err != nil {
			t.Fatalf("Overview() error = %v", err)
		}
		if len(out.Agents) != 1 || out.Agents[0].Kind != "" || out.Agents[0].Tokens.Output != 42 {
			t.Fatalf("agents = %+v, want the CEO agent with 42 output tokens", out.Agents)
		}
		got := map[string]int64{}
		for _, r := range out.Projects {
			got[r.Name] = r.Tokens.Output
		}
		return got
	}
	if got := projects(); len(got) != 2 || got["one"] != 10 || got["two"] != 32 {
		t.Fatalf("projects = %v", got)
	}
	kept, err := project_svc.Default().Merge(ctx, &project_svc.MergeProjectsRequest{SourceID: two.ID, TargetID: one.ID})
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	if got := projects(); len(got) != 1 || got[kept.Name] != 42 {
		t.Fatalf("projects after merge = %v, want everything under %s", got, kept.Name)
	}
}

// TestBillOnTheRealSchema 改单价后账单重算,走一遍真的表与内置的官方价:已绑定供应商的显示现在的
// 名字,钥匙串锁着也照样能看;系列、单独定价与清除都立刻反映在金额上。
func TestBillOnTheRealSchema(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRE_ENV", "test")
	ctx := context.Background()
	runtime, err := Init(ctx)
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)
	usage_view_svc.Default().Reload()
	if err := db.Ctx(ctx).Exec("INSERT INTO llm_providers (type, name, provider_key, status) VALUES ('anthropic', 'relay one', 'relay', 1)").Error; err != nil {
		t.Fatalf("insert provider: %v", err)
	}
	record := func(dedupeID, provider, model string, source usage.Source) {
		t.Helper()
		if err := usage_svc.Ledger().Record(ctx, usage_svc.Attribution{
			ConversationID: "conv-1", AgentSyncID: agent_entity.DefaultAgentSyncID, BackendType: "claudecode", ProviderKey: provider,
		}, []usage.Entry{{DedupeID: dedupeID, Model: model, Source: source, Tokens: usage.Tokens{Input: 1_000_000, Output: 1_000_000}}}); err != nil {
			t.Fatalf("Record(%s) error = %v", dedupeID, err)
		}
	}
	record("m1", "relay", "example-preview", usage.SourceProxy) // 绑了供应商的只认代理记的
	record("m2", "", "claude-sonnet-4-5-20250929", usage.SourceBackend)

	locked := keychain.Default()
	keychain.SetDefault(lockedKeychain{})
	t.Cleanup(func() { keychain.SetDefault(locked) })
	bill := func() *usage_view_svc.Bill {
		t.Helper()
		out, err := usage_view_svc.Default().Bill(ctx, &usage_view_svc.BillRequest{})
		if err != nil {
			t.Fatalf("Bill() error = %v", err)
		}
		return out
	}
	check := func(step, providers, unbound string) {
		t.Helper()
		if got := bill(); got.Providers.USD != providers || got.Unbound.USD != unbound {
			t.Errorf("%s: providers = %s, unbound = %s; want %s, %s", step, got.Providers.USD, got.Unbound.USD, providers, unbound)
		}
	}
	check("official price only", "0", "18")
	if got := bill().Groups; len(got) != 2 || got[0].Provider.Name != "relay one" || got[0].Rows[0].Source != usagekit.SourceUnpriced {
		t.Fatalf("groups = %+v", got)
	}

	set := func(name string, input, output float64) {
		t.Helper()
		req := &model_price_svc.SetRequest{ProviderKey: "relay", Name: name, Price: usagekit.PriceDraft{Input: &input, Output: &output}}
		if err := model_price_svc.Default().Set(ctx, req); err != nil {
			t.Fatalf("Set(%s) error = %v", name, err)
		}
	}
	set("example-*", 0.1, 0.000001)
	check("series price", "0.100001", "18")
	set("example-preview", 3, 4)
	check("own price wins", "7", "18")
	if err := model_price_svc.Default().Clear(ctx, "relay", "example-preview"); err != nil {
		t.Fatalf("Clear() error = %v", err)
	}
	check("back to the series", "0.100001", "18")
	prices, err := usage_view_svc.Default().Prices(ctx)
	if err != nil {
		t.Fatalf("Prices() error = %v", err)
	}
	if rows := prices.Groups[0].Rows; len(rows) != 2 || !rows[0].Series || rows[0].Covers != 1 || rows[1].PricedBy != "example-*" {
		t.Errorf("rows = %+v", rows)
	}
}

// lockedKeychain 是锁着的钥匙串:什么都读不出。
type lockedKeychain struct{}

func (lockedKeychain) Get(string) (string, error) { return "", errors.New("locked") }
func (lockedKeychain) Set(string, string) error   { return errors.New("locked") }
func (lockedKeychain) Delete(string) error        { return errors.New("locked") }

// TestSQLiteDSNShape 回归(design decisions 1/2/5, docs/specs/2026-08-07-autonomous-turn-resilience.md
// 「SQLite 事务与锁定行为」):DSN 必须带 _txlock=immediate,令所有事务以 BEGIN
// IMMEDIATE 开启 —— 写锁在 BEGIN 时即取,冲突走 busy handler 等锁,而不是像默认的
// deferred 事务那样在写升级时撞 SQLITE_BUSY 立即失败(实测 0.2ms 内即报错,busy
// handler 根本不参与)。同时带 _pragma=synchronous(NORMAL)(WAL 下仍崩溃安全),且不
// 再带 busy_timeout —— glebarez 驱动在每个连接建立时无条件硬编码执行
// `pragma BUSY_TIMEOUT(5000)`(glebarez/go-sqlite@v1.21.2/sqlite.go:880,早于处理
// _pragma),该 DSN 参数从未改变过任何行为,保留只会让读代码的人误以为超时是本项目
// 配置的、可调的。
func TestSQLiteDSNShape(t *testing.T) {
	dsn := sqliteDSN(filepath.Join(t.TempDir(), "x.db"))

	if !strings.Contains(dsn, "_txlock=immediate") {
		t.Fatalf("dsn = %q, want it to contain _txlock=immediate", dsn)
	}
	if !strings.Contains(dsn, "_pragma=synchronous(NORMAL)") {
		t.Fatalf("dsn = %q, want it to contain _pragma=synchronous(NORMAL)", dsn)
	}
	if strings.Contains(dsn, "busy_timeout") {
		t.Fatalf("dsn = %q, must not contain busy_timeout (driver hardcodes it unconditionally on every connection)", dsn)
	}
}

// TestSQLiteDSNAppliesPragmas 用真驱动验证 _pragma 参数确实生效,而不只是字符串拼对:
// synchronous 落到 NORMAL(=1)。busy_timeout 保持驱动硬编码的 5000 不变 —— 证明拿掉
// DSN 里冗余的 busy_timeout 参数没有回归实际行为(问题 2)。
func TestSQLiteDSNAppliesPragmas(t *testing.T) {
	gormDB, err := gorm.Open(sqlite.Open(sqliteDSN(filepath.Join(t.TempDir(), "x.db"))), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open() error = %v", err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB() error = %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	var sync int
	if err := gormDB.Raw("PRAGMA synchronous").Scan(&sync).Error; err != nil {
		t.Fatalf("PRAGMA synchronous query error = %v", err)
	}
	if sync != 1 {
		t.Fatalf("synchronous = %d, want 1 (NORMAL)", sync)
	}

	var busyTimeout int
	if err := gormDB.Raw("PRAGMA busy_timeout").Scan(&busyTimeout).Error; err != nil {
		t.Fatalf("PRAGMA busy_timeout query error = %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000 (driver default, unaffected by removing the DSN param)", busyTimeout)
	}

	// 检查点之后 -wal 文件截回 64 MiB 以内。
	var journalSizeLimit int64
	if err := gormDB.Raw("PRAGMA journal_size_limit").Scan(&journalSizeLimit).Error; err != nil {
		t.Fatalf("PRAGMA journal_size_limit query error = %v", err)
	}
	if journalSizeLimit != 64<<20 {
		t.Fatalf("journal_size_limit = %d, want %d (64 MiB)", journalSizeLimit, 64<<20)
	}

	// 新建的库必须是 INCREMENTAL(=2):空闲页回收(spaceReclaimer)只在这个模式下归还
	// 空间,而模式只能在建表之前定下(之后要整库 VACUUM 才能改)。
	if err := gormDB.Exec("CREATE TABLE probe (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("create probe table error = %v", err)
	}
	var autoVacuum int
	if err := gormDB.Raw("PRAGMA auto_vacuum").Scan(&autoVacuum).Error; err != nil {
		t.Fatalf("PRAGMA auto_vacuum query error = %v", err)
	}
	if autoVacuum != 2 {
		t.Fatalf("auto_vacuum = %d, want 2 (INCREMENTAL) on a freshly created database", autoVacuum)
	}
}

// Given 界面一次刷新并发发出几十条查询
// When 一批接一批地来
// Then 连接留着复用,不在每批之间关掉重开 —— 开一个连接要重读整个 schema,比这些查询本身贵
// 上千倍。
func TestConfigurePoolReusesConnectionsAcrossBursts(t *testing.T) {
	gormDB, err := gorm.Open(sqlite.Open(sqliteDSN(filepath.Join(t.TempDir(), "x.db"))), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open() error = %v", err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB() error = %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	configurePool(context.Background(), gormDB)

	const burst = 40
	for range 3 {
		conns := make([]*sql.Conn, 0, burst)
		for range burst {
			conn, err := sqlDB.Conn(context.Background())
			if err != nil {
				t.Fatalf("Conn() error = %v", err)
			}
			conns = append(conns, conn)
		}
		for _, conn := range conns {
			if err := conn.Close(); err != nil {
				t.Fatalf("conn.Close() error = %v", err)
			}
		}
	}

	stats := sqlDB.Stats()
	if stats.MaxIdleClosed != 0 || stats.OpenConnections != burst {
		t.Fatalf("closed %d connections between bursts, %d left open; want 0 closed and %d reused",
			stats.MaxIdleClosed, stats.OpenConnections, burst)
	}
	// 不设上限:事务里再取一个连接的代码会和等写锁的事务互相等。
	if stats.MaxOpenConnections != 0 {
		t.Fatalf("MaxOpenConnections = %d, want 0 (unlimited)", stats.MaxOpenConnections)
	}
}

// TestConvertToWALSucceedsOnFreshDatabase 回归(design decisions 3/4,规范「journal
// 模式」):启动时对数据库执行一次 WAL 转换,无竞争时必须成功生效。
func TestConvertToWALSucceedsOnFreshDatabase(t *testing.T) {
	gormDB, err := gorm.Open(sqlite.Open(sqliteDSN(filepath.Join(t.TempDir(), "x.db"))), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open() error = %v", err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB() error = %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	convertToWAL(context.Background(), gormDB)

	var mode string
	if err := gormDB.Raw("PRAGMA journal_mode").Scan(&mode).Error; err != nil {
		t.Fatalf("PRAGMA journal_mode query error = %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
}

// TestConvertToWALContinuesOnFailure 回归(design decision 4):转换失败(典型是转换
// 时刻另有连接持有写锁,见规范「journal 模式」)不当作致命错误 —— 这只是一次性能优
// 化,应用可用性不能靠它;失败只记警告、不返回错误,数据库继续以当前 journal 模式运
// 行,下次启动重试。用真驱动:开一条独立连接以 BEGIN IMMEDIATE(DSN _txlock=immediate)
// 持有写锁不提交,验证 convertToWAL 在冲突下既不 panic 也不改变现有 journal 模式。
func TestConvertToWALContinuesOnFailure(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "x.db")

	victim, err := gorm.Open(sqlite.Open(sqliteDSN(dbPath)), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open(victim) error = %v", err)
	}
	victimSQL, err := victim.DB()
	if err != nil {
		t.Fatalf("victim.DB() error = %v", err)
	}
	t.Cleanup(func() { _ = victimSQL.Close() })
	if err := victim.Exec("CREATE TABLE t (id INTEGER)").Error; err != nil {
		t.Fatalf("create table: %v", err)
	}

	blocker, err := gorm.Open(sqlite.Open(sqliteDSN(dbPath)), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open(blocker) error = %v", err)
	}
	blockerSQL, err := blocker.DB()
	if err != nil {
		t.Fatalf("blocker.DB() error = %v", err)
	}
	t.Cleanup(func() { _ = blockerSQL.Close() })

	tx := blocker.Begin()
	if tx.Error != nil {
		t.Fatalf("blocker.Begin() error = %v", tx.Error)
	}
	if err := tx.Exec("INSERT INTO t (id) VALUES (1)").Error; err != nil {
		t.Fatalf("blocker insert: %v", err)
	}
	t.Cleanup(func() { tx.Rollback() })

	convertToWAL(context.Background(), victim) // 冲突下不得 panic

	var mode string
	if err := victim.Raw("PRAGMA journal_mode").Scan(&mode).Error; err != nil {
		t.Fatalf("PRAGMA journal_mode query error = %v", err)
	}
	if mode == "wal" {
		t.Fatalf("journal_mode = wal, want unchanged — conversion should have failed while blocker holds the write lock")
	}
}

// TestInitIgnoresAGENTREDebugEnv 回归：旧的 AGENTRE_DEBUG 环境变量已被砍掉，
// 改由「设置 → 版本 & 更新 → Debug 日志」开关控制。即使设置该变量，启动也必须
// 保持默认 info 级别、cfg.Debug=false。
func TestInitIgnoresAGENTREDebugEnv(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv("AGENTRE_DEBUG", "true") // legacy var must be ignored

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	cfg := runtime.Config()
	if cfg.Debug {
		t.Fatal("Debug = true; AGENTRE_DEBUG must be ignored (use the in-app Debug toggle)")
	}

	var loggerCfg struct{ Level string }
	if err := cfg.Scan(context.Background(), "logger", &loggerCfg); err != nil {
		t.Fatalf("Scan(logger) error = %v", err)
	}
	if loggerCfg.Level != "info" {
		t.Fatalf("logger level = %q, want info", loggerCfg.Level)
	}
}

// TestInitRefusesInvalidBuildChannel: a binary built with a channel flag outside
// stable/beta/nightly/dev must refuse to start with the reason, instead of
// silently reading or writing some channel's data.
func TestInitRefusesInvalidBuildChannel(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	paths.SetBuildChannelForTest(t, "release")

	runtime, err := Init(context.Background())
	if err == nil {
		runtime.Close()
		t.Fatal("Init() succeeded with an invalid build channel, want failure")
	}
	for _, want := range []string{`"release"`, "stable, beta, nightly, dev"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Init() error = %q, want it to mention %s", err, want)
		}
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "agentre.db")); !os.IsNotExist(statErr) {
		t.Fatalf("database must not be created for an invalid channel, stat error = %v", statErr)
	}
}

func TestSeedCEOAgent(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	gdb := db.Default()
	var count int64
	if err := gdb.Table("agents").Where("system_badge = ?", "DEFAULT").Count(&count).Error; err != nil {
		t.Fatalf("count CEO agent: %v", err)
	}
	if count != 1 {
		t.Fatalf("CEO agent count = %d, want 1", count)
	}

	var ceoSyncID string
	if err := gdb.Table("agents").Where("system_badge = ?", "DEFAULT").
		Select("sync_id").Row().Scan(&ceoSyncID); err != nil {
		t.Fatalf("scan CEO agent sync ID: %v", err)
	}
	if ceoSyncID != agent_entity.DefaultAgentSyncID {
		t.Fatalf("CEO agent sync ID = %q, want canonical %q", ceoSyncID, agent_entity.DefaultAgentSyncID)
	}

	var deptCount int64
	if err := gdb.Table("departments").Count(&deptCount).Error; err != nil {
		t.Fatalf("count departments: %v", err)
	}
	if deptCount != 0 {
		t.Fatalf("departments count = %d, want 0 (no default seed)", deptCount)
	}

	// 回归 Problem 20 / 决策 26:202612010102 的 CEO agent 种子用
	// strftime('%s','now')（秒），全仓其余时间戳统一 UnixMilli——那一行的
	// createtime/updatetime 曾被解释成 1970 年附近。追加的补丁迁移把
	// < 1e11 的种子时间戳换算成毫秒；在全新库上跑完整条迁移链后，这一行应当
	// 已经是毫秒量级（> 1e11，即公元 1973 年之后）而不是秒量级。
	const millisecondFloor = 100_000_000_000
	var ceoCreatetime, ceoUpdatetime int64
	if err := gdb.Table("agents").Where("system_badge = ?", "DEFAULT").
		Select("createtime, updatetime").Row().Scan(&ceoCreatetime, &ceoUpdatetime); err != nil {
		t.Fatalf("scan CEO agent timestamps: %v", err)
	}
	if ceoCreatetime < millisecondFloor {
		t.Fatalf("CEO agent createtime = %d, want a millisecond epoch (> %d); seconds-to-milliseconds patch migration did not run",
			ceoCreatetime, millisecondFloor)
	}
	if ceoUpdatetime < millisecondFloor {
		t.Fatalf("CEO agent updatetime = %d, want a millisecond epoch (> %d); seconds-to-milliseconds patch migration did not run",
			ceoUpdatetime, millisecondFloor)
	}
}

// TestInitRegistersProjectLocationRepo 回归：远端 backend 拉 cwd 时会走
// project_location_repo.ProjectLocation()；bootstrap 漏注册会导致前端只看到
// 「Agent 调用失败：project_location_repo not registered」。
func TestInitRegistersProjectLocationRepo(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	prev := project_location_repo.ProjectLocation()
	project_location_repo.RegisterProjectLocation(nil)
	t.Cleanup(func() { project_location_repo.RegisterProjectLocation(prev) })

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	if project_location_repo.ProjectLocation() == nil {
		t.Fatal("project_location_repo.ProjectLocation() = nil after Init; bootstrap forgot to RegisterProjectLocation")
	}
}

// TestInitLetsAWorkRootBeClaimed 证明全新库上工作根认领集合真能落库、重复认领幂等、
// 能撤销:repo 层 sqlmock 只验 SQL 拼写(那边是 MySQL 方言),碰不到 SQLite 上
// ON CONFLICT DO NOTHING 与唯一索引的真实行为。
func TestInitLetsAWorkRootBeClaimed(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	ctx := context.Background()
	repo := workspace_fs_repo.WorkRoot()
	if repo == nil {
		t.Fatal("workspace_fs_repo.WorkRoot() = nil after Init; bootstrap forgot to RegisterWorkRoot")
	}
	for i := 0; i < 2; i++ {
		if err := repo.Create(ctx, &workspace_fs_entity.WorkRoot{SessionID: 42, Path: "/repo/.worktrees/x", Worktree: "x"}); err != nil {
			t.Fatalf("Create() #%d error = %v; 重复认领必须幂等", i+1, err)
		}
	}
	if err := repo.Create(ctx, &workspace_fs_entity.WorkRoot{SessionID: 43, Path: "/repo/.worktrees/x", Worktree: "x"}); err != nil {
		t.Fatalf("Create() other session error = %v", err)
	}
	rows, err := repo.ListBySession(ctx, 42)
	if err != nil || len(rows) != 1 || rows[0].Worktree != "x" {
		t.Fatalf("ListBySession(42) = %+v, %v; want one row with worktree x", rows, err)
	}
	if err := repo.Delete(ctx, 42, "/repo/.worktrees/x"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if rows, _ := repo.ListBySession(ctx, 42); len(rows) != 0 {
		t.Fatalf("ListBySession(42) after Delete = %+v, want empty", rows)
	}
	if err := repo.DeleteBySession(ctx, 43); err != nil {
		t.Fatalf("DeleteBySession() error = %v", err)
	}
	if rows, _ := repo.ListBySession(ctx, 43); len(rows) != 0 {
		t.Fatalf("ListBySession(43) after DeleteBySession = %+v, want empty", rows)
	}
}

// TestInitLetsADispatchBeRecorded 证明全新库上派发关系表真能落库、状态能推进、终态不被
// 迟到写入改回、要上传的列得出来、别的设备那条在本机没有会话时留着不显示、会话删除时两个
// 方向都清得掉(repo 层 sqlmock 只验 SQL 拼写)。
func TestInitLetsADispatchBeRecorded(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	ctx := context.Background()
	repo := session_dispatch_repo.SessionDispatch()
	if repo == nil {
		t.Fatal("session_dispatch_repo.SessionDispatch() = nil after Init; bootstrap forgot to RegisterSessionDispatch")
	}
	addSession(t, db.Default(), 1, "conv-1")
	addSession(t, db.Default(), 2, "conv-2")
	row := &session_dispatch_entity.SessionDispatch{
		DispatcherConversationID: "conv-1", DispatchedConversationID: "conv-2", Method: session_dispatch_entity.MethodAgrctlSend,
		Task: "t", Isolated: true, Status: session_dispatch_entity.StatusQueued,
	}
	if err := repo.Create(ctx, row); err != nil || row.ID == 0 || row.SyncID == "" {
		t.Fatalf("Create() = id %d, sync id %q, %v", row.ID, row.SyncID, err)
	}
	claims := []session_dispatch_repo.UploadClaim{{ID: row.ID, New: true, DispatcherSaved: true, DispatchedSaved: true}}
	if err := repo.Claim(ctx, 7, claims); err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if pending, err := repo.ListPending(ctx, 7); err != nil || len(pending) != 0 {
		t.Fatalf("ListPending(7) after Claim = %+v, %v; want empty", pending, err)
	}
	done, err := repo.UpdateState(ctx, row.ID, session_dispatch_repo.StateChange{Status: "completed", Finishtime: 9, ReplyMessageID: 5})
	if err != nil || done == nil || done.SyncID != row.SyncID || done.SyncAccountID != 7 {
		t.Fatalf("UpdateState(completed) = %+v, %v; want the updated row", done, err)
	}
	if late, err := repo.UpdateState(ctx, row.ID, session_dispatch_repo.StateChange{Status: "running"}); err != nil || late != nil {
		t.Fatalf("UpdateState(running) = %+v, %v; want nothing changed", late, err)
	}
	if pending, err := repo.ListPending(ctx, 7); err != nil || len(pending) != 1 {
		t.Fatalf("ListPending(7) after a status change = %+v, %v; want the row", pending, err)
	}
	rows, err := repo.ListByDispatcher(ctx, 1)
	if err != nil || len(rows) != 1 || rows[0].Status != "completed" || rows[0].ReplyMessageID != 5 || !rows[0].Isolated ||
		rows[0].DispatcherSessionID != 1 || rows[0].DispatchedSessionID != 2 {
		t.Fatalf("ListByDispatcher(1) = %+v, %v; want one completed isolated row with reply 5", rows, err)
	}

	elsewhere := &session_dispatch_entity.SessionDispatch{
		DispatcherConversationID: "conv-1", DispatchedConversationID: "conv-3", Method: "agent_call", Status: "running",
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "elsewhere-1"},
	}
	if err := repo.SaveFromSync(ctx, elsewhere); err != nil {
		t.Fatalf("SaveFromSync() error = %v", err)
	}
	if rows, _ := repo.ListByDispatcher(ctx, 1); len(rows) != 1 {
		t.Fatalf("ListByDispatcher(1) = %+v; a record whose session is not here must stay hidden", rows)
	}
	addSession(t, db.Default(), 3, "conv-3")
	if rows, _ := repo.ListByDispatched(ctx, 3); len(rows) != 1 || !rows[0].Remote {
		t.Fatalf("ListByDispatched(3) = %+v, want the record from the other device", rows)
	}
	if n, err := repo.FinishUnfinished(ctx, "canceled", 11); err != nil || n != 0 {
		t.Fatalf("FinishUnfinished() = %d, %v; another device's record is not ours to finish", n, err)
	}

	if err := db.Default().Exec(`UPDATE chat_sessions SET status = 2 WHERE id = 2`).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteBySession(ctx, 2); err != nil {
		t.Fatalf("DeleteBySession() error = %v", err)
	}
	kept := &session_dispatch_entity.SessionDispatch{}
	if err := db.Default().First(kept, row.ID).Error; err != nil || kept.IsActive() || kept.Task != "" {
		t.Fatalf("the deleted record = %+v, %v; want it soft deleted without the task text", kept, err)
	}
	if rows, _ := repo.ListByDispatcher(ctx, 1); len(rows) != 1 {
		t.Fatalf("ListByDispatcher(1) after deleting session 2 = %+v, want only the other record", rows)
	}
}

// TestSessionDispatchesMadeBeforeSyncStayLocal 已有的派发记录在升级后照常显示,但永远不在要
// 上传的里面;会话已删的那条不搬。
func TestSessionDispatchesMadeBeforeSyncStayLocal(t *testing.T) {
	gormDB := openMigratedSQLite(t, "session-dispatches-upgrade.db")
	addSession(t, gormDB, 1, "conv-1")
	addSession(t, gormDB, 2, "conv-2")
	addSession(t, gormDB, 3, "conv-3")
	for _, stmt := range []string{
		`DROP TABLE session_dispatches`,
		`DELETE FROM migrations WHERE id = '202612250102'`,
		`CREATE TABLE session_dispatches (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	dispatcher_session_id INTEGER NOT NULL,
	dispatched_session_id INTEGER NOT NULL,
	method TEXT NOT NULL,
	task TEXT NOT NULL DEFAULT '',
	isolated INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'queued',
	reply_message_id INTEGER NOT NULL DEFAULT 0,
	createtime BIGINT NOT NULL DEFAULT 0,
	finishtime BIGINT NOT NULL DEFAULT 0
)`,
		`CREATE INDEX ix_session_dispatches_dispatcher ON session_dispatches(dispatcher_session_id)`,
		`CREATE INDEX ix_session_dispatches_dispatched ON session_dispatches(dispatched_session_id)`,
		`INSERT INTO session_dispatches (id, dispatcher_session_id, dispatched_session_id, method, task, isolated, status, reply_message_id, createtime, finishtime)
VALUES (4, 1, 2, 'agent_call', 'old task', 1, 'running', 8, 100, 0), (6, 2, 1, 'agrctl_send', '', 0, 'completed', 0, 200, 300), (9, 1, 3, 'agrctl_send', '', 0, 'completed', 0, 300, 400)`,
		`UPDATE chat_sessions SET status = 2 WHERE id = 3`,
	} {
		if err := gormDB.Exec(stmt).Error; err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := migrations.RunMigrations(gormDB); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}

	ctx := db.WithContextDB(context.Background(), gormDB)
	repo := session_dispatch_repo.NewSessionDispatch()
	if n, err := repo.FinishUnfinished(ctx, "canceled", 500); err != nil || n != 1 {
		t.Fatalf("FinishUnfinished() = %d, %v; want the unfinished old record", n, err)
	}
	rows, err := repo.ListByDispatcher(ctx, 1)
	if err != nil || len(rows) != 1 || rows[0].Task != "old task" || !rows[0].Isolated || rows[0].ReplyMessageID != 8 ||
		rows[0].Status != "canceled" || rows[0].Createtime != 100 || rows[0].DispatchedSessionID != 2 {
		t.Fatalf("ListByDispatcher(1) = %+v, %v; want the old record of sessions 1 and 2", rows, err)
	}
	if rows, err := repo.ListByDispatched(ctx, 1); err != nil || len(rows) != 1 || rows[0].Finishtime != 300 {
		t.Fatalf("ListByDispatched(1) = %+v, %v", rows, err)
	}
	fresh := &session_dispatch_entity.SessionDispatch{
		DispatcherConversationID: "conv-1", DispatchedConversationID: "conv-2", Method: "agrctl_send", Status: "queued",
	}
	if err := repo.Create(ctx, fresh); err != nil {
		t.Fatalf("Create() after the upgrade error = %v", err)
	}
	pending, err := repo.ListPending(ctx, 7)
	if err != nil || len(pending) != 1 || pending[0].ID != fresh.ID {
		t.Fatalf("ListPending(7) = %+v, %v; want only the record made after the upgrade", pending, err)
	}
}

// TestWebAppsMadeBeforePanelsKeepTheDefaults 已有的网页应用在升级后按「没有声明」读：默认面板、可以
// 分享；声明了不能分享的照实存取。
func TestWebAppsMadeBeforePanelsKeepTheDefaults(t *testing.T) {
	gormDB := openMigratedSQLite(t, "web-apps-upgrade.db")
	for _, stmt := range []string{
		`ALTER TABLE web_apps DROP COLUMN panel_json`,
		`ALTER TABLE web_apps DROP COLUMN shareable`,
		`DELETE FROM migrations WHERE id = '202612250103'`,
		`INSERT INTO web_apps (name, html, sync_id) VALUES ('Calc', '<p/>', 'calc')`,
	} {
		if err := gormDB.Exec(stmt).Error; err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := migrations.RunMigrations(gormDB); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}

	ctx := db.WithContextDB(context.Background(), gormDB)
	repo := app_repo.NewWebApp()
	old, err := repo.FindBySyncID(ctx, "calc")
	if err != nil || old == nil || !old.Shareable {
		t.Fatalf("FindBySyncID(calc) = %+v, %v; want a shareable app", old, err)
	}
	if panel, err := old.GetPanel(); err != nil || !reflect.DeepEqual(panel, syncwire.DefaultAppPanel()) {
		t.Fatalf("GetPanel() = %+v, %v; want the default panel", panel, err)
	}
	if err := repo.Create(ctx, &app_entity.WebApp{Name: "Desk", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "desk"}}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if desk, err := repo.FindBySyncID(ctx, "desk"); err != nil || desk == nil || desk.Shareable {
		t.Fatalf("FindBySyncID(desk) = %+v, %v; want an app that cannot be shared", desk, err)
	}
}

// TestInitWiresTheClaudecodeHookLocations 钉死桌面端的 hook 位置簿接线:漏了它,本机
// Claude Code 会话的 PostToolUse hook 照常上报 cwd,却没人把它盖到工具事件上(agentred
// 那一侧由 internal/daemon 的同名回归盯着)。
func TestInitWiresTheClaudecodeHookLocations(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv("AGENTRE_PROXY_PORT", "0")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	if !claudecode.Default().HookLocationsConfigured() {
		t.Fatal("claudecode runtime has no hook location book after Init; bootstrap forgot SetHookLocations")
	}
}

// TestInitPublishesSessionCtlEndpoint 钉死 spec「会话级 token」的接线：bootstrap 拿到
// gateway 实际 URL 后，CLI 子进程的会话凭证来源就位，按 (agent, session) 签出端点与 token。
func TestInitPublishesSessionCtlEndpoint(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	// OS 选端口：同包其它用例起的 gateway 不关，固定端口会被占，gateway 降级、URL 为空。
	t.Setenv("AGENTRE_PROXY_PORT", "0")
	agentruntime.RegisterCtlCredentialSource(nil)
	t.Cleanup(func() { agentruntime.RegisterCtlCredentialSource(nil) })

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	creds := agentruntime.RunRequest{AgentID: 7, SessionID: 42}.CtlCredentials()
	if creds.Endpoint == "" || creds.Token == "" {
		t.Fatalf("session ctl credentials after Init = %+v, want endpoint and token", creds)
	}
	if ref, ok := ctl_svc.Default().VerifySessionToken(creds.Token); !ok || ref.AgentID != 7 || ref.SessionID != 42 {
		t.Fatalf("token does not verify against ctl_svc: ref=%+v ok=%v", ref, ok)
	}
}

// TestInitLetsAProjectLocationBeWritten 证明全新库上「给别的机器配项目路径」这条写
// 路径真的能落库。repo 层的单测按约定走 sqlmock,它验的是 SQL 拼写,永远碰不到真实
// schema —— 迁移漏建一列时那边照绿,而这里会红。
func TestInitLetsAProjectLocationBeWritten(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	ctx := context.Background()
	row := &project_location_entity.ProjectLocation{
		ProjectID:         1,
		DeviceID:          "1",
		DeviceFingerprint: "sha256:d0",
		Path:              "/srv/work",
	}
	if err := project_location_repo.ProjectLocation().Create(ctx, row); err != nil {
		t.Fatalf("Create() error = %v; 全新库上写不进项目位置,「给别的机器配路径」整个功能不可用", err)
	}

	got, err := project_location_repo.ProjectLocation().Get(ctx, row.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	// device_id 是由指纹解析出的本地缓存,读回来必须还是写进去的那个值。
	if got.DeviceID != "1" {
		t.Errorf("Get().DeviceID = %q, want %q", got.DeviceID, "1")
	}
	if got.Path != "/srv/work" {
		t.Errorf("Get().Path = %q, want %q", got.Path, "/srv/work")
	}
}

func TestInitDoesNotResetActiveSessions(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	gdb := db.Default()
	now := time.Now().UnixMilli()
	if err := gdb.Exec(`INSERT INTO chat_sessions (id, agent_id, title, agent_status, status, createtime, updatetime)
VALUES (?, ?, ?, ?, ?, ?, ?)`, 9001, 1, "still running", "running", 1, now, now).Error; err != nil {
		t.Fatalf("insert running session: %v", err)
	}

	runtime2, err := Init(context.Background())
	if err != nil {
		t.Fatalf("second Init() error = %v", err)
	}
	t.Cleanup(runtime2.Close)

	var got string
	if err := db.Default().Table("chat_sessions").Select("agent_status").Where("id = ?", 9001).Scan(&got).Error; err != nil {
		t.Fatalf("load session status: %v", err)
	}
	if got != "running" {
		t.Fatalf("agent_status after Init = %q, want running", got)
	}
}

func TestResetStaleActiveSessionsMarksRunningAndWaitingAsError(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	gdb := db.Default()
	now := time.Now().UnixMilli()
	rows := []struct {
		id     int64
		status string
	}{
		{9101, "running"},
		{9102, "waiting"},
		{9103, "idle"},
	}
	for _, row := range rows {
		// conversation_id 上有唯一索引:每一行都得有自己的身份,插空串会第二行就撞车。
		if err := gdb.Exec(`INSERT INTO chat_sessions (id, conversation_id, agent_id, title, agent_status, status, createtime, updatetime)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, row.id, testConversationID(row.id), 1, row.status, row.status, 1, now, now).Error; err != nil {
			t.Fatalf("insert %s session: %v", row.status, err)
		}
	}

	if err := ResetStaleActiveSessions(context.Background()); err != nil {
		t.Fatalf("ResetStaleActiveSessions() error = %v", err)
	}

	got := map[int64]string{}
	type row struct {
		ID          int64
		AgentStatus string
	}
	var out []row
	if err := db.Default().Table("chat_sessions").Select("id, agent_status").Where("id IN ?", []int64{9101, 9102, 9103}).Scan(&out).Error; err != nil {
		t.Fatalf("load statuses: %v", err)
	}
	for _, row := range out {
		got[row.ID] = row.AgentStatus
	}
	if got[9101] != "error" || got[9102] != "error" || got[9103] != "idle" {
		t.Fatalf("statuses after reset = %#v, want running/waiting error and idle unchanged", got)
	}
}

// TestResetStaleActiveSessionsLeavesRemoteSessionsAlone 钉死启动期清理的边界:跑在
// 远端 daemon 上的会话不归它管。
//
// 那一轮的执行者是另一台机器上的进程,它不随桌面 App 退出而消亡(R4:断连不终止会话)。
// 在连上那台 daemon 之前无从知道它是不是还在跑,一律翻成 error 就是报一个假失败;而一条
// 在桌面端离线期间没产出任何新内容的远端会话不会被补齐重放改写,那条假失败会**永久**
// 留在界面上 —— 恰好推翻「关掉 App 再打开,看得到这段时间远端跑出来的全部内容」。
// 远端会话的去向改由 chat_svc.CatchUpRemoteSessions 按 daemon 交回的生命周期逐条判定。
func TestResetStaleActiveSessionsLeavesRemoteSessionsAlone(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	gdb := db.Default()
	now := time.Now().UnixMilli()
	rows := []struct {
		id       int64
		deviceID int64
		fp       string
	}{
		{9201, 7, "sha256:beef"}, // 远端跑着:不动
		{9202, 0, ""},            // 本机:照旧翻 error
		{9203, 7, ""},            // 记了设备却没有实例标识:游标无从校验,按本机处理
	}
	for _, row := range rows {
		if err := gdb.Exec(`INSERT INTO chat_sessions (id, conversation_id, agent_id, title, agent_status, status, exec_device_id, exec_device_fingerprint, createtime, updatetime)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, row.id, testConversationID(row.id), 1, "t", "running", 1, row.deviceID, row.fp, now, now).Error; err != nil {
			t.Fatalf("insert session %d: %v", row.id, err)
		}
	}

	if err := ResetStaleActiveSessions(context.Background()); err != nil {
		t.Fatalf("ResetStaleActiveSessions() error = %v", err)
	}

	type row struct {
		ID          int64
		AgentStatus string
	}
	var out []row
	if err := db.Default().Table("chat_sessions").Select("id, agent_status").
		Where("id IN ?", []int64{9201, 9202, 9203}).Scan(&out).Error; err != nil {
		t.Fatalf("load statuses: %v", err)
	}
	got := map[int64]string{}
	for _, r := range out {
		got[r.ID] = r.AgentStatus
	}
	if got[9201] != "running" {
		t.Fatalf("remote session status = %q, want running (the daemon may still be running it)", got[9201])
	}
	if got[9202] != "error" || got[9203] != "error" {
		t.Fatalf("local session statuses = %#v, want both error", got)
	}
}

// testConversationID 给手工插进 chat_sessions 的测试行造一个身份。取值形态无所谓,
// 唯一索引只要求彼此不同 —— 生产上这个值由 chat_repo.Session().Create 铸。
func testConversationID(id int64) string {
	return fmt.Sprintf("0198f4c1-a000-7c0d-8b21-%012d", id)
}

// realColumns 交出某个表真实建出来的列名集合。
//
// 刻意不用 Migrator().HasColumn：SQLite 那一份实现是拿 `%列名%` 去 LIKE 建表语句的
// **文本**，于是注释里出现过的列名会被当成真的列。本轮就撞上了——chat_messages 的建表
// 注释里提了一句 project_locations 的某列，下面「旧列名必须不存在」那条断言就把那个名字
// 认成了列。断言一列建没建出来，本来就不该被注释左右；正向断言同样因此更严（以前它也可
// 能被别的表的同名列或一句注释碰巧蒙对）。
func realColumns(t *testing.T, gormDB *gorm.DB, table string) map[string]bool {
	t.Helper()
	types, err := gormDB.Migrator().ColumnTypes(table)
	if err != nil {
		t.Fatalf("read columns of %s: %v", table, err)
	}
	names := make(map[string]bool, len(types))
	for _, columnType := range types {
		names[columnType.Name()] = true
	}
	return names
}

// openMigratedSQLite 开一个空库并跑全链迁移,交出迁移后的库。
func openMigratedSQLite(t *testing.T, name string) *gorm.DB {
	t.Helper()
	gormDB, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), name)), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite %s: %v", name, err)
	}
	if err := migrations.RunMigrations(gormDB); err != nil {
		t.Fatalf("RunMigrations() on %s error = %v", name, err)
	}
	return gormDB
}

// TestEveryTableHasAutoIncrementIDPrimaryKey 钉死一条库级约定：迁移建出的每一张业务表
// 都以单列 `id` 为主键，且该列自增。
//
// 复合主键与自然主键都不算数 —— 一张表的行身份必须是一个与业务取值无关的数字。原来
// 的复合键/自然键降级为 UNIQUE 索引，它们表达的唯一性照旧成立。实体侧的同一条约定由
// internal/model/entity 的 TestEveryEntityHasAutoIncrementIDPrimaryKey 独立钉住：两侧
// 差一格，同一段代码就会在内存里和库里各认一套行身份。
func TestEveryTableHasAutoIncrementIDPrimaryKey(t *testing.T) {
	gormDB := openMigratedSQLite(t, "primary-keys.db")

	var tables []struct {
		Name string `gorm:"column:name"`
		SQL  string `gorm:"column:sql"`
	}
	if err := gormDB.Raw(`SELECT name, sql FROM sqlite_master
WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'migrations'`).Scan(&tables).Error; err != nil {
		t.Fatalf("list tables: %v", err)
	}
	if len(tables) == 0 {
		t.Fatal("migration chain produced no tables")
	}

	for _, table := range tables {
		t.Run(table.Name, func(t *testing.T) {
			var cols []struct {
				Name string `gorm:"column:name"`
				Type string `gorm:"column:type"`
				PK   int    `gorm:"column:pk"`
			}
			if err := gormDB.Raw(`SELECT name, type, pk FROM pragma_table_info(?)`, table.Name).
				Scan(&cols).Error; err != nil {
				t.Fatalf("pragma_table_info(%s): %v", table.Name, err)
			}
			var pk []string
			for _, col := range cols {
				if col.PK > 0 {
					pk = append(pk, col.Name)
					if col.Name == "id" && !strings.EqualFold(col.Type, "INTEGER") {
						t.Errorf("id column type = %q, want INTEGER", col.Type)
					}
				}
			}
			if len(pk) != 1 || pk[0] != "id" {
				t.Errorf("primary key = %v, want [id]", pk)
			}
			if !strings.Contains(strings.ToUpper(table.SQL), "AUTOINCREMENT") {
				t.Errorf("primary key is not AUTOINCREMENT; DDL:\n%s", table.SQL)
			}
		})
	}
}

// addSession 直接插一条存活的会话行，只填关联读口要的列。
func addSession(t *testing.T, gormDB *gorm.DB, id int64, conversationID string) {
	t.Helper()
	if err := gormDB.Exec(`INSERT INTO chat_sessions (id, conversation_id, agent_id, status) VALUES (?, ?, 1, 1)`, id, conversationID).Error; err != nil {
		t.Fatalf("insert session %d: %v", id, err)
	}
}

// TestInitLetsASessionBeLinkedToAnIssue 证明全新库上会话 ↔ 任务关联表真能落库:重复关联幂等
// (部分唯一索引 + 冲突忽略的真实 SQL)、按会话 / 按任务 / 计数互通、取消后能马上再关联、按任务
// 与按会话清理;账号里来的关联在本机没有那条会话时留着不显示,会话出现后就看得见(repo 层
// sqlmock 只验 SQL 拼写)。
func TestInitLetsASessionBeLinkedToAnIssue(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	ctx := context.Background()
	repo := session_issue_link_repo.SessionIssueLink()
	if repo == nil {
		t.Fatal("session_issue_link_repo.SessionIssueLink() = nil after Init; bootstrap forgot to RegisterSessionIssueLink")
	}
	addSession(t, db.Default(), 1, "conv-1")
	addSession(t, db.Default(), 2, "conv-2")
	addSession(t, db.Default(), 3, "conv-3")
	link := func(conversationID string, issueID int64, wantNew bool) {
		t.Helper()
		row, err := repo.Link(ctx, conversationID, issueID)
		if err != nil || (row != nil) != wantNew {
			t.Fatalf("Link(%s, %d) = %+v, %v; want new row = %v", conversationID, issueID, row, err, wantNew)
		}
	}
	link("conv-1", 10, true)
	link("conv-1", 10, false)
	link("conv-1", 11, true)
	link("conv-2", 10, true)
	if rows, err := repo.ListBySession(ctx, 1); err != nil || len(rows) != 2 || rows[0].SessionID != 1 {
		t.Fatalf("ListBySession(1) = %+v, %v; want two rows of session 1 (duplicate link ignored)", rows, err)
	}
	if rows, err := repo.ListByIssues(ctx, []int64{10}); err != nil || len(rows) != 2 || rows[1].SessionID != 2 {
		t.Fatalf("ListByIssues(10) = %+v, %v; want sessions 1 and 2", rows, err)
	}
	if counts, err := repo.CountByIssues(ctx, []int64{10, 11, 12}); err != nil || counts[10] != 2 || counts[11] != 1 || len(counts) != 2 {
		t.Fatalf("CountByIssues = %v, %v; want {10:2, 11:1}", counts, err)
	}
	removed, err := repo.Unlink(ctx, 1, 11)
	if err != nil || removed == nil {
		t.Fatalf("Unlink() = %+v, %v; want the removed row", removed, err)
	}
	if again, err := repo.Unlink(ctx, 1, 11); err != nil || again != nil {
		t.Fatalf("second Unlink() = %+v, %v; want nothing to remove", again, err)
	}
	link("conv-1", 11, true)
	relinked, _ := repo.ListByIssues(ctx, []int64{11})
	if len(relinked) != 1 || relinked[0].SyncID == removed.SyncID {
		t.Fatalf("relinked rows = %+v, want one row with a sync id other than %s", relinked, removed.SyncID)
	}

	remote := func(conversationID, syncID string, issueID int64) {
		t.Helper()
		if err := repo.UpsertFromSync(ctx, &session_issue_link_entity.SessionIssueLink{
			ConversationID: conversationID, IssueID: issueID, SyncMeta: syncmeta_entity.SyncMeta{SyncID: syncID},
		}); err != nil {
			t.Fatalf("UpsertFromSync(%s) error = %v", syncID, err)
		}
	}
	remote("conv-1", "remote-11", 11)
	if rows, _ := repo.ListByIssues(ctx, []int64{11}); len(rows) != 1 || rows[0].SyncID != "remote-11" {
		t.Fatalf("after the account sends the same pair: %+v, want the local row under its sync id", rows)
	}
	remote("conv-elsewhere", "remote-12", 12)
	if counts, _ := repo.CountByIssues(ctx, []int64{12}); len(counts) != 0 {
		t.Fatalf("CountByIssues(12) = %v, want a link without a local session to stay hidden", counts)
	}
	addSession(t, db.Default(), 4, "conv-elsewhere")
	if rows, _ := repo.ListBySession(ctx, 4); len(rows) != 1 || rows[0].IssueID != 12 {
		t.Fatalf("ListBySession(4) = %+v, want the link to show once its session exists", rows)
	}
	if err := repo.DeleteBySyncID(ctx, "remote-12"); err != nil {
		t.Fatalf("DeleteBySyncID() error = %v", err)
	}
	if rows, _ := repo.ListBySession(ctx, 4); len(rows) != 0 {
		t.Fatalf("ListBySession(4) after DeleteBySyncID = %+v, want empty", rows)
	}

	if err := repo.DeleteByIssue(ctx, 10); err != nil {
		t.Fatalf("DeleteByIssue() error = %v", err)
	}
	if rows, _ := repo.ListByIssues(ctx, []int64{10}); len(rows) != 0 {
		t.Fatalf("ListByIssues(10) after DeleteByIssue(10) = %+v, want empty", rows)
	}
	link("conv-3", 20, true)
	if err := db.Default().Exec(`UPDATE chat_sessions SET status = 2 WHERE id = 3`).Error; err != nil {
		t.Fatalf("soft delete session 3: %v", err)
	}
	if err := repo.DeleteBySession(ctx, 3); err != nil {
		t.Fatalf("DeleteBySession() error = %v", err)
	}
	unclaimed, err := repo.ListUnclaimed(ctx, 7)
	if err != nil || len(unclaimed) != 1 || unclaimed[0].IssueID != 11 {
		t.Fatalf("ListUnclaimed(7) = %+v, %v; want only the live link to issue 11", unclaimed, err)
	}
	if err := repo.Claim(ctx, 7, []int64{unclaimed[0].ID}); err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if rows, _ := repo.ListUnclaimed(ctx, 7); len(rows) != 0 {
		t.Fatalf("ListUnclaimed(7) after Claim = %+v, want empty", rows)
	}
	if err := repo.ReleaseUnversioned(ctx, 7); err != nil {
		t.Fatalf("ReleaseUnversioned() error = %v", err)
	}
	if rows, _ := repo.ListUnclaimed(ctx, 7); len(rows) != 1 {
		t.Fatalf("ListUnclaimed(7) after ReleaseUnversioned = %+v, want the link back", rows)
	}
}

// TestSessionIssueLinksMadeBeforeSyncAreKept 已有的关联在升级后照常显示,并各有自己的同步标识、
// 等着上传;会话已删的那条不搬。
func TestSessionIssueLinksMadeBeforeSyncAreKept(t *testing.T) {
	gormDB := openMigratedSQLite(t, "session-links-upgrade.db")
	addSession(t, gormDB, 1, "conv-1")
	addSession(t, gormDB, 2, "conv-2")
	addSession(t, gormDB, 3, "conv-3")
	for _, stmt := range []string{
		`DROP TABLE session_issue_links`,
		`DELETE FROM migrations WHERE id = '202612250101'`,
		`CREATE TABLE session_issue_links (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id INTEGER NOT NULL,
	issue_id INTEGER NOT NULL,
	createtime BIGINT NOT NULL DEFAULT 0
)`,
		`CREATE UNIQUE INDEX uk_session_issue_links_pair ON session_issue_links(session_id, issue_id)`,
		`CREATE INDEX ix_session_issue_links_issue ON session_issue_links(issue_id)`,
		`INSERT INTO session_issue_links (id, session_id, issue_id, createtime) VALUES (4, 1, 10, 100), (6, 2, 10, 200), (9, 3, 10, 300)`,
		`UPDATE chat_sessions SET status = 2 WHERE id = 3`,
	} {
		if err := gormDB.Exec(stmt).Error; err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := migrations.RunMigrations(gormDB); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}

	ctx := db.WithContextDB(context.Background(), gormDB)
	repo := session_issue_link_repo.NewSessionIssueLink()
	rows, err := repo.ListByIssues(ctx, []int64{10})
	if err != nil || len(rows) != 2 || rows[0].SessionID != 1 || rows[1].SessionID != 2 || rows[0].Createtime != 100 {
		t.Fatalf("ListByIssues(10) = %+v, %v; want the links of sessions 1 and 2", rows, err)
	}
	pending, err := repo.ListUnclaimed(ctx, 7)
	if err != nil || len(pending) != 2 || pending[0].SyncID == "" || pending[0].SyncID == pending[1].SyncID {
		t.Fatalf("ListUnclaimed(7) = %+v, %v; want both links with their own sync ids", pending, err)
	}
	if _, err := repo.Link(ctx, "conv-1", 11); err != nil {
		t.Fatalf("Link() after the upgrade error = %v", err)
	}
}

// TestInitLetsAnEngineProfileBeTheAccountDefault 证明全新库上引擎配置真能落库，且账号默认
// 能在两份配置之间移动：「先清后写」与部分唯一索引（至多一份活的账号默认）只有真 SQLite
// 才判得了——sqlmock 那边只验 SQL 拼写。
func TestInitLetsAnEngineProfileBeTheAccountDefault(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	prev := engine_profile_repo.EngineProfile()
	engine_profile_repo.RegisterEngineProfile(nil)
	t.Cleanup(func() { engine_profile_repo.RegisterEngineProfile(prev) })

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	repo := engine_profile_repo.EngineProfile()
	if repo == nil {
		t.Fatal("engine_profile_repo.EngineProfile() = nil after Init; bootstrap forgot to RegisterEngineProfile")
	}
	ctx := context.Background()
	first := &engine_profile_entity.EngineProfile{Type: "claudecode", Name: "Claude Code", IsAccountDefault: true, Status: 1}
	second := &engine_profile_entity.EngineProfile{Type: "codex", Name: "Codex", Sandbox: "read-only", Status: 1}
	for _, p := range []*engine_profile_entity.EngineProfile{first, second} {
		if err := repo.Create(ctx, p); err != nil {
			t.Fatalf("Create(%s) error = %v", p.Name, err)
		}
	}
	if err := repo.SetAccountDefault(ctx, second.ID); err != nil {
		t.Fatalf("SetAccountDefault() error = %v", err)
	}
	def, err := repo.FindAccountDefault(ctx)
	if err != nil || def == nil {
		t.Fatalf("FindAccountDefault() = %v, %v", def, err)
	}
	if def.ID != second.ID || def.Sandbox != "read-only" {
		t.Fatalf("account default = id %d sandbox %q, want id %d sandbox read-only", def.ID, def.Sandbox, second.ID)
	}
	var marked int64
	if err := db.Default().Raw("SELECT COUNT(*) FROM engine_profiles WHERE is_account_default = 1").Scan(&marked).Error; err != nil {
		t.Fatalf("count defaults: %v", err)
	}
	if marked != 1 {
		t.Fatalf("rows marked account default = %d, want 1", marked)
	}
}

// baselineMigrationIDs 是首发基线的七份迁移编号（spec 2026-11-30「迁移基线」）：
// 引擎、组织、设备、项目与看板、会话、账号与同步、应用。
//
// 编号全部是新取的：gormigrate 只按编号跳过已执行过的迁移，任何沿用旧链编号的基线
// 都会在旧库上被静默跳过，于是「旧库在第一条语句失败」这条边界根本不会被触发。
var baselineMigrationIDs = []string{
	"202612010101",
	"202612010102",
	"202612010103",
	"202612010104",
	"202612010105",
	"202612010106",
	"202612010107",
}

// baselineFreshRowCounts 是全新库跑完基线后**唯一**允许有数据的表及其行数：
// CEO 助手、五个内置标签、两条代理设置、server_state 单行。
var baselineFreshRowCounts = map[string]int64{
	"agents":       1,
	"labels":       5,
	"app_settings": 2,
	"server_state": 1,
}

// assertLedgerStartsWithBaseline 只固定开头七条：基线之后照常在末尾追加迁移。
func assertLedgerStartsWithBaseline(t *testing.T, ids []string) {
	t.Helper()
	n := len(baselineMigrationIDs)
	if len(ids) < n || strings.Join(ids[:n], ",") != strings.Join(baselineMigrationIDs, ",") {
		t.Fatalf("migrations ledger = %v, want it to start with %v", ids, baselineMigrationIDs)
	}
}

// TestBaselineMigrationsAreSevenFixedIDs 钉死首发基线的编号清单：全新库的迁移记录
// 必须以这七条开头，少一条、换了编号或中间插一条都会失败。
func TestBaselineMigrationsAreSevenFixedIDs(t *testing.T) {
	gormDB := openMigratedSQLite(t, "baseline-ids.db")

	var ids []string
	if err := gormDB.Raw("SELECT id FROM migrations ORDER BY id").Scan(&ids).Error; err != nil {
		t.Fatalf("read migrations ledger: %v", err)
	}
	assertLedgerStartsWithBaseline(t, ids)
}

// TestBaselineMigrationsSecondRunChangesNothing 钉死「重复启动不再执行」：第二次跑
// 迁移既不能新增迁移记录，也不能改写任何一行默认数据。
func TestBaselineMigrationsSecondRunChangesNothing(t *testing.T) {
	gormDB, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "second-run.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB(): %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	if err := migrations.RunMigrations(gormDB); err != nil {
		t.Fatalf("first RunMigrations() error = %v", err)
	}
	before := sqlitesnap.Take(t, gormDB)
	if err := migrations.RunMigrations(gormDB); err != nil {
		t.Fatalf("second RunMigrations() error = %v", err)
	}
	after := sqlitesnap.Take(t, gormDB)

	for _, line := range sqlitesnap.Diff(before, after) {
		t.Errorf("second migration run changed the database: %s", line)
	}
}

// TestBaselineMigrationsSeedExactlyTheFreshInstallRows 钉死全新库的默认数据与合并前
// 完全一致：只有这四张表有行，且每一格都对得上；其余业务表一览为空（含 device_prefs：
// 旧链的补写行是回填，不是全新安装该有的数据）。
func TestBaselineMigrationsSeedExactlyTheFreshInstallRows(t *testing.T) {
	gormDB := openMigratedSQLite(t, "baseline-rows.db")

	var tableNames []string
	if err := gormDB.Raw(`SELECT name FROM sqlite_master
WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'migrations' ORDER BY name`).
		Scan(&tableNames).Error; err != nil {
		t.Fatalf("list tables: %v", err)
	}
	for _, table := range tableNames {
		var count int64
		if err := gormDB.Table(table).Count(&count).Error; err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		want := baselineFreshRowCounts[table]
		if count != want {
			t.Errorf("%s row count = %d, want %d", table, count, want)
		}
	}
	for table := range baselineFreshRowCounts {
		found := false
		for _, name := range tableNames {
			if name == table {
				found = true
			}
		}
		if !found {
			t.Errorf("table %s is missing from the fresh baseline", table)
		}
	}

	assertFreshInstallCEORow(t, gormDB)
	assertFreshInstallLabelRows(t, gormDB)
	assertFreshInstallAppSettings(t, gormDB)
	assertFreshInstallServerState(t, gormDB)
}

type freshCEORow struct {
	ID                    int64  `gorm:"column:id"`
	Name                  string `gorm:"column:name"`
	Description           string `gorm:"column:description"`
	AvatarColor           string `gorm:"column:avatar_color"`
	AvatarIcon            string `gorm:"column:avatar_icon"`
	AvatarDataURL         string `gorm:"column:avatar_data_url"`
	SystemBadge           string `gorm:"column:system_badge"`
	DepartmentID          int64  `gorm:"column:department_id"`
	ParentAgentID         int64  `gorm:"column:parent_agent_id"`
	SortOrder             int64  `gorm:"column:sort_order"`
	PromptJSON            string `gorm:"column:prompt_json"`
	ToolsJSON             string `gorm:"column:tools_json"`
	Pinned                int    `gorm:"column:pinned"`
	Status                int    `gorm:"column:status"`
	Createtime            int64  `gorm:"column:createtime"`
	Updatetime            int64  `gorm:"column:updatetime"`
	SyncID                string `gorm:"column:sync_id"`
	SyncAccountID         int64  `gorm:"column:sync_account_id"`
	SyncVersion           int64  `gorm:"column:sync_version"`
	SyncUpdatedAt         int64  `gorm:"column:sync_updated_at"`
	SyncOriginFingerprint string `gorm:"column:sync_origin_fingerprint"`
	SyncDeletedAt         int64  `gorm:"column:sync_deleted_at"`
	MemoryEnabled         int    `gorm:"column:memory_enabled"`
	EngineProfileID       int64  `gorm:"column:engine_profile_id"`
	ExecConstraintJSON    string `gorm:"column:exec_constraint_json"`
	SkillGrantsRuntime    string `gorm:"column:skill_grants_runtime"`
	SkillGrantsJSON       string `gorm:"column:skill_grants_json"`
}

func assertFreshInstallCEORow(t *testing.T, gormDB *gorm.DB) {
	t.Helper()
	var rows []freshCEORow
	if err := gormDB.Table("agents").Find(&rows).Error; err != nil {
		t.Fatalf("read agents: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("agents = %d rows, want exactly the CEO seed", len(rows))
	}
	got := rows[0]
	const millisecondFloor = 100_000_000_000
	want := freshCEORow{
		ID: 1, Name: "CEO 助手", Description: "默认入口 · 不可删除", AvatarColor: "agent-1",
		SystemBadge: "DEFAULT", PromptJSON: "[]", ToolsJSON: `[{"key":"org","enabled":true}]`,
		Status: 1, Createtime: got.Createtime, Updatetime: got.Createtime,
		SyncID: agent_entity.DefaultAgentSyncID, MemoryEnabled: 1,
		ExecConstraintJSON: "{}", SkillGrantsJSON: "[]",
	}
	if got.Createtime < millisecondFloor || got.Updatetime != got.Createtime {
		t.Fatalf("CEO timestamps = %d/%d, want one millisecond epoch (> %d) for both",
			got.Createtime, got.Updatetime, millisecondFloor)
	}
	got.Createtime, got.Updatetime = want.Createtime, want.Updatetime
	if got != want {
		t.Fatalf("CEO row = %+v, want %+v", got, want)
	}
}

type freshLabelRow struct {
	ID                    int64  `gorm:"column:id"`
	Name                  string `gorm:"column:name"`
	Tone                  string `gorm:"column:tone"`
	SortOrder             int64  `gorm:"column:sort_order"`
	Status                int    `gorm:"column:status"`
	Createtime            int64  `gorm:"column:createtime"`
	Updatetime            int64  `gorm:"column:updatetime"`
	SyncID                string `gorm:"column:sync_id"`
	SyncAccountID         int64  `gorm:"column:sync_account_id"`
	SyncVersion           int64  `gorm:"column:sync_version"`
	SyncUpdatedAt         int64  `gorm:"column:sync_updated_at"`
	SyncOriginFingerprint string `gorm:"column:sync_origin_fingerprint"`
	SyncDeletedAt         int64  `gorm:"column:sync_deleted_at"`
}

func assertFreshInstallLabelRows(t *testing.T, gormDB *gorm.DB) {
	t.Helper()
	var rows []freshLabelRow
	if err := gormDB.Table("labels").Order("sort_order ASC, id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("read labels: %v", err)
	}
	want := []struct {
		name string
		tone string
		ord  int64
	}{
		{"bug", "red", 1},
		{"critical", "red_solid", 2},
		{"docs", "gray", 3},
		{"feature", "green", 4},
		{"refactor", "steel", 5},
	}
	if len(rows) != len(want) {
		t.Fatalf("labels = %d rows, want %d", len(rows), len(want))
	}
	for i, w := range want {
		got := rows[i]
		if got.ID != int64(i+1) || got.Name != w.name || got.Tone != w.tone || got.SortOrder != w.ord ||
			got.Status != 1 || got.SyncID != issue_entity.SeedLabelSyncID(w.name) ||
			got.SyncAccountID != 0 || got.SyncVersion != 0 || got.SyncUpdatedAt != 0 ||
			got.SyncOriginFingerprint != "" || got.SyncDeletedAt != 0 {
			t.Errorf("label #%d = %+v, want name=%s tone=%s sort_order=%d sync_id=%s status=1 and empty sync meta",
				i+1, got, w.name, w.tone, w.ord, issue_entity.SeedLabelSyncID(w.name))
		}
		if got.Createtime == 0 || got.Updatetime != got.Createtime {
			t.Errorf("label %s timestamps = %d/%d, want one non-zero value", w.name, got.Createtime, got.Updatetime)
		}
	}
}

func assertFreshInstallAppSettings(t *testing.T, gormDB *gorm.DB) {
	t.Helper()
	var rows []struct {
		ID         int64  `gorm:"column:id"`
		Key        string `gorm:"column:key"`
		Value      string `gorm:"column:value"`
		Updatetime int64  `gorm:"column:updatetime"`
	}
	if err := gormDB.Table("app_settings").Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("read app_settings: %v", err)
	}
	want := []struct {
		key   string
		value string
	}{
		{"proxy.listen_host", "127.0.0.1"},
		{"proxy.listen_port", "52401"},
	}
	if len(rows) != len(want) {
		t.Fatalf("app_settings = %+v, want exactly the two proxy seeds", rows)
	}
	for i, w := range want {
		if rows[i].ID != int64(i+1) || rows[i].Key != w.key || rows[i].Value != w.value || rows[i].Updatetime != 0 {
			t.Errorf("app_settings #%d = %+v, want id=%d key=%s value=%s updatetime=0", i+1, rows[i], i+1, w.key, w.value)
		}
	}
}

func assertFreshInstallServerState(t *testing.T, gormDB *gorm.DB) {
	t.Helper()
	var rows []struct {
		ID                int64  `gorm:"column:id"`
		Singleton         int    `gorm:"column:singleton"`
		ServerURL         string `gorm:"column:server_url"`
		DeviceID          int64  `gorm:"column:device_id"`
		DeviceFingerprint string `gorm:"column:device_fingerprint"`
		ServerUserID      int64  `gorm:"column:server_user_id"`
		KeychainAccount   string `gorm:"column:keychain_account"`
		Updatetime        int64  `gorm:"column:updatetime"`
	}
	if err := gormDB.Table("server_state").Find(&rows).Error; err != nil {
		t.Fatalf("read server_state: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("server_state = %d rows, want the single id=1 row", len(rows))
	}
	if got := rows[0]; got.ID != 1 || got.Singleton != 1 || got.ServerURL != "" || got.DeviceID != 0 ||
		got.DeviceFingerprint != "" || got.ServerUserID != 0 || got.KeychainAccount != "" || got.Updatetime != 0 {
		t.Fatalf("server_state row = %+v, want id=1 singleton=1 and every other column at its default", got)
	}
}

// TestInitDoesNotWriteADevicePrefSelfRow 钉死设备偏好表里没有「本机」那一行：本机指纹
// 已经在钥匙串里也不写——设备偏好是用户自己设的，安装时没有可写的值。全新安装没有
// 这一行也要照常工作，所以这里同时走一遍设备页的读取路径。
func TestInitDoesNotWriteADevicePrefSelfRow(t *testing.T) {
	dataDir := t.TempDir()
	kcDir := filepath.Join(t.TempDir(), "kc")
	if err := os.MkdirAll(kcDir, 0o700); err != nil {
		t.Fatalf("create keychain dir: %v", err)
	}
	prevKC := keychain.Default()
	t.Cleanup(func() { keychain.SetDefault(prevKC) })
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv(KeychainDirEnv, kcDir)
	t.Setenv("AGENTRE_PROXY_PORT", "0")

	fingerprint := "sha256:" + strings.Repeat("d0", 32)
	if err := keychain.NewFile(kcDir).Set(deviceidentity.KeychainAccount, fingerprint); err != nil {
		t.Fatalf("seed keychain fingerprint: %v", err)
	}

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	// 指纹真的被读到过（否则这条用例证明不了「钥匙串里已有指纹也不写」）。
	got, err := keychain.Default().Get(deviceidentity.KeychainAccount)
	if err != nil || got != fingerprint {
		t.Fatalf("keychain fingerprint = %q, %v; want the seeded %q", got, err, fingerprint)
	}

	gdb := db.Default()
	for _, table := range []string{"device_prefs", "device_cli_paths"} {
		var count int64
		if err := gdb.Table(table).Count(&count).Error; err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("%s row count = %d, want 0: the self row was a backfill, not fresh-install data", table, count)
		}
	}

	// 没有偏好行，设备页也要能列出本机（缺失行按「没有位置、没有标签」处理）。
	resp, err := device_pref_svc.Default().ListDevices(context.Background())
	if err != nil {
		t.Fatalf("ListDevices() error = %v; the device page must work without a device_prefs row", err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("ListDevices() items = %+v, want just the local device", resp.Items)
	}
	self := resp.Items[0]
	if !self.IsSelf || string(self.Fingerprint) != fingerprint {
		t.Fatalf("ListDevices() local item = %+v, want the seeded fingerprint marked as self", self)
	}
	if len(self.Labels) != 0 {
		t.Errorf("local device labels = %v, want empty", self.Labels)
	}
	if !resp.LocalFirst {
		t.Error("LocalFirst = false, want the default true")
	}
}

// TestInitRefusesADatabaseWithAnExistingSchema 钉死旧库的边界：库里已经有
// llm_providers（带一行数据）和一条旧迁移记录时，启动在第一条建表语句失败；失败后
// 表结构、数据和迁移记录一格都不变（整轮迁移连同迁移记录一起回滚）。
func TestInitRefusesADatabaseWithAnExistingSchema(t *testing.T) {
	dataDir := t.TempDir()
	kcDir := filepath.Join(t.TempDir(), "kc")
	if err := os.MkdirAll(kcDir, 0o700); err != nil {
		t.Fatalf("create keychain dir: %v", err)
	}
	prevKC := keychain.Default()
	t.Cleanup(func() { keychain.SetDefault(prevKC) })
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv(KeychainDirEnv, kcDir)
	t.Setenv("AGENTRE_PROXY_PORT", "0")

	dbPath := filepath.Join(dataDir, "agentre.db")
	seedExistingDesktopDatabase(t, dbPath)
	before := snapshotSQLiteFile(t, dbPath)

	runtime, err := Init(context.Background())
	if err == nil {
		runtime.Close()
		t.Fatal("Init() succeeded on a database that already has llm_providers, want failure on the first baseline statement")
	}
	if !strings.Contains(err.Error(), "llm_providers") {
		t.Fatalf("Init() error = %q, want it to name the first baseline table llm_providers", err)
	}

	after := snapshotSQLiteFile(t, dbPath)
	for _, line := range sqlitesnap.Diff(before, after) {
		t.Errorf("failed startup changed the existing database: %s", line)
	}
}

// TestInitSecondStartAddsNoRecordsOrRows 钉死真实启动路径上的幂等：同一份数据目录起
// 两次，迁移记录不变，任何一张表的任何一行都没变。
func TestInitSecondStartAddsNoRecordsOrRows(t *testing.T) {
	dataDir := t.TempDir()
	kcDir := filepath.Join(t.TempDir(), "kc")
	if err := os.MkdirAll(kcDir, 0o700); err != nil {
		t.Fatalf("create keychain dir: %v", err)
	}
	prevKC := keychain.Default()
	t.Cleanup(func() { keychain.SetDefault(prevKC) })
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv(KeychainDirEnv, kcDir)
	t.Setenv("AGENTRE_PROXY_PORT", "0")

	first, err := Init(context.Background())
	if err != nil {
		t.Fatalf("first Init() error = %v", err)
	}
	t.Cleanup(first.Close)
	before := sqlitesnap.Take(t, db.Default())

	second, err := Init(context.Background())
	if err != nil {
		t.Fatalf("second Init() error = %v", err)
	}
	t.Cleanup(second.Close)
	after := sqlitesnap.Take(t, db.Default())

	var ids []string
	if err := db.Default().Raw("SELECT id FROM migrations ORDER BY id").Scan(&ids).Error; err != nil {
		t.Fatalf("read migrations ledger: %v", err)
	}
	assertLedgerStartsWithBaseline(t, ids)
	for _, line := range sqlitesnap.Diff(before, after) {
		t.Errorf("second start changed the database: %s", line)
	}
}

// TestBaselineFailureRollsBackTheWholeChain 钉死「整轮迁移是一个事务」：让第一份
// 迁移（引擎域）建到一半撞上已存在的表，此时它前面建好的表、索引与迁移记录都必须一起
// 回滚 —— 库里只剩启动前那张表，连 gormigrate 的 migrations 表都不该留下。
func TestBaselineFailureRollsBackTheWholeChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mid-chain-failure.db")
	gormDB, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB(): %v", err)
	}
	// 只预先建出第一份迁移的第二张表：llm_providers 会先被建成功，随后这张表撞车。
	if err := gormDB.Exec(`CREATE TABLE llm_provider_models (id INTEGER PRIMARY KEY AUTOINCREMENT)`).Error; err != nil {
		t.Fatalf("seed table: %v", err)
	}
	before := sqlitesnap.Take(t, gormDB)

	err = migrations.RunMigrations(gormDB)
	if err == nil {
		t.Fatal("RunMigrations() succeeded with llm_provider_models already present, want failure")
	}
	if !strings.Contains(err.Error(), "llm_provider_models") {
		t.Fatalf("RunMigrations() error = %q, want it to name the conflicting table llm_provider_models", err)
	}

	after := sqlitesnap.Take(t, gormDB)
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}
	for _, line := range sqlitesnap.Diff(before, after) {
		t.Errorf("a failed migration left changes behind: %s", line)
	}
}

// seedExistingDesktopDatabase 造一份「旧库」：已经有 llm_providers（含一行数据）和一条
// 旧迁移记录，另有一张与本表无关的表。基线第一条语句就撞上它。
func seedExistingDesktopDatabase(t *testing.T, path string) {
	t.Helper()
	gormDB, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB() on %s: %v", path, err)
	}
	defer func() {
		if err := sqlDB.Close(); err != nil {
			t.Fatalf("close sqlite %s: %v", path, err)
		}
	}()

	for _, stmt := range []string{
		`CREATE TABLE migrations (id TEXT, PRIMARY KEY (id))`,
		`INSERT INTO migrations (id) VALUES ('202609040101')`,
		`CREATE TABLE llm_providers (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	type TEXT NOT NULL,
	name TEXT NOT NULL,
	api_key TEXT NOT NULL DEFAULT '',
	base_url TEXT NOT NULL DEFAULT '',
	provider_key TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	default_model_key TEXT NOT NULL DEFAULT '',
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
		`INSERT INTO llm_providers (type, name, api_key, provider_key)
VALUES ('anthropic', 'kept', 'old-plaintext', 'pk-kept')`,
		`CREATE TABLE agents (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL)`,
	} {
		if err := gormDB.Exec(stmt).Error; err != nil {
			t.Fatalf("seed existing database: %v\n%s", err, stmt)
		}
	}
}

func snapshotSQLiteFile(t *testing.T, path string) sqlitesnap.Snapshot {
	t.Helper()
	gormDB, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB() on %s: %v", path, err)
	}
	defer func() { _ = sqlDB.Close() }()
	return sqlitesnap.Take(t, gormDB)
}

// Given 一次启动 When 装配完成 Then 自动化服务已经就位并接上了设备身份与脚本执行器：未登录时
// 列表读得出来（执行设备就是本机），解释器清单来自真实的执行器。漏了这次装配，自动化页与
// 调度器在后面全都会拿到 nil。
func TestInitRegistersTheAutomationService(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRE_ENV", "test")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	svc := automation_svc.Automation()
	if svc == nil {
		t.Fatal("automation_svc.Automation() is nil after Init")
	}
	items, err := svc.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v (the device identity port is not wired)", err)
	}
	if len(items) != 0 {
		t.Fatalf("List() = %d items, want an empty list on a fresh database", len(items))
	}
	interpreters, err := svc.ProbeInterpreters(context.Background())
	if err != nil {
		t.Fatalf("ProbeInterpreters() error = %v", err)
	}
	if len(interpreters) == 0 {
		t.Fatal("ProbeInterpreters() returned no interpreter")
	}
	if !slices.ContainsFunc(interpreters, func(o automation_svc.InterpreterOption) bool { return o.Key == "bash" }) {
		t.Fatalf("ProbeInterpreters() = %+v, want the bash entry", interpreters)
	}
}

// TestInitRegistersPluginAndAppReposAndExercisesRealSQLite 在真实 SQLite 上验证：
//   - bootstrap 完成五个新仓储注册；
//   - plugins 活行 key 部分唯一索引：活行重名报错，软删后允许同 key 重装；
//   - local_only 插件不被 ClaimForAccount 认领，而普通插件正常认领；
//   - plugin_sources / web_apps / device_apps / app_sessions 读写与幂等约束。
func TestInitRegistersPluginAndAppReposAndExercisesRealSQLite(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv("AGENTRE_PROXY_PORT", "0")

	runtime, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(runtime.Close)

	if plugin_repo.Plugin() == nil || plugin_repo.PluginSource() == nil ||
		app_repo.WebApp() == nil || app_repo.DeviceApp() == nil || app_repo.AppSession() == nil {
		t.Fatal("plugin / app repositories must be registered after Init")
	}

	ctx := context.Background()

	// 1. plugins：活行 key 唯一、软删后可重建；local_only 不被 syncstate 认领。
	synced := &plugin_entity.Plugin{Key: "github-mcp", Name: "GitHub", Enabled: true}
	if err := synced.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceIndex}); err != nil {
		t.Fatalf("SetSource: %v", err)
	}
	if err := plugin_repo.Plugin().Create(ctx, synced); err != nil {
		t.Fatalf("Create(synced plugin): %v", err)
	}
	dup := &plugin_entity.Plugin{Key: "github-mcp", Name: "GitHub Dup", Enabled: true}
	if err := plugin_repo.Plugin().Create(ctx, dup); err == nil {
		t.Fatal("duplicate active plugin key must fail unique index")
	}
	localOnly := &plugin_entity.Plugin{
		Key: "local-dev", Name: "Local Dev", Enabled: true, LocalOnly: true, LocalDir: "/tmp/local-dev",
	}
	if err := plugin_repo.Plugin().Create(ctx, localOnly); err != nil {
		t.Fatalf("Create(local_only plugin): %v", err)
	}
	claimed, err := syncstate_repo.SyncState().ClaimForAccount(ctx, syncwire.KindPlugin, 7)
	if err != nil {
		t.Fatalf("ClaimForAccount(plugin): %v", err)
	}
	if len(claimed) != 1 || claimed[0].SyncID != synced.SyncID {
		t.Fatalf("ClaimForAccount(plugin) = %+v, want only synced plugin %q", claimed, synced.SyncID)
	}
	if err := plugin_repo.Plugin().Delete(ctx, synced.ID); err != nil {
		t.Fatalf("Delete(synced plugin): %v", err)
	}
	reinstalled := &plugin_entity.Plugin{Key: "github-mcp", Name: "GitHub v2", Enabled: false}
	if err := plugin_repo.Plugin().Create(ctx, reinstalled); err != nil {
		t.Fatalf("reinstall same key after soft delete error = %v", err)
	}
	gotPlugin, err := plugin_repo.Plugin().FindByKey(ctx, "github-mcp")
	if err != nil || gotPlugin == nil || gotPlugin.Enabled {
		t.Fatalf("reinstalled plugin = %+v, %v; want Enabled=false preserved", gotPlugin, err)
	}

	// 2. plugin_sources & web_apps
	src := &plugin_entity.PluginSource{Name: "Team", URL: "https://example.com/index.json", Ref: "main"}
	if err := plugin_repo.PluginSource().Create(ctx, src); err != nil {
		t.Fatalf("Create(plugin_source): %v", err)
	}
	wa := &app_entity.WebApp{Name: "Calc", Icon: "calc", HTML: "<div>ok</div>", OriginConversationID: "conv-1"}
	if err := app_repo.WebApp().Create(ctx, wa); err != nil {
		t.Fatalf("Create(web_app): %v", err)
	}

	// 3. device_apps：app_id 唯一
	da := &app_entity.DeviceApp{
		AppID: "status-panel", Name: "Status", Kind: syncwire.AppKindProgram,
		Dir: "/apps/status-panel", Managed: true, Autostart: true,
	}
	if err := app_repo.DeviceApp().Create(ctx, da); err != nil {
		t.Fatalf("Create(device_app): %v", err)
	}
	if err := app_repo.DeviceApp().Create(ctx, &app_entity.DeviceApp{AppID: "status-panel", Name: "Dup", Kind: syncwire.AppKindProgram}); err == nil {
		t.Fatal("duplicate device_app app_id must fail unique index")
	}

	// 4. app_sessions：重复记录幂等
	for i := 0; i < 2; i++ {
		if err := app_repo.AppSession().Record(ctx, &app_entity.AppSession{
			ConversationID: "conv-9", SubjectKind: app_entity.SubjectKindApp,
			SubjectID: "status-panel", Kind: app_entity.SessionKindStarted,
		}); err != nil {
			t.Fatalf("Record(app_session) #%d error = %v", i+1, err)
		}
	}
	has, err := app_repo.AppSession().Has(ctx, "conv-9", app_entity.SubjectKindApp, "status-panel")
	if err != nil || !has {
		t.Fatalf("Has() = %v, %v; want true", has, err)
	}
	sessRows, err := app_repo.AppSession().ListBySubject(ctx, app_entity.SubjectKindApp, "status-panel")
	if err != nil || len(sessRows) != 1 {
		t.Fatalf("ListBySubject() = %+v, %v; want 1 deduplicated row", sessRows, err)
	}
}

// TestAgentsTableSchemaMatchesEntityColumns 验证 agents 表的实际列集与当前实体完全一致（不含已删列）。
func TestAgentsTableSchemaMatchesEntityColumns(t *testing.T) {
	gormDB := openMigratedSQLite(t, "agents-columns.db")
	present := realColumns(t, gormDB, "agents")
	want := []string{
		"id", "name", "description", "avatar_color", "avatar_icon", "avatar_data_url",
		"system_badge", "department_id", "parent_agent_id", "sort_order", "prompt_json",
		"tools_json", "status", "pinned", "createtime", "updatetime",
		"sync_id", "sync_account_id", "sync_version", "sync_updated_at", "sync_origin_fingerprint", "sync_deleted_at",
		"memory_enabled", "engine_profile_id", "exec_constraint_json", "skill_grants_runtime", "skill_grants_json",
		"model_override_source", "model_override_provider_key", "model_override_model_key",
		"model_override_runtime", "model_override_cli_model", "reasoning_effort_override",
	}
	if len(present) != len(want) {
		t.Fatalf("agents column count = %d, want %d; got=%v", len(present), len(want), present)
	}
	for _, col := range want {
		if !present[col] {
			t.Errorf("agents missing expected column %q", col)
		}
	}
}

func TestInitWithProgressReportsEachStepInOrder(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	run := func() []Step {
		var steps []Step
		runtime, err := InitWithProgress(context.Background(), func(s Step) { steps = append(steps, s) })
		if err != nil {
			t.Fatalf("InitWithProgress() error = %v", err)
		}
		runtime.Close()
		return steps
	}

	t.Run("Given a fresh data dir When booting Then the migration step is reported between keychain and services", func(t *testing.T) {
		got := run()
		want := []Step{StepDataDir, StepDatabase, StepKeychain, StepMigrate, StepServices}
		if !slices.Equal(got, want) {
			t.Fatalf("steps = %v, want %v", got, want)
		}
	})

	t.Run("Given every migration already applied When booting again Then no migration step is reported", func(t *testing.T) {
		got := run()
		want := []Step{StepDataDir, StepDatabase, StepKeychain, StepServices}
		if !slices.Equal(got, want) {
			t.Fatalf("steps = %v, want %v", got, want)
		}
	})
}

func TestInitWithProgressAttributesAFailedMigrationToTheMigrationStep(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	// 旧库：建过表、却没有新基线的迁移记录——与本机 Beta 的旧数据库同形。
	seed, err := gorm.Open(sqlite.Open(filepath.Join(dataDir, dbFileName)), &gorm.Config{})
	if err != nil {
		t.Fatalf("open seed db: %v", err)
	}
	if err := seed.Exec("CREATE TABLE llm_providers (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	if sqlDB, err := seed.DB(); err == nil {
		_ = sqlDB.Close()
	}

	var last Step
	_, err = InitWithProgress(context.Background(), func(s Step) { last = s })
	if err == nil {
		t.Fatal("InitWithProgress() succeeded on a database that already has a schema, want failure")
	}
	if last != StepMigrate {
		t.Fatalf("last reported step = %q, want %q (err = %v)", last, StepMigrate, err)
	}
}

// TestPluginBoot_PreinstallsBundledPluginsOncePerDevice 走生产装配：
//
//	Given 全新、离线、没有登录的桌面端
//	When  第一次启动
//	Then  随程序附带的每个插件都已启用、对新建的 agent 可用，文件齐全，没有运行过 git
//	When  全部卸载之后重启
//	Then  不再出现
func TestPluginBoot_PreinstallsBundledPluginsOncePerDevice(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	binDir := t.TempDir()
	gitLog := filepath.Join(binDir, "git.log")
	script := "#!/bin/sh\necho \"$@\" >> '" + gitLog + "'\nexit 128\n"
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := context.Background()

	boot := func() (*plugin_svc.Service, func()) {
		t.Helper()
		runtime, err := Init(ctx)
		if err != nil {
			t.Fatalf("Init() error = %v", err)
		}
		PluginBoot(ctx)
		svc, ok := plugin_svc.Plugin().(*plugin_svc.Service)
		if !ok {
			t.Fatalf("plugin service is %T", plugin_svc.Plugin())
		}
		return svc, func() {
			_ = PluginShutdown(ctx)
			runtime.Close()
		}
	}
	list := func(svc *plugin_svc.Service) []plugin_svc.PluginView {
		t.Helper()
		views, err := svc.ListPlugins(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return views
	}

	svc, shutdown := boot()
	want := bundled.Plugins()
	for deadline := time.Now().Add(20 * time.Second); len(list(svc)) < len(want) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	views := list(svc)
	if len(views) != len(want) {
		t.Fatalf("installed %d plugins, want the %d bundled ones", len(views), len(want))
	}
	surfaces, err := svc.ListEffectiveSurfaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if !v.Enabled || !v.AutoGrant || v.LocalOnly || !v.Source.Official {
			t.Errorf("%s = %+v, want enabled, granted to every agent and official", v.Key, v)
		}
		for _, surface := range surfaces {
			if surface.Key != v.Key {
				continue
			}
			for _, hash := range append(slices.Collect(maps.Values(surface.Assets)), surface.EntryHash) {
				if _, err := svc.ReadPluginUIFile(ctx, v.Key, hash); err != nil {
					t.Errorf("%s: read UI file %s: %v", v.Key, hash, err)
				}
			}
		}
		if err := svc.UninstallPlugin(ctx, v.SyncID); err != nil {
			t.Fatal(err)
		}
	}
	if len(surfaces) == 0 {
		t.Error("no bundled plugin shows content")
	}
	shutdown()

	svc, shutdown = boot()
	defer shutdown()
	time.Sleep(300 * time.Millisecond)
	if views := list(svc); len(views) != 0 {
		t.Fatalf("plugins came back after a restart: %+v", views)
	}
	if raw, err := os.ReadFile(gitLog); err == nil { //nolint:gosec // G304: 测试自己的临时文件
		t.Fatalf("git ran on a fresh offline desktop: %s", raw)
	}
}
