# remote-devices

Desktop host of 设置 › 设备 (spec 2026-11-25「设备页」): this computer, the account's other
desktops and agentred in one list (no `cli` devices), in account device order. Each row is the
shared `DeviceListRow` from `@agentre-hub/agentre-ui` (`src/device/`); this directory supplies
the desktop-only parts — LAN pairing, row actions, peer sessions, drag sensors and the Wails
data sources.

## Components

| File | Purpose |
|---|---|
| `remote-devices-panel.tsx` | 设置 › 设备 主面板，挂载 hook、调度对话框、接「各设备上」的聚焦请求（`settings/device-focus.ts`） |
| `device-entries.ts` | 行序：账号设备顺序（本机、其它桌面端、账号与已配对的 agentred，可拖）→ 未进顺序的 agentred 行 → 未进顺序的其它桌面端；不含 cli |
| `device-list.tsx` | 设备列表：本机优先开关、拖动 / 方向键排序（送显示顺序，本机的账号位置由后端保住）、每行的展开区写入口（刷新：本机与已配对 agentred；标签、CLI 路径：顺序里的设备；项目路径：只有本机） |
| `device-sortable-list.tsx` | dnd-kit 传感器与 `useSortable` → 共享包的 `DeviceRowDragBinding` |
| `use-device-page.ts` | hook：ListDevicePrefs / ReorderDevices / SetDeviceLocalFirst / UpdateDeviceLabels / Get·SetDeviceCLIPath / ListDeviceFacts / RefreshDeviceFacts / ListEngineProfiles（端点名）/ ProjectListTree（项目名）/ ProjectSetLocalPath·ProjectClearLocalPath（本机项目路径）/ ProjectLocationList·ProjectLocationUpsert·ProjectLocationRemove（已配对 agentred 的项目路径，存在本机的项目位置表里） |
| `device-row.tsx` | 单台 agentred 行：共享行 + TLS 徽标、直连地址、可达路径、版本 / 升级、端口转发与行菜单 |
| `device-row-version.tsx` | 副行的版本呈现：版本文字（决策 5 开发构建）、可升级/协议不匹配徽标（决策 17）、协议不匹配的强提示与命令卡（决策 18） |
| `device-row-upgrade.tsx` | 行卡片下方/菜单里的「一键升级」呈现：菜单项文案与可用性（决策 5/20/21）、准备中/升级中/成功/超时的一句话反馈、活跃轮次的二次确认（决策 8/21） |
| `removed-devices.tsx` | 从本机移除过、仍在账号里的设备：默认收起，逐台恢复 |
| `desktop-device-row.tsx` | 桌面端行（本机与其它桌面端）：共享行 + 另一台在跑的桌面端的会话列表 |
| `device-action-menu.tsx` | 行右侧 `…` 菜单（Refresh / Rename / Edit TLS / Remove） |
| `agentred-onboarding.tsx` | 三步接入引导（安装 / 常驻 / 配对），页头「添加 agentred」召唤，页面上有设备行时默认收起、可收起。安装与常驻两段、命令与步骤条来自 `@agentre-hub/agentre-ui` 的引导域，与 agentre-server 同一份 |
| `device-pairing-form.tsx` | 配对表单：地址 + 6 位 code + name + Advanced TLS Trust（引导第 3 步的宿主） |
| `tls-trust-dialog.tsx` | 4 模式 radio：default / pin-cert / ca-bundle / skip-verify |
| `device-port-forward.tsx` | 设备行下的「端口转发」子块：把共享包 `PortForwardSection` 接到 PortForward* 绑定 |
| `login-dialog.tsx` | 账号登录对话框（设备流：code / 倒计时 / 打开浏览器） |
| `mention-items.ts` | 设备面板行 → `@` 菜单设备清单的投影（本机置顶、指纹为唯一身份） |
| `agentred-version.ts` | agentred 版本比较与升级判定（semver 解析、预发布排序） |
| `use-remote-devices.ts` | hook：list / mutate / `remote.device.state` 事件推送 / window focus 重新拉 |
| `use-device-mentions.ts` | `@` 菜单设备清单取数（走 device-list-store，复用面板同一份合并规则） |
| `use-device-upgrade.ts` | 桌面端取数适配：把共享包 `useAgentredUpgrade` 接到 Wails 绑定 |
| `use-latest-agentred-version.ts` | 「桌面端已知的最新 agentred 版本」：update store 结果 + 本机构建标识 |
| `use-server-login.ts` | 账号登录态 hook（ServerGetState / StartLogin / Poll / Logout + `server.state` 事件） |
| `format.ts` | `deriveDeviceName` / `friendlyLastError` / `friendlyLoginError` / `formatCountdown` / `hostOf` |

## Data flow

```
RemoteDevicesPanel
   │
   ├── useRemoteDevices ─── EventsOn('remote.device.state') → row state update
   │                       window 'focus' event            → RemoteDeviceList
   │
   ├── AgentredOnboarding → DevicePairingForm
   │                          onSubmit({URL, code, name, tlsMode, tlsCertPEM})
   │                                                 ↓
   │                                           svc.Add (Go) → daemon auth.pair
   │
   ├── TLSTrustDialog ──── standalone: writes mode+pem into Add form
   │                       edit-row: svc.UpdateTLS → svc.Refresh
   │
   └── DeviceRow → DeviceActionMenu
                       ├── Refresh → svc.Refresh
                       ├── Rename  → RenameDialog → svc.Rename
                       ├── Edit TLS → opens TLSTrustDialog
                       └── Remove   → RemoveConfirmDialog → svc.Remove
```

## Manual smoke test (M7)

Requires mac with `agentre` + linux VM (or another machine) running `agentred`.

```bash
# On remote machine
agentred run --port 7456
agentred pair    # copy printed code

# On desktop
agentre   # open 设置 › 引擎 › 设备 → 添加 agentred（没有配对行时引导已展开）
# Step 3: paste URL, paste 6-char code, leave TLS = Default, click Pair
# → row appears, status dot turns green

# Edit TLS → switch to Pin certificate → paste cert → Apply
# → row updates immediately (Refresh runs)

# Stop remote agentred
# → row dot turns muted, last_error filled

# Restart remote agentred (same state.json)
# → row dot turns green again

# Delete remote state.json + restart agentred
# → Refresh shows tofu_mismatch in red

# Remove device → DB row + keychain token disappear (verify via
# `sqlite3 ~/Library/Application\ Support/agentre/agentre.db
#  "SELECT name, url, status FROM paired_agentreds"`)
```
