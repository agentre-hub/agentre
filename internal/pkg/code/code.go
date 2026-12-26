// Package code 集中维护 Agentre 的业务错误码与 i18n 提示。
//
// 规则：
//   - 错误码从 10000 起，向上递增，按业务域分段（10000 通用、11000 Agent、…），
//     新增时把新常量加在所属段末尾，避免插入中间导致后续值变化。
//   - 每个错误码对应一条 i18n 文案（见 zh_cn.go），运行时通过
//     i18n.NewError(ctx, code.Xxx) 返回，由 cago 自动按 ctx 语言渲染。
package code

// 业务错误码
const (
	// 通用 10000~10999
	OperationFailed  = iota + 10000 // 操作失败
	InvalidParameter                // 参数错误
	NotFound                        // 资源不存在
	ServerError                     // 服务器内部错误
)

// LLM 供应商 11000~11999
const (
	LLMProviderNotFound             = iota + 11000 // LLM 供应商不存在
	LLMProviderNameDuplicated                      // LLM 供应商名称已存在
	LLMProviderInvalidType                         // LLM 供应商类型不支持
	LLMProviderFetchModels                         // 拉取模型列表失败
	LLMProviderDisabled                            // LLM 供应商已停用
	LLMProviderNoEnabledDefault                    // 启用前必须设置属于该供应商的启用默认模型
	LLMProviderReferenced                          // 供应商被引擎配置 / Session / Route 引用，删除需二次确认
	LLMProviderModelNotFound                       // 模型不存在
	LLMProviderModelNotOwned                       // 模型不属于该供应商
	LLMProviderModelDisabled                       // 模型已停用
	LLMProviderModelIsDefault                      // 默认模型不能停用或删除，请先指定其它默认模型
	LLMProviderModelReferenced                     // 模型被引擎配置 / Session / Route 引用，删除需二次确认
	LLMProviderModelConfirmRequired                // 修改被引用模型的 model_id 需要二次确认
	LLMProviderDefaultModelInvalid                 // 供应商未配置可用的默认模型
	LLMProviderModelTargetInvalid                  // 固定模型目标已失效（Provider/模型缺失/停用/不兼容）
	LLMProviderCreateEnabled                       // 创建供应商时不能启用（还没有模型）
)

// 引擎配置 12000~12999
const (
	_                                = iota + 12000 // 空号
	_                                               // 已随旧执行模型删除（编号保留，后面的码不改号）
	EngineProfileInvalidType                        // 引擎配置的运行时类型不合法
	EngineProfileTypeUnsupported                    // 引擎配置的运行时类型暂未支持
	EngineProfileLLMProviderRequired                // builtin 引擎配置必须绑定 LLM 供应商
	EngineProfileCLIPathNotAllowed                  // builtin 引擎配置不允许填写 CLI 路径
	EngineProfileLLMProviderNotFound                // 绑定的 LLM 供应商不存在
	EngineProfileLLMProviderInactive                // 绑定的 LLM 供应商已停用
)

// 引擎配置 12009~（claudecode/codex 与远端 device 接入）
const (
	EngineProfileProviderTypeMismatch   = iota + 12009 // claudecode/codex 与 provider.type 不匹配
	EngineProfileUnknownAlias                          // model_routes 含未知 alias
	EngineProfileAliasProviderInvalid                  // alias 引用的 provider 不存在 / 已停用 / 类型不匹配
	EngineProfileInvalidSandbox                        // codex sandbox 不在枚举
	EngineProfileInvalidApproval                       // codex approval 不在枚举
	EngineProfileInvalidEnvJSON                        // env_json 反序列化失败
	EngineProfileReservedEnvKey                        // env_json 含 ANTHROPIC_BASE_URL 等保留键
	EngineProfileGatewayUnavailable                    // 测试时本地代理未启动
	EngineProfileInvalidReasoningEffort                // reasoning_effort 不在 6 档枚举（""/low/medium/high/xhigh/max）
	EngineProfileInvalidDevice                         // device_id 引用的设备不存在、已移除或已离线
)

// 引擎配置 12019~（piagent 绑定自定义供应商）
const (
	EngineProfileProviderModelRequired = iota + 12019 // 绑定供应商的引擎配置要求 provider.Model 非空（--model 必须能选中模型）
)

