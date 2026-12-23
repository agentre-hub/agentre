# 引擎配置：扫描 CLI 自动添加，新建默认跳过审批

> Status: Approved
> Owner: desktop + console (agentre / agentre-server)
> Last updated: 2026-12-22

**Objective:** 装好 claude / codex / pi 的用户不用手填就有可用的引擎配置，而且新建出来的配置默认不再逐次询问权限——桌面端与网页控制台行为一致。

**Hard invariant:** 已有引擎配置的权限、环境变量、名称一律不被改动；用户删掉的引擎配置不会被自动添加「复活」。

## Problem

1. **自动扫描添加在引擎配置改版时丢了。** PR #3（`e3cb35b9b`）的 `agent_backend_svc/scan_create.go` 会扫 PATH 并建后端；#105（`f6f4998a9`）删旧执行模型时一起删掉，没有在引擎配置上接回。扫描本身还在：`internal/pkg/cliprober/resolve.go` 的 `ScanAllCLIs()`，以及桌面端与 agentred 都答得出的 `engine.scan`（`internal/peer/engine.go`、`internal/daemon/protobuf_registry.go`），但没有任何调用方（verified）。
2. **新配置默认要人确认。** Claude Code 新建时权限模式留空 = `acceptEdits`（`engine_profile_entity/engine_profile.go` 注释）；Codex sandbox 留空 = CLI 默认。用户要的是默认跳过审批（user-decided）。
3. **以 root 跑的 agentred 会拒绝 bypass。** claude CLI 把 `--permission-mode bypassPermissions` 当 `--dangerously-skip-permissions` 做 root 检查；编辑器已有 `IS_SANDBOX=1` 提示与按钮（`engine-profiles-fields.tsx` `DefaultPermissionModeField`），但要用户自己点（verified）。默认改成 bypass 后，这个坑会被默认值踩到。

## Actors and user stories

1. As a 新装桌面端的用户，I want 本机已装的 CLI 自动出现在引擎配置里，so that 第一次打开就能直接对话。
2. As a 只用网页控制台的用户，I want 控制台按在线设备上装的 CLI 自动建好配置，so that 不必回桌面端操作。
3. As a 已有配置的用户，I want 随时手动扫一遍、勾选要加的，so that 后装的 CLI 也能一键加入。
4. As a 在 root 容器里跑 agentred 的用户，I want 新的 Claude Code 配置直接带 `IS_SANDBOX=1`，so that bypass 不会被 CLI 拒绝。

## Design decisions

