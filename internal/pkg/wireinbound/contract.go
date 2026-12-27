package wireinbound

import (
	"slices"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// contract.go 回答一个此前只存在于口头知识里的问题:**谁必须答得出什么。**
//
// 同一个 RpcMethod 枚举有四类调用方和两种执行端。调用方并不总能选被调方是哪一种:
// 浏览器控制台按设备指纹拨号,而设备表里 desktop 与 agentred 混在一起;server 后端
// 同理。于是「这个方法我这一侧没实现」不是一个内部细节 —— 它是用户按下按钮之后
// 什么都不发生。
//
// 这类缺陷此前一个都红不了:两个宿主各手写一份注册面,少注册一个方法既不影响编译,
// 也没有任何测试在看。已经因此上过线的有:控制台对桌面端会话的「停止」是死按钮
// (RUNTIME_ABORT 桌面端没注册,而 SessionDetailHeader 无条件渲染那颗按钮,catch{}
// 把 -32601 吞掉);引擎探测四个方法对 kind=desktop 的机器全线打不通。
//
// 表里每一行是一条**可以去核对的断言**,不是注释:Callers 说谁会发它,Hosts 说因此
// 谁必须答得出,Evidence 给出调用点。两个宿主各有一条守卫测试拿它比对自己的注册面。
//
// 加一个方法、或把一个已有方法接到新的调用方上,都要回来改这张表 —— 那正是本文件
// 存在的意义:让「对面认不认识这个方法」变成一件写下来、且会被检查的事。
//
// 这张表还有第二个读者,而且是**机械**读者:TS 生成器
// (internal/pkg/agentruntime/runtimes/remote/wire/tsgen_test.go)按 AST 读 Contract()
// 与 KnownGaps(),生成 @agentre-hub/agentre-wire 的 host-contract.gen.ts,好让
// agentre-server 在它自己仓里对账「这个方法发给这一侧打不打得通」。它 import 不进来
// (wireinbound 依赖那个 wire 包,反过来就是导入环),所以读的是源码形态:
// Requirement / KnownGap 要按位置序写(不是 Field: 形式),Hosts 只能是 []HostKind{…}
// 或函数体里的局部别名。形态一变,那边的守卫会判红并说明缘由,不会静默少读一行。

// HostKind 是执行端的两种形态。它与设备表里的 device.kind 同名同义。
type HostKind string

const (
	HostAgentred HostKind = "agentred"
	HostDesktop  HostKind = "desktop"
)

// Caller 是调用方的四个类别。分类的依据是「它能打到哪种执行端」,而不是它跑在哪:
// 前两类由连接的建立方式天然限定了对端种类,后两类不能。
type Caller string

const (
	// CallerDesktopToAgentred 经 remote_device_svc 的连接池借已配对 daemon 的连接,
	// 对端**只可能**是 agentred。
	CallerDesktopToAgentred Caller = "桌面端 → agentred"
	// CallerDesktopToDesktop 经 server_svc.DialDesktopRelay,对端只可能是桌面端。
	CallerDesktopToDesktop Caller = "桌面端 → 桌面端"
	// CallerConsole 是浏览器,按 machine:<fingerprint> 或对话解析拨通道。**除非调用点
	// 自己筛了 kind,否则两种执行端都可能在那一头。**
	CallerConsole Caller = "浏览器控制台 → 机器"
	// CallerServerBackend 是 server 自己的 Go 后端(mirror_svc / activity_svc /
	// sessionimport_svc),经 wirecall 直接说 wire 协议。与浏览器同样不天然筛 kind。
	CallerServerBackend Caller = "server 后端 → 机器"
	// CallerAgentredToExecutor 是同账号的一台 agentred 经中继拨到另一台执行端
	// （桌面端或 agentred），用于固定设备的插件工具转发与事件投递。
	CallerAgentredToExecutor Caller = "agentred → 执行端"
)

// Requirement 是一个方法的实现义务。
type Requirement struct {
	Method  agentrewire.RpcMethod
	Callers []Caller
	// Hosts 是**必须**注册这个方法的执行端。它由 Callers 加上各调用点的 kind 筛选
	// 推出:调用点筛了 kind 就只列那一种,没筛就两种都列。
	Hosts []HostKind
	// Evidence 是推出 Hosts 的那处判据(调用点或筛选点),写成 file:line 便于复核。
	Evidence string
}

// Contract 是这张表本身。
//
// 只收**跨种类可达**的方法与两种执行端各自的专属调用方；纯粹本地的、以及
// 反向调用(agentred → 桌面端的 mcp.proxy,注册在调用方连接上而非执行端注册面)
// 不在其中。
func Contract() []Requirement {
	both := []HostKind{HostAgentred, HostDesktop}
	return []Requirement{
		// ── 握手:三类调用方都发,两种执行端都必须答 ──
		{agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT, []Caller{CallerConsole, CallerDesktopToDesktop, CallerServerBackend}, both,
			"relayClient.ts:284 逐通道握手;桌面端那条经 server_svc/relayclient.go:401 手搓帧,不经 wirecall"},

		// ── 会话族:控制台的会话详情与设备页对两种机器都发 ──
		{agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST, []Caller{CallerConsole, CallerDesktopToDesktop, CallerDesktopToAgentred, CallerServerBackend}, both,
			"useMachineReachability.tsx:275 机器轴含 desktop;SessionDetailView.tsx:882 详情页不筛 kind"},
		{agentrewire.RpcMethod_RPC_METHOD_SESSION_COUNTS, []Caller{CallerConsole}, both,
			"Devices.tsx:472 d.kind === KIND_AGENTRED || d.kind === KIND_DESKTOP"},
		{agentrewire.RpcMethod_RPC_METHOD_SESSION_ATTACH, []Caller{CallerConsole, CallerDesktopToDesktop, CallerDesktopToAgentred, CallerServerBackend}, both,
			"relayClient.ts:424 会话详情通道,目标由对话解析,不筛 kind"},
		{agentrewire.RpcMethod_RPC_METHOD_SESSION_PULL, []Caller{CallerConsole, CallerDesktopToDesktop, CallerDesktopToAgentred, CallerServerBackend}, both,
			"relayClient.ts:506"},
		{agentrewire.RpcMethod_RPC_METHOD_SESSION_PENDING_WAITERS, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"useSessionDecisionPorts.ts:95 详情页 clientRef"},
		{agentrewire.RpcMethod_RPC_METHOD_SESSION_DELETE, []Caller{CallerDesktopToAgentred, CallerServerBackend}, both,
			"mirror_svc 经 wirecall.SessionDelete,server 侧不筛 kind;chat_svc/delete_propagation.go 未登录时直连已配对 agentred"},
		{agentrewire.RpcMethod_RPC_METHOD_SET_MODEL_TARGET, []Caller{CallerConsole}, both,
			"SessionDetailView.tsx:1405;sessionMirror.ts:142 写发起端"},
		{agentrewire.RpcMethod_RPC_METHOD_SET_SESSION_CLI_MODEL, []Caller{CallerConsole}, both,
			"规格 2026-10-26-cli-native-model-switch「agentre-server web 控制台」:会话选择写承载端与发起端"},
		{agentrewire.RpcMethod_RPC_METHOD_SET_SESSION_REASONING_EFFORT, []Caller{CallerConsole}, both,
			"SessionDetailView.tsx:1466;dispatch.ts:466"},
		{agentrewire.RpcMethod_RPC_METHOD_ACTIVITY_ROLLUP, []Caller{CallerServerBackend}, both,
			"mirror_svc/machineconn.go:111;架构文档明说两种执行端都注册同一个方法"},
		{agentrewire.RpcMethod_RPC_METHOD_USAGE_ROLLUP, []Caller{CallerServerBackend}, both,
			"规格 2026-12-22-token-usage「向账号上报」:与 ACTIVITY_ROLLUP 同一调用方,server 的拉取在任务 16 接上"},

		// ── 运行时控制族:控制台的会话详情对两种机器都发 ──
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CAPABILITIES, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"DraftSession.tsx:233 派发目标可为 desktop(dispatch.ts:55);SessionDetailView.tsx:729"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN, []Caller{CallerConsole, CallerDesktopToDesktop, CallerDesktopToAgentred}, both,
			"dispatch.ts:297,且 :309 显式区分 choice.kind === \"agentred\",说明 desktop 也走这条"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STEER, []Caller{CallerConsole, CallerDesktopToDesktop, CallerDesktopToAgentred}, both,
			"useSessionSend.ts:328"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CANCEL_STEER, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"SessionDetailView.tsx:1310 撤回排队消息"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_ABORT, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"SessionDetailHeader.tsx:129 停止按钮按 running 无条件渲染,不筛 kind"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SET_PERMISSION_MODE, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"SessionDetailView.tsx:1262"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SUBMIT_ANSWER, []Caller{CallerConsole, CallerDesktopToDesktop, CallerDesktopToAgentred}, both,
			"useSessionDecisionPorts.ts:272,经共享包 TranscriptPorts 递进转录卡片"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SUBMIT_TOOL_PERMISSION, []Caller{CallerConsole, CallerDesktopToDesktop, CallerDesktopToAgentred}, both,
			"useSessionDecisionPorts.ts:252,同上"},
		// 答 agent 内置写工具的审批卡(org / ctl / hook …):控制台的 answerToolApproval
		// 端口按会话目标机拨号,目标可能是桌面端也可能是 agentred(规格
		// 2026-09-22-agrctl-resource-management 问题 5、决策 13)。
		{agentrewire.RpcMethod_RPC_METHOD_TOOL_APPROVAL_ANSWER, []Caller{CallerConsole}, both,
			"规格 2026-09-22-agrctl-resource-management「控制台作答」:桌面端(作为 relay 目标)与 agentred 都要处理它"},

		// CLI 默认模型属于执行设备；控制台按设备中继，不筛宿主种类。
		{agentrewire.RpcMethod_RPC_METHOD_CLI_MODELS_LIST, []Caller{CallerDesktopToAgentred, CallerConsole}, both,
			"规格 2026-10-26-cli-native-model-switch「远端 agentred / agentre-server web 控制台」:列表与默认解析向承载设备查询"},

		// ── 外围族 ──
		{agentrewire.RpcMethod_RPC_METHOD_SKILLS_CATALOG, []Caller{CallerConsole}, both,
			"skillCatalog.ts 按控制台所选的设备查询,不筛 kind"},
		{agentrewire.RpcMethod_RPC_METHOD_SKILLS_COMMANDS, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"skillCatalog.ts:214,fingerprint 来自会话目标机,不筛 kind"},
		{agentrewire.RpcMethod_RPC_METHOD_REMOTE_FS_LIST_DIR, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"remotefs.ts:84;projectPorts.ts:170 toPickerMachine 两种 kind 都交给选择器"},
		{agentrewire.RpcMethod_RPC_METHOD_REMOTE_FS_MKDIR, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"remotefs.ts:107,同上"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"filePreviewPorts.ts:117,client 是详情页通道,不筛 kind"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_CONTENT, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"filePreviewPorts.ts:137,同上"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_HEADS, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-10-local-branch-review「宿主与通路」:机器宿主列出分支与基线，控制台与桌面端均调用"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_RANGE, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-10-local-branch-review「宿主与通路」:机器宿主按两个提交取 diff 与提交列表"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_AT, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-10-local-branch-review「宿主与通路」:机器宿主按提交与路径读文件内容"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_MERGE, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-10-local-branch-review「合并」:机器宿主无工作区合并源分支到基线"},

		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_LIST_DIR, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:变更与目录经中继问会话所在设备,不筛 kind;workspace_fs_svc/svc.go:292"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_SEARCH_FILES, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:变更与目录经中继问会话所在设备,不筛 kind;workspace_fs_svc/svc.go:419"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_STATE, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:变更与目录经中继问会话所在设备,不筛 kind;workspace_fs_svc/svc.go:506"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_CHANGES, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:变更与目录经中继问会话所在设备,不筛 kind;workspace_fs_svc/svc.go:567"},

		// ── 会话进程清单与终端 ──
		//
		// 桌面端的终端只对控制台开放,且要那台桌面端打开「允许控制台使用终端」
		// (internal/peer/terminal.go);同账号的另一台桌面端不在调用方里。
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_LIST_SESSION_PROCESSES, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:控制台按会话所在设备拨号,不筛 kind;remote.Runtime.ListSessionProcesses"},
		{agentrewire.RpcMethod_RPC_METHOD_TERMINAL_OPEN, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:终端开在会话所在设备上;pty/remote/client_adapter.go:108"},
		{agentrewire.RpcMethod_RPC_METHOD_TERMINAL_WRITE, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:终端开在会话所在设备上;pty/remote/client_adapter.go:115"},
		{agentrewire.RpcMethod_RPC_METHOD_TERMINAL_RESIZE, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:终端开在会话所在设备上;pty/remote/client_adapter.go:119"},
		{agentrewire.RpcMethod_RPC_METHOD_TERMINAL_CLOSE, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-12-22-app-panels「控制台窗口」:终端开在会话所在设备上;pty/remote/client_adapter.go:123"},

		// ── 端口转发声明族:两端各有一个入口,读的是**同一台设备上的同一份声明** ──
		//
		// 义务不是从某个已存在的调用点推出来的(界面落在后续任务),而是从决策 1
		// 「映射存在被访问的那台设备上」推出来的:宿主手上没有这张表,要列举 / 新增 /
		// 启停 / 删除都只能问那台机器。两种执行端都列,因为规格「设备侧的目标限制」
		// 明写两类设备都可能是被访问的一方,而控制台的设备卡与桌面端的设备清单里
		// agentred 与 desktop 是混着的。
		{agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_LIST, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-09-06-device-port-forward「两端的入口」:控制台设备卡展开区的小节 + 桌面端 DeviceActionMenu 的子块,两端呈现同一批映射"},
		{agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CREATE, []Caller{CallerConsole, CallerDesktopToAgentred}, both, "同 list"},
		{agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_SET_ENABLED, []Caller{CallerConsole, CallerDesktopToAgentred}, both, "同 list"},
		{agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_DELETE, []Caller{CallerConsole, CallerDesktopToAgentred}, both, "同 list"},

		// ── 导入族:server 后端发,机器清单含 desktop ──
		{agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_SCAN, []Caller{CallerServerBackend, CallerDesktopToAgentred}, both,
			"useMachineReachability.tsx:275 机器清单含 desktop → SessionIndex.tsx:1032 喂给导入端口;sessionimport_ctr 全链路不筛 kind"},
		{agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_OPEN, []Caller{CallerServerBackend, CallerDesktopToAgentred}, both, "同 scan"},
		{agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_TURNS, []Caller{CallerServerBackend, CallerDesktopToAgentred}, both, "同 scan"},
		{agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_EXECUTE, []Caller{CallerServerBackend}, both, "同 scan"},

		// ── 引擎/CLI 探测:调用点经 executionDevice() 放行 desktop,因此两种都在义务里。
		// 两侧都已答得出(桌面端见 internal/peer/engine.go)。ENGINE_DISCOVER 不在这里,
		// 是因为它恰好只走 onlineAgentred() 那条路 —— 它安全是**巧合,不是设计不变量**,
		// 调用点哪天不筛了它就成第四条,所以两者分开列。
		{agentrewire.RpcMethod_RPC_METHOD_ENGINE_SCAN, []Caller{CallerConsole}, both,
			"enginePorts.ts:457 scanDevice → executionDevice(:420) → isExecutionDevice(:76) 含 desktop"},
		{agentrewire.RpcMethod_RPC_METHOD_ENGINE_TEST, []Caller{CallerConsole}, both,
			"enginePorts.ts:774 testBackend → executionDevice(:771);另一处 :728 经 onlineAgentred() 已收窄"},
		{agentrewire.RpcMethod_RPC_METHOD_CLI_RESOLVE_PATH, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"enginePorts.ts:802 resolveBackendCLIPath → executionDevice(:799)"},

		// ── 只有 agentred 会被问到的 ──
		{agentrewire.RpcMethod_RPC_METHOD_ENGINE_DISCOVER, []Caller{CallerConsole}, []HostKind{HostAgentred},
			"enginePorts.ts:744 经 relayRequest → onlineAgentred()(:412)收窄成 agentred"},
		{agentrewire.RpcMethod_RPC_METHOD_AGENTRED_SELF_UPDATE, []Caller{CallerServerBackend, CallerDesktopToAgentred}, []HostKind{HostAgentred},
			"自更新按定义只对 agentred 有意义;桌面端的版本由它自己的更新流程管"},
		{agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote_device_svc/dial.go:34 局域网配对"},
		{agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote_device_svc/dial.go:53"},
		// 本地直连凭据只由 agentred 签发(随 auth.account 下发给桌面端),桌面端从不签发,
		// 所以没有任何调用方会拿它去问一台桌面端。
		{agentrewire.RpcMethod_RPC_METHOD_AUTH_DIRECT, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred},
			"remote_device_svc/dial.go:164 来自账号的直连行出示本地直连凭据"},
		{agentrewire.RpcMethod_RPC_METHOD_HEALTH_PING, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote_device_watcher_svc/watcher.go:188"},
		{agentrewire.RpcMethod_RPC_METHOD_CLAUDE_CODE_USAGE, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "internal/app/cc_usage.go:60"},
		// 设备情况:未登录(或要即时答案)的桌面端直接问一台已配对的 agentred;设备页点「刷新」
		// 一台只在账号里出现的设备(其它桌面端、本机没配对的账号 agentred)时经账号中继问它,
		// 让它立即重探并上报。控制台设备页的「刷新」同样按设备指纹拨号、不筛 kind。
		{agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS, []Caller{CallerDesktopToAgentred, CallerDesktopToDesktop, CallerConsole}, []HostKind{HostAgentred, HostDesktop},
			"device_facts_svc/remote.go:42;bootstrap/device_facts.go relayDeviceFacts;控制台设备页「刷新」经 rpcMethods.deviceFacts"},
		{agentrewire.RpcMethod_RPC_METHOD_SKILLS_LIST, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "engine_profile_svc/remote_skills.go:49"},
		{agentrewire.RpcMethod_RPC_METHOD_CLI_PROBE, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "engine_profile_svc/remote_cli.go:81"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SET_CLI_MODEL, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote.Runtime.SetCLIModel:已附着会话的即时切换"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RENAME_SESSION, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote.Runtime.RenameSession:改名写回执行端的 CLI"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GENERATE_SESSION_TITLE, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote.Runtime.GenerateSessionTitle:请执行端的 CLI 起标题"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STOP_BACKGROUND_TASK, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote/runtime.go:1041"},
		// 结束会话进程只由桌面端发给远程会话的执行设备;本机会话桌面端自己结束,不经 RPC,
		// 控制台只列不结束。
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_KILL_SESSION_PROCESS, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred},
			"remote.Runtime.KillSessionProcess:「进程与端口」行的「结束进程」"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GOAL_GET, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote/runtime.go:1113"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GOAL_SET, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote/runtime.go:1129"},
		{agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GOAL_CLEAR, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "remote/runtime.go:1145"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_BRANCHES, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "workspace_fs_svc/svc.go:459"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_STAT, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred}, "workspace_fs_svc/svc.go:Stat"},
		{agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_SYNC_REMOTE, []Caller{CallerDesktopToAgentred}, []HostKind{HostAgentred},
			"规格 2026-12-10-local-branch-review「Git 托管」:桌面端向已配对 agentred 配置托管 remote 与 credential helper"},
		// 设备本地后端凭据:凭据只存在后端绑定的那台设备上,两种执行端都可能是那台设备 ——
		// 绑到 agentred 的后端由 agentred 答,绑到桌面端的由桌面端答。控制台按设备指纹拨号,
		// 而设备表里两种 kind 混在一起,所以这一族两侧都必须答得出。
		{agentrewire.RpcMethod_RPC_METHOD_BACKEND_CREDENTIAL_STATUS, []Caller{CallerConsole, CallerDesktopToAgentred}, both,
			"规格 2026-09-17-device-local-backend-credentials「设备操作」:编辑器打开时向绑定设备查询凭据状态;enginePorts.ts:435 按指纹拨号不筛 kind"},
		// 桌面端不再向设备推 OpenClaw token(OpenClaw 不在 agentred 上跑),只剩控制台这一个调用方。
		{agentrewire.RpcMethod_RPC_METHOD_OPENCLAW_TOKEN_SET, []Caller{CallerConsole}, both, "同 status"},
		{agentrewire.RpcMethod_RPC_METHOD_HERMES_AUTH_PROVIDERS, []Caller{CallerConsole, CallerDesktopToAgentred}, both, "同 status"},
		{agentrewire.RpcMethod_RPC_METHOD_HERMES_LOGIN, []Caller{CallerConsole, CallerDesktopToAgentred}, both, "同 status"},
		{agentrewire.RpcMethod_RPC_METHOD_HERMES_LOGOUT, []Caller{CallerConsole, CallerDesktopToAgentred}, both, "同 status"},
		{agentrewire.RpcMethod_RPC_METHOD_BACKEND_CONNECTION_TEST, []Caller{CallerConsole, CallerDesktopToAgentred}, both, "同 status"},

		// ── 插件与应用:桌面端与 agentred 两种执行端都实现这一族 ──
		// 控制台、同账号桌面端与局域网已配对桌面端均可调用设备管理方法；
		// PLUGIN_EVENTS 与 PLUGIN_CALL_TOOL 仅在执行端之间调用。
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_SET_SECRETS, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both,
			"插件与应用的密钥直接下发到目标在线执行端，不经同步存储"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_RETRY, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "同 plugin.setSecrets"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_LOG, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "同 plugin.setSecrets"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_OAUTH_START, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "OAuth 校验值留在目标执行端，控制台与桌面端均可发起"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_OAUTH_FINISH, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "同 plugin.oauthStart"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_BIND_START, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "协作插件的 6 位绑定码在固定设备上生成与核验"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_BIND_STATUS, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "同 plugin.bindStart"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_EVENTS, []Caller{CallerDesktopToAgentred, CallerDesktopToDesktop, CallerAgentredToExecutor}, both,
			"由产生事件的执行端投递到插件固定所在的执行端"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_TOOL, []Caller{CallerDesktopToAgentred, CallerDesktopToDesktop, CallerAgentredToExecutor}, both,
			"会话所在执行端在通过工具闸门后转发到固定设备执行"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_OPEN, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop, CallerAgentredToExecutor}, both,
			"界面向会话所在执行端打开插件调用；插件固定在别的设备时由执行端再转一次"},
		{agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CATALOG, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both,
			"读取市场来源目录，支持本地缓存与强制刷新"},
		{agentrewire.RpcMethod_RPC_METHOD_APP_LIST, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both,
			"列举目标执行端上已安装的程序应用"},
		{agentrewire.RpcMethod_RPC_METHOD_APP_INSTALL, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "同 app.list"},
		{agentrewire.RpcMethod_RPC_METHOD_APP_CONTROL, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "同 app.list"},
		{agentrewire.RpcMethod_RPC_METHOD_APP_UPDATE, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "同 app.list"},
		{agentrewire.RpcMethod_RPC_METHOD_APP_LOG, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both, "同 app.list"},
		{agentrewire.RpcMethod_RPC_METHOD_APP_OPEN, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop, CallerServerBackend}, both,
			"打开本机程序应用的端口转发映射，供转发与分享入口使用"},
		{agentrewire.RpcMethod_RPC_METHOD_APP_AGENT_ANSWER, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both,
			"回答程序应用发起的使用 agent 授权请求"},
		{agentrewire.RpcMethod_RPC_METHOD_APP_SESSIONS, []Caller{CallerConsole, CallerDesktopToAgentred, CallerDesktopToDesktop}, both,
			"列出指定程序应用发起过的会话"},

		// ── 只有桌面端会被问到的 ──
		{agentrewire.RpcMethod_RPC_METHOD_PROJECT_SET_LOCAL_PATH, []Caller{CallerConsole}, []HostKind{HostDesktop},
			"projectPorts.ts:187 machine.kind === \"agentred\" 走 REST,只有非 agentred 才经中继"},
		{agentrewire.RpcMethod_RPC_METHOD_PROJECT_CLEAR_LOCAL_PATH, []Caller{CallerConsole}, []HostKind{HostDesktop},
			"projectPorts.ts:140 同上"},
	}
}