// Hermes gated serve 认证 12030~（原生 PKCE 登录，只存 refresh token）
//
// 这些码会经 internal/app 的 codedError 前缀过 Wails 桥，前端据此把失败分成
// 「去登录」「登录过期」等不同出路，而不是笼统一句连接失败。
const (
	HermesLoginRequired       = iota + 12030 // 该 serve 需要登录，但本机还没存凭据
	HermesLoginExpired                       // 存着的 refresh token 已被服务端拒绝，需要重新登录
	HermesLoginRejected                      // 用户名或密码错误
	HermesRateLimited                        // 登录尝试过于频繁，稍后再试
	HermesProviderUnsupported                // 该 provider 需要浏览器授权，本阶段不支持
	HermesProviderUnavailable                // 身份提供方暂时不可用
	HermesProviderNotFound                   // 服务端不认识的 provider
	HermesUnreachable                        // 登录端点不可达
)

// OpenClaw 运行期 12040~
//
// 这一段是**转录里的可读错误**：runtime 用 i18n.NewError 包进一轮的 ErrorEvent，
// 用户在对话里直接读到，不是给 Wails 桥分流的码。
const (
	OpenClawYieldFollowUpUnconfirmed = iota + 12040 // 让出（yielded）后等待的后续 run，在断线 / 丢帧后无法确认状态
)

// 引擎配置 12050~（spec 2026-11-25「组织成员与执行位置解耦」）：后端去掉设备成为引擎
// 配置，成员 / 部门引用它。
const (
	EngineProfileNotFound                  = iota + 12050 // 引擎配置不存在或已删除
	EngineProfileAccountDefaultUndeletable                // 账号默认的引擎配置不能删，先把别的设为账号默认
	EngineProfileRequired                                 // 成员没有可用的引擎配置（自己没选、部门与账号默认也没有）
	EngineExecConstraintInvalid                           // 「在哪跑」约束不合法
)

// 设备偏好与设备相关配置 12060~（同一份 spec：设备标签 / 账号设备顺序、项目默认设备、
// 供应商「谁能连到」、CLI 路径覆盖按（运行时类型, 设备）存）。
const (
	DevicePrefInvalidDevice        = iota + 12060 // 设备指纹缺失或不是参与派发的设备
	DevicePrefInvalidOrder                        // 设备顺序里有空项或重复项
	DeviceCLIRuntimeInvalid                       // 运行时类型没有 CLI 可执行文件，不能覆盖路径
	ProjectDefaultDeviceNoPath                    // 项目默认设备必须是在这个项目里有路径的设备
	LLMProviderReachInvalid                       // 供应商「谁能连到」取值不合法
	LLMProviderKeychainUnavailable                // 无法写入系统钥匙串（供应商 key 只存钥匙串，不落明文）
	LLMProviderUnreachableHere                    // 供应商的「谁能连到」不含这台设备，不从这里测试
)

// 设备情况 12070~（同一份 spec「设备与设备情况上报」）：设备页读取 / 刷新设备上报的情况。
const (
	DeviceFactsDeviceNotFound    = iota + 12070 // 要刷新的设备不是本机、已配对的设备，也不在账号里
	DeviceFactsDeviceUnreachable                // 已配对的设备此刻连不上，读不到它的情况
)

// 派发 12080~（同一份 spec「派发规则」）：派发判定本身只给原因码，只有必须报错的地方才用这些码。
const (
	DispatchNoEligibleDevice        = iota + 12080 // 成员现在没有能跑的设备
	DispatchManualDeviceUnavailable                // 手动指定的设备现在不能跑这名成员
	DispatchDeviceReasonLine                       // 「无处可跑」报错里一台设备的一行：设备名 + 原因码
)

// 凭据租约 12090~(同一份 spec「凭据 › agentred：按需租用」)。
const (
	ChatRemoteProviderLeaseUnavailable = iota + 12090 // 远端 agentred 拿不到供应商的凭据租约(过期且连不上账号服务器)
	ChatRemoteSyncVersionMismatch                     // 远端 agentred 与账号 server 的同步版本不一致，带两端版本
	ChatRemoteSyncVersionMissing                      // 同上，但 server 没有报告版本，只带 agentred 的
)

// 派发原因 12100~（同一份 spec「派发规则」）：「无处可跑」报错里每台设备那一行的原因正文，
// 一个原因码一条（参数按码填）。界面的同一份措辞在 agentre-ui 的 engine-device-reason。
const (
	DispatchReasonOffline             = iota + 12100 // 离线，带上次在线时间
	DispatchReasonOfflineNever                       // 离线，不知道上次在线时间
	DispatchReasonAppNotRunning                      // 那台电脑上的 Agentre 没开
	DispatchReasonNotPaired                          // 这台电脑未配对它
	DispatchReasonLabelMissing                       // 缺「在哪跑」要求的标签
	DispatchReasonNotInDevices                       // 不在「在哪跑」限定的设备里
	DispatchReasonRuntimeDesktopOnly                 // 运行时只能在桌面端运行
	DispatchReasonRuntimeMissing                     // 没装运行时
	DispatchReasonRuntimeTooOld                      // 运行时版本过低
	DispatchReasonNotLoggedIn                        // 运行时未登录
	DispatchReasonProviderUnreachable                // 供应商连不到这台设备
	DispatchReasonEngineKeyMissing                   // 这台设备没有引擎配置的凭据
	DispatchReasonNoProjectPath                      // 没有项目的路径
	DispatchReasonUnknown                            // 没见过的原因码
	DispatchReasonProviderNotFound                   // 找不到供应商
	DispatchReasonProviderDisabled                   // 供应商已停用
)

