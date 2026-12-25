package bootstrap

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/buildinfo"
	"github.com/agentre-hub/agentre/internal/model/entity/app_setting_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/claudecode"
	openclawrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/openclaw"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentskill/claudeskill"  // 触发 discoverer init 注册
	_ "github.com/agentre-hub/agentre/internal/pkg/agentskill/codexskill"   // 触发 discoverer init 注册
	_ "github.com/agentre-hub/agentre/internal/pkg/agentskill/piagentskill" // 触发 discoverer init 注册
	"github.com/agentre-hub/agentre/internal/pkg/agrctlinstall"
	"github.com/agentre-hub/agentre/internal/pkg/ctlendpoint"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/paths"
	"github.com/agentre-hub/agentre/internal/pkg/procscan"
	"github.com/agentre-hub/agentre/internal/pkg/sysnotify"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/memory_repo"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/workspace_fs_repo"
	"github.com/agentre-hub/agentre/internal/service/app_settings_svc"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/automationtool_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/ctlskill_svc"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/internal/service/issue_svc"
	"github.com/agentre-hub/agentre/internal/service/notification_svc"
	"github.com/agentre-hub/agentre/internal/service/orgtool_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/internal/service/skill_svc"
	"github.com/agentre-hub/agentre/internal/service/subagent_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
	"github.com/agentre-hub/agentre/internal/service/workspace_fs_svc"
	"github.com/agentre-hub/agentre/migrations"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"

	"github.com/cago-frame/cago"
	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/configs/memory"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	// 注册 SQLite 驱动
	_ "github.com/cago-frame/cago/database/db/sqlite"
)

// dbFileName 桌面端 SQLite 数据库文件名（位于 AppDataDir 根目录）
const dbFileName = "agentre.db"

var runtime *Runtime

// Runtime owns the cago config and lifecycle hooks used by the desktop app.
type Runtime struct {
	config          *configs.Config
	dataDir         string
	reclaimer       *spaceReclaimer
	reviewTurnUnsub func()
}

// Init initializes the cago config/logger/database stack for the process.
// 启动顺序：dataDir → logger → SQLite(db.Database 组件) → migrations。
func Init(ctx context.Context) (*Runtime, error) {
	return InitWithProgress(ctx, nil)
}

