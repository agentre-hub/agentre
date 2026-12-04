# 异步 agrctl send 也升级成子代理卡

> Status: Draft
> Owner: desktop app + agentred maintainers（agentre-server 只在共享包变化后抬钉）
> Last updated: 2026-12-04

**Objective:** Agentre 会话里的 agent 用 shell 跑**不带 `--wait`** 的 `agrctl send --agent <X> "<任务>"` 时，父转录里那条 shell 调用同样原地变成子代理卡，卡片跟着子会话跑到收尾，并在会话头部的后台任务里可见、可停止。

**Hard invariant:**
- [`2026-10-27-agrctl-send-subagent-card`](2026-10-27-agrctl-send-subagent-card.md) 的三条硬约束照旧：不挂错卡、卡片状态不说谎、现有行为不变。
- `agrctl send` 不带 `--wait` 时的请求、响应、stdout / stderr、退出码不变；父轮被停时子会话照旧继续跑（异步 send 从来不随父轮停止）。
- `send --wait` 的绑定、卡片和「客户端断开即停止子会话」不变。

## Problem

1. **异步 send 不升级，父转录里看不到子任务。** sess-5340（2026-12-04）里 agent 三次派任务都用不带 `--wait` 的 `agrctl send`，再另开后台 Bash 跑 `agrctl wait`；桌面端日志对每次都记 `ctl_svc.serveSend: subagent card not bound reason=no_wait`（子会话 5343 / 5344 / 5345）。绑定前提写死了 `--wait`：桌面端 `internal/service/ctl_svc/subagent_card.go:57-67`，agentred 代理 `internal/daemon/handlers/ctlproxy.go:270-276`（桌面端拥有的远端会话与控制台会话共用）。（已验证：本机数据库、日志与代码）
2. **帮助文本把 agent 引向不升级的写法。** `agrctl help send` 的长任务提示是「dispatch it without --wait and run agrctl wait as a background shell command」（`internal/cli/ctlcmd/help.go:72-74`），随附的 agrctl skill 也这样写（`internal/pkg/ctlskill/assets/plugin/skills/agrctl/references/commands.md:257-260`）。agent 照做就拿不到卡片。（已验证）
3. **原 spec 否掉异步升级的理由不成立。** 原 spec 决策 2 的理由是「父 agent 没在等结果，卡片的生命周期没有锚点」。但子会话自己的轮次就是锚点：`send --wait` 等到超时或子会话等待输入而提前返回时，卡片已经脱离 send 请求、跟着子会话这一轮直到收口——本机 `finishCardLater`（`internal/service/ctl_svc/handler.go:564-591`），agentred 上 `consoleCard.detach`（`internal/daemon/handlers/ctlproxy_console.go:288-309`）。（已验证：代码路径）
4. **一条命令里的第二个 send 不会有卡。** 一条 shell 调用最多绑一个子会话（原 spec「Binding」规则 5，`internal/pkg/transcript/handlers/subagent.go:483-500`）。sess-5340 的任务 1、任务 2 就在同一条 Bash 里。它们都已登记成派发关系，出现在对话右侧「关联 → 我派发的」里（`frontend/src/components/agentre/tool-windows/relations-tool-window.tsx:146-156`）。（已验证）

## Actors and user stories

1. As a `用户`，I want agent 异步派出去的子任务也在父转录里显示成子代理卡，so that 不用去侧栏或关联窗里找它在做什么。
2. As a `用户`，I want 父轮结束后还在跑的异步子任务出现在会话头部的后台任务里、能直接停掉，so that 能看到并控制这个会话派出去、还没回来的活。
3. As a `Agentre 会话里的 agent`，I want `agrctl send` 的用法和返回不变，so that 已有提示词和脚本照常可用。

## Design decisions

