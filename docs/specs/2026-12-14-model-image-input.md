# 模型的图片输入能力

> Status: Approved
> Owner: desktop app、agentre-server 维护者（协议 `pkg/wire`、同步契约 `pkg/syncwire`、共享界面包成对交付）
> Last updated: 2026-12-14

**Objective:** 供应商下的每个模型可以标明是否支持图片输入；Pi 按这个值运行，给不支持图片的模型挂图时，输入框当场提示。

**Hard invariant:**

- 没有被标成「不支持」的模型，跑起来与本轮之前完全相同（既有模型全部属于这一类）。
- 这个标记从不阻止发送。

## Problem

证据标注：【已验证】= 读过完整路径或实测过。

1. **Agentre 的模型没有图片能力这一项，绑定供应商的 Pi 一律按「支持」跑。** 模型只有上下文窗口、最大输出、启用等字段（`internal/model/entity/llm_provider_model_entity/llm_provider_model.go`）；下发给 Pi 的模型配置把输入类型写死为文本 + 图片（`internal/pkg/agentruntime/piagentprovider.go:146`）。真正只支持文本的模型也会收到图片，且没有地方关。【已验证】
2. **模型看不到图时，界面不说。** 输入框能否挂图只看运行时的能力位，Pi、Claude Code、Codex 恒为支持（`internal/pkg/agentruntime/runtimes/piagent/runtime.go:204` 等），与所选模型无关。用户挂了图、发了出去，只能从回答里猜模型没看见。【已验证】
3. **内置模型目录有图片能力，但没用上。** 目录每个条目都带输入类型，拉取模型列表时后端已返回（`internal/service/llm_provider_svc/llm_provider.go:940`），界面丢弃了它。【已验证】
4. **「添加模型」的目录预填在桌面端不生效。** 填完 Model ID 后的查询把 ID 传成了 `null`，目录永远不命中（`frontend/src/components/agentre/engine-ports-desktop.ts` 的 `lookupModel`）。图片能力的预填依赖它。【已实测：发出的参数是 `{"id": null}`】
5. **新建供应商时「拉取模型」必然失败。** 供应商尚未保存，代码却先按 ID 查供应商，抛出 `Provider not found`（`frontend/packages/agentre-ui/src/engine/port-bridge.ts:288`）；表单里填的类型、API Key、Base URL 没有被使用。桌面与控制台共用这段代码。【已实测（桌面前端）】

## Actors and user stories

1. 作为**配置模型的人**，我想标明中转站上的某个模型能不能收图，因为同一个模型 ID 在不同渠道上能力不同。
2. 作为**和成员对话的人**，我给一个看不了图的模型贴了截图时，想在发送前就知道，从而换个模型或改用文字。

## Design decisions

| # | Decision | Basis and rejected option |
|---|---|---|
| 1 | 能力按模型存，只有「支持 / 不支持」两态，缺省为支持 | 缺省支持 = 既有行为不变。Rejected: 增加「未知」第三态——运行时仍要二选一，界面多一种说不清的状态 |
| 2 | 内置目录只用来预填，用户可以改；之后以存的值为准 | 目录不可全信：它把 `deepseek-v4-flash` 标为纯文本，而某中转站上的同名模型实测能认图。Rejected: 运行时直接查目录 |
| 3 | 既有模型不回填，一律算支持 | 用户确认「不用管历史数据」 |
| 4 | 给不支持的模型挂图时只提示，不禁止发送 | 用户确认。标记可能不准，拦截会误伤能用的模型 |
| 5 | 列表里只标例外：不支持图片的模型带「仅文本」小标 | 用户在 mockup 的 A / B 中选了 A。Rejected: 给支持的模型标图片图标——大多数行都会带上图标 |
| 6 | 本轮只有「绑定 Agentre 供应商的 Pi」按这个值改变行为；提示则与运行时无关 | Pi 的模型声明由 Agentre 下发，改动就在这一处；Claude Code、Codex 今天不从 Agentre 读模型的输入类型，图片照旧原样发给它们，有提示兜底 |
| 7 | 一并修复 Problem 4、5 | 用户确认。前者是预填的前提，后者让新建供应商里的图片开关有行可用 |
| 8 | 控制台新建供应商时不显示「拉取模型」按钮 | 控制台的拉取经 agentred 进行，只认已保存的供应商；未保存的草稿拉不了。Rejected: 为此新增「用草稿凭证拉取」的协议——要把明文 key 从浏览器经中转送到设备，超出本轮 |