// InitWithProgress 与 Init 相同，并在进入每一步时调用 progress（可为 nil）。
// 出错时最后一次上报的步骤就是出错的那一步；启动页据此显示进度与失败原因。
func InitWithProgress(ctx context.Context, progress func(Step)) (*Runtime, error) {
	report := func(s Step) {
		if progress != nil {
			progress(s)
		}
	}
	report(StepDataDir)
	dataDir, err := AppDataDir()
	if err != nil {
		return nil, err
	}

	logsDir, err := LogsDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create logs dir: %w", err)
	}

	dbPath := filepath.Join(dataDir, dbFileName)
	cfg, err := configs.NewConfig(paths.AppName, configs.WithSource(memory.NewSource(defaultConfigValues(logsDir, sqliteDSN(dbPath)))))
	if err != nil {
		return nil, fmt.Errorf("create cago config: %w", err)
	}
	if err := logger.Logger(ctx, cfg); err != nil {
		return nil, fmt.Errorf("init cago logger: %w", err)
	}
	// 注册 SQLite 数据库组件。cago 启动 db 失败时会 panic，由调用方 recover/log。
	report(StepDatabase)
	cago.New(ctx, cfg).Registry(db.Database())
	// 协议引擎 pkg/wire/protorpc 不绑 cago：把它的日志接到 cago 的 context logger 上，
	// 去向、级别与 ctx 关联字段与桌面端其余日志相同。
	protorpc.SetLogger(logger.Ctx)

	configurePool(ctx, db.Default())

	// journal_mode 是持久化的数据库属性，一次转换成功即永久生效，不必（也不能）挂进
	// sqliteDSN 的 _pragma 让每个连接重复执行——失败只记警告、不阻断启动，详见
	// convertToWAL。放在 migrations 之前，让迁移本身也跑在 WAL 上。
	convertToWAL(ctx, db.Default())

	// keychain 后端本身不碰数据库、也不依赖任何服务;放在迁移之前是纯粹的顺序
	// 安排,装配 Server / Remote Device 时仍然捕获的是同一个实例。
	report(StepKeychain)
	if err := initKeychain(ctx); err != nil {
		return nil, fmt.Errorf("init keychain: %w", err)
	}

	if migrations.HasPending(db.Default()) {
		report(StepMigrate)
	}
	if err := migrations.RunMigrations(db.Default()); err != nil {
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	report(StepServices)

	// 注入 repository 默认实现，service 层调 llm_provider_repo.LLMProvider() 直接拿到 GORM 版。
	llm_provider_repo.RegisterLLMProvider(llm_provider_repo.NewLLMProvider())
	engine_profile_repo.RegisterEngineProfile(engine_profile_repo.NewEngineProfile())
	app_setting_repo.RegisterAppSetting(app_setting_repo.NewAppSetting())
	device_pref_repo.RegisterDevicePref(device_pref_repo.NewDevicePref())
	device_pref_repo.RegisterCLIPath(device_pref_repo.NewCLIPath())
	department_repo.RegisterDepartment(department_repo.NewDepartment())
	agent_repo.RegisterAgent(agent_repo.NewAgent())
	automation_repo.RegisterAutomation(automation_repo.NewAutomation())
	automation_repo.RegisterAutomationRun(automation_repo.NewAutomationRun())
	automation_repo.RegisterAutomationSeenKey(automation_repo.NewAutomationSeenKey())
	chat_repo.RegisterSession(chat_repo.NewSession())
	chat_repo.RegisterPendingDelete(chat_repo.NewPendingDelete())
	transcript_repo.RegisterMessage(transcript_repo.NewMessage())
	project_repo.RegisterProject(project_repo.NewProject())
	project_repo.RegisterProjectAgent(project_repo.NewProjectAgent())
	project_location_repo.RegisterProjectLocation(project_location_repo.NewProjectLocation())
	// 本地同步骨架三张表（387-390 行）：真正的入队/出队/上行/下行是后续任务，
	// 这里只注册仓储读写口，让它们有地方落脚。
	syncqueue_repo.RegisterLostChange(syncqueue_repo.NewLostChange())
	syncqueue_repo.RegisterOutboundQueue(syncqueue_repo.NewOutboundQueue())
	syncqueue_repo.RegisterInboundQueue(syncqueue_repo.NewInboundQueue())
	project_svc.SetDefault(project_svc.New())
	issue_repo.RegisterIssue(issue_repo.NewIssue())
	issue_repo.RegisterLabel(issue_repo.NewLabel())
	issue_repo.RegisterIssueLabel(issue_repo.NewIssueLabel())
	review_repo.RegisterReview(review_repo.NewReview())
	review_repo.RegisterReviewActivity(review_repo.NewReviewActivity())
	review_repo.RegisterReviewThread(review_repo.NewReviewThread())
	review_repo.RegisterReviewComment(review_repo.NewReviewComment())
	review_repo.RegisterReviewMark(review_repo.NewReviewMark())
	attachment_repo.RegisterAttachment(attachment_repo.NewAttachment())
	issue_svc.SetDefault(issue_svc.New())
	memory_repo.RegisterMemory(memory_repo.NewMemory())
	plugin_repo.RegisterPlugin(plugin_repo.NewPlugin())
	plugin_repo.RegisterPluginSource(plugin_repo.NewPluginSource())
	plugin_repo.RegisterPreinstall(plugin_repo.NewPreinstall())
	app_repo.RegisterWebApp(app_repo.NewWebApp())
	app_repo.RegisterDeviceApp(app_repo.NewDeviceApp())
	app_repo.RegisterAppSession(app_repo.NewAppSession())
	workspace_fs_repo.RegisterWorkRoot(workspace_fs_repo.NewWorkRoot())
	// 「用量」页跟着新用量更新,所以账本外面包一层落库通知。
	usage_repo.RegisterUsage(usage_view_svc.Observe(usage_repo.NewUsage(), usage_view_svc.NotifyChanged))
	usage_repo.RegisterStats(usage_repo.NewStats())
	usage_repo.RegisterBaseline(usage_repo.NewBaseline())
	usage_repo.RegisterReport(usage_repo.NewReport())
	model_price_repo.RegisterModelPrice(model_price_repo.NewModelPrice())
	session_dispatch_repo.RegisterSessionDispatch(session_dispatch_repo.NewSessionDispatch())
	session_issue_link_repo.RegisterSessionIssueLink(session_issue_link_repo.NewSessionIssueLink())
	// 上次运行留下的未收尾派发:跟踪它们的 goroutine 随上个进程没了,收成「已停止」。
	chat_svc.Dispatch().ReconcileAfterRestart(ctx)
	// 派发服务：共享派发函数 + 本机的设备、设备情况、设备偏好；会话在哪台设备、哪个目录也由它
	// 回答，本机会话 cwd 规则来自 project_svc。
	dispatch_svc.RegisterDispatch(dispatch_svc.New(dispatch_svc.DefaultDeps(project_svc.Default().ResolveSessionCwd)))
	// 引擎配置「测试连接」在哪台设备上跑:本机优先,本机不能运行时用派发规则选出的第一台。
	engine_profile_svc.RegisterTestDevicePicker(func(ctx context.Context, p *engine_profile_entity.EngineProfile) (devicefp.Carrier, error) {
		return dispatch_svc.Dispatch().TestDevice(ctx, p)
	})
	// 会话还没钉住时的只读口（会话头、工具审批投递等）取成员此刻生效的引擎配置。
	sessionengine.RegisterEffective(memberEffectiveEngine)
	// 一批成员各自生效的配置（侧栏成员列表、活跃统计）一次解析，与组织页同一条继承链。
	sessionengine.RegisterEffectiveBatch(department_svc.Department().EffectiveEngines)
	// 同一批成员这一层之后实际跑的值（侧栏成员列表的「跟随」），与组织页同一次目录核对。
	sessionengine.RegisterMemberModelsBatch(department_svc.Department().MemberModels)
	// 把会话的执行设备 / cwd 解析注入 workspace_fs_svc（它自己声明的窄接口），让它不必
	// 跨域读会话、成员与设备。
	workspace_fs_svc.RegisterSessionWorkspaceResolver(
		func(ctx context.Context, sessionID int64) (int64, string, error) {
			return dispatch_svc.Dispatch().ResolveSessionWorkspace(ctx, sessionID)
		})
	// 第二个窄接口：工作根认领要知道「本会话 AI 写过哪些路径」，那是 chat 消息
	// 里的事实。这里注入的是包级函数（不经 chat_svc.Chat()），因为它只读消息、
	// 不依赖那个单例的任何状态。
	workspace_fs_svc.RegisterSessionWrittenPaths(chat_svc.SessionWrittenPaths)
	// 第三个窄接口：AI 当前位置（据它标出 AI 所在的工作根）。位置随工具事件实时更新，
	// 状态在 chat_svc 单例上；单例在 app.go 里才注册，所以这里每次现取。
	workspace_fs_svc.RegisterSessionAILocation(func(ctx context.Context, sessionID int64) (string, error) {
		chat := chat_svc.Chat()
		if chat == nil {
			return "", nil
		}
		return chat.AILocation(ctx, sessionID)
	})

	// 启动时按持久化的开关恢复 Debug 日志级别（取代旧 AGENTRE_DEBUG 环境变量）。
	applyDebugLoggingOnBoot(ctx)

	// Server 接入：注册 server_state_repo + server_svc 默认实现。
	// server_svc 此时的 emit 为 nil；app.go.startup 在 wails ctx 就绪后调 SetEmitter 绑定事件源。
	if err := InitServer(ctx); err != nil {
		return nil, fmt.Errorf("init server: %w", err)
	}
	if err := InitRemoteDevice(ctx); err != nil {
		return nil, fmt.Errorf("init remote device: %w", err)
	}
	openclawrt.RegisterConfigResolver(openclawrt.ConfigResolverFunc(openClawRuntimeConfig))

	// 装配本地 HTTP 代理。启动失败软降级——只记日志、不阻断 App。
	host, port := loadProxyAddr(ctx)
	gw := httpgateway.New(host, port, llm_provider_repo.LLMProvider())
	if err := gw.Start(ctx); err != nil {
		logger.Default().Warn("httpgateway start", zap.Error(err))
	}
	if st := gw.Status(); st.State != "running" {
		logger.Default().Warn("httpgateway degraded", zap.String("reason", st.Reason))
	}
	engine_profile_svc.RegisterGateway(gw)
	app_settings_svc.RegisterGateway(gw)
	chat_svc.RegisterGateway(gw)
	// 会话进程与端口:本机会话的进程扫描/结束(后台任务弹层「进程与端口」一节)。
	chat_svc.RegisterSessionProcessScanner(procscan.New())

	// 挂组织架构工具 MCP handler(/mcp/org/),并注册 TurnMCPProvider:
	// agent 开了 org 工具的会话 turn 注入该 MCP server(审批在服务端,见 orgtool_svc)。
	// 注意:RegisterDeps(含 chat_svc.Chat() 作为 ApprovalGateway)延迟到 app.go
	// registerChatService() 中 RegisterChat 之后执行——此时 chat_svc.Chat() 已非 nil。
	gw.RegisterMCP("/mcp/org/", orgtool_svc.Default().MCPHandler())
	orgtool_svc.Default().SetGatewayBaseURL(gw.URL())
	chat_svc.RegisterTurnMCPProvider(orgtool_svc.Default().BuildTurnMCP)
	// 挂「调用子 agent」工具 MCP handler(/mcp/subagent/) + 注册 TurnMCPProvider:
	// agent 开了 subagent 工具的会话 turn 注入该 MCP server(无审批门, 见 subagent_svc)。
	gw.RegisterMCP("/mcp/subagent/", subagent_svc.Default().MCPHandler())
	subagent_svc.Default().SetGatewayBaseURL(gw.URL())
	chat_svc.RegisterTurnMCPProvider(subagent_svc.Default().BuildTurnMCP)
	// 挂「自动化」工具 MCP handler(/mcp/automation/):agent 开了自动化工具的会话 turn 注入
	// 该 MCP server(写与运行走审批)。存储键仍是 hook;deps(含 chat_svc.Chat() 作为
	// ApprovalGateway)在 app.go registerChatService 的 RegisterChat 之后接线。
	gw.RegisterMCP("/mcp/automation/", automationtool_svc.Default().MCPHandler())
	automationtool_svc.Default().SetGatewayBaseURL(gw.URL())
	chat_svc.RegisterTurnMCPProvider(automationtool_svc.Default().BuildTurnMCP)

	// 插件与应用共用同一个专用身份签发器与一次性绑定码状态机。
	extIssuer := extidentity.NewIssuer()
	extBindings := extidentity.NewBindings(nil)

	// 挂插件 MCP 闸门(/mcp/plugin/) + 注册 TurnMCPProvider + 退出密钥清理钩子。
	// ChatPort(审批与 plugin_page / plugin_notice 落块)在 app.go registerChatService
	// 中 RegisterChat 之后注入。
	initPlugins(dataDir, gw, extIssuer, extBindings)
	// 本地控制 API(/ctl/*):供外部 `agrctl ctl` CLI 驱动——列 agent/项目、给指定 agent
	// 建会话并派发任务(等价于「@ 某 agent 发消息」),无需注入 MCP。这里只挂 handler;
	// deps(含 chat_svc.Chat())在 app.go registerChatService 的 RegisterChat 之后接线。
	// BaseURL 就绪后把「实际 URL + 控制 token」写进 AppDataDir 的握手文件,CLI 据此定位并鉴权。
	gw.RegisterControl(ctl_svc.Default().ControlHandler())
	if base := gw.URL(); base != "" {
		ctl_svc.Default().PublishSessionEndpoint(base)
		if err := ctlendpoint.Write(dataDir, ctlendpoint.Endpoint{URL: base, Token: ctl_svc.Default().Token()}); err != nil {
			logger.Default().Warn("ctl endpoint file write", zap.Error(err))
		}
	}
	// 远端执行(agentred):daemon 上 CLI 子进程访问内置工具 MCP(org/subagent)
	// 会被 daemon 改写成 daemon 本地 URL,再经 WS 反向请求隧道回 desktop。这里
	// 装配把隧道请求重放到 desktop 本机 gateway 的 dispatcher。无 client 超时:approval 类
	// 工具可挂几分钟,由 MCP handler 自身上限收口(见 approvalTimeout)。
	remote.RegisterMCPProxyDispatcher(remote.NewLocalGatewayDispatcher(gw.URL, &http.Client{}))

	// 技能包(skill pack)注入:skill_svc 组合成员授权 + 发现,chat_svc 按 CapSkills
	// 在 runTurn 注入 RunRequest.EnabledPlugins(runtime 各自渲染到 CLI 配置)。
	skill_svc.Register(agent_repo.Agent(), skillEngine{}, skillPlacement{}, skillCLIPaths{}, engine_profile_svc.NewRemoteSkillDiscoverer())
	chat_svc.RegisterEnabledPluginsProvider(turnEnabledPlugins)

	// 注入平台原生通知实现，供前端 App.ShowNotification 调用。
	notification_svc.RegisterNotifier(sysnotify.New())

	// PostToolUse hook 子进程经 gateway 报工具跑完之后的目录(Bash `cd` 之后),runtime 据此把
	// 位置盖到工具事件上(spec 2026-11-24-chat-right-toolwindows 决策 15/17)。
	claudecode.Default().SetHookLocations(gw.HookLocations())

	// 安装 agrctl 伴随 CLI 并把 PostToolUse hook 指向它（<AppDataDir>/bin/agrctl）。hook 每次
	// 工具调用都会 exec，用小二进制而非整个桌面 app。从随 app 打进 bundle 的源拷到可写的
	// AppDataDir（版本变则重装）；dev 无 bundle 源则跳过安装。hookCLIPath 始终指向该确定路径，
	// 缺失时该次 hook 优雅失败(不报位置)，绝不因回落到 agentre 而误 boot GUI。
	if src, ok := agrctlinstall.BundledSourcePath(); ok {
		if _, _, err := agrctlinstall.EnsureInstalled(dataDir, src, buildinfo.CommitID); err != nil {
			logger.Default().Warn("agrctl install", zap.Error(err))
		}
	}
	agrctlPath := agrctlinstall.InstalledPath(dataDir)
	// dev 覆盖：无 bundle 源时(wails dev)自动安装不发生，开发者 `make agrctl` 后可用
	// AGENTRE_AGRCTL_PATH 指向 build/bin/agrctl 让 hook 在 dev 下也生效。
	if override := strings.TrimSpace(os.Getenv("AGENTRE_AGRCTL_PATH")); override != "" {
		agrctlPath = override
	}
	claudecode.Default().SetHookCLIPath(agrctlPath)
	// 会话里 agent 直接跑裸 `agrctl …`：登记路径，注入会话凭证时把它所在目录排进子进程 PATH。
	agentruntime.RegisterAgrctlPath(agrctlPath)

	// 装配桌面端应用域服务（网页应用 + 本机程序应用托管），并完成插件与应用的专用身份
	// （Issuer / Bindings / Policy）以及 agrctl 应用管理网关接线。
	initAppsAndExtIdentity(ctx, dataDir, agrctlPath, gw, extIssuer, extBindings)

	// ctl 控制通道技能包(internal/pkg/ctlskill)：让 agrctl 以 Claude Code 插件 + 通用
	// Agent Skill 目录两种形态出现在各 CLI 的技能发现里，复用刚算出的 agrctlPath。
	// 拒绝标记、AGENTRE_ENV=test 两道跳过闸，以及失败降级为 warn，都在服务层内部处理，
	// 与上面 agrctl 安装本身同一降级口径。
	ctlskill_svc.Register(agrctlPath, ctlSkillVersion())
	ctlskill_svc.CtlSkill().InstallOnBoot(ctx)

	// 装配审阅服务：真实宿主路由器（本机 / agentred / 托管服务端）+ chatMessenger + attachment_svc，
	// 并在 chat_svc 轮次结束观察者上只登记一次；重复 Init 或 Close 时取消订阅。
	if runtime != nil && runtime.reviewTurnUnsub != nil {
		runtime.reviewTurnUnsub()
	}
	reviewHost := review_svc.NewHost(review_svc.HostDeps{
		MachineGit: workspace_fs_svc.NewGitReview(nil, agrctlPath),
		ServerGit:  bootstrapGitHostingClient,
	})
	reviewSvc := review_svc.New(review_svc.Options{
		Host:        reviewHost,
		Messenger:   review_svc.NewChatMessenger(nil),
		Attachments: attachment_svc.Default(),
	})
	review_svc.Register(reviewSvc)
	reviewTurnUnsub := chat_svc.AddTurnEndedObserver(reviewSvc.OnSessionTurnEnded)

	// 空闲页回收:删除会话后触发 + 低频定时,分批短事务,不阻塞写入。
	if runtime != nil && runtime.reclaimer != nil {
		runtime.reclaimer.Stop() // 重复 Init(测试)时不留下指向旧库的 goroutine
	}
	reclaimer := newSpaceReclaimer(db.Default(), spaceReclaimerOptions{Busy: chat_svc.HasActiveTurns})
	reclaimer.Start(ctx)
	chat_svc.RegisterSessionDeletedHook(func(context.Context) error {
		reclaimer.Trigger()
		return nil
	})

	runtime = &Runtime{config: cfg, dataDir: dataDir, reclaimer: reclaimer, reviewTurnUnsub: reviewTurnUnsub}
	return runtime, nil
}