// KnownGap 是一条**已知未修**的缺口:调用方发得出,而这一侧答不出。
//
// 它存在不是为了让守卫变绿,而是为了让缺口从「读代码才看得见」变成「写在这里、
// 数得清、每一条都欠一个理由」。新长出来的缺口不在表里,守卫立刻判红;修好的缺口
// 忘了删,守卫同样判红(Stale 那一半,住在两条宿主守卫里:internal/peer 与
// internal/daemon 各一条 contract_guard_test.go)——两个方向都钉住,
// 这张表才不会退化成一张越积越长、没人敢删的豁免清单。
type KnownGap struct {
	Method agentrewire.RpcMethod
	Host   HostKind
	Reason string
}

// KnownGaps 是当前欠着的那些。**每修好一条就删一行** —— 忘了删,守卫会替你记得
// (CheckContract 的 Stale 那一半)。
func KnownGaps() []KnownGap {
	// 此刻一条都不欠。空表不是「这张表没用了」:两个宿主的守卫仍拿 Contract() 逐条
	// 比对注册面,新长出来的缺口会立刻判红,而修它的人要么补上实现,要么回这里记一行。
	return nil
}

// ContractResult 是一次比对的结论。两个方向都要为空才算过。
type ContractResult struct {
	// Missing 是这一侧该实现却没实现、且不在 KnownGaps 里的。**新长出来的缺口。**
	Missing []Requirement
	// Stale 是记在 KnownGaps 里、但这一侧其实已经实现了的。修好了忘了删这一行,
	// 豁免清单就开始腐烂 —— 它下一次会掩护一个真缺口。
	Stale []KnownGap
}