## 设置 · 模型

**编辑模型、添加模型**：在「上下文窗口 / 最大输出 Token」下面加一行，左侧标签「支持图片输入」，右侧开关。整行可点。

- 编辑时显示存的值；随「保存更改」一起提交，失败时沿用对话框现有的报错，不改动已存的值。
- 添加时默认开。Model ID 输入框失焦后若命中内置目录，上下文窗口、最大输出与图片开关一起按目录填好，并显示「内置目录命中了这个 ID，已自动填好上下文窗口、最大输出与图片输入，可以改。」同一个 ID 只填一次，之后用户的改动不被覆盖；没命中或查询失败时保留已填的值、不提示。
- 控制台没有内置目录查询，添加时开关停在默认「开」。

**模型表与触屏模型清单**：不支持图片的模型在 Model ID 后面带「仅文本」小标；支持的不带标记，不增加列。

**发现并导入**：目录里标为不支持的模型，在「上下文 / 输出」信息前带「仅文本」。导入时按目录的值存；目录里没有的存为支持。已存在的模型照旧跳过，不改它的图片能力。控制台的发现结果不含能力信息，不带标记，导入后为支持。

**新建供应商的模型行**：每行在「最大输出」之后、「移除」之前有一个图标按钮，表示并切换这一行的图片能力：支持为图片图标，不支持为带斜杠的图片图标并压暗。按钮有悬停提示（「支持图片输入」/「仅文本」），对读屏软件报出模型名与开关状态。「拉取模型」得到的行按目录预填，手动添加的行默认支持。

**新建供应商时拉取模型（桌面端）**：用表单里当前的类型、API Key、Base URL 向上游取模型列表，不要求供应商已保存；失败时在表单内显示上游返回的原因。控制台不显示该按钮，空清单的说明文字相应只提「添加模型」。

## 模型选择器

固定模型行在「上下文 · 输出」信息前带「仅文本」小标（仅不支持时）。会话、引擎配置、成员详情里用到同一选择器的地方一致。

## 输入框的提示

前提：输入框里至少挂了一张图，且这一轮实际会用的模型（会话 > 成员 > 引擎配置，含「跟随供应商默认」解析后的结果）是标为不支持图片的供应商模型。

结果：缩略图下方出现一行警告色文字「<模型名> 不支持图片输入，图片可能不会被识别」，前置带斜杠的图片图标。模型名用展示名，没有则用 Model ID。

- 发送键、快捷键与排队行为都不变。
- 移除全部图片、或换成支持图片的模型后，提示立即消失；反过来换成不支持的模型则立即出现。
- 文字可换行，窄窗口与触屏下不截断。出现时以礼貌播报告知读屏软件，不抢焦点。
- 走 CLI 自身登录的会话、以及解析不出模型时不提示：Agentre 不知道那个模型的能力。
- 编辑旧消息的模式不能挂图，不提示。历史消息里已有的图片不触发提示。
- 桌面端与控制台的会话、新会话输入框都有这条提示。

## 执行

绑定 Agentre 供应商的 Pi：模型标为不支持时，下发给 Pi 的模型声明只含文本输入，Pi 会把图片换成它自己的「已省略图片」占位文字，不再把图发给上游；标为支持时与现在相同。主进程与 Pi 的子代理用同一份声明。本机、agentred、账号模式开的会话结果一致。改了标记后，从下一次启动 Pi 进程的那一轮起生效。

`builtin`、Claude Code、Codex 及其它运行时不读这个值。

## agrctl

- `agrctl get model` 显示该模型是否支持图片输入；JSON 输出恒带该字段。
- `agrctl create model` 与 `update model` 增加一对参数：`--image-input`（支持）、`--text-only`（不支持），写法与现有 `--enable` / `--disable` 一致；同用时按那一对的现有规则处理。创建时不给则为支持，不查内置目录（与 `--context-window` 的现有行为一致）。
- 桌面模式与账号模式行为一致。`agrctl help model` 与 agrctl skill 补上说明。

## 数据、同步与协议