// App 设置 15000~15999
const (
	AppSettingNotFound      = iota + 15000 // 设置项不存在
	AppSettingInvalidPort                  // 端口越界或非数字
	AppSettingInvalidHost                  // 监听地址非合法 IP
	AppGatewayRestartFailed                // 应用并重启时绑定端口失败
	AppSettingInvalidBool                  // 布尔设置项取值非法
)

// Hook / 信号源 16000~16999
const (
	HookSourceNotFound                 = iota + 16000 // 信号源不存在
	HookSourceNameDuplicated                          // 信号源名称已存在
	HookInvalidSourceType                             // 信号源类型不支持
	HookInvalidConfig                                 // 信号源配置 / payload JSON 不合法
	HookRuleNotFound                                  // 路由规则不存在
	HookRuleTargetAgentNotFound                       // 路由目标 Agent 不存在
	HookRuleFallbackImmutable                         // 兜底规则不可删除
	HookEventNotFound                                 // Hook 事件不存在
	HookInvalidEventStatus                            // Hook 事件状态不合法
	HookNotFound                                      // 脚本 Hook 不存在
	HookNameDuplicated                                // Hook 名称已存在
	HookInvalidInterpreter                            // 不支持的解释器
	HookInvalidSchedule                               // 调度表达式无效
	AutomationNotFound                                // 自动化不存在
	AutomationNameRequired                            // 自动化名称必填
	AutomationNameDuplicated                          // 自动化名称已存在
	AutomationAgentRequired                           // 自动化必须选择 Agent
	AutomationPromptRequired                          // 提示词必填
	AutomationInvalidSchedule                         // 定时表达式无效
	AutomationInvalidTimezone                         // 时区无法加载
	AutomationInvalidInterpreter                      // 不支持的数据源解释器
	AutomationScriptRequired                          // 数据源脚本必填
	AutomationInvalidEnv                              // 环境变量 JSON 不合法
	AutomationInvalidState                            // state JSON 不合法
	AutomationAgentNotFound                           // 自动化选择的 Agent 不存在
	AutomationLoginRequired                           // 该操作需要登录账号
	AutomationExecutionDeviceInvalid                  // 执行设备不是账号里的桌面端
	AutomationDryRunNotExecutionDevice                // 只能在该自动化的执行设备上试运行
	AutomationScriptTimedOut                          // 数据源脚本执行超时
	AutomationScriptExitNonZero                       // 数据源脚本非零退出
	AutomationScriptBadOutput                         // 数据源脚本输出不是合法 JSON
	AutomationOutputTruncated                         // 数据源脚本输出超过上限被截断
	AutomationScriptStartFailed                       // 数据源脚本无法启动
	// 不是错误：没有数据源时事件条目的标题（走 i18n.T 落到条目 / 提示词 / 运行记录里）。
	AutomationWebhookItemTitle   // Webhook 事件条目标题（%s 是事件类型）
	AutomationRemoteItemTitle    // 远程运行条目标题
	AutomationNotExecutionDevice // 只能在该自动化的执行设备上触发
	AutomationSessionGone        // 这次运行的会话已不存在
	AutomationSkippedRunning     // 上一次运行的会话还没结束，这次跳过（%s 是会话标题）
	AutomationSkippedQueued      // 已经有一条运行在排队
	AutomationScriptStderrTail   // 运行记录里的 stderr 尾部
	AutomationScriptStdoutTail   // stderr 为空时的 stdout 尾部
	// 自动化把派发失败的原因写进运行记录，用户读的就是这句：按界面语言渲染，不出现命令行
	// 写法与原始设备指纹（派发原因正文仍用 code.DispatchReason*）。
	AutomationDispatchNoDevice                  // 没有能跑这名 Agent 的设备（表头）
	AutomationDispatchDeviceUnavailable         // 选定的会话设备跑不了这名 Agent（表头）
	AutomationDispatchDeviceGone                // 选定的会话设备已不存在
	AutomationDispatchDeviceUnnamed             // 给用户看的设备名：没有名字的设备
	AutomationDispatchModelUnsupported          // 选的模型目标后端不支持
	AutomationDispatchPermissionModeUnsupported // 选的权限模式目标后端不支持
	AutomationDispatchStartTurnFailed           // 这一轮回话起不来
	AutomationNotSynced                         // 这条自动化还没同步到账号，稍后重试
	AutomationServerRejected                    // server 拒绝并给出了自己的原因（%s）
	AutomationServerRefused                     // server 拒绝了这次请求，没给原因
	AutomationQueueFull                         // 排队运行合并的事件已到上限，这次触发整批拒绝
)