// ctlSkillVersion 技能包清单里的版本号：应用版本，构建注入了 commit 就再缀上它，这样
// 每次发布构建都会触发一次重铺。不能直接用 buildinfo.CommitID —— 它只在 make build 的
// ldflags 里注入，wails dev / go run 起的进程里是空串，写出去就是 "version": "" 的
// plugin.json / marketplace.json。configs.Version 有内置缺省，永远非空。
func ctlSkillVersion() string {
	if commit := buildinfo.ShortCommitID(); commit != "" {
		return configs.Version + "+" + commit
	}
	return configs.Version
}

// sessionResetter is bootstrap's narrow view of chat_repo.SessionRepo (ISP): only the
// startup cleanup this package needs, not the full ~40-method surface.
// chat_repo.Session() satisfies it structurally.
type sessionResetter interface {
	ResetActiveSessions(ctx context.Context) (int64, error)
}

// ResetStaleActiveSessions turns persisted running/waiting sessions left by a
// dead previous desktop process into error. Call this only after the Wails
// single-instance lock has admitted the process as the primary instance.
func ResetStaleActiveSessions(ctx context.Context) error {
	var repo sessionResetter = chat_repo.Session()
	n, err := repo.ResetActiveSessions(ctx)
	if err != nil {
		logger.Default().Warn("reset stale active sessions", zap.Error(err))
		return err
	}
	if n > 0 {
		logger.Default().Info("reset stale active sessions", zap.Int64("count", n))
	}
	return nil
}