| # | Decision | Basis and rejected option |
|---|---|---|
| 1 | 不带 `--wait` 的 send 也绑定，绑定点仍是发出 send 的那条 shell 调用；凡是今天 `--wait` 能绑定的地方都绑定（本机父轮、桌面端拥有的远端父轮、控制台拥有的父轮），匹配规则不变 | 用户决定。Rejected: 绑到后面的 `agrctl wait` 上——同一子会话会被 wait 多次（任务 1 在 sess-5340 里 wait 了两回，超时退出码 5 后还会再 wait），一个子任务冒出多张卡，卡片也离派出位置很远 |
| 2 | 卡片跟着 send 起的那一轮子会话收尾：完成、失败、取消照子轮的真实结果 | Problem 3，沿用提前返回路径的收尾语义。Rejected: 跟着 shell 调用收尾——异步 send 一秒内就返回，子任务远没结束 |
| 3 | 一条 shell 调用仍最多绑一个子会话；同一条命令里的其余 send 不出卡，靠「关联 → 我派发的」回到它们 | 用户决定（mockup 方案 A）。Rejected: 一条调用挂多张卡——要改块模型、重载投影、远端注入；Rejected: 卡片下挂「同一条命令还派出」一行——与关联窗重复，且要把未绑定的 send 记进 overlay |
| 4 | 异步卡进会话头部的后台任务，归在「子代理」一节；卡片和后台任务弹层都提供停止，停止 = 停掉子会话 | 用户决定。Rejected: 不进面板——父轮结束后还在跑的子任务在头部没有任何踪迹 |
| 5 | 异步卡的状态一律归注入方（跟子会话），包括 send 跑在 Claude 后台 Bash 里的情况 | 后台 Bash 在异步 send 返回后立刻结束，CLI 会把 `local_bash` 卡翻成已完成，而子任务还在跑。原 spec 决策 11 让后台卡状态归 CLI，只对 `--wait` 成立（agrctl 退出码跟着子任务走） |
| 6 | 父轮被停、父轮正常结束都不改异步卡的状态 | 异步子会话不随父轮停止（Hard invariant）。卡片要停子任务就用决策 4 的停止 |
| 7 | 桌面端重启后，未收尾的异步卡按子会话的实际状态处理：子会话那一轮还在跑就继续跟，已经结束就按结果收尾 | 「卡片状态不说谎」。今天的启动清理把所有未收尾的 agrctl 卡一律收成已取消（`internal/service/chat_svc/ctl_subagent_recovery.go:16-58`），理由是承载它的 agrctl 进程随桌面死掉；异步卡没有这样的进程，在 agentred 上执行的子会话也可能还活着。Rejected: 照旧一律收成已取消 |
| 8 | 帮助文本和 agrctl skill 补一句：一条 shell 命令只放一个 `agrctl send`，每个 send 才各有一张卡 | 降低决策 3 的发生频率。长任务「异步 send + 后台 wait」的建议保留，它现在也会出卡 |

## Binding

前提：调用方带会话级 token，请求新建子会话（不是 `--session` 续写），send 成功起轮。

1. 带不带 `--wait` 走同一套匹配（原 spec「Binding」规则 1、2、4、5）：在调用方会话当前这一轮里找外层 shell 调用，命令文本含 `agrctl`、`send` 和目标 agent，唯一候选才绑；一条调用最多绑一个子会话。
2. 异步 send 的响应在绑定判定之后写出：shell 调用拿到结果时，已经绑上的那条已经是子代理卡。父轮里一时还找不到那条调用时（Codex 的命令比 send 请求晚几十毫秒出现），本机按今天的待定绑定处理，不拖慢响应；agentred 转发前最多等待的时长与 `--wait` 相同（2 秒），只在找不到候选时才会等满。
3. 不绑定的情况：调用方不是会话 token、`--session` 续写、没有候选、有歧义、这条调用已绑过。send 照今天执行，父转录不变，记一条 info 日志说明原因。`no_wait` 不再是不绑定的原因。

## Card lifecycle

**升级与运行中。** 与 `--wait` 卡相同：名字是目标 agent，描述是任务文本，模型、步数、用量跟子会话，STEPS 实时镜像子会话的工具调用和结果，同一条嵌套步骤只出现一次。shell 调用拿到结果（打印出会话 id）之后，卡片仍显示运行中，后续步骤写进原来那条消息。子会话等待用户输入时卡片显示等待中。

**收尾。** 子会话那一轮收口时卡片在原位收尾：成功显示「N 步 · 用量 · 耗时」，SUMMARY 是子轮的最终文本；失败显示失败和原因；子会话被停（从卡片、后台任务弹层或子会话自己的界面）显示已停止。已经镜像的步骤保留。

**与父轮无关。** 父轮正常结束、被用户停止、shell 被超时杀掉，都不改异步卡的状态。父轮之后的新轮次、CLI 自主续轮、resume 前奏里的 CLI 通知，都不能把它写成已完成或已取消；CLI 为这条 shell 调用发的 `local_bash` 帧一律不影响它（决策 5）。

