/**
 * `@agentre-hub/agentre-ui` —— Agentre 桌面端与 agentre-server 共用的前端层。
 *
 * 四个消费面：
 *   - `@agentre-hub/agentre-ui/tokens.css`         —— design tokens（无需 import 本模块）
 *   - `@agentre-hub/agentre-ui/code-highlight.css` —— CodeBlock 的 highlight.js 配色
 *   - `@agentre-hub/agentre-ui/i18n`               —— 语言包 + namespace（不拖组件树）
 *   - `@agentre-hub/agentre-ui`                    —— 对话流渲染器、数据契约与语言包
 */
export {
  AGENTRE_UI_NAMESPACE,
  agentreUiResources,
  useUiTranslation,
} from "./i18n";
export { cn } from "./lib/utils";
export { IdentityFields } from "./identity/identity-fields";
export type { IdentityFieldsProps } from "./identity/identity-fields";
export { IdentityMarkPicker } from "./identity/identity-mark-picker";
export type { IdentityMarkPickerProps } from "./identity/identity-mark-picker";
export type { IdentityImageUpload } from "./identity/image-panel";
export { LlmProvidersPanel, EngineProfilesPanel } from "./engine/panels";
// 引擎设置端口经 context 下发：两个面板同时挂载时各用各的那一份，与谁最后渲染无关。
export {
  EngineSettingsPortsProvider,
  useEngineSettingsPorts,
} from "./engine/ports-context";
export {
  BackendLogo,
  agentreLogoUrl,
  LlmModelLogo,
  LlmProviderLogo,
  resolveModelBrand,
} from "./engine/ai-brand-logo";
// 设备的端口转发小节：桌面端设备行下的子块与控制台设备卡展开区渲染同一份行与
// 同一份新增表单(规格「控制台界面」:两个宿主各自只接数据与动作)。
export { PortForwardSection } from "./port-forward/port-forward-section";
export type {
  PortForwardCreateInput,
  PortForwardMappingView,
} from "./port-forward/port-forward-section";
// 目标的纯呈现/校验：行上「环回只显示端口」与新增表单的即时反馈校验，两处共用
// 同一份判定，权威判定恒在设备侧(规格「映射与目标」决策 8)。
export {
  formatPortForwardTarget,
  isExplicitHttpsTarget,
  isLikelyValidPortForwardTarget,
  parsePortForwardTarget,
} from "./port-forward/target";
export { PermissionModePill } from "./permission-mode";
export {
  PERMISSION_MODE_META_UI,
  fallbackPermissionModeMetaUI,
  isPermissionModeDisabled,
  nextPermissionMode,
  normalizePermissionMode,
} from "./permission-mode";
export type { PermissionMode } from "./permission-mode";
export { ModelTargetPicker } from "./engine/model-target-picker";
export type {
  CliModelOption,
  CliModelChoice,
  CliModelCatalog,
  CliModelPickerState,
  ListCliModels,
} from "./engine/model-target-picker/cli-models";
export {
  ProviderPillResolution,
  ProviderPillTrigger,
} from "./engine/model-target-picker";
export type { ProviderPillState } from "./engine/model-target-picker";
export { useCLIModels } from "./engine/engine-profile-editor/use-cli-models";
export { followsMemberEngine } from "./engine/member-engine-follow";
export type { EngineKey } from "./engine/member-engine-follow";
export { supportsCLIModel } from "./engine/engine-profile-editor/draft";
export {
  resolveCLIPillState,
  cliModelResolution,
} from "./engine/model-target-picker/cli-models";
export { resolveProviderPillState } from "./engine/model-target-picker";
export {
  readRecentTargets,
  recordRecentTarget,
  removeRecentTarget,
  recentStorageKey,
} from "./engine/model-target-picker/recents";
export {
  buildPickerCatalog,
  providerCompatibleForBackend,
  resolveTextOnlyModelName,
} from "./engine/model-target-picker";
export type {
  ModelTarget,
  PickerEngineSection,
  PickerProvider,
} from "./engine/model-target-picker/types";
export type { BackendType } from "./engine/engine-profiles-shared";
// 扫描 CLI、按结果建引擎配置：规则与界面都在这个包，宿主只接 scanCLIs 端口。启动时
// 自动添加的宿主用这个 hook，再把结果交给面板的 autoAddResult。
export { useAutoAddEngineProfiles } from "./engine/cli-scan/auto-add";
export type { AutoAddResult } from "./engine/cli-scan/auto-add";
export type {
  CLIScanDeviceView,
  DiscoveredModel,
  EngineProfileView,
  EngineDeviceReasonView,
  EngineDeviceStatusView,
  EngineID,
  EngineProfilePorts,
  EngineReferencesView,
  EngineSettingsPorts,
  ModelView,
  PreviewModelsDraft,
  ProviderReachMode,
  ProviderReachPorts,
  ProviderReachView,
  ProviderView,
  ReachDeviceView,
} from "./engine/ports";
// 派发原因码 → 文案：「各设备上」与设备页共用同一份措辞。
export { engineDeviceReasonText } from "./engine/engine-device-reason";
// 设置 › 设备页：行、展开的设备情况、本机优先开关与排序辅助（桌面端与控制台共用；拖动
// 传感器、设备来源与写入都在宿主，经插槽 / DeviceDetailPorts 进来）。
export { DeviceListRow } from "./device/device-list-row";
export {
  DeviceLabel,
  deviceLabelSuffix,
  deviceLabels,
  deviceLabelText,
} from "./device/device-label";
export type {
  DeviceLabelEntry,
  DeviceLabelParts,
  DeviceLabelTranslate,
} from "./device/device-label";
export { DeviceFactsDetail } from "./device/device-facts-detail";
export { DeviceLocalFirstSwitch } from "./device/device-local-first-switch";
export { moveDeviceOrder } from "./device/device-order";
export {
  DeviceSortableList,
  SortableDevice,
} from "./device/device-sortable-list";
export {
  DEVICE_KNOWN_RUNTIMES,
  deviceRuntimeLabel,
  deviceRuntimeSummary,
} from "./device/device-runtimes";
export type {
  DeviceDetailPorts,
  DeviceFactsReportDTO,
  DeviceKind,
  DeviceListItemView,
  DeviceLocalPathDTO,
  DeviceProjectOptionView,
  DeviceRowDragBinding,
  DeviceRuntimeFactDTO,
} from "./device/types";
// agent 调色板的 token 词汇表（与 tokens.css 同源）+ token → css 变量。
export { agentColorOrder, tokenToCssColor } from "./lib/agent-color";
export type { AgentColor } from "./lib/agent-color";
export {
  copyTextToClipboard,
  copyTextWithToast,
  setClipboardWriter,
} from "./lib/clipboard-toast";
export {
  copyImageToClipboard,
  copyImageWithToast,
  imageToPngBlob,
  setClipboardImageWriter,
} from "./lib/clipboard-image";
export { ImageViewer } from "./image-viewer/image-viewer";
export type { ViewerImage } from "./image-viewer/image-viewer";
export { AgentAvatar, getAgentInitials } from "./ui/agent-avatar";
export { Alert, AlertTitle, AlertDescription } from "./ui/alert";
export { Badge } from "./ui/badge";
export { Button, buttonVariants } from "./ui/button";
export { Checkbox } from "./ui/checkbox";
export {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogBody,
  DialogFooter,
  DialogTitle,
  DialogDescription,
} from "./ui/dialog";
export {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "./ui/dialog-shell";
export {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubTrigger,
  DropdownMenuSubContent,
} from "./ui/dropdown-menu";
export {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
  ContextMenuTrigger,
} from "./ui/context-menu";
// engine/ 下最后四件私拷（field / radio-group / switch / table）回并到这里，
// 连同 Field 自己的两个零件 Label 与 Separator——`field` 那份私拷漏掉了
// orientation，把调用方写的横排静默改成了竖排。回并后两个宿主与引擎面板同取这
// 一份（守卫见 ./ui/single-source.test.ts）。
export {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "./ui/field";
export { HoverCard, HoverCardContent, HoverCardTrigger } from "./ui/hover-card";
export { Input } from "./ui/input";
export { Label } from "./ui/label";
export {
  Popover,
  PopoverAnchor,
  PopoverContent,
  PopoverTrigger,
} from "./ui/popover";
export { RadioGroup, RadioGroupItem } from "./ui/radio-group";
export {
  Select,
  SelectValue,
  SelectTrigger,
  SelectContent,
  SelectItem,
  SELECT_NONE,
} from "./ui/select";
export { SearchInput } from "./ui/search-input";
export { SegmentedControl, SegmentedControlItem } from "./ui/segmented-control";
export { ResizableSidebar } from "./ui/resizable-sidebar";
export { Separator } from "./ui/separator";
export { Skeleton } from "./ui/skeleton";
export { Spinner } from "./ui/spinner";
export { Switch } from "./ui/switch";
export {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "./ui/table";
export { Textarea } from "./ui/textarea";
export { Toggle } from "./ui/toggle";
export { TouchProvider, useTouch } from "./ui/touch";
export {
  PageHeaderSlotProvider,
  usePageHeaderSlot,
  type PageHeaderSlotProps,
  type PageHeaderSlotRender,
} from "./ui/page-header-slot";
export {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "./ui/tooltip";
export type { LiveTurnInput } from "./transcript/turn-stats";
export { classifyLink } from "./lib/link-classify";
export { loopbackURLPort } from "./lib/loopback-url";
export {
  anchoredOpenSegment,
  previewKind,
  resolvePreviewRelPath,
  toRelPath,
} from "./lib/previewable";
// ── 文件预览的内容视图 ─────────────────────────────────────────────────────
// previewKind 判出来的四类内容各有一个渲染器：代码 / 文本与 markdown 源码走
// Monaco 只读（markdown 的渲染档是 MarkdownText），图片直接渲染，改动 diff 走
// Monaco 的并排 diff。Monaco 命名空间由宿主经 `monaco` prop 注入——装载器与
// worker 环境留在宿主（Vite `?worker` 进不了本包的纯 tsc 构建，见 ./file-preview/
// monaco.ts）。
export { monacoLanguageForPath } from "./file-preview/monaco-language";
// JSON 的 Monarch 词法：0.56 起 json 移出了 basic-languages，两端的装载器都要在
// 拿到命名空间之后补注册这一门语言。语法是纯数据 + 一次调用（对 monaco 只有类型
// 依赖），因此住在包里，而不是两个宿主各抄一份。
export { registerJsonLanguage } from "./file-preview/monaco-json";
export type { MonacoNS } from "./file-preview/monaco";
// 定位目标:PreviewAnchor 是链接里读出来的事实(包解析、交给宿主),
// PreviewRevealTarget 多一个宿主铸的 nonce(交回面板)。两端宿主都要用。
export type { PreviewAnchor, PreviewRevealTarget } from "./file-preview/anchor";
// 预览标签条：开着哪些标签、谁是活动标签、动作落到哪个 store，全部由宿主经 props
// 注入（桌面端是 file-preview-tabs-store，控制台是它自己的那份）。
export {
  PreviewTabStrip,
  type FilePreviewTab,
  type PreviewTabStripProps,
} from "./file-preview/preview-tab-strip";
// 预览面板：读取走注入的 ports、状态走 props，宿主只剩一层装配根。七个态（四类
// 内容 + tooLarge / binary / 文件不存在 / 对端离线）都在这里，两端一份实现。
export {
  FilePreviewPanel,
  previewNeedsMonaco,
} from "./file-preview/file-preview-panel";
export type { FilePreviewSegment } from "./file-preview/file-preview-panel";
// 失败归类留在宿主：它 reject 一个带 `kind` 的错误，面板据此分终态 / 可重试态。
export type {
  FilePreviewFailure,
  FilePreviewFailureKind,
  FilePreviewPorts,
  GitFileContentResult,
} from "./file-preview/ports";
// 与 `@agentre-hub/agentre-ui/base.css` 里的滚动条规则是一对：那半边把滑块颜色绑到
// --sb-thumb 并默认透明，这半边在滚动时改值。宿主两样都要接。
export { useAutoHideScrollbars } from "./hooks/use-auto-hide-scrollbars";
// 一键升级的状态机：两端（桌面端的设备行、控制台的设备卡）共用同一份态与迁移，
// 各端只注入自己的取数（Wails 绑定 / HTTP）。
export { useAgentredUpgrade } from "./hooks/use-agentred-upgrade";
export type {
  AgentredUpgrade,
  AgentredUpgradePhase,
} from "./hooks/use-agentred-upgrade";
export { isOpenInNewTabModifier } from "./lib/keyboard";
export { StatusDot } from "./ui/status-dot";
// 「状态 → 图标」的唯一实现：纯图标的状态标记，自带界面语言的可访问名与悬停提示。
export { StatusMark } from "./ui/status-mark";
export type { StatusMarkState } from "./ui/status-mark";
// ── 会话索引 ───────────────────────────────────────────────────────────────
// 行、分组容器，以及**轴投影本身**（规格 2026-08-18「共享包承载什么」把它收了
// 进来：组怎么分、怎么排、兜底组摆在哪只该有一份实现）。留在宿主的是各端的取数与
// 装配，以及**可选轴清单**——桌面端三档、server 控制台四档（决策 17）。
export { SessionGroup } from "./session-index/session-group";
// 组的展开偏好。宿主要把某一组打开（刚在它下面建了东西、得让人看见）就写这里，
// 挂着的组会跟着动。
export {
  readSidebarExpanded,
  writeSidebarExpanded,
} from "./session-index/expanded-state";
export { SessionGroupOverflow } from "./session-index/session-group-overflow";
export type { SessionGroupOverflowPage } from "./session-index/session-group-overflow";
// 紧凑列表容器：控制区与组集合之间的唯一列表边界（只拥有「组怎么连续排列」）。
export { SessionGroupList } from "./session-index/session-group-list";
export { SessionFilterChips } from "./session-index/session-filter-chips";
export type { SessionFilterValue } from "./session-index/session-filter-chips";
export { SessionIndexEmpty } from "./session-index/session-index-empty";
export { SessionRow } from "./session-index/session-row";
export { SessionForkMark } from "./session-index/session-fork-mark";
// 行的链接渲染端口：宿主拿到行的原始字符串身份，自己算导航目标；包不把宿主约定
// 注入 DOM。
export type { SessionRowLinkRenderer } from "./session-index/session-row";
// 会话行骨架：宿主取数时顶位，并抑制组内空态。
export { SessionRowSkeleton } from "./session-index/session-row-skeleton";
export type {
  SessionAttentionRank,
  SessionRowModel,
} from "./session-index/types";
// 轴投影（纯函数）与组的形状契约 —— 两端共用的那一份。
export {
  buildAxisGroups,
  UNASSIGNED_PROJECT_KEY,
  UNKNOWN_MACHINE_KEY,
  UNNAMED_AGENT_KEY,
} from "./session-index/axis-groups";
export type {
  AgentInfo,
  AxisInput,
  IndexAxis,
  IndexGroup,
  IndexGroupRow,
  IndexRow,
  MachineInfo,
  ProjectNode,
} from "./session-index/axis-groups";
// 索引的零耦合呈现件：轴选择器、组头、行的前置槽与次行。
export { AxisPicker } from "./session-index/axis-picker";
export { ProjectGroupHeader } from "./session-index/project-group-header";
export { AgentGroupHeader } from "./session-index/agent-group-header";
export { MachineGroupHeader } from "./session-index/machine-group-header";
export { FreeGroupHeader } from "./session-index/free-group-header";
export { phaseSections } from "./session-index/phase-sections";
export type { PhaseSectionKey } from "./session-index/phase-sections";
// 手机形态的范围列表。ScopeProjectNode 的名字已被看板的查询面占用，这里换名导出。
export { ScopeList } from "./session-index/scope-list";
export type {
  ScopeAgentGroup,
  ScopeAgentItem,
  ScopeListProps,
  ScopeMachineItem,
  ScopeProjectNode as ScopeListProjectNode,
  ScopeTab,
  ScopeValue,
} from "./session-index/scope-list";
// 导入本地会话（规格 2026-08-26）：入口条目、候选列表、转录预览与对话框都归包，
// 宿主只提供 ports（发现 / 预览 / 写入 / 打开会话）。
export { ImportLocalSessionMenu } from "./session-import/import-menu";
export { ImportSessionDialog } from "./session-import/import-dialog";
export type { ImportDialogPrefill } from "./session-import/import-dialog";
export type {
  ImportCandidatesResult,
  ImportOutcome,
  ImportPreviewResult,
  SessionImportPorts,
} from "./session-import/ports";
// 批量清理对话历史（规格 2026-11-12）：条件 / 预览 / 确认 / 重试整段归包，宿主只提供 ports。
export { SessionCleanupSection } from "./session-cleanup/session-cleanup-section";
export type { SessionCleanupSectionProps } from "./session-cleanup/session-cleanup-section";
export type {
  CleanupBefore,
  CleanupCopyView,
  CleanupExecuteView,
  CleanupFilter,
  CleanupOption,
  CleanupPreviewView,
  SessionCleanupPorts,
} from "./session-cleanup/ports";
export { OwnSessionsHeader } from "./session-index/own-sessions-header";
export { ProjectSessionGroup } from "./session-index/project-session-group";
export { nestProjectGroups } from "./session-index/project-group-tree";
export type { IndexGroupNode } from "./session-index/project-group-tree";
export { ProjectGlyph } from "./session-index/project-glyph";
export type { ProjectGlyphInfo } from "./session-index/project-glyph";
export {
  computeAttention,
  indexRowFromMeta,
  reasonToDisplayStatus,
  reasonToPillText,
  strongestAttentionTone,
} from "./session-index/attention";
export type {
  AttentionInput,
  AttentionReason,
} from "./session-index/attention";
export {
  lifecycleToAgentStatus,
  SessionLifecycle,
} from "./session-index/lifecycle-status";
export { RowLeadingSlot } from "./session-index/row-leading-slot";
export { RowSecondaryLine } from "./session-index/row-secondary-line";
export { mentionsToDisplayText } from "./chat-input/mentions/xml";
export type { MentionRef } from "./chat-input/mentions/xml";
// ── 聊天输入编辑器 ─────────────────────────────────────────────────────────
export { AIChatInput } from "./chat-input";
export type {
  AIChatInputHandle,
  LocalCommandSubmitHandler,
} from "./chat-input/types";
export { ChatComposer } from "./composer/chat-composer";
export type {
  ChatComposerDraft,
  ChatComposerDropZone,
  ChatComposerHandle,
  ChatComposerInsertOptions,
  ChatComposerProps,
  ChatComposerSubmit,
  ChatImageAttachment,
} from "./composer/chat-composer";
export { ContextMeter } from "./composer/context-meter";
export { QueuedMessagesBar } from "./composer/queued-messages-bar";
// 排队队列的状态迁移:两个宿主共用同一份归约,只有键控与「被丢弃的字去哪儿」归宿主。
export {
  adoptSteerHandle,
  applySteerReceipt,
  clearSteerQueue,
  consumeSteers,
  dropSteers,
  emptySteerQueue,
  enqueueSettledSteer,
  enqueueSteer,
  expectedSteerMode,
  landSteerReplies,
  markSteerChanging,
  markSteerNotCancellable,
  markSteerTaken,
  markSteerWithdrawing,
  settleSteerTurn,
  steerDeliveryTraits,
  steerDraft,
  steerSurfaceReplies,
  toSteerReceipt,
  withdrawSteer,
} from "./composer/steer-queue";
export type {
  ConsumedSteerRef,
  QueuedItem,
  SteerDeliveryMode,
  SteerDeliveryProfile,
  SteerDraft,
  SteerItemState,
  SteerQueueState,
  SteerReceipt,
  SteerResponse,
} from "./composer/steer-queue";
export { ReasoningEffortPicker } from "./composer/reasoning-effort-picker";
export {
  NewSessionDeviceLine,
  newSessionDeviceFix,
} from "./composer/new-session-device";
export type {
  NewSessionAlternativeEngine,
  NewSessionDeviceFix,
  NewSessionDeviceView,
  NewSessionPlanState,
  NewSessionPlanView,
} from "./composer/new-session-device";
// 档位枚举与后端编辑器同源（engine/engine-profiles-shared），两个宿主的 composer
// 接线都需要它。
export type { ReasoningEffortValue } from "./engine/engine-profiles-shared";
export { usageLevel } from "./composer/usage-level";
export type { UsageLevel } from "./composer/usage-level";
export { formatTokens } from "./lib/format-tokens";
export { ToolPermissionDock } from "./transcript/canonical-tool/tool-permission/dock";
export { UserAskCard } from "./transcript/canonical-tool/user-ask/card";
export { ShortcutHintsProvider } from "./transcript/canonical-tool/tool-permission/shortcut-hints";
export { DecisionCardEnvProvider } from "./transcript/canonical-tool/tool-permission/decision-card-env";
export { isPendingToolPermission } from "./transcript/canonical-tool/tool-permission/use-tool-permission-decision";
export { groupAgentsForPicking } from "./lib/agent-picking";
export { StatusBanner } from "./session-status/status-banner";
export type { StatusBannerTone } from "./session-status/status-banner";
export { MachineOfflineBanner } from "./session-status/machine-offline-banner";
export { MachineRemovedBanner } from "./session-status/machine-removed-banner";
export { removedMachineLabel } from "./session-status/removed-machine-label";
export { SessionHeaderBand } from "./session-detail/header-band";
export { SessionHeaderAgentMark } from "./session-detail/header-agent-mark";
export type { SessionHeaderMetaPart } from "./session-detail/header-band";
export { buildMentionSources } from "./chat-input/mentions/build-sources";
// `/` 命令：机制与清单都在包里，宿主只递「问哪台机器拿到的 Skill 目录」和它
// 自己那几条命令（见 chat-input/slash/registry.ts 的文件头）。
export {
  SLASH_COMPACT,
  buildSlashCommands,
  isNativeCompactBackend,
  listAvailable,
  skillCommandPrefix,
  skillCommandsFromCatalog,
  useSlashCommands,
} from "./chat-input/slash/registry";
export type { SkillCommandSource } from "./chat-input/slash/registry";
export type { SlashCommand, SlashExec } from "./chat-input/slash/types";
// `!` Shell 历史：可选的宿主接缝（agentre-server 没有这条能力）。
export { LocalCommandHistoryProvider } from "./chat-input/local-command-history/access";
export type {
  LocalCommandHistoryAccess,
  LocalCommandHistoryScope,
} from "./chat-input/local-command-history/access";
export { scoreSuggestion } from "./lib/suggestion-score";
export {
  __resetChatPanelScrollStateForTesting,
  COLLAPSED_RESTORE_GUARD_MS,
  loadTranscriptScrollState,
  nextAutoFollow,
  prepareTranscriptShrink,
  pruneChatPanelScrollState,
} from "./transcript/chat-panel-scroll-state";
// 转录滚动几何(贴底跟随 / 折叠恢复 / 快照 / 回到底部)整块住在包里,宿主只接线。
export { useTranscriptScroll } from "./transcript/use-transcript-scroll";
// 生成指示器挂哪一条 —— 两端同一条规则,不各写一份(见函数注释)。
export {
  indicatorHostMessageId,
  isNoticeOnlyMessage,
} from "./transcript/generating-indicator";
// 对话流行模型 —— 宿主把消息喂进来、拿回虚拟行,渲染细节留在包里。
export {
  applyLiveTranscriptRows,
  buildSettledTranscriptRows,
  buildSourceByMessageId,
  buildTranscriptRows,
  estimateRowSizeWithSpacing,
  lastRecordedToolCwd,
  transcriptRowPadClass,
} from "./transcript/transcript-rows";
export type {
  LiveRowContent,
  TranscriptRow,
} from "./transcript/transcript-rows";
// 行渲染出口:活动块(工具步骤)与 canonical 工具卡路由。
export { CanonicalToolRouter } from "./transcript/canonical-tool/registry";
// 模型短名(剥 claude- 前缀与结尾日期段):转录里的子代理卡片与宿主的后台任务面板
// 用同一条规则,不各写一份。
export { shortenModelName } from "./transcript/canonical-tool/agent-spawn/card";
// agrctl send 升级出的子代理卡的来源标记与异步 kind(overlay.origin / overlay.kind):宿主的
// store 认它决定能否原地升级一条还没有 overlay 的 shell 块,后台任务面板认它决定停止走
// 子会话,不另写一份字面量。
export {
  AGRCTL_ORIGIN,
  AGRCTL_ASYNC_KIND,
  isAsyncAgrctl,
} from "./transcript/canonical-tool/agrctl";
// 工作根的显示名：该行、浮窗与预览标签共用一份（AGENTS.md 约束 6）。
export { pathBasename } from "./lib/work-root-path";
export type { PlanActionStream } from "./transcript/canonical-tool/props";
// 消息行装配:把行模型装成带外壳(头像/名字/时间戳/元信息)的一条消息。
// 这是 agentre-server 拿到「完整消息」而不只是正文块的那一层。
export {
  ChatMessage,
  ErrorCard,
  MessageMeta,
  TranscriptRenderContext,
  TranscriptRowView,
} from "./transcript/transcript-row-view";
export type { TranscriptRenderContextValue } from "./transcript/transcript-row-view";
// 一轮失败的分类与那句事实：失败卡与宿主的出错通知共用这一个匹配点（spec C3）。
export {
  classifyTurnFailure,
  turnFailureFact,
} from "./transcript/turn-failure";
export type { TurnFailureKind } from "./transcript/turn-failure";
// 提问卡提交失败是不是「提问已不存在」：共享卡与宿主的远端决策条共用这一个判据。
export { isAskExpiredError } from "./transcript/ask-expired";
// 失败的机器原话：默认折叠、等宽、可选中的「详情」。
export { FailureDetail } from "./transcript/failure-detail";
export { AutoTriggerBanner } from "./transcript/auto-trigger-banner";
export { CodeBlock } from "./transcript/code-block";
export { CompactBoundaryDivider } from "./transcript/compact-boundary-divider";
export { TranscriptSkeleton } from "./transcript/transcript-skeleton";
export { TranscriptJumpControl } from "./transcript/transcript-jump-control";
export {
  countPendingBelow,
  pendingDecisionId,
} from "./transcript/pending-below";
export {
  autonomousTurnMessageIds,
  computeBottomVisibleMessageId,
  countTurnsAfterMessage,
} from "./transcript/transcript-turns";
export { MarkdownText } from "./transcript/markdown-text";
export { ThinkingBlock } from "./transcript/thinking-block";
export {
  TranscriptCard,
  TranscriptCardBody,
  TranscriptCardHeader,
  TranscriptPill,
} from "./transcript/transcript-card";
// 变更清单卡的纯展示部分（T5）：桌面端全局审批弹窗（非会话内的外部调用，T6）复用同一份
// 渲染，只是外壳换成 DialogShell 而不是 TranscriptCard——只导出这个宿主无关的切片，
// toolKey=ctl 会话内卡片（CtlApprovalCard）本身仍是包内私有。
export {
  CtlChangeList,
  isCtlAutomationRun,
} from "./transcript/tool-approval/ctl-approval-card";
export type { CtlChangeListProps } from "./transcript/tool-approval/ctl-approval-card";
export { TranscriptUIStateProvider } from "./transcript/transcript-ui-state";
export { TranscriptPortsProvider } from "./transcript/ports-context";
// 会话在哪台机器上:宿主提供,决定「文件不在本机」提示给的原因。
export { SessionLocationProvider } from "./transcript/session-location";
export type { SessionLocation } from "./transcript/session-location";
export { TranscriptLiveStateProvider } from "./transcript/live-state";
export type { TranscriptLiveState } from "./transcript/live-state";
// 本地 `!command` 卡片 + 它与宿主状态之间的接缝(反应式投影 / 输出订阅 / 写动作)。
export { LocalCommandCard } from "./transcript/local-command/card";
export { isLocalCommandCollapsed } from "./transcript/local-command/collapsed";
export { makeStreamDecoder } from "./transcript/local-command/decode";
export { LocalCommandsProvider } from "./transcript/local-command/access";
export type {
  LocalCommandsAccess,
  LocalCommandView,
} from "./transcript/local-command/access";
export { statusConfig } from "./transcript/agent-status";
export type { AgentStatus } from "./transcript/agent-status";
// 消息外壳:头像列 + 内容列的布局骨架。头像节点由调用方给(见 message-row.tsx)。
export { MESSAGE_AVATAR_CLASS } from "./transcript/message-row";
export type {
  AnswerToolApprovalInput,
  AnswerToolPermissionInput,
  AnswerUserQuestionInput,
  CallPluginPageInput,
  CallPluginPageResult,
  FillComposerInput,
  PluginNameSource,
  ReadFileResult,
  ResolvedWorkspacePath,
  ToolApprovalDecision,
  TranscriptPorts,
} from "./transcript/ports";
export { createPluginNameSource } from "./transcript/plugin-name-source";
export type {
  RetryNotice,
  ToolApprovalDecisionDTO,
  TranscriptBlock,
  TranscriptBlockExecApproval,
  TranscriptBlockPluginNotice,
  TranscriptBlockPluginPage,
  TranscriptBlockToolApproval,
  TranscriptLocalCommand,
  TranscriptMessage,
  TranscriptTurnOrigin,
} from "./transcript/dto";
export { PluginIcon } from "./transcript/plugin-icon";
export type { PluginIconProps } from "./transcript/plugin-icon";
export {
  MAX_PLUGIN_PAGE_HTML_BYTES,
  normalizePluginPageToolResult,
  PluginPageCard,
} from "./transcript/plugin-page/card";
export type { PluginPageCardProps } from "./transcript/plugin-page/card";
export { PluginNoticeRow } from "./transcript/plugin-notice/row";
export type { PluginNoticeRowProps } from "./transcript/plugin-notice/row";
export {
  formatTurnOrigin,
  messageTurnOrigin,
  sessionTurnOrigin,
  TurnOriginLabel,
} from "./transcript/turn-origin";
export type { TurnOriginLabelProps } from "./transcript/turn-origin";
export {
  extractPluginResultText,
  summarizeTranscriptBlock,
  summarizeTranscriptBlocks,
} from "./transcript/block-summary";
// wire 事件帧的归约 —— 上面那份 DTO 的**另一条入口**。桌面端自己的会话由 Go 侧
// 把块算好直接喂 DTO 进来;只拿得到 wire 事件流的那两个面(agentre-server 的 relay、
// 桌面端 Peer Tab 的 peer_svc 事件)在浏览器里补上同一次投影。帧来源留在各宿主。
export {
  createTranscriptProjector,
  interactiveRequestIds,
  opensAssistantMessage,
  reduceFrames,
  reduceSessionState,
} from "./transcript/frames";
export type { TranscriptFrame, TranscriptProjector } from "./transcript/frames";
// 终端视图 —— 交互式 PTY 面板(live 开新 PTY / attach 接管本地命令那条)。
export { TerminalPanel } from "./terminal/terminal-panel";
// 终端传输端口 —— 订阅式接缝(长连接的字节流),与上面那批一次性动作端口分开。
export {
  TerminalTransportProvider,
  useTerminalTransport,
} from "./terminal/transport-context";
export type {
  TerminalExit,
  TerminalSubscriber,
  TerminalTransport,
  TerminalUnsubscribe,
} from "./terminal/transport";
// ── 组织面：部门轴索引 + 主区三栏详情 ─────────────────────────────────────
// 规格 2026-08-18「server 端的组织管理面」要求两端「索引与详情同形、同一批共享
// 组件」。所以进来的是**只吃 props** 的那一层：索引投影、落点判据、行与组头、
// 归属下拉、工具清单。留在宿主的是取数、拖拽传感器与它们的 DnD 装配、
// store，以及身份怎么画（头像 / 图标注册表，经 slot 注入）。
export {
  buildDepartmentTree,
  departmentChainReaches,
  departmentPath,
} from "./org/department-tree";
export { buildOrgIndex, buildOrgReportsToOptions } from "./org/org-index-model";
export type { OrgIndexGroup, OrgIndexRow } from "./org/org-index-model";
export { resolveOrgReportTo } from "./org/reporting";
export {
  isValidOrgDepartmentDrop,
  isValidOrgDrop,
  resolveOrgDrop,
} from "./org/org-drop";
export type {
  OrgDragSubject,
  OrgDropContext,
  OrgDropTarget,
} from "./org/org-drop";
export {
  ProjectHeaderActions,
  ProjectHeaderContextMenu,
} from "./project/project-header-actions";
export type {
  ProjectHeaderActionsProps,
  ProjectHeaderMember,
} from "./project/project-header-actions";
export { ProjectCreateDialog } from "./project/project-create-dialog";
export { ProjectDeleteDialog } from "./project/project-delete-dialog";
export { ProjectSettingsDialog } from "./project/project-settings-dialog";
// 身份区与字形选择器：两个弹窗共用那一份，宿主也可能要单独摆（新建向导之类）。
export type {
  DirectoryFailure,
  DirectoryFailureKind,
  ListDirOutcome,
  MkdirOutcome,
  PickerMachine,
  ProjectCandidateView,
  ProjectCreatePorts,
  ProjectDeletePorts,
  ProjectFieldValues,
  ProjectFsPort,
  ProjectHostingAction,
  ProjectHostingMachineView,
  ProjectHostingOutcome,
  ProjectHostingPort,
  ProjectHostingRemote,
  ProjectHostingSync,
  ProjectHostingUsageView,
  ProjectHostingView,
  ProjectMachineView,
  ProjectMemberView,
  ProjectSettingsPorts,
  ProjectSettingsView,
  ProjectWriteFailure,
  ProjectWriteOutcome,
} from "./project/ports";
export { isOrgSystemAgent } from "./org/types";
export type {
  OrgAgentModel,
  OrgDepartmentModel,
  OrgSelection,
} from "./org/types";
export { OrgAgentRow } from "./org/org-agent-row";
export { DepartmentMark } from "./org/department-mark";
export { OrgGroupHeader } from "./org/org-group-header";
export { LeaderMark } from "./org/leader-mark";
export { OrgInsertLine } from "./org/org-insert-line";
export { OrgPlacementField } from "./org/org-placement-field";
export type { OrgPlacement } from "./org/org-placement-field";
export { OrgToolList } from "./org/org-tool-list";
// 成员「执行」栏与部门「成员默认引擎」（规格 2026-11-25「成员与部门」）：引擎卡与选择弹层、
// 「在哪跑」约束、「现在能跑在」、技能授权芯片。取数与写入都归宿主。
export {
  OrgEngineField,
  orgRuntimeLabel,
  resolveOrgEngineCard,
} from "./org/org-engine-field";
export type {
  OrgEngineFollow,
  OrgEngineProfileOption,
} from "./org/org-engine-field";
// 引擎卡下沿的「模型」「力度」两行（规格 2026-12-10「成员的模型与思考力度」）。
export { OrgMemberModelStrip } from "./org/org-member-model-strip";
export type {
  OrgMemberModelOverride,
  OrgMemberModelProfile,
  OrgMemberModelStripProps,
} from "./org/org-member-model-strip";
export { OrgExecConstraintField } from "./org/org-exec-constraint-field";
export type { OrgExecConstraint } from "./org/org-exec-constraint-field";
export { OrgMemberAvailability } from "./org/org-member-availability";
export type { OrgAvailabilityState } from "./org/org-member-availability";
export { OrgSkillGrants, buildOrgSkillChips } from "./org/org-skill-grants";

// 主题:三态 + 存储端口 + 切换按钮。两个宿主原本各写一份,而 `.dark` 变体本来就
// 由本包的 tokens.css 定义 —— 契约在包里、实现在宿主的倒挂到此为止。
export { ThemeProvider, ThemeToggle, useTheme } from "./theme";
export type { AppTheme, AppThemePreference } from "./theme";
// 图标词表:key 是持久化的 avatar_icon 列值,两个宿主必须同一份;
// `iconNode` 把 key 解成画好的节点,两端不再各写一份(选择器仍是宿主各画各的)。
export {
  ICON_VOCABULARY,
  hasIcon,
  iconForKey,
  iconList,
  iconMeta,
  iconNode,
  iconsByCategory,
  searchIcons,
} from "./org/icon-registry";
// 预设头像：64 张贴纸 webp 的注册表（key 为持久化值 `preset:<group>-<name>`）。
export {
  isPresetKey,
  presetForKey,
  presetsByGroup,
  searchPresets,
} from "./presets/preset-registry";
export type { PresetAvatar, PresetGroup } from "./presets/preset-registry";
// 相对时间:同一套 60 秒 / 60 分 / 24 小时阶梯的三种输出形态。
export {
  formatCompactRelativeTime,
  formatIntlRelativeTime,
  formatRelativeTime,
} from "./lib/relative-time";
export { computeContextUsage } from "./composer/context-usage";
/**
 * 看板一族：宿主中立的呈现件 + 8 档色调表。桌面端与 agentre-server 的 /issues
 * 画的是同一块板，取数与拖拽手势各自留在宿主。
 */
export { IssueBoard } from "./board/issue-board";
// 取值域只有一份，与 `IssueTone` 同一个文件：两处各写一份 8 档的话，谁跟
// issue_entity 的 allowedTones 对齐是碰运气。
export { BOARD_STAGES } from "./board/types";
export type {
  BoardCardProject,
  BoardCardView,
  BoardColumnView,
  BoardDragBindings,
  BoardEmptyScope,
  BoardLinkedSession,
  BoardStage,
  BoardViewModel,
  IssueTone,
} from "./board/types";
// 看板的**查询面**：范围选择器、六条筛选、任务表单壳与标签管理。取数、拖拽手势与
// 执行归属的三颗 pill 实现都留在宿主，包只发意图、只画同一形状。
export { ProjectScopePicker } from "./board/project-scope-picker";
export {
  buildScopeRows,
  filterScopeRows,
  splitMatch,
} from "./board/scope-tree";
export type { ScopeRow } from "./board/scope-tree";
export { BoardFilterBar } from "./board/board-filter-bar";
export { activeConditions } from "./board/query-conditions";
export { TaskFormShell } from "./board/task-form";
export type { BoardAgentOption, ExecPillContext } from "./board/exec-ports";
// 执行段的引擎配置与设备两颗：呈现在包里，候选（引擎配置清单、派发结果）由宿主算好递进来。
export { BoardEnginePill } from "./board/board-engine-pill";
export type {
  BoardEngineOption,
  BoardEnginePillProps,
} from "./board/board-engine-pill";
export { BoardDevicePill } from "./board/board-device-pill";
export type {
  BoardDeviceOption,
  BoardDevicePillProps,
} from "./board/board-device-pill";
export { initialTaskFormValue } from "./board/use-task-form";
export { LabelManagerPanel } from "./board/label-manager";
export { ALL_PROJECTS_SCOPE, EMPTY_BOARD_QUERY } from "./board/query-types";
export type {
  BoardQuery,
  LabelMutation,
  LabelUsageView,
  ProjectScope,
  ScopeProjectNode,
  TaskFormValue,
  TimeRange,
} from "./board/query-types";

// ── agentred 接入引导 ─────────────────────────────────────────────────
// 桌面端与 agentre-server 的引导渲染同一份实现：命令是唯一的一份，两段正文与外壳
// 归包，各自宿主的配对表单 / 设备码输入 / 路由留在宿主，经 props 与插槽接进来。
export {
  AGENTRED_RELEASES_URL,
  agentredLoginCommand,
  agentredPairCommand,
} from "./onboarding/agentred-commands";
export type {
  AgentredInstallMethod,
  AgentredRunMode,
  AgentredTargetOS,
} from "./onboarding/agentred-commands";
export { CommandCard } from "./onboarding/command-card";
export { GuideStepRail } from "./onboarding/guide-step-rail";
export type { GuideStep } from "./onboarding/guide-step-rail";
export {
  AgentredInstallDocsLink,
  AgentredInstallSection,
} from "./onboarding/agentred-install-section";
export { AgentredServiceSection } from "./onboarding/agentred-service-section";

// ── Agent 记忆 ────────────────────────────────────────────────────────
// 记忆页的行、分组、预算条与就地编辑表单；对话里的记忆卡片复用同一份编辑表单。
// 写入经 props 回到宿主（桌面端接 Wails、控制台接 HTTP），包不认识任何传输。
export { MemoryBudgetMeter } from "./memory/memory-budget-meter";
export { MemoryEditForm } from "./memory/memory-edit-form";
export { MemoryEntryGroups } from "./memory/memory-entry-groups";
export { MemoryEntryRow } from "./memory/memory-entry-row";
export { MemoryRow } from "./memory/memory-row";
export { formatMemoryDate } from "./memory/format";
export type {
  MemoryDraft,
  MemoryEntryGroupsProps,
  MemoryEntryView,
  MemoryMoveTarget,
  MemoryOwnerKind,
  MemoryOwnerRef,
  MemoryRowAction,
  MemoryRowProps,
  MemoryWriteResult,
} from "./memory/types";

// ── 审阅模块 ──────────────────────────────────────────────────────────
// 桌面端与网页端共用的审阅列表、详情页（概览时间线 + 文件 diff）、
// 新建对话框、提交意见浮层/底栏、附件、@ 提及、agent 活动与纯派生模块。
export {
  ActionNotice,
  AttachmentComposer,
  AttachmentList,
  AttachmentPortsContext,
  AttachmentInlineDetail,
  AttachmentSection,
  BranchPair,
  ChatReviewMessage,
  ChecklistLeadIcon,
  CommentCard,
  CommentEditor,
  CompactChecklistList,
  HostChip,
  MAX_ATTACHMENT_BYTES,
  MAX_COMMENT_ATTACHMENTS,
  MAX_LINE_COMMENTABLE_BYTES,
  MentionContext,
  MentionText,
  MergeButton,
  NewReviewDialog,
  PersonAvatar,
  PersonChip,
  QueuedBadge,
  REVIEW_STATUSES,
  ReviewConversation,
  ReviewDetailPage,
  ReviewFiles,
  ReviewListPage,
  ReviewOverview,
  ReviewSidePanel,
  ReviewTaskPill,
  ReviewViewerContext,
  SingleFileReview,
  StatusBadge,
  StatusIcon,
  SubmitActions,
  SubmitBottom,
  SubmitForm,
  TaskChip,
  ThreadCard,
  WithdrawContext,
  WorkMark,
  WorkRow,
  anchorTargetName,
  authorWork,
  buildTimeline,
  checklistCounts,
  classifyDeliverableKind,
  collectWorkConversations,
  deriveWork,
  effectiveChecklistMark,
  fileIconFor,
  formatFileSize,
  hasConversationNeedsMeReview,
  isImageAttachment,
  isQueued,
  isThreadCollapsed,
  needsMe,
  parseReviewMessage,
  parseUpstreamReason,
  personName,
  reviewsForConversation,
  samePerson,
  useAnchorLabel,
  useHostLabel,
  useMentionPicker,
  useMerge,
  usePortsData,
  useRangeLabel,
  useReady,
  useSubmitState,
  useSubmitVariant,
  useThreadUi,
  useWorkText,
} from "./review";
export type {
  ActionResult,
  AgentWork,
  ArrangeReviewState,
  Attachment,
  AttachmentComposerProps,
  AttachmentPorts,
  AttachmentUnavailableReason,
  ChatReviewMessageProps,
  ChecklistEvidence,
  ChecklistItem,
  ChecklistMark,
  Commit,
  ConversationProps,
  CreateReviewResult,
  DeliverableAttachment,
  DeliverableSummary,
  DeliverablesResult,
  DeliveryResult,
  DeliveryState,
  DiffRange,
  FilesResult,
  HostUnavailableReason,
  LiveSessionState,
  LiveSessionsMap,
  MentionScope,
  MergeMethod,
  MergeRefusal,
  MergeResult,
  MergeState,
  NewReviewDialogProps,
  NewReviewInput,
  ParsedReviewMessage,
  Person,
  ProjectBranchesResult,
  ReadyState,
  ReviewAgent,
  ReviewDetail,
  ReviewDetailPageProps,
  ReviewFileChange,
  ReviewFilesSlotProps,
  ReviewHost,
  ReviewListFilters,
  ReviewListPageProps,
  ReviewMessageKind,
  ReviewNav,
  ReviewOrigin,
  ReviewOverviewProps,
  ReviewPorts,
  ReviewProject,
  ReviewSideFocusTarget,
  ReviewSidePanelProps,
  ReviewStatus,
  ReviewSummary,
  ReviewTaskLink,
  ReviewTaskOption,
  ReviewThread,
  Round,
  SingleFileReviewProps,
  SubmitState,
  ThreadAnchor,
  ThreadMessage,
  ThreadUi,
  TimelineEvent,
  TimelineItem,
  UpstreamErrorCode,
  UpstreamResult,
  WithdrawResult,
} from "./review";

// ── 自动化 ────────────────────────────────────────────────────────────
// 桌面端与网页控制台共用的自动化页外壳、设置编辑器、区块卡与视图契约；数据读写与导航
// 由宿主通过 props / ports 注入，设置编辑器经 renderSettings 插槽挂入。
export { AutomationPage } from "./automation/automation-page";
export { AutomationEditor } from "./automation/automation-editor";
export { AutomationSectionCard } from "./automation/section-card";
export type { AutomationSectionCardProps } from "./automation/section-card";
export {
  formatAutomationClock,
  formatAutomationDuration,
  formatAutomationTriggerSummary,
} from "./automation/format";
export {
  AUTOMATION_RUN_STATUSES,
  AUTOMATION_TRIGGERS,
} from "./automation/types";
export { AUTOMATION_TIMEZONES } from "./automation/editor-types";
export type {
  AutomationDraft,
  AutomationDryRunItem,
  AutomationDryRunPort,
  AutomationDryRunResult,
  AutomationEditorField,
  AutomationEditorProps,
  AutomationEnvRow,
  AutomationFieldErrors,
  AutomationInterpreterOption,
  AutomationScheduleDraft,
  AutomationSourceDraft,
  AutomationWebhookPort,
  AutomationWebhookStatus,
} from "./automation/editor-types";
export type {
  AutomationAgentIdentity,
  AutomationDiscardConfirm,
  AutomationExecDeviceView,
  AutomationLastRunView,
  AutomationLoadError,
  AutomationLoadState,
  AutomationPageProps,
  AutomationRunItemView,
  AutomationRunSessionView,
  AutomationRunStatus,
  AutomationRunsState,
  AutomationRunView,
  AutomationScheduleView,
  AutomationSourceSummary,
  AutomationTab,
  AutomationTrigger,
  AutomationView,
} from "./automation/types";

// ── 两层隔离框（插件页面与网页应用）────────────────────────────────────
// 外层与内层均以 sandbox="allow-scripts allow-forms" 与严格 CSP 隔离，
// 经 MCP Apps (2026-01-26) JSON-RPC 2.0 协议与宿主通信。
export { SandboxFrame } from "./sandbox/sandbox-frame";
export { OpenLinkConfirmDialog } from "./sandbox/open-link-confirm-dialog";
export type { OpenLinkConfirmDialogProps } from "./sandbox/open-link-confirm-dialog";
export type {
  SandboxFrameHandle,
  SandboxFrameProps,
} from "./sandbox/sandbox-frame";
export {
  buildFrameHtml,
  buildInnerCsp,
  buildOuterCsp,
  SANDBOX_ATTRIBUTES,
  validateAllowedDomains,
} from "./sandbox/frame-html";
export type {
  BuildFrameHtmlOptions,
  BuiltFrameHtml,
} from "./sandbox/frame-html";
export {
  buildHostContextChangedNotification,
  buildJsonRpcError,
  buildJsonRpcResult,
  buildResourceTeardownRequest,
  buildToolInputNotification,
  buildToolResultNotification,
  isAllowedMessageSource,
  MAX_SANDBOX_ERROR_LENGTH,
  MAX_SANDBOX_FRAME_HEIGHT,
  MAX_SANDBOX_MESSAGE_LENGTH,
  MAX_SANDBOX_TOOL_ARGS_BYTES,
  MAX_SANDBOX_TOOL_NAME_LENGTH,
  MAX_SANDBOX_URL_LENGTH,
  MCP_APPS_PROTOCOL_VERSION,
  MIN_SANDBOX_FRAME_HEIGHT,
  parseAllowedLinkUrl,
  parseFrameMessage,
} from "./sandbox/protocol";
export type {
  HostContextChangedOptions,
  McpUiDisplayMode,
  ParsedFrameMessage,
  SandboxErrorEvent,
  SandboxErrorPhase,
  SandboxRpcId,
  SandboxToolCallRequest,
  SandboxToolCallResult,
} from "./sandbox/protocol";
export {
  buildHostStyleVariables,
  buildThemeStyle,
  defaultSandboxTheme,
  normalizeSandboxTheme,
  readHostTheme,
  SANDBOX_THEME_TOKENS,
} from "./sandbox/theme";
export type {
  SandboxColorScheme,
  SandboxTheme,
  SandboxThemeToken,
} from "./sandbox/theme";
// 插件页与市场共享视图：两端共用同一份列表、四页签详情、市场浏览与弹窗；
// 宿主数据、路由与跨设备操作均经 PluginsPort 注入。
export { PluginsView } from "./plugins/plugins-view";
export type { PluginsViewProps } from "./plugins/plugins-view";
export { MemberPluginsBlock } from "./plugins/member-plugins-block";
export type {
  MemberPluginsBlockProps,
  MemberPluginsPort,
} from "./plugins/member-plugins-block";
export { PluginDetail } from "./plugins/plugin-detail";
export type { PluginDetailProps } from "./plugins/plugin-detail";
export { AddPluginDialog } from "./plugins/add-plugin-dialog";
export type { AddPluginDialogProps } from "./plugins/add-plugin-dialog";
export { PluginSecretDialog } from "./plugins/plugin-secret-dialog";
export type { PluginSecretDialogProps } from "./plugins/plugin-secret-dialog";
export { UpdatePluginDiffDialog } from "./plugins/update-plugin-diff-dialog";
export type { UpdatePluginDiffDialogProps } from "./plugins/update-plugin-diff-dialog";
export { PluginBindDialog } from "./plugins/plugin-bind-dialog";
export type { PluginBindDialogProps } from "./plugins/plugin-bind-dialog";
export { PluginLogDialog } from "./plugins/plugin-log-dialog";
export type { PluginLogDialogProps } from "./plugins/plugin-log-dialog";
export { UninstallPluginDialog } from "./plugins/uninstall-plugin-dialog";
export type { UninstallPluginDialogProps } from "./plugins/uninstall-plugin-dialog";
export {
  PLUGIN_ERROR_CODES,
  PluginErrorText,
  extractErrorInfo,
  formatPluginErrorText,
  resolvePluginError,
} from "./plugins/error-text";
export type {
  FormatPluginErrorOptions,
  PluginErrorCode,
  PluginErrorSubject,
  PluginErrorTextProps,
  PluginErrorTranslate,
  ResolvePluginErrorInput,
  ResolvedPluginError,
} from "./plugins/error-text";
export { PluginIcon as PluginAvatar } from "./plugins/plugin-icon";
export type { PluginIconProps as PluginAvatarProps } from "./plugins/plugin-icon";
export {
  hasPluginGrantsTab,
  hasPluginLinkTab,
  hasPluginToolsTab,
  isRemoteOnlyPlugin,
  isUIOnlyPlugin,
  requiresDevicePlacement,
} from "./plugins/types";
export type {
  AddPluginInput,
  MarketCatalogItemView,
  MarketCatalogResult,
  MarketItemKind,
  MarketSourceView,
  PluginAgentOption,
  PluginBindStartResult,
  PluginBindState,
  PluginBindStatusResult,
  PluginBoundPersonView,
  PluginCallbackCapability,
  PluginConfigFieldSpec,
  PluginConfigFieldType,
  PluginConfigHeaderSpec,
  PluginDeviceOption,
  PluginDeviceStateView,
  PluginDeviceStatus,
  PluginEventKind,
  PluginInspectPreview,
  PluginInstallMarketInput,
  PluginLinkView,
  PluginManifestUIView,
  PluginManifestView,
  PluginOAuthStartResult,
  PluginOriginView,
  PluginPatchInput,
  PluginPlacementMode,
  PluginPlacementView,
  PluginServerSummary,
  PluginSourceType,
  PluginTakeoverView,
  PluginToolMode,
  PluginToolView,
  PluginUIClaimView,
  PluginUpdateAvailableView,
  PluginUpdateDiffChange,
  PluginView,
  PluginsPort,
  PluginsSelection,
} from "./plugins/types";
export { MarketView } from "./market/market-view";
export type { MarketViewProps } from "./market/market-view";
export { MarketSourcesDialog } from "./market/market-sources-dialog";
export type { MarketSourcesDialogProps } from "./market/market-sources-dialog";
export { MarketInstallConfirmDialog } from "./market/market-install-confirm-dialog";
export type { MarketInstallConfirmDialogProps } from "./market/market-install-confirm-dialog";

// ── 界面插件：宿主实现 TranscriptPorts 的 surfaces 与 surfaceReplies，并在自己的虚拟列表里用
// useKeepMountedRows ──
export { SurfaceRegistry } from "./surfaces/registry";
export type {
  SurfaceClaim,
  SurfacePlacement,
  SurfacePluginEntry,
  SurfacePluginInput,
} from "./surfaces/registry";
export { identifySurfaces, surfaceContentId } from "./surfaces/identity";
export type { IdentifiedSegment, SurfaceIdentity } from "./surfaces/identity";
export { useKeepMountedRows } from "./surfaces/keep-mounted";
export { MAX_SURFACE_VALUES_BYTES, SURFACE_ACTIONS } from "./surfaces/protocol";
export {
  LOCAL_DRAFT_STORAGE_PREFIX,
  MAX_LOCAL_DRAFTS,
  createLocalDraftStore,
} from "./surfaces/local-draft-store";
export type {
  LocalDraftStore,
  LocalDraftStoreOptions,
  SaveLocalDraftOptions,
} from "./surfaces/local-draft-store";
export {
  SURFACE_DRAFT_PREFIX,
  clearSurfaceDraftsByScope,
  createSurfaceDraftsPort,
  formatSurfaceDraftKey,
  surfaceDraftScopePrefix,
} from "./surfaces/surface-drafts";
export type { CreateSurfaceDraftsPortOptions } from "./surfaces/surface-drafts";
export {
  isSurfaceAction,
  normalizeSurfacePlugins,
} from "./surfaces/normalize-plugin";
export type {
  NormalizeSurfacePluginOptions,
  SurfacePluginRow,
  SurfacePluginRowAsset,
  SurfacePluginRowClaim,
} from "./surfaces/normalize-plugin";
export { createSurfaceRegistrySource } from "./surfaces/registry-source";
export type {
  CreateSurfaceRegistrySourceOptions,
  DisposableSurfaceRegistrySource,
} from "./surfaces/registry-source";
export type {
  OpenSurfaceCallInput,
  SendSurfaceReplyInput,
  SurfaceDraftsPort,
  SurfacePlugin,
  SurfaceRegistrySource,
  SurfaceRepliesPort,
  SurfacesPort,
} from "./surfaces/port";
export type { SurfaceReply } from "./surfaces/history";
export { SURFACE_CALL_ERROR_KEYS } from "./surfaces/protocol";
export {
  SurfaceCallSendError,
  createSurfaceCallErrors,
  surfaceCallErrorKind,
} from "./surfaces/call-errors";
export type { SurfaceCallErrors } from "./surfaces/call-errors";
export type {
  SurfaceAction,
  SurfaceCallEnd,
  SurfaceCallErrorKind,
  SurfaceCallMessage,
  SurfaceRefusal,
  SurfaceValues,
} from "./surfaces/protocol";
export type {
  SurfaceCallHandle,
  SurfaceCallLimits,
} from "./surfaces/surface-frame";

// 应用页共享视图：两端共用列表、三页签详情、agent 授权弹窗、分享窗口与目录登记/删除确认；
// 宿主数据、页面内嵌/新标签页渲染及跨设备操作均经 AppsPort 与 renderApp 注入。
export { AppsView } from "./apps/apps-view";
export type { AppsViewProps } from "./apps/apps-view";
export { AppDetail } from "./apps/app-detail";
export type { AppDetailProps, AppDetailTab } from "./apps/app-detail";
export { AgentAccessDialog } from "./apps/agent-access-dialog";
export type { AgentAccessDialogProps } from "./apps/agent-access-dialog";
export { ShareDialog } from "./apps/share-dialog";
export type { ShareDialogProps } from "./apps/share-dialog";
export { AddDirectoryAppDialog } from "./apps/add-directory-app-dialog";
export type { AddDirectoryAppDialogProps } from "./apps/add-directory-app-dialog";
export { DeleteAppDialog } from "./apps/delete-app-dialog";
export type { DeleteAppDialogProps } from "./apps/delete-app-dialog";
export { AppSecretDialog } from "./apps/app-secret-dialog";
export type { AppSecretDialogProps } from "./apps/app-secret-dialog";
export { decodeProgramAppId, encodeProgramAppId } from "./apps/program-app-id";
export {
  APP_PANEL_PERMISSIONS,
  appOriginFromDevice,
  awaitsAgentAccess,
  effectiveAppStatus,
  isCrashLoopStopped,
  isDirectoryApp,
  isMarketManagedApp,
  isShareExpired,
  requiresShareVisitorAck,
} from "./apps/types";
export type {
  AppAgentAccessView,
  AppAgentOption,
  AppControlAction,
  AppEffectiveStatus,
  AppKind,
  AppOriginView,
  AppPanelPermission,
  AppPanelView,
  AppRegisterDirectoryInput,
  AppRuntimeState,
  AppShareExpiry,
  AppShareUnavailableReason,
  AppShareUpdateInput,
  AppShareView,
  AppSourceKind,
  AppStartedSessionView,
  AppUpdateInput,
  AppView,
  AppsPort,
} from "./apps/types";

// 用量页共享视图：Token、账单、单价三个视图与它们的时间控件，热力图与堆叠柱状图；取数、保存与
// 更新通知由宿主经 UsageDataPort / BillPort / PricePort 注入。控制台的会话热力图也用这里的 Heatmap。
export { UsagePage, type UsageAccount } from "./usage/usage-page";
export { UsageNotEnabledNotice } from "./usage/card";
export { USAGE_POLL_MS, whileVisible } from "./usage/while-visible";
export { TokenUsageView, UsageRangePicker } from "./usage/token-usage-view";
export type { HostState } from "./lib/host-state";
export { useTokenUsage, type TokenUsageState } from "./usage/use-token-usage";
export { BillMonthPicker, BillView } from "./usage/bill-view";
export { useBill, type BillState } from "./usage/use-bill";
export { PriceView } from "./usage/price-view";
export { usePrices, type PricesState } from "./usage/use-prices";
export {
  Heatmap,
  HEATMAP_DESKTOP_WEEKS,
  HEATMAP_MOBILE_WEEKS,
  HEATMAP_TOUCH_WEEKS,
  heatmapColumnsFor,
  HeatmapLegend,
  type HeatmapProps,
  heatmapWidthPx,
  useHeatmapWeeks,
} from "./usage/heatmap";
export type { HeatDay } from "./usage/heat-grid";
export { formatMoney, formatUsage } from "./usage/format";
export type {
  BillDay,
  BillGroup,
  BillPort,
  BillRow,
  CostRankRow,
  ModelPrice,
  PriceCell,
  PriceFocus,
  PriceGroup,
  PriceList,
  PricePort,
  PriceProblem,
  PriceReason,
  PriceRow,
  PriceSaveRequest,
  PriceSaveResult,
  PriceSource,
  PriceTarget,
  SeriesPreview,
  UsageBill,
  UsageDataPort,
  UsageDay,
  UsageDevice,
  UsageLiveSource,
  UsageMetric,
  UsageMoney,
  UsageNotEnabled,
  UsageOverview,
  UsageProvider,
  UsageRange,
  UsageRankIdentity,
  UsageRankRow,
  UsageTokens,
} from "./usage/types";

export {
  AgentPickerChip,
  ComposerOptionsButton,
  NewSessionDeviceChip,
  NewSessionDeviceProblem,
  ProjectPickerChip,
  RecentComboChips,
  loadRecentCombos,
  recordRecentCombo,
  resolveInitialSelection,
  visibleRecentCombos,
} from "./new-conversation/index";
export type {
  NewConversationAgent,
  NewConversationProject,
  RecentCombo,
} from "./new-conversation/index";
export { AttentionQueue, attentionCount } from "./attention-queue/index";
export type {
  AttentionDetail,
  AttentionItem,
  AttentionOutcome,
  AttentionQuestion,
  AttentionQueueProps,
} from "./attention-queue/index";
// 对话右侧的工具窗骨架：图标条、槽位、布局记忆。
export {
  DEFAULT_DIVIDER_RATIOS,
  DEFAULT_RIGHT_WIDTH,
  DIVIDER_LIMITS,
  MIN_FLOAT_SIZE,
  RIGHT_WIDTH_LIMITS,
  TOOL_WINDOW_MODES,
  ToolWindowLayout,
  ToolWindowTitleBarSlot,
  createToolWindowLayoutStore,
  fitRightWidth,
  resolvePresentation,
  rightWidthCss,
  selectIsToolWindowShown,
  selectRegionState,
  useToolWindowFrameKeys,
  useToolWindowLayoutStore,
} from "./tool-window/index";
export type {
  FloatRect,
  FocusedToolWindowAction,
  SlotId,
  ToolWindowDefinition,
  ToolWindowIcon,
  ToolWindowLayoutDefaults,
  ToolWindowLayoutProps,
  ToolWindowLayoutState,
  ToolWindowLayoutStore,
  ToolWindowLayoutStoreOptions,
  ToolWindowMode,
  ToolWindowRegion,
  ToolWindowScope,
  ToolWindowShortcuts,
} from "./tool-window/index";
export {
  ChangesPanel,
  CONTEXT_MENU_PARTS,
  DROPDOWN_MENU_PARTS,
  DirectoryPanel,
  DirectorySearchPanel,
  DirectoryView,
  FileTypeIcon,
  GIT_STATUS_META,
  GitStatusBar,
  GitView,
  INACTIVE_DIRECTORY_SEARCH,
  PanelError,
  PanelNotice,
  PanelSkeleton,
  RowMenu,
  SidebarList,
  SidebarRow,
  classifyFileType,
  collapseDirChain,
  countSubtreeChanges,
  createWorkspaceError,
  deriveGitRows,
  deriveGitTree,
  gitStatusLabel,
  indentStyle,
  useDirectorySearch,
  useSidebarListRow,
  useWorkRoots,
  useWorkspaceGitChanges,
  useWorkspaceGitState,
  workspaceFailureKind,
  workspaceFailureUserMessage,
} from "./workspace/index";
export type {
  ChainEntry,
  ChainResult,
  Change,
  ChangesPanelProps,
  DirectoryPanelProps,
  DirectorySearch,
  DirectorySearchState,
  DirectoryViewProps,
  FileTypeIconProps,
  FileTypeMeta,
  FileTypeTone,
  GitChangesState,
  GitRow,
  GitStatusBarProps,
  GitStatusMeta,
  GitTreeDir,
  GitTreeLevel,
  GitViewProps,
  RowMenuModel,
  RowMenuParts,
  SearchHit,
  SidebarRowActions,
  SidebarRowProps,
  UseWorkspaceGitChangesParams,
  UseWorkspaceGitStateParams,
  WorkRootItem,
  WorkRootsSnapshot,
  WorkRootsSource,
  WorkspaceChange,
  WorkspaceChangesView,
  WorkspaceEntry,
  WorkspaceFailure,
  WorkspaceFailureKind,
  WorkspaceGitChanges,
  WorkspaceGitChangesResult,
  WorkspaceGitState,
  WorkspaceListDirResult,
  WorkspaceOpenAction,
  WorkspacePort,
  WorkspacePreviewSourceMode,
  WorkspaceRowFileActions,
  WorkspaceSearchFilesResult,
  WorkspaceSearchHit,
} from "./workspace/index";
export {
  OutlinePanel,
  OutlineView,
  RelationsPanel,
  SessionInfoPanel,
  deriveOutline,
  formatDuration,
  useRelations,
  useVisibleMessageId,
} from "./session-windows/index";
export type {
  OutlineItem,
  OutlineMessageBlockInput,
  OutlineMessageInput,
  OutlinePanelProps,
  OutlineSource,
  OutlineViewProps,
  RelationDispatchedByItem,
  RelationDispatchedItem,
  RelationGroupKey,
  RelationGroupState,
  RelationLinkedTask,
  RelationSharingItem,
  RelationTaskCandidate,
  RelationsPanelProps,
  RelationsPort,
  RelationsState,
  SessionInfoAgent,
  SessionInfoContextUsage,
  SessionInfoLocation,
  SessionInfoPanelProps,
  SessionInfoView,
  SessionUsageTotals,
  UseRelationsParams,
} from "./session-windows/index";
export {
  SessionTerminalWindow,
  TerminalMobileKeybar,
  applyCtrlModifier,
  wrapTransportWithCtrl,
} from "./session-terminal/index";
export type {
  SessionTerminalRootOption,
  SessionTerminalTab,
  SessionTerminalUnavailable,
  SessionTerminalUnavailableReason,
  SessionTerminalWindowProps,
  SessionTerminalsPort,
  SessionTerminalsSnapshot,
  TerminalMobileKeybarProps,
} from "./session-terminal/index";
export {
  EMPTY_SESSION_PREVIEW,
  WEB_PREVIEW_LOAD_TIMEOUT_MS,
  WebPreviewWindow,
  activatePreview,
  backPreview,
  closePreviewTab,
  currentPreviewUrl,
  navigatePreview,
  openPreviewUrl,
  reloadPreview,
  selectActivePreviewTab,
  syncPreviewPorts,
} from "./web-preview/index";
export type {
  LocalPageEntry,
  LocalPageFailureKind,
  LocalPageForwardFailureKind,
  LocalPageResolveResult,
  LocalPagesPort,
  PreviewTab,
  SessionPreview,
  WebPreviewWindowProps,
} from "./web-preview/index";
export {
  AppAddressError,
  AppFrame,
  AppPanel,
  AppPanelAddButton,
  AppPanelPicker,
  PROGRAM_APP_IFRAME_SANDBOX,
  appPanelKey,
  appPanelWindowId,
  createAppPanels,
  useAppPanelWindows,
  useAppPanelsState,
} from "./app-panels/index";
export type {
  AppFramePort,
  AppFrameProps,
  AppOpenResult,
  AppPanelDevice,
  AppPanelEntry,
  AppPanelProps,
  AppPanels,
  AppPanelsPort,
  AppPanelsState,
} from "./app-panels/index";
export { ToolWindowScreen, ToolWindowSheet } from "./tool-window/sheet/index";
export type {
  ToolWindowScreenProps,
  ToolWindowSheetApp,
  ToolWindowSheetProps,
} from "./tool-window/sheet/index";
export { EmbeddedPage } from "./embedded-page/index";
export type { EmbeddedPageProps } from "./embedded-page/index";
export {
  KeepAlive,
  KeepAliveProvider,
  renderToolWindowContent,
} from "./tool-window/keep-alive/index";