// loadProxyAddr 从 app_settings 表读监听地址 / 端口；缺失走默认 127.0.0.1:DefaultProxyListenPort。
func loadProxyAddr(ctx context.Context) (string, int) {
	host := app_setting_entity.DefaultProxyListenHost
	port := app_setting_entity.DefaultProxyListenPort
	if got, err := app_setting_repo.AppSetting().Get(ctx, app_setting_entity.KeyProxyListenHost); err == nil && got != nil && strings.TrimSpace(got.Value) != "" {
		host = strings.TrimSpace(got.Value)
	}
	if got, err := app_setting_repo.AppSetting().Get(ctx, app_setting_entity.KeyProxyListenPort); err == nil && got != nil && strings.TrimSpace(got.Value) != "" {
		port = app_setting_entity.ParseProxyPort(got.Value)
	}
	// 环境变量覆盖(最高优先级):e2e 用 AGENTRE_PROXY_PORT=0 绑 OS 临时端口,与已运行的正式
	// Agentre(固定 52401)互不抢端口,保证 gateway 在 e2e 中可靠起来(否则 BaseURL 为空、
	// 内置工具之类经 gateway 的回投全部失效)。生产不设此变量,行为不变。
	if p, ok := proxyPortFromEnv(); ok {
		port = p
	}
	return host, port
}