- 桌面端在模型表上追加一列，缺省值为支持；按 `migrationList()` 末尾追加，不改既有迁移。server 把供应商存为整份同步载荷，不需要迁移。
- 同步载荷、agentred 拉取的账号快照、桌面端随租用附带的模型信息、ctl 的模型消息都带上这一项；**键缺省一律表示支持**，只有明确的「不支持」才改变行为。
- 控制台编辑模型时只改它发来的字段：没带图片能力的写入不得把已存的「不支持」改回支持。
- 数据备份的导出带上这一项；导入旧备份（没有该键）时为支持。
- 协议（`pkg/wire`，当前 0.4.0）与同步契约（`pkg/syncwire`，当前 0.2.0）各升一档。另有几轮未合并的工作已占用契约 0.3.0，最终版本号在合并时取主干上的下一档。版本不一致的两端沿用现有处理。
- 交付顺序按工作区约定：先 `agentre`，再由 `agentre-server` 钉已推送的提交。

## Out of scope

- 读取 Pi 自己的模型目录（`~/.pi/agent/models.json`），给走 Pi 自身登录的会话做同样的提示。用户已确认放到下一步。
- 音频、视频等其它输入类型。
- 用真实请求探测模型是否认图。
- 控制台新建供应商时用草稿凭证拉取模型（决策 8）。
- 更新内置目录里个别模型的能力值。

## Testing decisions

| Seam | What it verifies | Prior art |
|---|---|---|
| Pi 供应商声明的渲染（`agentruntime`） | 不支持 → 只含文本；支持 / 未指定 → 文本 + 图片；主进程与子代理同一份 | `internal/pkg/agentruntime/piagentprovider_test.go` |
| 供应商服务（mockgen 注入仓储） | 新增、编辑、导入时存取能力；未指定 = 支持；导入不改已有模型；目录查询与拉取列表带出能力 | `internal/service/llm_provider_svc/llm_provider_test.go` |
| 执行配置解析（本机与 agentred） | 「不支持」从模型一路带到执行配置；经租用附带与账号快照两条来源都成立；键缺省 = 支持 | `internal/pkg/agentruntime/effective_llm_test.go`、`internal/daemon/providerlookup_test.go`、`internal/daemon/enginesnapshot/manager_test.go` |
| 同步契约、适配与备份 | 往返保留「不支持」；键缺省 = 支持；旧备份导入 = 支持 | `pkg/syncwire/payload_test.go`、`internal/service/sync_svc/adapter_test.go`、`internal/service/data_svc/data_svc_test.go` |
| agrctl（ctlcmd + 两端 ctl 服务） | 两个参数的写入、显示、创建缺省；账号模式写入 | `internal/cli/ctlcmd` 资源命令测试、两仓 `ctl_svc` 测试 |
| server 引擎服务 | 部分更新不清掉已存的「不支持」；读写契约字段 | `agentre-server/internal/service/engine_svc` 现有测试 |
| 共享界面组件（vitest） | 编辑 / 添加 / 新建行的开关与预填；四处「仅文本」小标；提示的出现、消失与不拦发送；宿主不能用草稿拉取时隐藏按钮 | `frontend/packages/agentre-ui` 的 engine 与 composer 现有测试 |
| 桌面端宿主适配（vitest） | 目录查询发出的是用户填的 Model ID（先复现 Problem 4）；未保存的供应商能按表单内容拉取（先复现 Problem 5）；会话与新会话解析出正确的提示对象 | `frontend/src/components/agentre/__tests__/llm-providers.test.tsx`、`chat-panel.test.tsx` |
| 控制台宿主适配（vitest） | 能力字段的读写映射；会话与新会话的提示 | `agentre-server/frontend/src/__tests__/engine-ports.test.ts`、`session-detail.test.tsx`、`new-conversation.test.tsx` |

无法自动化、收尾时实机观察：绑定供应商的 Pi，同一张图在「支持」下能被模型认出，在「不支持」下模型只看到占位文字；桌面端改标记后控制台看到同一结果。桌面端迁移按 `docs/develop.md`「When Touching Persistent Data」第 4 步，在带真实数据的库副本上手工验证既有模型全部为支持。

## 参考

- 本地 mockup（真实前端 + 补丁，仅供对照，取方案 A）：`.dev-kit/artifacts/2026-12-14-model-image-input/mockups/`。触屏模型清单未单独画，按上文「模型表与触屏模型清单」实现。

## Open questions