// Department 13000~13999
const (
	DepartmentNotFound            = iota + 13000 // 部门不存在
	DepartmentNameDuplicated                     // 部门名称在同父下已存在
	DepartmentInvalidColor                       // 部门主题色不合法
	DepartmentParentNotFound                     // 父部门不存在
	DepartmentParentInactive                     // 父部门已停用
	DepartmentCircularReference                  // 父部门指向自身或形成环
	DepartmentLeadNotInDepartment                // Lead 必须是本部门直挂的 Agent
	DepartmentHasChildren                        // 保留：strict 模式下子树非空
)

// Agent 14000~14999
const (
	AgentNotFound           = iota + 14000 // Agent 不存在
	AgentNameDuplicated                    // Agent 名称全局重复
	AgentInvalidColor                      // 头像配色不合法
	AgentInvalidPayload                    // prompt / skills JSON 反序列化失败
	AgentDepartmentRequired                // 非 CEO Agent 必须指定部门
	AgentDepartmentNotFound                // 指定的部门不存在
	AgentDepartmentInactive                // 指定的部门已停用
	_                                      // 空号
	_                                      // 已随旧执行模型删除（编号保留，后面的码不改号）
	AgentSystemImmutable                   // CEO 不能改部门 / 删 / Move
	AgentParentNotFound                    // 指定的上级 Agent 不存在
	AgentCircularReference                 // 上级 Agent 指向自身或形成环
	AgentAvatarInvalid                     // 头像格式不合法（需 PNG / JPEG / WEBP base64 data URL）
	AgentAvatarTooLarge                    // 头像超出 2MB 上限
)

// Chat 会话 / 消息 17000~17999
const (
	ChatSessionNotFound                = iota + 17000 // 会话不存在
	ChatAgentNotChattable                             // 生效的引擎配置不能用来对话（没绑供应商或类型不匹配）
	ChatBlocksMalformed                               // 消息内容块解码失败
	ChatSendInFlight                                  // 该会话已有进行中的对话
	ChatProviderFailed                                // LLM 供应商调用失败
	ChatInvalidRole                                   // 消息 role 不合法
	ChatTextTooLong                                   // 单条消息文本过长
	ChatTitleTooLong                                  // 会话标题过长
	ChatBackendGatewayUnavailable                     // claudecode / codex 后端关联了 LLM 供应商但本地网关未就绪
	ChatMessageNotFound                               // 消息不存在
	ChatRegenerateNotAssistant                        // 重新生成只能作用于 assistant 消息
	ChatRegenerateNoUserAnchor                        // 目标 assistant 之前找不到 user 消息（不可恢复的脏数据）
	ChatRegenerateUnsupported                         // 该后端尚未支持中段重新生成（Step 1 仅 builtin）
	ChatEditNotUser                                   // 编辑只能作用于 user 消息
	ChatProviderSessionGone                           // CLI 的 provider 原生 Session 已不存在，本会话已重置
	ChatRemoteProviderNotConfigured                   // 远端 agentred 未配置该 provider key
	ChatAgentNoBackend                                // 成员没有生效的引擎配置
	ChatRemoteRunInterrupted                          // 远端 agentred 重启/会话已中断，本轮被打断（不是运行失败）
	ChatRemoteDaemonUnreachable                       // 与远端 agentred 断连且重连未成功，本轮到此为止
	_                                                 // 已随旧执行模型删除（编号保留，后面的码不改号）
	_                                                 // 已随旧执行模型删除（编号保留，后面的码不改号）
	_                                                 // 已随旧执行模型删除（编号保留，后面的码不改号）
	ChatBackendRemoteHermesUnavailable                // hermes 后端绑到了远端设备，但 hermes 不能派发到 agentred
	ChatRemoteEngineProfileUnavailable                // 远端 agentred 上没有这条会话的引擎配置（配置已删且 daemon 重启过 / 不是当前账号）
	ChatSessionPinFailed                              // 会话的设备与引擎配置没有保存成功，这一轮没有开跑，可以重新发送
	ChatForkNotAssistant                              // 分叉只能从一条 AI 回复出发
	ChatForkMessageFailed                             // 这条回复失败了，不能分叉
	ChatForkTurnRunning                               // 这条回复还在生成中，不能分叉
	ChatForkNoAnchor                                  // 无法确定这条回复在原 CLI 会话里的位置，不能分叉
	ChatForkUnsupported                               // 当前后端暂不支持分叉
	ChatForkSourceGone                                // 分支首轮派生时,原对话的 CLI 会话已不存在
	// 分支对话标题的后缀(不是错误):走 i18n.T 拼在原标题后落库。
	ChatForkBranchTitleSuffix
)