// proxyPortFromEnv 解析 AGENTRE_PROXY_PORT 覆盖值。未设置 / 非数字 / 越界 → ok=false(回退默认)。
// 0 合法,表示让 OS 选一个空闲端口(e2e 隔离用)。
func proxyPortFromEnv() (int, bool) {
	raw := strings.TrimSpace(os.Getenv("AGENTRE_PROXY_PORT"))
	if raw == "" {
		return 0, false
	}
	p, err := strconv.Atoi(raw)
	if err != nil || p < 0 || p > 65535 {
		return 0, false
	}
	return p, true
}

// Default returns the initialized runtime, if Init has already been called.
func Default() *Runtime {
	return runtime
}

// Config returns the cago config associated with this runtime.
func (r *Runtime) Config() *configs.Config {
	if r == nil {
		return nil
	}
	return r.config
}

// DataDir returns the resolved data directory for this runtime.
func (r *Runtime) DataDir() string {
	if r == nil {
		return ""
	}
	return r.dataDir
}

// Close flushes logger buffers.
func (r *Runtime) Close() {
	if r != nil && r.reviewTurnUnsub != nil {
		r.reviewTurnUnsub()
		r.reviewTurnUnsub = nil
	}
	if att := attachment_svc.Default(); att != nil {
		att.Stop()
	}
	if r != nil && r.reclaimer != nil {
		r.reclaimer.Stop()
	}
	if err := logger.Default().Sync(); err != nil {
		logger.Default().Debug("sync logger", zap.Error(err))
	}
}