| # | Decision | Basis and rejected option |
|---|---|---|
| 1 | 账号**从未有过**引擎配置时自动添加，不问 | user-decided（方案 A）。Rejected: 空态里列出扫描结果、点一下才建（方案 B）——多一步 |
| 2 | 「从未有过」= 账号的引擎配置列表为空 | 账号默认那份两端都禁止删除（`engine_profile_svc/engine_profile.go` `Delete`、agentre-server `engine_svc/engine_profile.go` `DeleteEngineProfile`，均返回 `EngineProfileAccountDefaultUndeletable`，verified），而第一份配置必为默认，所以有过配置的账号列表不会变空。Rejected: 查墓碑——服务端墓碑 30 天后回收（`sync_svc.TombstoneWindow`），判断会失效，还要多一个接口字段；本地标记——换设备/换浏览器会再加一遍 |
| 3 | 桌面端已登录时，必须先完成该账号的一轮下行同步才判断（`SyncStatus` 的 `enabled`、本轮新增的 `caughtUp`，且没有暂缓落地的行；`lastSuccessAt` 每落一页就更新，首轮拉到一半也非零，不能用）；未登录直接判断 | 新装桌面端的本地库是空的，不等同步就会给已有配置的账号再建一套。Rejected: 不等同步 |
| 4 | 桌面端自动添加只扫本机；手动「扫描 CLI」扫本机 + 当时在线的远程设备（经 `cli.resolvePath`：`engine.scan` 要求对方登录了账号，只做局域网配对的 agentred 会拒绝） | 启动时远程设备多半还没连上，扫一半会让结果随时机变化；手动扫描是补齐入口 |
| 5 | 控制台没有本机：自动添加与手动扫描都经中继问账号下在线的设备（`engine.scan`） | 控制台只能经中继触达设备（`enginePorts.ts` `relayCall`，verified）|
| 6 | 只扫 Claude Code / Codex / Pi；不扫 Antigravity / Hermes / OpenClaw / 内置 | 与 `ScanAllCLIs` 一致：Antigravity 必须绑 Gemini 供应商，自动建会失败（resolve.go 注释）；其余不是 PATH 上的 CLI |
| 7 | 扫描建的配置走 CLI 自身登录（不绑供应商），名称 = 运行时名（`Claude Code CLI` / `Codex CLI` / `Pi Agent CLI`） | 与编辑器新建时的默认名一致；名称不唯一，无冲突处理（verified：引擎配置无重名错误码） |
| 8 | 跳过规则：账号里已有**同运行时、走 CLI 登录**的有效配置 → 该运行时不建；绑了供应商的同运行时配置不算 | 绑供应商的配置与 CLI 登录是两种用法，可以并存 |
| 9 | 「新建默认跳过审批」覆盖所有新建入口（扫描建 + 手动新建）：Claude Code = `bypassPermissions` + `IS_SANDBOX=1`；Codex = sandbox `danger-full-access` + approval `never`；Pi 无可配项 | user-decided（bypass + IS_SANDBOX）。手动新建也带 IS_SANDBOX 是为与扫描建一致。Rejected: 只对扫描建的配置写 IS_SANDBOX——同一种配置两个入口两种结果 |
| 10 | 只改新建时的初值；「留空」语义不变（Claude 留空仍是 acceptEdits，Codex 留空仍是 CLI 默认） | 改留空语义会静默改变所有已有配置的行为，违反 Hard invariant |
| 11 | bypass 成为默认后，编辑器权限框不再整块标红，只保留一行事实说明 | 默认值被画成危险态会让每次新建都像在做错事；权限仍可在下拉里改 |
| 12 | 整个功能在共享包 `@agentre-hub/agentre-ui` 只实现一份：扫描对话框、自动添加提示、空态、新建默认值，**以及**「汇总多设备结果 → 判断建哪些 → 逐份创建」的逻辑。宿主只经端口提供「扫描」（桌面走 Wails，控制台走中继）与既有的 `createEngineProfile`、列表 | user-decided（与 server 复用、做好公共包）。Rejected: 桌面端在 Go `engine_profile_svc` 里建、控制台在 TS 里建——默认值与跳过规则会有两份。agentre-server 的 Go 代码因此不改 |
| 13 | 编辑器权限下拉按内容定宽，最窄 170px，中英文五个选项都完整显示 | user-decided（纳入本轮）：`bypassPermissions · 跳过审批` 成为默认值后每次新建都会被截断。手机整页档已独占一行，不变 |
| 14 | 未登录时自动建的配置是「暂定」的：登录后先不归入账号、不上推，等该账号的数据拉到头再裁定。账号里已有同运行时、走 CLI 登录的配置，而这一份没人改过（含设为默认）、也没有成员 / 部门 / 会话 / 看板任务 / 自动化用着 → 只在本机删掉；否则照常归入账号。账号原有的默认不变 | user-decided（2026-12-23，真机发现）：换一台新电脑登录，账号里会多出一份「Claude Code CLI」，它带着的默认标记还会把所有设备的账号默认换掉。Rejected: 先推上去再删——别的设备会看见它一闪而过，默认也已经换了；登录前不自动建——多数人首次打开时还没登录，功能等于没有 |

## 自动添加（两端）

