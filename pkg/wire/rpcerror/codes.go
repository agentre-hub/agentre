package rpcerror

// 领域错误码 —— 本包是它们的唯一主人。
//
// 这些数字是**过线的稳定协议值**:对端按码分支,不按 message 文本。它们住在共享
// module 里,消费方(agentre-server)直接引用,不手抄魔数。
//
// # 段位划分
//
// 同一条连接上跑着好几个方法族,而客户端只拿得到一个数字。两个族用同一个码,
// 客户端就会把别人的失败 rehydrate 成自己的 sentinel,所以每个族占一段互不重叠
// 的连续码:
//
//	-32001..-32009   daemon 会话 / 鉴权 / 凭据租约 / 同步版本(见 error.go)
//	-32010..-32018   runtime.*
//	-32030..-32035   remotefs.*
//	-32040..-32043   workspacefs.*
//	-32050..-32052   project.*
//	-32060..-32062   transcriptImport.*
//	-32070..-32076   portforward.*
//	-32080           runtime 会话进程(listSessionProcesses / killSessionProcess)
//	-32090           terminal.*
//	-32600..-32700   JSON-RPC 标准码(见 error.go)
//	-32800           取消(见 error.go)
//
// 加新码之前先给它的方法族划一段:segments_test.go 的撞号守卫会 AST 扫本包的
// 全部 Code* 常量,既不许两个名字共用一个数字,也不许有码落在所有段位之外。
// 那张段表与这段注释是同一件事的两种写法,守卫只认前者。
//
// 守卫只看得见**住在本包的**码:在别处自己声明的码可能与这里的段位逐个撞上,而编译器
// 与守卫都看不见。
//
// 与 error.go 里那几个 int32 常量不同,这一族是**无类型**常量:它们既要填进
// Error.Code(int32),也要填进线上帧里 int 的 stopErrCode 那一格,还要被各方法族
// 包起短名字用。定死一个类型只会逼着调用点写一圈转换,而转换写多了迟早有人写错
// 方向 —— 无类型常量让编译器在每个用处自己挑对的那个。
const (
	// ── runtime.* ──────────────────────────────────────────────────────────
	//
	// 前五个是 agentruntime 标准 sentinel 的稳定 wire 值,daemon 与桌面端靠
	// 它们让 errors.Is(err, agentruntime.ErrXxx) 跨机继续成立。

	CodeRuntimeNoActiveTurn  = -32010
	CodeRuntimeSteerNotFound = -32011
	CodeRuntimeUnsupported   = -32012
	// CodeRuntimeAborted 是「用户自己按了停止」。turnstate.AbortedCode 是同一个
	// 数字的另一处声明 —— 那个包判定一轮是否故障收场时不该反向依赖本包,两者由
	// segments_test.go 里的一条断言钉在一起,谁也漂不走。
	CodeRuntimeAborted         = -32013
	CodeRuntimeSessionNotFound = -32014
	// CodeRuntimePeerExecutionUnavailable:会话钉住的执行目标(agentred)当前
	// 不可用。它与上面五个不同,不对应任何 agentruntime sentinel —— 那条链路是
	// daemon 回给 remote 客户端,而这一条是桌面端 peer 回给浏览器。浏览器靠它把
	// 「执行目标不可用」与普通拒绝分开。
	CodeRuntimePeerExecutionUnavailable = -32015
	// CodeRuntimeSessionRunning:这条会话正在跑一轮,agentred 拒绝在它上面再开一轮
	// (runtime.run)。任何对端来都一样 —— 运行中的会话不会被再塞进一个新的轮次;要往
	// 当前这一轮里加话走 runtime.steer,当前轮没送进去的插话由 agentred 自己在下一轮
	// 补发。调用方据它提示「会话运行中」,而不是把它当成一次普通失败。
	CodeRuntimeSessionRunning = -32016
	// CodeRuntimeEngineProfileUnavailable:这次请求只点名了引擎配置(同步身份 + 运行时
	// 类型,不带任何设置),而这台设备上找不到它 —— 当前账号快照里没有、没登录、还没有
	// 第一份快照,或者它已被删且 daemon 重启过。执行端因此拒绝这一轮,绝不退回运行时
	// 自己的默认设置:一份只读的 Codex 会话会因此跑成 workspace-write。
	//
	// 与 CodeInvalidParams 分开:那是调用方把请求写错了(点名的两份配置不一致),这一条
	// 是设备这一侧解不出配置,用户要做的事也不同(从桌面端继续,而不是改参数)。
	CodeRuntimeEngineProfileUnavailable = -32017
	// CodeRuntimeOutcomeUnknown:桌面端把请求转给会话所在的 agentred 之后断了线,不知道那边收没收到
	// (runtime.steer / runtime.cancelSteer)。调用方不能当成被拒绝:把文字还给用户重发,同一条就会处理
	// 两次。插话与改送达方式等执行端的队列说明;领取带同一个 claim_id 重试。它只由转交请求的桌面端答,
	// 与 CodeRuntimePeerExecutionUnavailable 一样不对应 agentruntime sentinel。
	CodeRuntimeOutcomeUnknown = -32018

	// ── remotefs.* ─────────────────────────────────────────────────────────
	//
	// 「浏览远端机器任意绝对路径」那一族。

	CodeRemoteFSPathRefused = -32030
	CodeRemoteFSPermDenied  = -32031
	CodeRemoteFSNotFound    = -32032
	CodeRemoteFSNotDir      = -32033
	CodeRemoteFSMkdirExists = -32034
	CodeRemoteFSInvalidName = -32035

	// ── workspacefs.* ──────────────────────────────────────────────────────
	//
	// 「浏览某个会话已解析出的工作目录」那一族,与 remotefs.* 刻意分开。

	CodeWorkspaceFSPathRefused      = -32040
	CodeWorkspaceFSBaselineRequired = -32041
	// CodeWorkspaceFSNoCwd:调用方没给工作目录。与「越界」分开 —— cwd 为空是
	// 会话配置问题,不是路径问题。
	CodeWorkspaceFSNoCwd = -32042
	// CodeWorkspaceFSNotFound:relPath 所指的文件在那台机器上不存在。越界判定
	// 在前,所以 root 之外的路径无论存不存在都只会得到 PathRefused ——
	// 这个码不能成为「那台机器上有没有这个文件」的探测器。
	CodeWorkspaceFSNotFound = -32043

	// ── project.* ──────────────────────────────────────────────────────────

	// CodeProjectNotSynced:这台机器上没有这个同步标识的项目。它与「写失败了」
	// 必须分得开 —— 项目可以先在 web 上建出来,那一刻目标机器可能还没拉到这一行,
	// 等一会儿就好;折进通用失败会让用户去查权限和磁盘。
	CodeProjectNotSynced    = -32050
	CodeProjectInvalidPath  = -32051
	CodeProjectPathNotFound = -32052

	// ── transcriptImport.* ─────────────────────────────────────────────────

	CodeTranscriptImportBackendUnavailable = -32060
	CodeTranscriptImportTranscriptOpen     = -32061
	CodeTranscriptImportSessionInUse       = -32062
)