// AppDataDir returns the directory for local Agentre state.
// 实际实现在 paths.AppDataDir；保留 wrapper 是为了让现有 internal/bootstrap.AppDataDir
// 调用点（main.go 等）零改动。
func AppDataDir() (string, error) { return paths.AppDataDir() }

// sqliteDSN 给 SQLite 文件路径挂上连接参数。
//
// _txlock=immediate: 令每个事务以 BEGIN IMMEDIATE 开启,在 BEGIN 时就取写锁,冲突走
// busy handler 等锁最多 5s(驱动硬编码的 busy_timeout,见下)。默认的 deferred 事务先
// 拿读快照、写升级时才取锁,而 SQLite 规范在升级冲突时不调用 busy handler、直接返回
// SQLITE_BUSY —— 并发 turn 流式写库时曾借此在 0.2ms 内报 database is locked,busy
// handler 根本没机会介入。glebarez 驱动解析该参数(glebarez/go-sqlite@v1.21.2/sqlite.go:902)
// 对每个池化连接生效;启动后 Exec("BEGIN ...") 只作用单个连接,不可用。
//
// _pragma=synchronous(NORMAL): 配合 WAL(见 convertToWAL)仍崩溃安全 —— 进程崩溃不
// 会损坏数据库,只在断电/内核崩溃时可能丢失最后若干已提交事务,换来 WAL 写性能收益。
//
// _pragma=journal_size_limit(67108864): 检查点把 WAL 写完后把 -wal 文件截回 64 MiB 以内
// (默认不限,一次大写入撑大的 WAL 会永远留在磁盘上,实测 1.38 GB)。
//
// _pragma=auto_vacuum(2): 新建的库定为 INCREMENTAL,空闲页回收(spaceReclaimer)才有空间
// 可还。模式只在建表之前生效;已有的 NONE 库上这一句是空操作(转换要整库 VACUUM,不做)。
//
// 不带 busy_timeout: glebarez 驱动在每个连接建立时无条件硬编码执行
// `pragma BUSY_TIMEOUT(5000)`(glebarez/go-sqlite@v1.21.2/sqlite.go:880,且早于处理
// _pragma),该 DSN 参数从未改变过任何行为,保留只会让读代码的人误以为超时是本项目
// 配置的、可调的。
//
// journal_mode 不在这里设置 —— 见 convertToWAL 的 doc 注释：_pragma 对每个连接无条件
// 执行，首次转换失败会让那次连接建立本身失败进而阻断启动。
func sqliteDSN(dbPath string) string {
	return dbPath + "?_txlock=immediate&_pragma=synchronous(NORMAL)&_pragma=journal_size_limit(67108864)&_pragma=auto_vacuum(2)"
}