// Chat 排队消息（Enqueue / Steer / Cancel）17050~ 留段
const (
	ChatSteerNoActive             = iota + 17050 // 没有进行中的对话可以插入消息
	ChatSteerUnsupported                         // 当前后端不支持插入消息
	ChatSteerInternal                            // 插入消息写入失败
	ChatCancelUnsupported                        // 当前后端不支持撤回排队消息
	ChatCancelNotFound                           // 排队消息已被 AI 取走或本身不存在
	ChatStopNoActive                             // 没有正在进行的对话可停止
	ChatStopInternal                             // 中止当前对话时内部错误
	ChatPermissionModeUnsupported                // 当前后端不支持运行时切换 permission mode（仅 claudecode 支持）
	ChatPermissionModeInvalid                    // 非法 mode 值（合法：default / acceptEdits / plan / bypassPermissions）
	ChatPermissionModeNoActive                   // 没有可切换的常驻会话（先发一轮消息让 CLI 起来）
	ChatPermissionModeInternal                   // 切换 mode 失败（I/O 错误 / CLI 拒绝）
	ChatCompactUnsupported                       // 当前后端不支持原生压缩
	ChatCompactNoSession                         // CLI backend 尚无 provider 原生会话可压缩
	ChatCompactInternal                          // 压缩失败
	ChatGoalUnsupported                          // 当前后端不支持目标状态
	ChatGoalNoSession                            // Codex 尚无 provider thread 可设置目标
	ChatGoalInternal                             // 目标状态操作失败
	ChatQueuedIDExists                           // 这条会话里已经用过这个消息编号
)

// Chat 启动命令 17080~
const (
	ChatLaunchCommandNotAvailable = iota + 17080 // 当前后端不支持复制启动命令
)

// Chat plan action 17090~
const (
	ChatPlanActionUnknown = iota + 17090 // PlanAction ID 无法识别(前端传错或 backend 不支持)
)

// Chat git state 17100~
const (
	ChatGitStateUnavailable = iota + 17100 // 当前 cwd 不是 git 仓库 / git 命令读取失败
)

// Chat stop background task 17110~
const (
	ChatStopBgUnsupported = iota + 17110 // 当前后端不支持停止后台任务
	ChatStopBgTaskUnknown                // 该后台任务缺少 CLI task_id（没记下）/ 已不在运行,无法停止
)

// Chat 派发说明 17120~
//
// 这是**用户可见的正文**，不是错误码：它经派发的逐设备原因透到前端。因此和其它文案一样
// 必须两份语言都有。
const (
	_                         = iota + 17120 // 已删除（编号保留，后面的码不改号）
	ChatExecTargetDeviceLocal                // 派发原因里指代「当前这台桌面端」的机器名
)

// Chat 生成标题 17130~
const (
	ChatGenerateTitleNoSession = iota + 17130 // 对话的 CLI 进程不在运行（空闲已回收 / 刚重启），生成不了标题
)

// Project 18000~18999
const (
	ProjectNotFound          = iota + 18000 // 项目不存在
	ProjectNameDuplicated                   // 同级下已存在同名项目
	ProjectInvalidColor                     // 项目主题色不合法
	ProjectInvalidPath                      // 项目路径非法
	ProjectPathNotExist                     // 项目路径不存在
	ProjectParentNotFound                   // 父项目不存在
	ProjectParentInactive                   // 父项目已停用
	ProjectCircularReference                // 父项目指向自身或形成环
	ProjectAgentNotMember                   // Agent 不是该项目成员
	ProjectAgentNotFound                    // 引用的 Agent 不存在或已删除
	ProjectHasChildren                      // 项目下还有子项目
	ProjectHasActiveSessions                // 项目下还有未归档会话
	_                                       // (removed) ProjectWorktreePoolFull
	_                                       // (removed) ProjectWorktreeNotGitRepo
	_                                       // (removed) ProjectWorktreeConflict
	_                                       // (removed) ProjectWorktreeNotImplemented
	_                                       // (removed) ProjectMergeStrategyInvalid
	_                                       // (removed) ProjectAtLeastOneWorkMode
	ProjectLocalPathMissing                 // 本机未配置该项目的路径(R10,与 ProjectLocationMissing/WorkspaceFsNoCwd 均可区分)
)

