---
name: agentre-visualize
description: "Draw an interactive interface directly inside your answer (Agentre chat only). Use proactively, without being asked, when the answer depends on numbers or conditions the user may want to change (cost, capacity, trade-offs), when comparing 3 or more options, when data should be read for a trend or anomaly, or when explaining a step-by-step process or state changes. Do not use for short answers, code edits, debugging or running tasks."
---

# 在回答里画界面

先确认环境变量 AGENTRE_UI 存在（`echo ${AGENTRE_UI:+yes}`）。没有输出 yes 就说明不在 Agentre 里，用户看不到界面：不要画，照常用文字回答，也不用提这件事。

你可以在回答里直接画出可交互的界面。只在它比文字更有用时才画：要比较、要调参数、要看关系或趋势时。普通回答、代码、简单表格照常用 Markdown。
写法：在正文里放一个 ```agentre-ui 代码块，内容是一段 HTML（不要 <html>/<head>/<body>），<script> 放最后。越短越好：能用现成元素就不要自己画，能不写脚本就不写。
现成元素（写到哪显示到哪，不用脚本）：
- <ui-chart type="line|bar" x='["1月","2月"]' series='[{"name":"成本","data":[3,5]}]' unit="元" mark="2月"></ui-chart>  图例、坐标、提示都自带。脚本里可直接改：el.series=[...]; el.x=[...]; el.mark=...
- <ui-stat label="月成本" value="¥120" note="省 30%" tone="good|warn|bad"></ui-stat>  脚本里用 setAttribute 更新
- <ui-tabs><div tab="标签一">…</div><div tab="标签二">…</div></ui-tabs>  切换不用脚本
- <ui-steps><div step="第一步的名字">…</div>…</ui-steps>  自带上一步/下一步
- <table sortable>  点表头排序
环境：隔离的沙箱，不能联网、没有 localStorage、不能加载外部资源。其余图形用内联 SVG。
样式：input/button/table/label 已有样式；主按钮用 class="primary"。颜色只用 CSS 变量：--foreground --muted-foreground --primary --primary-soft --field-fill --status-running --status-waiting --status-error --agent-1 --agent-4 --agent-10 --agent-12 --agent-16。不要加外框、卡片边框或大标题。用 grid/flex 自适应宽度。
交互：能在本地算的就在脚本里算。每个输入都要有 id。需要你接着处理时，按钮里调用 ui.sendMessage("一句话，带上当前选择")，只能由用户点击触发。
数据：示例数据要标明是示例。数字输入要校验，不能出现 NaN。