**停止。** 卡片运行中时头部有停止按钮，后台任务弹层的那一行也有。点击后停掉子会话，按钮进入进行态，直到卡片翻成已停止；停止失败时按钮复原并报错。宿主不提供停止能力时（例如 agentre-server 网页端没接这条路径）不显示停止按钮。

**后台任务。** 运行中的异步卡出现在会话头部后台任务胶囊的计数里，弹层「子代理」一节列出它：任务描述、目标 agent、已运行时长、步数、模型；点行定位到卡片。收尾后进「已结束」，与其它后台任务一样可清理。

**跳转。** 「打开会话」与 `--wait` 卡相同（`--isolated` 的子会话不显示）。同一条命令里没绑上卡的其余 send，通过对话右侧「关联 → 我派发的」查看和打开，这部分不改。

**重启与重载。** 刷新、重开会话后卡片内容与收尾时一致。桌面端重启后，未收尾的异步卡：子会话那一轮还在跑就继续跟进并收尾；已经结束就按它的结果收尾（完成带最终文本、失败带原因、被停显示已停止）；子会话已删除则收成已停止。`--wait` 卡的重启清理不变。

**远端。** 父会话在 agentred 上执行（桌面端拥有或控制台拥有）时，绑定、镜像、收尾都走 `--wait` 卡今天的远端路径，表现与本机一致。

## Help text

`agrctl help send` 和随附 agrctl skill 的 send 说明补充：在 Agentre 会话里，每个 `agrctl send` 会把发出它的 shell 命令显示成一张子代理卡；一条命令里有多个 send 时只有第一个有卡，所以一条命令只放一个 send。英文措辞，不改其余段落。

## Out of scope

- `send --session` 续写既有会话的升级。
- 一条 shell 调用挂多张卡；在转录里显示未绑上的 send（走关联窗）。
- `--wait` 卡在重启后的处理、`--wait` 提前返回后卡片的停止按钮。
- shell 层面的 `&` / `nohup` 后台化；MCP `call_agent`；Codex 沙箱挡网关（原 spec 决策 5 照旧）。
- agentre-server 网页端为异步卡接停止能力（共享包变化后只抬钉，不接新端口）。

## Testing decisions

| Seam | What it verifies | Prior art |
|---|---|---|
| `serveSend` 绑定（mock chat 网关） | 会话 token 的异步 send 绑定、`--session` 不绑；响应、退出码不变；卡片随子轮结果收尾；绑定判定先于响应 | `internal/service/ctl_svc/handler_test.go` |
| chat_svc 异步卡（mock repo） | 父轮结束 / 父轮被停不改状态；后台 Bash 里 CLI 的完成帧不改状态；停止 = 停子会话；重启后按子会话实际状态跟进或收尾 | `ctl_subagent` 测试、`ctl_subagent_recovery` 测试 |
| transcript handler | 异步卡忽略 CLI `local_bash` 帧；不被父轮结束翻成取消 | `internal/pkg/transcript/handlers/subagent_test.go` |
| agentred ctl 代理 | 桌面端拥有与控制台拥有两条路径都绑定异步 send，并跟到子会话收口 | `internal/daemon/handlers` 现有 ctlproxy 测试 |
| 前端（Vitest） | 后台任务派生收入异步卡并归「子代理」；卡片与弹层的停止按钮出现条件与进行态；中英文案 | `background-tasks/derive.test.ts`、`background-tasks-popover.test.tsx`、`agent-spawn/card.test.tsx`、`i18n.test.ts` |
| agrctl 帮助文本 | `help send` 含新增说明 | 无（`internal/cli/ctlcmd` 现在没有帮助文本测试，新增一条） |
| E2E（fake runtime） | 本机异步 send：升级、父轮结束后继续更新、收尾、重载、从后台弹层停止 | 原 spec 的 agrctl send E2E |

无法自动化、收尾时人工验证：在隔离验证台用真实 Claude Code 跑一条命令里两个异步 send + 后台 `agrctl wait`（复现 sess-5340 的写法），确认第一个出卡、第二个在关联窗里、后台弹层可停；在 dev 的 agentred 上跑一次远端异步 send；按 `docs/verification.md` 留证据。

mockup（本地证据，不提交）：`.dev-kit/artifacts/2026-12-04-agrctl-async-send-card/mockups/`。

## Open questions

（无）