// Project Location 18100~ (远端 device 路径子表)
const (
	ProjectLocationNotFound    = iota + 18100 // 项目路径不存在
	ProjectLocationInvalidPath                // 项目路径必须是绝对路径
	ProjectLocationMissing                    // 该项目尚未在所选设备上配置路径
	ProjectLocationDuplicate                  // 同 (project, device) 已有 active 路径
)

// Issue 18200~18999
const (
	IssueNotFound            = iota + 18200 // issue 不存在
	IssueTitleRequired                      // issue 标题不能为空
	IssueInvalidState                       // issue 状态非法
	IssueLabelNameRequired                  // 标签名不能为空
	IssueLabelInvalidTone                   // 标签色调非法
	IssueLabelNotFound                      // 引用的标签不存在
	IssueLabelNameDuplicated                // 标签名已存在
)

// Server 接入 20300~20399
const (
	ServerURLInvalid          = iota + 20300
	ServerUnreachable         // Server 不可达
	ServerVersionMismatch     // Server 版本不兼容
	ServerLoginPending        // 等待浏览器授权
	ServerLoginExpired        // device code 已过期
	ServerLoginDenied         // 用户拒绝授权
	ServerRefreshFailed       // refresh token 失败
	ServerKeychainUnavailable // 系统 keychain 不可用
	ServerSyncVersionMismatch // server 报告的同步契约版本与本机不同
	ServerSyncVersionMissing  // server 没报告同步契约版本
	ServerOfficialInTestEnv   // AGENTRE_ENV=test 的实例不能登录官方 server
)

// 远程设备（agentred LAN）20400~20499
const (
	RemoteDeviceNotFound         = iota + 20400
	RemoteDeviceURLInvalid       // URL 非 ws:///wss:// 或缺路径
	RemoteDeviceAlreadyPaired    // 已配对该 URL
	RemoteDevicePairingInvalid   // pairing code 过期 / 无效 / 限速
	RemoteDeviceUnauthorized     // token / fingerprint 不匹配
	RemoteDeviceDialFailed       // WS dial 失败
	RemoteDeviceTOFUMismatch     // daemon_fingerprint 变了
	RemoteDeviceTLSConfigInvalid // PEM 解析失败 / 模式与字段不匹配
	RemoteDeviceKeychainFailed   // keychain set/get 失败
	RemoteDeviceTimeout          // RPC 超时（远端响应慢 / 卡死）
	RemoteCLIDetectFailed        // 远端 cli.resolvePath 返回错（PATH 扫描失败等）
	RemoteCLIProbeFailed         // 远端 cli.probe 返回错（CLI 子进程失败 / 验证失败等）
	// RemoteDeviceProtocolUnsupported 远端根本不说 agentre 的 Protobuf 子协议
	RemoteDeviceProtocolUnsupported
	// RemoteDeviceProtocolVersionMismatch 远端说这套协议但版本对不上（没报版本用 RemoteDeviceProtocolVersionMissing）
	RemoteDeviceProtocolVersionMismatch
	// RemoteDeviceAuthOpFailed 绑定设备上的凭据操作失败（对端回了个说不出所以然的错）。
	// 名字里刻意不带 credential/token 字样：gosec G101 会把带这些词的常量连同它的
	// 文案一起判成硬编码凭据，而这是一句给用户看的提示。
	RemoteDeviceAuthOpFailed
	// RemoteDeviceUpgradeUnavailable 本机是 Dev 构建（没有发布可升级到）或构建渠道
	// 标记非法，不提供远端 agentred 一键升级（决策 9/10）
	RemoteDeviceUpgradeUnavailable
	// RemoteDeviceProtocolVersionMissing 远端说这套协议但没有报告版本
	RemoteDeviceProtocolVersionMissing
)

// Remote Runner / 跨端审批 20500~
const (
	RemoteRunnerDialFailed      = iota + 20500 // 无法连接到远端 agentred
	RemoteRunnerCallFailed                     // 远端调用失败
	RemoteRunnerConnectionLost                 // 与远端 agentred 的连接已断开
	RemoteRunnerInvalidState                   // 远端会话状态异常
	ApprovalCrossDeviceMismatch                // 跨端审批请求 ID 不匹配
)