const (
	// maxIdleConns 要盖得住界面一次刷新的并发(侧栏每个打开过的项目组各一次查询)。盖不住
	// 时多出来的连接照样每批开关一遍,只放大一点没有用。
	maxIdleConns = 64
	// connMaxIdleTime 让突发过后闲下来的连接自己退掉,不常驻页缓存与句柄。
	connMaxIdleTime = time.Minute
)

// configurePool 让一批并发查询用过的连接留给下一批。database/sql 默认只留 2 个空闲连接,
// 其余用完即关;而新连接的第一条查询要先读完整个 schema,比界面那些按索引取几行的查询贵
// 得多,查询一密,时间与 CPU 就都花在开关连接上。
//
// 不设连接总数上限:每个事务都是 BEGIN IMMEDIATE,等写锁时也占着连接;设了上限,持写锁的
// 事务里只要再取一个连接,就会和它们互相等到 busy handler 超时。
func configurePool(ctx context.Context, gormDB *gorm.DB) {
	sqlDB, err := gormDB.DB()
	if err != nil {
		logger.Ctx(ctx).Warn("bootstrap.configurePool: sql.DB unavailable, keeping default pool", zap.Error(err))
		return
	}
	sqlDB.SetMaxIdleConns(maxIdleConns)
	sqlDB.SetConnMaxIdleTime(connMaxIdleTime)
}

