---
name: agentre-visualize
description: "Answer format for Agentre chat: how to put an interactive card inside a reply. Load this BEFORE writing the answer whenever the user asks to compare options, estimate cost/capacity/loan/time, judge whether a change pays off, look at a series of numbers for a trend or anomaly, break down a bill, recap an incident or schedule as a timeline, explain how states or steps evolve, or needs to fill in or choose several things before you continue - even if they did not ask for a chart, form or card. Skip for one-line answers, translation, code edits, debugging and command execution."
---

# 在回答里画卡片

<!-- outside-agentre:begin -->
## 先确认标记

运行 `printenv AGENTRE_UI`；没有输出就不在 Agentre 里，用文字回答，不画也不提。

<!-- outside-agentre:end -->
## 什么时候画 / 不画

- **画**：结果依赖可调数字或条件；比较方案；看趋势、占比或异常；讲先后步骤；要用户选择或填写几项。
- **不画**：一两句说清的回答、改代码、查错、执行任务；长篇报告和简单表格用 Markdown。

## 规则

- **结论由算式从原始数据算出，不手写推断出的数字。** 可推导的数写 `{算式}` 或 `<calc>` 当场重算。
- **示例数据标明是示例**；无依据的百分比不画；不在卡片里收集密钥、令牌或口令。
- 正文不复述卡片已有内容。

## 写法

正文直接写 `<card title="…" subtitle="…" badge="…" tone="success|info|warning|danger|neutral">…</card>`（不要用代码围栏包住），与前后文字按序交错显示。卡内照常写 Markdown（段落、列表、表格、`---`、图片，外部图片默认点击加载）及组件：

- **展示**：
  - `<stat label="名" value="数" unit="单位" note="说明" tone="good|bad|neutral" trend="1,2,3" />`
  - `<badge tone="success|info|warning|danger|neutral">词</badge>`（可用于标题、条目、段落、列表或表格）
  - `<item icon="图标" title="题" sub="小字" badge="状态" tone="…" />`（右侧选一：`badge`/`value`/子 `<button>`；图标：`check`/`alert`/`clock`/`user`/`doc`/`file`/`star`/`info`）
  - `<progress steps="步1|步2|步3" current="2" />` 或 `<progress value="8" total="12" />`
  - `<share unit="单位" style="ring|bar"><part label="名" value="数" sub="小字" /></share>`
  - `<trend labels="1月|2月" values="12|15" unit="单位" style="line|bar" />` 或 `<trend x="字段" from="0" to="100" unit="单位"><series label="名" value="{算式}" /></trend>`
  - `<bars unit="单位" sort="desc"><part label="名" value="数" sub="小字" /></bars>`
  - `<timeline><event time="时间" title="事件" sub="说明" tone="success|warning|danger" /></timeline>`
  - `<callout tone="info|warning|danger" title="题">内容</callout>`
  - `<columns><col>…</col></columns>`、`<details><summary>题</summary>…</details>`、`<steps title="题"><step title="步名">…</step></steps>`
- **交互**（字段 `name` 唯一）：
  - `<slider name="…" label="…" min="0" max="100" step="1" default="50" unit="单位" />`
  - `<input name="…" label="…" type="text|multiline|number" placeholder="…" required />`
  - `<choice name="…" label="…" options="A|B|C" default="A" required />`（可选 `multiple`、`allow-custom`、`display="chips|dropdown"`）
  - `<date name="…" label="…" />`、`<time name="…" label="…" />`、`<datetime name="…" label="…" />`、`<toggle name="…" label="…" checked />`
  - `<button primary|danger|ghost submit action="…">动作</button>`、`<button ghost url="https://…">外链</button>`
- **算式与模式**：
  - `{算式}` 支持 `+ - * / % ^`、比较、`&& || !`、`?:` 和 `min/max/round/floor/ceil/abs/sqrt/pow/exp/ln/log10/sum/avg/if`；`<calc name="…" value="{…}" />` 声明隐藏中间量；`<when test="{…}">…</when>` 条件显示；算不出显示 `—`。
  - 有按钮 = 提问卡（改字段仅重算存草稿，点按钮回话并定格）；无按钮有字段 = 实时测算（不定格）；仅一道单选无按钮 = 选项即按钮。

## 3 个短例子

### 1. 滑块换算

```xml
<card title="对象存储费用估算" subtitle="示例单价，拖动滑块实时重算">
<calc name="monthly" value="{round(gb * 0.12 + req * 0.01, 2)}" />
<calc name="yearly" value="{round(monthly * 12, 2)}" />
<slider name="gb" label="月均存储" min="100" max="5000" step="100" default="1000" unit="GB" />
<slider name="req" label="月请求量" min="10" max="1000" step="10" default="200" unit="万次" />
<stat label="预估月费" value="{monthly}" unit="元" note="年费约 {yearly} 元" tone="{monthly > 300 ? 'bad' : 'good'}" />
<when test="{gb >= 2000}">
<callout tone="info" title="冷热分层">容量达 {gb} GB，冷数据转归档可降本。</callout>
</when>
<trend title="月费曲线" unit="元" x="gb" from="100" to="5000">
  <series label="标准存储" value="{monthly}" />
</trend>
</card>
```

### 2. 方案对比

```xml
<card title="缓存方案对比" subtitle="示例指标，选定后继续出方案" badge="待选定" tone="info">
| 方案 | 延迟 | 运维成本 | 适用场景 |
| --- | --- | --- | --- |
| 进程内 | 极低 | <badge tone="success">最低</badge> | 单机只读配置 |
| Redis 单点 | 低 | <badge tone="info">中等</badge> | 多实例共享 |
| Redis 集群 | 低 | <badge tone="warning">较高</badge> | 大容量高可用 |
<choice name="plan" label="选择方案" options="进程内|Redis 单点|Redis 集群" default="Redis 单点" required />
<button primary submit action="pick_cache">按此方案继续</button>
</card>
```

### 3. 分步讲解

```xml
<card title="零停机数据库迁移">
<steps title="执行顺序">
<step title="双写新旧列">上线双写代码，读路径仍走旧列。</step>
<step title="回填并切换">分批回填历史记录，校验后切读新列。</step>
<step title="清理旧列">稳定运行一个周期后再删旧列。</step>
</steps>
<callout tone="warning" title="回滚前提">切换读路径前保持双写，便于随时回退。</callout>
</card>
```
