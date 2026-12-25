---
name: agentre-app
description: "Build a small program or web page that keeps running on the user's device and register it as an app in Agentre. Use when the user wants a tool to open again later, something that keeps watching or running in the background, or a page to share with others. Not for a one-off answer, a script to run once, or changes to an existing project."
---

# 做成应用

先确认环境变量 AGENTRE_CTL_ENDPOINT 存在（`echo ${AGENTRE_CTL_ENDPOINT:+yes}`），没有就不要登记应用。
1. 在当前目录建子目录，写 `app.json`（必填 `id`（小写字母/数字/连字符）、`name`、`version`、`kind`；可选 `description`、`icon`）和应用文件：
   - **程序应用**（需要后台运行、访问本机资源或调用 agent）：设 `"kind": "program"` 与 `"run": ["..."]`（可选 `entry`、`autostart`、`config`、`usesAgents`、`visitorAware`），并自带网页服务。
     - 监听环境变量 `HOST` 与 `PORT`，启动后须在 30 秒内响应网页请求，否则视为启动失败。
     - 持久化状态写到 Agentre 通过环境变量 `AGENTRE_APP_DATA` 分配的独立数据目录（不要写死用户主目录）。
     - 在 Agentre 窗口里打开时每次都换一个网页来源，Cookie、`localStorage` 等浏览器存储不会保留：要留下的数据存到上面的数据目录。
     - 需要配置项或密钥时在 `app.json` 的 `config` 里声明，运行时以同名环境变量传入。
     - 需要后台调用 agent 时在 `app.json` 设 `"usesAgents": true`，程序里直接运行 `agrctl send --agent <agent> --wait <内容>`（首次使用会请求用户授权）。
     - 可选：只接受经 Agentre 打开的请求。每次启动 Agentre 都用环境变量 `AGENTRE_APP_ACCESS_KEY` 给一份新凭据，并在转发给应用的请求头 `X-Agentre-App-Access` 里带上它；程序对每个请求（含 WebSocket 升级）用常数时间比较，不符就回 403。这样本机其他程序直接访问端口也会被拒。能操作设备或看到隐私内容的应用应当校验；不要打印凭据，也不要在响应里回显请求头。
       ```js
       const key = Buffer.from(process.env.AGENTRE_APP_ACCESS_KEY ?? "");
       const allowed = (req) => {
         const got = Buffer.from(String(req.headers["x-agentre-app-access"] ?? ""));
         return key.length > 0 && got.length === key.length && crypto.timingSafeEqual(got, key);
       };
       ```
   - **网页应用**（只靠一个网页文件就能完成、不需要后台运行，随账号同步、不占设备）：设 `"kind": "web"` 与 `"html": "index.html"`（单文件不超过 1 MB，不能用 `agrctl`，发消息按钮调 `window.ui.sendMessage(...)`）。
   - 两种应用都能被用户放到对话右侧，不用声明。需要时再写：
     - `"panel": {"defaultSlot": "rightTop", "follow": true, "permissions": []}`：`defaultSlot` 是默认位置（`rightTop`、`rightBottom`、`bottomLeft`、`bottomRight`）；`follow` 为 `false` 时程序应用默认固定在一台设备上，不随会话换设备；`permissions` 只写页面真正用到的浏览器权限（`clipboard-read`、`clipboard-write`、`fullscreen`）。写了别的值，整份清单会被拒绝。
     - `"shareable": false`：应用不能分享。能操作这台设备或看到隐私内容的应用要写。能分享的应用要注意：访问凭据只证明请求来自 Agentre，经分享链接来的访客也带着它；要区分访客，看请求头 `X-Agentre-Visitor: 1`。
2. 运行 `agrctl create app --dir <目录>` 登记。登记成功后告诉用户应用名。

## 放在对话右侧时与 Agentre 往来

两种应用用同一套消息，都不是必须的。监听要在页面脚本里直接注册，不要等异步加载之后；页面每次加载完 Agentre 就发下面两条，变了再发：

- `ui/notifications/host-context-changed`：`theme`（`light` / `dark`）、`locale`（`zh-CN` / `en`）、`agentreCss`（配色变量，可直接用作根元素的样式）。网页应用的配色已自动应用，不用自己处理。
- `panel/visibility`：`visible` 为 `false` 时用户看不见页面（窗口收起、切到别的对话、被最大化的窗口盖住、浏览器标签页隐藏）。页面仍在运行，5 分钟内回来不会重新加载：停下轮询、动画、画面请求，变回 `true` 时立即刷新一次。

页面会接管键盘时（画布、终端、远程画面），约定一个组合键调用 `releaseFocus()`，把键盘还给对话的输入框。只有键盘正在这个页面里时才有效。

```js
addEventListener("message", (event) => {
  if (event.source !== window.parent || event.data?.jsonrpc !== "2.0") return;
  const { method, params } = event.data;
  if (method === "ui/notifications/host-context-changed") {
    document.documentElement.style.cssText = params.agentreCss;
    document.documentElement.lang = params.locale;
  } else if (method === "panel/visibility") {
    params.visible ? start() : stop();
  }
});
const releaseFocus = () =>
  window.parent.postMessage({ jsonrpc: "2.0", method: "panel/release-focus" }, "*");
```

在浏览器里单独打开时收不到这些消息，页面要能照常使用。应用读不到对话，也不能改 Agentre 的界面；程序应用发别的消息会被忽略。