// convertToWAL 启动时把数据库转换成 WAL journal 模式，仅需成功执行一次 —— 该属性
// 持久化在数据库文件头，后续启动无须重复生效判断。转换失败(典型是转换时刻另有连接
// 持有写锁,实测并发连接下 PRAGMA journal_mode=WAL 会直接报 database is locked)不
// 当作致命错误:这只是一次性能优化，应用可用性不应被它绑架，失败只记警告，下次启动
// 重试。不得挂进 sqliteDSN 的 _pragma —— 那对每个连接都无条件执行，首次转换失败会让
// 那一次连接建立本身失败，进而阻断启动。
func convertToWAL(ctx context.Context, gormDB *gorm.DB) {
	var mode string
	if err := gormDB.Raw("PRAGMA journal_mode=WAL").Scan(&mode).Error; err != nil {
		logger.Ctx(ctx).Warn("bootstrap.convertToWAL: journal mode conversion failed, continuing with current mode", zap.Error(err))
		return
	}
	logger.Ctx(ctx).Info("bootstrap.convertToWAL: journal mode converted", zap.String("mode", mode))
}

func defaultConfigValues(logsDir, dbPath string) map[string]interface{} {
	// 启动默认 info 级别；debug 日志改由「设置 → 版本 & 更新」开关在 Init 末尾按
	// app_settings.logger.debug_enabled 热重载（见 applyDebugLoggingOnBoot）。
	return map[string]interface{}{
		"env":    string(appEnv()),
		"debug":  false,
		"source": "file",
		"logger": map[string]interface{}{
			"level":          "info",
			"disableConsole": false,
			"logFile": map[string]interface{}{
				"enable":        true,
				"filename":      filepath.Join(logsDir, "agentre.log"),
				"errorFilename": filepath.Join(logsDir, "error.log"),
			},
		},
		"db": map[string]interface{}{
			"driver": string(db.SQLite),
			"dsn":    dbPath,
			"debug":  false,
		},
	}
}

func appEnv() configs.Env {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AGENTRE_ENV"))) {
	case string(configs.PROD):
		return configs.PROD
	case string(configs.PRE):
		return configs.PRE
	case string(configs.TEST):
		return configs.TEST
	default:
		return configs.DEV
	}
}