// 远端文件系统(remotefs)20600~
const (
	RemoteFsPathRefused      = iota + 20600 // 路径被拒绝(系统目录或非法路径)
	RemoteFsPermDenied                      // 远端权限不足
	RemoteFsNotFound                        // 路径不存在
	RemoteFsNotDir                          // 目标不是目录
	RemoteFsDeviceOffline                   // 远端设备不在线 / pool borrow 失败
	RemoteFsMkdirExists                     // 同名目录已存在
	RemoteFsMkdirInvalidName                // 文件夹名非法
)

// 数据导入导出 20700~
const (
	DataBundleFormatInvalid      = iota + 20700 // 文件格式不识别
	DataBundleVersionUnsupported                // 文件版本不兼容,请升级 Agentre
	DataBundleScopeUnknown                      // bundle 含未知 scope
	DataExportEncodeFailed                      // 导出 JSON 编码失败
	DataExportWriteFailed                       // 写入导出文件失败
	DataImportReadFailed                        // 读取导入文件失败
	DataImportDanglingRef                       // 跨域引用不在导入范围内
	DataImportDuplicateLocal                    // 本地存在多条同名记录,无法自动覆盖
	DataImportRollback                          // 导入失败,所有改动已回滚
	DataImportInvalidAction                     // 未知的导入 action
)

// 会话工作目录浏览(workspacefs)20800~
const (
	WorkspaceFsNoCwd            = iota + 20800 // 会话没有可浏览的工作目录
	WorkspaceFsPathRefused                     // 相对路径越出会话工作目录
	WorkspaceFsReadFailed                      // 目录 / git 读取失败
	WorkspaceFsBaselineRequired                // 「本分支」档缺少对比基线
	WorkspaceFsDeviceOffline                   // 远端设备不在线 / pool borrow 失败
	WorkspaceFsNotFound                        // 目标文件在那台机器上不存在(仅 readFile 的远端分支产出,随即被翻成视图态)
)

// 导入本地会话(chat import)20900~
const (
	ChatImportBackendUnavailable     = iota + 20900 // 这台机器上没有这个后端的会话档案
	ChatImportBackendMismatch                       // 选中的 Agent 后端与这条会话的后端不一致
	ChatImportTranscriptOpenFailed                  // 转录打不开(文件已删或已损坏)
	ChatImportTranscriptReplayFailed                // 转录回放失败
	ChatImportTranscriptEmpty                       // 这条转录解不出任何一轮
	ChatImportAgentNoBackend                        // 成员没有生效的引擎配置
	// 下面五条是**转录内的就地说明块**文案(不是错误):思维链 / 子代理内部过程 /
	// 截断 / 未闭合工具调用 / 坏行。走 i18n.T 落进 NoticeBlock 的正文。
	ChatImportGapThinking
	ChatImportGapSubagentInternals
	ChatImportGapTruncated
	ChatImportGapUnclosedToolCall
	ChatImportGapUnparsableRecords
	// 远端设备(agentred)那一半:三态里的两个非 ok 档各有各的出路。
	ChatImportDeviceOffline // 远端设备此刻连不上 / 租约借不出来
)

// 设备端口转发(port forward)21000~
//
// 这一段是**声明族**(列举 / 新增 / 启停 / 删除)在桌面端这一侧的落点:设备侧
// 用 rpcerror 的 -32070 段答复,服务层照码(不照文案)把它翻成这里的业务码,
// 再由 internal/app/coded_error.go 写成 `agentre-code:<码>` 过 wails 桥。视图层
// 因此分得开「等机器回来」与「把端口改一改」这两类完全不同的出路。
const (
	PortForwardDeviceOffline = iota + 21000 // 设备够不着(租约借不出 / 连接断了):列表出离线态,不出新增入口
	PortForwardNotDeclared                  // 要改 / 要删的那条声明在设备上已经没有了(别的客户端刚删掉)
	PortForwardPortTaken                    // 新增时这个端口在那台设备上已经声明过——用户改得动
	PortForwardInvalidPort                  // 端口号不在 1..65535 内——用户改得动
)

// 设备端口转发 21000 段补位:新增声明改收目标写法(见规格「映射与目标」)之后,
// 与目标相关的失败理由不再只有一种。
const (
	// PortForwardInvalidTarget 对应设备侧 rpcerror.CodePortForwardInvalidTarget(-32076):
	// 目标写法不合法——路径、查询串、用户信息、http(s) 以外的协议、端口越界、主机为空
	// 六种理由报同一个码。判定完全在设备侧(规格决策 8),这里只转码,新增表单据此
	// 指着目标那一格说。
	PortForwardInvalidTarget = iota + 21004
)

// 会话进程与端口(后台任务弹层「进程与端口」一节)。
const (
	SessionProcessNotOwned = iota + 21010 // 要结束的进程不属于这条会话(已退出、PID 被复用或不是它留下的)
)