**桌面端。** 前置：启动完成；账号的引擎配置列表为空；已登录时该账号至少完成过一轮下行同步，未登录则不等。动作：扫本机 PATH 上的 claude / codex / pi（用户给本机固定过 CLI 路径的，以那条为准），为找到的每个运行时各建一份配置（决策 7、9）。结果：
- 建出至少一份时弹一条 toast「已添加 Claude Code CLI、Codex CLI」，带「查看」打开 设置 › 引擎配置；引擎配置页顶部出现一条可关闭的提示「已按本机扫描结果添加 …」，带「扫描详情」打开扫描对话框，关掉后不再出现。
- 第一份建出的配置按现有规则成为账号默认（`engine_profile.go` 新建时无默认即设为默认，verified）；顺序 Claude Code → Codex → Pi。
- 一个都没找到：什么也不建、不提示，引擎配置页保持现有空态。
- 某一份创建失败：其余照建；失败原因写 `console.warn`，不弹错误（用户随后仍可手动扫描）。
- 未登录时建的，登录后按决策 14 裁定：账号里已有同类配置就让位，列表随之刷新；账号为空或缺这一种时，同一轮同步里归入账号。
- 每次启动都重新判断前置条件；条件一旦不成立（列表不为空）就不再扫描。

**控制台。** 前置：打开 设置 › 引擎配置；账号的引擎配置列表为空；至少一台设备在线。动作：经中继向每台在线设备发 `engine.scan`，按「任一设备找到」决定建哪些（决策 7、9）。结果：列表直接出现新配置，顶部提示「已按 studio、build-01 的扫描结果添加 …」（设备名为实际在线设备）。
- 没有在线设备：不显示自动添加提示条；空态写「没有在线的设备可以扫描」「打开桌面端或启动 agentred 后会自动扫描；也可以先手动新建。」，主按钮「手动新建」，旁边是「扫描 CLI」；设备上线后再进入该页会自动添加。
- 某台设备扫描超时或报错：按其余设备的结果建；该设备在扫描详情里标为未扫描。
- 同一页内只自动添加一次；建完后前置条件自然不再成立。

两端并发（同账号多台桌面端同时首装、或桌面端与控制台同时首次打开）可能各建一套，属已知限制，见 Out of scope。

## 手动「扫描 CLI」

入口：引擎配置页头「扫描 CLI」，位于「新建引擎配置」左侧；清单为空时，空态里的新建按钮旁也有一颗（用户 2026-12-22 决定：打开页面后才装上 CLI、或设备刚上线时，不必离开再进）；自动添加提示条的「扫描详情」打开同一对话框。

对话框（外观沿用「发现模型」对话框：`discover-dialog.tsx` / `discover-model-list.tsx`）：
- 头部：标题「扫描 CLI」，说明（桌面：「在这台 Mac 与在线的远程设备上查找 claude / codex / pi，为找到的运行时各建一份走 CLI 自身登录的引擎配置。」；控制台：「在账号下在线的设备上查找 …」），完成后右上角「扫描完成」。
- 状态行：已扫描的设备名、离线未扫描的设备名；右侧计数「找到 N · 新 M · 已有 K」。
- 每个运行时一行：勾选框、运行时图标与名称、在哪些设备上找到（桌面端本机附绝对路径；远程设备只有设备名）、将写入的权限（`bypassPermissions · IS_SANDBOX=1` / `danger-full-access · never` / Pi 无），以及状态标记「新」「已有配置 · 跳过」（不可勾，悬停显示已有配置名）「未找到」（不可勾，说明「哪台设备的 PATH 里都没有 <binary>」）。「新」默认勾上。
- 底部：「将新建 N 个引擎配置」；按钮「取消」「重新扫描」「添加」（N=0 时禁用）。
- 扫描中：列表位置显示加载态；扫描整体失败：在对话框内显示失败原因与「重新扫描」，不关闭对话框。
- 添加成功：关闭对话框，toast「已添加 N 个引擎配置」，列表刷新并可见新行；部分失败：已成功的保留，对话框内列出失败的运行时与原因。