// ── portforward.* ──────────────────────────────────────────────────────
//
// 「访问设备上某个已声明目标」那一族。段位取 -32078..-32070,前面两个
// 十位段都避开:-3205x 今天被 project.* 与桌面仓 internal/pkg/transcriptimport/wire
// 各占一次(见本文件开头的盲区那段);-3206x 则是 transcriptimport.* 搬进本包后
// 拿到的段位。往这两段里塞新码等于给一次已知撞号再加一层。-32079 还空着。
//
// 这几个码的分辨率是产品要求而不是洁癖:「等那台机器回来」「去把服务起起来」
// 「那个端口压根没被声明出来」是用户要做的三件不同的事,折进一个笼统失败就等于
// 让用户去猜。
const (
	// CodePortForwardNotDeclared:这台设备上没有这个端口的声明(从没建过,或已被
	// 删除)。端口白名单只由设备判定,调用方不持有授权。
	CodePortForwardNotDeclared = -32070
	// CodePortForwardDisabled:声明还在,但被停用了。与上一个分开 —— 停用是一次
	// 可撤销的开关,界面据此提示「把它打开」而不是「重新建一条」。
	CodePortForwardDisabled = -32071
	// CodePortForwardNoListener:映射通过了判定,但目标连不上——连接被拒(端口
	// 写错了,或服务还没起),或者网络上够不着那个地址。它是「目标连不上」三种原因
	// 里的第一种,另两种是下面的名字解析失败与 TLS 校验失败。名字沿用「没有监听」
	// 是历史遗留:目标只能是环回时,连不上只有这一种解释。
	//
	// 它与下面的 CodePortForwardNameResolution、CodePortForwardTLSVerification 这三个
	// 码的 Details 是一条 PortForwardMapping(只填 id 与 target):那条被拒的声明与它
	// 规范化后的目标。宿主手上只有映射 id,失败页却要把话说到具体的目标上
	// (spec 2026-09-21「失败的呈现」)。Details 可以缺席,宿主此时不点名目标。
	CodePortForwardNoListener = -32072
	// CodePortForwardStreamNotFound:write / close / ack 指向的流不存在 —— 它已经
	// 收尾,或从没 open 过。与「设备拒绝了这次 open」必须分得开:前者是调用方的
	// 状态机落后了一步,后者是这次访问根本不被允许。
	CodePortForwardStreamNotFound = -32073
	// CodePortForwardPortTaken:新增声明时这个目标(规范化后的协议、主机、端口)
	// 在这台设备上已经声明过。目标在一台设备下唯一,所以它是一次可以就地改正的
	// 输入错误,不是写失败。名字沿用「端口」是历史遗留——决策把唯一性的判据从
	// 端口扩成了整个目标,但这仍是同一类错误,调用方不必学一个新码。
	CodePortForwardPortTaken = -32074
	// CodePortForwardInvalidPort:端口号不在 1..65535 内。**新增声明不再产生这个
	// 码**——新增改走 CodePortForwardInvalidTarget(端口越界是那六种拒绝理由之
	// 一)。留着这个常量不删,因为它是过线的稳定协议值(包注释开头那句话),删掉
	// 就是给一个可能还在用它做 errors.Is 分支的调用方判红。
	CodePortForwardInvalidPort = -32075
	// CodePortForwardInvalidTarget:新增声明时目标写法不合法——路径、查询串、
	// 用户信息、http(s) 以外的协议、端口越界、主机为空,六种理由报同一个码。目标
	// 现在是一整条字符串而不是一个数字,拒绝的理由不再只有「端口越界」这一种,
	// 折成一个码好过让调用方对六种输入错误分别猜。
	CodePortForwardInvalidTarget = -32076
	// CodePortForwardNameResolution:目标的主机名在那台设备上解析不出来。主机名
	// 恒在设备上解析(目标在设备所在的网络里),所以这是那台设备的 DNS 给出的答案,
	// 与发起访问的那台机器能不能解析无关。
	CodePortForwardNameResolution = -32077
	// CodePortForwardTLSVerification:https 目标的证书没通过校验(自签、过期、
	// 主机名不符)。与「连不上」分开,因为用户能做的事不同:内网自签证书的出路是给
	// 这条映射勾选「忽略证书错误」。
	CodePortForwardTLSVerification = -32078
)

// ── 会话进程 ──────────────────────────────────────────────────────────
//
// 「列出 / 结束会话留下的进程」那一族(runtime.listSessionProcesses /
// runtime.killSessionProcess)。它单独起一个十位段 -3208x:-32079 是 portforward.*
// 十位段里的最后一个空号,留给那一族,不拿来给别人用。
const (
	// CodeSessionProcessNotOwned:要结束的进程已不属于这条会话 —— 已经退出、环境标记
	// 不再是本会话,或启动时刻与列出时不符(pid 被复用)。执行端此时一个信号都不发。
	// 与「权限不足 / 设备离线」分开:这一种的出路是刷新列表,而不是重试。
	CodeSessionProcessNotOwned = -32080
)

// ── terminal.* ─────────────────────────────────────────────────────────
const (
	// CodeTerminalNotAllowed:这台桌面端没有打开「允许控制台使用终端」。与
	// CodeScopeDenied 分开:这一种用户自己能解决 —— 去那台电脑上打开开关,控制台据它
	// 说明去哪里打开。agentred 没有这个开关,从不答它。
	CodeTerminalNotAllowed = -32090
)