// Agent 记忆 21100~21199。内容检查的几条要把上限 / 原因说清楚：AI 写入失败时这句话
// 会原样回给 agent，它据此改写后重试。
const (
	MemoryNotFound         = iota + 21100 // 记忆不存在
	MemoryInvalidOwner                    // 归属形状非法(未知层，或全局带了 id / 其他层缺 id)
	MemoryOwnerNotFound                   // 归属的部门 / agent / 项目不存在
	MemoryInvalidActor                    // 写入者非法(AI 写入缺 agent 或会话)
	MemorySummaryRequired                 // 摘要为空
	MemorySummaryTooLong                  // 摘要超过 200 字
	MemorySummaryMultiline                // 摘要含换行
	MemoryDetailTooLong                   // 详情超过 4000 字
	MemoryInvisibleChars                  // 含不可见字符
	MemorySensitiveContent                // 含明显的凭据格式
	MemoryNoPrevious                      // 没有上一版可恢复
	MemoryNotOwnLayer                     // AI 写入的层不是本会话 agent 所属的层(决策 7)
)

// 审阅附件 21200~21299
const (
	AttachmentTooLarge      = iota + 21200 // 单个附件超过 25 MiB 上限
	AttachmentNotFound                     // 附件不存在
	AttachmentNotUploaded                  // 附件尚未上传到服务端
	AttachmentQuotaExceeded                // 账号托管空间已满
	AttachmentOffline                      // 无法连接到服务端，暂时无法获取附件
	AttachmentNotText                      // 附件不是可按行阅读的 UTF-8 文本或超过 1 MiB
	AttachmentHashMismatch                 // 附件内容哈希校验失败
	AttachmentAmbiguousID                  // 附件短标识前缀不唯一
)

// 审阅模块 21300~21399
const (
	ReviewNothingToReview      = iota + 21300 // 没有可审阅的交付物，或源分支相对基线没有新提交
	ReviewNothingNew                          // 相对上一轮没有任何新改动
	ReviewNeedsReason                         // 部分完成或未做的清单项必须填写原因
	ReviewTooMany                             // 附件或清单项数量超过上限
	ReviewTooLarge                            // 说明、正文或附件体积超过上限
	ReviewNeedsContent                        // 提交「需修改」至少需要一条评论、一条「要改」标记、整体意见或附件
	ReviewNeedsFixer                          // 来源会话已不可用，提交「需修改」前需要指定修复 Agent
	ReviewMarksNotApproved                    // 完成清单里仍有标记为「要改」的条目，不能通过
	ReviewStaleRound                          // 审阅已交付新一轮，请先查看最新一轮再通过
	ReviewNotOpen                             // 审阅已合并或已关闭，不允许此操作
	ReviewNotReviewer                         // 只有审阅者列表中的 Agent 才能提交审阅结论
	ReviewHasVerdict                          // 该审阅者已在本轮给出结论，不能移开
	ReviewLastReviewer                        // 至少需要保留一位审阅者
	ReviewNoCode                              // 无代码审阅不能执行合并
	ReviewNotApproved                         // 审阅尚未通过，不能合并
	ReviewSourceMoved                         // 通过后源分支有新提交，需要重新审阅后再合并
	ReviewWrongStatus                         // 当前审阅状态不允许此操作
	ReviewAmbiguousID                         // 审阅标识（同步标识末尾）匹配到多条审阅，请提供更多位或本机编号
	ReviewNotFound                            // 审阅或对话串不存在
	ReviewNotDraft                            // 只能编辑或删除尚未发布的草稿对话串
	ReviewNotAuthor                           // 只能操作自己创建的内容
	ReviewCommentAlreadyTaken                 // 该评论已被 Agent 取走或不再处于排队中，无法撤回
	ReviewPushFailed                          // 推送源分支到托管仓库失败
	ReviewArrangeUnavailable                  // 当前会话无法运行 agrctl（例如只读沙箱或内置后端）
	ReviewArrangePending                      // 该会话已有正在进行的「整理成审阅」请求
	ReviewConversationNotFound                // 找不到对应的会话
	ReviewHostUnavailable                     // 审阅宿主当前不可用

	ReviewHostUnavailableDetail // 审阅宿主当前不可用（带具体原因）
)

// Git 托管 21400~21499
const (
	HostingInvalidProject = iota + 21400 // 项目不存在或尚未生成同步标识
	HostingNotLoggedIn                   // 未登录 Agentre 账号，无法操作托管
	HostingNotEnabled                    // 该项目尚未启用 Agentre 托管
)
