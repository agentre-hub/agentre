---
name: agentre-app
description: "Build a small program or web page that keeps running on the user's device and register it as an app in Agentre. Use when the user wants a tool to open again later, something that keeps watching or running in the background, or a page to share with others. Not for a one-off answer, a script to run once, or changes to an existing project."
---

# 做成应用

先确认环境变量 AGENTRE_CTL_ENDPOINT 存在（`echo ${AGENTRE_CTL_ENDPOINT:+yes}`），没有就不要登记应用。
1. 在当前目录建子目录，写 `app.json`（必填 `id`（小写字母/数字/连字符）、`name`、`version`、`kind`；可选 `description`、`icon`）和应用文件：
   - **程序应用**（需要后台运行、访问本机资源或调用 agent）：设 `"kind": "program"` 与 `"run": ["..."]`（可选 `entry`、`autostart`、`config`、`usesAgents`、`visitorAware`），并自带网页服务。
     - 监听环境变量 `PORT`，启动后须在 30 秒内响应网页请求，否则视为启动失败。
     - 持久化状态写到 Agentre 通过环境变量 `AGENTRE_APP_DATA` 分配的独立数据目录（不要写死用户主目录）。
     - 需要配置项或密钥时在 `app.json` 的 `config` 里声明，运行时以同名环境变量传入。
     - 需要后台调用 agent 时在 `app.json` 设 `"usesAgents": true`，程序里直接运行 `agrctl send --agent <agent> --wait <内容>`（首次使用会请求用户授权）。
   - **网页应用**（只靠一个网页文件就能完成、不需要后台运行，随账号同步、不占设备）：设 `"kind": "web"` 与 `"html": "index.html"`（单文件不超过 1 MB，不能用 `agrctl`，发消息按钮调 `window.ui.sendMessage(...)`）。
2. 运行 `agrctl create app --dir <目录>` 登记。登记成功后告诉用户应用名。
