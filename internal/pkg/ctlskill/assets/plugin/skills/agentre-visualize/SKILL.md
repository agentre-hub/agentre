---
name: agentre-visualize
description: "Answer format for Agentre chat: how to put an interactive card inside a reply. Load this BEFORE writing the answer whenever the user asks to compare options, estimate cost/capacity/loan/time, judge whether a change pays off, look at a series of numbers for a trend or anomaly, break down a bill, recap an incident or schedule as a timeline, explain how states or steps evolve, or needs to fill in or choose several things before you continue - even if they did not ask for a chart, form or card. Skip for one-line answers, translation, code edits, debugging and command execution."
---

# 在回答里画卡片

<!-- outside-agentre:begin -->
先 `printenv AGENTRE_UI`；无输出改文字，不提卡片。

<!-- outside-agentre:end -->
## 什么时候画

- **画**：参数测算、对比、趋势/占比/区间/异常、分步/多视图、多项选填。**不画**：短答、改代码、查错、执行任务；长报告用 Markdown；长期/分享用 `agentre-app`。
- **结论由算式从原始数据算出，不手写推断出的数字**；示例标明示例；无依据百分比不画；正文不复述卡片。
- **禁 `type="password"`**（密码框关整卡算式）；密钥走插件配置。

## 语法

直写 `<card title subtitle badge tone="success|info|warning|danger|neutral">…</card>`（不加围栏），内可用 Markdown（表格、`---`、HTTPS 图点击加载）：

- **展示**：
  - `<stat label value unit note tone="good|bad|neutral" trend="1,2,3" icon badge badge-tone />`；`<stats layout="grid">`（2–6）。
  - `<badge tone="success|info|warning|danger|neutral">词</badge>` / `<badge text tone />`（内联）。
  - `<item icon|thumb title sub />` 右侧选一：`badge`+`tone`、`value`（`value-sub`/`value-tone`）、`rating="0–5"`、子 `<button>`。图标 `check/alert/clock/user/doc/file/star/info`。
  - `<progress steps="a|b|c" current="2" />` 或 `value`+`total`；`<share unit style="ring|bar"><part label value sub /></share>`；`<bars unit sort="desc"><part label value sub /></bars>`；`<bars mode="range" unit><part label min max sub /></bars>`（2–30，min≤max，省 `sort`/`value`）。
  - `<trend labels="1月|2月" values="12|15" unit style="line|bar" />` / `<trend x from to points unit><series label value="{…}" /></trend>`。
  - `<timeline><event time title sub tone /></timeline>`；`<callout tone="info|success|warning|danger" title badge badge-tone>…<button /></callout>`（≤1 按钮）。
  - `<columns weights="2 1"><col>…</col></columns>`；连续 `<details>` 手风琴，首项 `controls`、`subtitle`。
  - 根级：`<tabs label><tab label>…</tab></tabs>`（2–6 纯展示）；`<steps initial="1"><step title>…</step></steps>`（2–10）；`<flashcards title><flash front back hint /></flashcards>`（2–30）；`<carousel title><slide title cover="https://…" source subtitle value rating badge points="a|b"><button /></slide></carousel>`（2–10）；`<collage>`（2–12 HTTPS 图，连续自动拼贴，`---` 隔开）。
- **交互**（`name` 唯一，1–64）：
  - `<slider name label min max step default unit />`（0/100/1，1–10000 格，刻度对齐）；`<rating name label default required />`（1–5 星）。
  - `<input name label type="text|multiline|number" placeholder required />`；`<choice name label options="A|B" default multiple allow-custom display="chips|dropdown" required />`。
  - `<date/>` `<time/>` `<datetime/>` `<toggle name label checked hint />`；`<checklist title reset="false"><toggle /></checklist>`（2–30）。
  - `<button primary|danger|ghost submit action hint>动作</button>`、`<button ghost url="https://…">外链</button>`（url 勿混 action/submit）。
  - 分页：`<card paged>` / 末尾 `<form name paged>`（2–20 题+1 `submit`）。有按钮=定格；无按钮=测算；单选无按钮=快捷按钮。
- **算式与限制**：
  - `{算式}`：`+ - * / % ^`、`== != < > <= >=`（禁连写，写 `1<x&&x<10`）、`&& || !`、`?:`、`min/max/round/floor/ceil/abs/sqrt/pow/exp/ln/log10/sum/avg/if`（`round` −10..10）；根级 `<calc name value="{…}" />`；错显 `—`。
  - `<when test="{…}">`、`<steps>` 仅根级，每块 1–24 纯展示（禁字段/按钮/链接/图/开关/容器）。
  - 上限：单式 ≤500、全卡 ≤200 槽/节点、≤100 KiB、深 ≤4；曲线用滑块/评分/数字，1–3 系列，2–100 点。

## 示例

```xml
<card title="存储估算" subtitle="示例">
<calc name="m" value="{round(gb*0.12+req*0.01,2)}" />
<slider name="gb" label="存储" min="100" max="5000" step="100" default="1000" unit="GB" />
<slider name="req" label="请求" min="10" max="1000" step="10" default="200" unit="万" />
<stat label="月费" value="{m}" unit="元" tone="{m>300?'bad':'good'}" />
<when test="{gb>=2000}"><callout tone="info">{gb} GB 可归档。</callout></when>
<trend title="曲线" unit="元" x="gb" from="100" to="5000"><series label="标准" value="{m}" /></trend>
</card>
```

```xml
<card title="缓存评估" subtitle="示例" badge="待选" tone="info">
<tabs label="视角">
<tab label="指标"><stats layout="grid"><stat label="延迟" value="1.2" unit="ms" icon="clock" badge="低" badge-tone="success" /><stat label="月费" value="320" unit="元" /></stats><bars mode="range" unit="ms"><part label="进程内" min="0.1" max="0.5" /><part label="Redis" min="0.8" max="2.4" /></bars></tab>
<tab label="明细"><item title="运维" value="中" value-sub="需监控" value-tone="neutral" /></tab>
</tabs>
<choice name="plan" label="方案" options="进程内|Redis" default="Redis" required />
<rating name="prio" label="优先级" default="4" required />
<button primary submit action="pick">继续</button>
</card>
```

```xml
<card title="迁移">
<steps initial="1"><step title="双写">写新旧列。</step><step title="切读">切新列。</step></steps>
<checklist title="核对"><toggle name="d" label="双写" checked /><toggle name="b" label="备份" /></checklist>
<callout tone="warning" badge="必看" badge-tone="warning">切读前双写。</callout>
</card>
```