## 新建默认值

前置：打开「新建引擎配置」（桌面与控制台同一个共享编辑器）。结果：
- 选 Claude Code：默认权限模式预选 `bypassPermissions`；环境变量里预置 `IS_SANDBOX=1`（两端都能在环境变量表里看到并删除）。
- 选 Codex：Sandbox 预选 `danger-full-access`，Approval Policy 预选 `never`。
- 新建时切换类型：沿用现有行为先清空类型专属字段，再套用新类型的上述默认值。
- 编辑既有配置：所有字段显示库里的原值，不套默认。
- 权限框（Claude）：bypass 时不再整块标红，只显示一行「工具调用、改文件、跑命令都不再询问。」；远端 root 提示块保留现有行为。

文案全部走 i18n（桌面 `frontend/src/i18n` 与共享包 `useUiTranslation` 两套中英文）；扫描结果里的路径、设备名、运行时名是动态值，不翻译。

## Out of scope

- 已有引擎配置的权限、sandbox、环境变量迁移或批量改成 bypass。
- `agrctl create engine` 与账号 ctl 的默认值（仍按传入值）。
- Antigravity / Hermes / OpenClaw / 内置 Agent 的扫描。
- 多台桌面端同时首装、或桌面端与控制台同时首次进入造成的重复配置去重；用户可手动删除。
- 用户自己新建、或已改过 / 用着的配置在登录时与账号已有配置的去重（沿用现有同步合并行为）。
- agentre-server Go 代码与接口、同步契约、设备协议的任何改动（`engine.scan` 已存在，直接用）。
- 部署：本轮不部署 dev/prod。

## Testing decisions

| Seam | What it verifies | Prior art |
|---|---|---|
| 共享包 Vitest：扫描与自动添加逻辑（假端口） | 列表非空 / 宿主未就绪时不扫；多设备汇总；建出的字段（名称、CLI 登录、bypass + IS_SANDBOX、Codex 两项）；跳过规则（绑供应商的不算）；单份失败不影响其余；同页只跑一次 | `create-request.test.tsx`、`optional-ports.test.tsx` |
| 共享包 Vitest：扫描对话框、自动添加提示、编辑器新建默认值 | 行状态与勾选规则、计数与按钮禁用、扫描中 / 失败 / 部分失败；新建 Claude/Codex 初值、编辑不套默认、切类型后套默认 | `engine-profiles-panel.test.tsx`、`engine-profiles-fields.test.tsx`、`create-request.test.tsx` |
| 桌面 Go：本机 + 远程扫描绑定（假连接） | 本机带绝对路径；离线 / 报错设备标未扫描，不拖累其余；远程不带路径 | `engine_profile_svc/remote_cli_test.go`、`remote_cli_models_test.go` |
| 桌面 Go：同步层对暂定配置的裁定（内存账号） | 账号已有同类 → 从不上推、默认不变；账号为空 / 缺一种 / 同类绑了供应商 / 改过或用着 → 留下；拉不全时等待 | `sync_svc/keyed_world_test.go` |
| 桌面 Vitest：启动后的自动添加接线 | 未登录直接跑；已登录未完成首轮同步不跑、完成后跑；toast 与「查看」 | `__tests__/engine-profiles.test.tsx` |
| agentre-server 控制台 Vitest：`enginePorts` 扫描（假中继） | 按在线设备发 `engine.scan`、超时设备不阻塞、无在线设备不建 | `frontend/src/__tests__/engine-ports.test.ts` |

不能自动化、留给收尾运行验证：权限下拉的实际显示宽度（中英文）；桌面端隔离验证台用空数据目录启动、PATH 上放 claude/codex，观察配置出现与 toast；控制台对 dev 环境在线 agentred 的真实中继扫描。root 运行的 agentred 上 bypass + IS_SANDBOX 实际不被拒，用源码审阅 + 一次手动观察覆盖。

## Open questions

（无）