// CheckContract 拿一侧的注册面比对这张表。
//
// 宿主各自调它,因为构造一个生产注册面要宿主自己的装配代码(桌面端的
// productionProtobufInboundDeps、agentred 的 daemon.New),那是包外面的事。
func CheckContract(host HostKind, registered []uint32) ContractResult {
	have := make(map[uint32]bool, len(registered))
	for _, methodID := range registered {
		have[methodID] = true
	}
	gapped := make(map[uint32]bool)
	for _, gap := range KnownGaps() {
		if gap.Host == host {
			gapped[uint32(gap.Method)] = true
		}
	}

	var out ContractResult
	required := make(map[uint32]bool)
	for _, req := range Contract() {
		if !slices.Contains(req.Hosts, host) {
			continue
		}
		required[uint32(req.Method)] = true
		if !have[uint32(req.Method)] && !gapped[uint32(req.Method)] {
			out.Missing = append(out.Missing, req)
		}
	}
	for _, gap := range KnownGaps() {
		if gap.Host != host {
			continue
		}
		// 一条豁免只有在「这一侧确实该实现、而且确实没实现」时才成立。已经实现了,
		// 或者压根不在这一侧的义务里,都是这行该被删掉的信号。
		if have[uint32(gap.Method)] || !required[uint32(gap.Method)] {
			out.Stale = append(out.Stale, gap)
		}
	}
	return out
}
