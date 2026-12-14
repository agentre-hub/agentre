import type {
  BoardAgentOption,
  DevicePort,
  EngineProfilePort,
  ModelTargetPort,
} from "../board/exec-ports";
import type { ScopeProjectNode } from "../board/query-types";
import type { PermissionMode } from "../permission-mode";
import type { AutomationExecDeviceView, AutomationLoadError } from "./types";

/** 内置常用 IANA 时区列表；草稿中的自定义时区也会自动并入下拉选项。 */
export const AUTOMATION_TIMEZONES = [
  "Asia/Shanghai",
  "UTC",
  "America/New_York",
  "Europe/London",
  "Asia/Tokyo",
] as const;

/** 数据源脚本的一行环境变量。 */
export interface AutomationEnvRow {
  key: string;
  value: string;
  secret: boolean;
  /** 执行设备上缺少该密钥的值（例如切换执行设备后）。 */
  missing?: boolean;
  /** 密钥在执行设备上是否已有值（预留字段；非执行设备上不可知时留空）。 */
  hasValue?: boolean;
}

/** 数据源脚本配置草稿。 */
export interface AutomationSourceDraft {
  enabled: boolean;
  interpreter: string;
  commandPath: string;
  script: string;
  env: AutomationEnvRow[];
}

/** 定时触发配置草稿。 */
export interface AutomationScheduleDraft {
  enabled: boolean;
  cron: string;
  timezone: string;
}

/** 自动化设置编辑器的纯数据草稿。 */
export interface AutomationDraft {
  name: string;
  /** 执行设备指纹；未登录或默认本机时可为空串。 */
  execDeviceFingerprint: string;
  schedule: AutomationScheduleDraft;
  webhookEnabled: boolean;
  /** 数据源脚本草稿；null 仅表示从未配置过数据源，开关关闭时保留内容并置 enabled=false。 */
  source: AutomationSourceDraft | null;
  projectId: number | null;
  agentId: number | null;
  engineProfileId: number | null;
  /** 会话运行设备指纹（空串 = 自动按派发规则选）。 */
  deviceFingerprint: string;
  /** 模型目标字符串（空串 = 跟随引擎配置）。 */
  modelTarget: string;
  /** 权限模式（空串 = 跟随引擎配置默认档）。 */
  permissionMode: string;
  prompt: string;
}

/** 编辑器按字段名映射的校验错误键。 */
export type AutomationEditorField =
  | "name"
  | "execDevice"
  | "cron"
  | "timezone"
  | "interpreter"
  | "commandPath"
  | "script"
  | "env"
  | "agent"
  | "permissionMode"
  | "prompt"
  | "form";

export type AutomationFieldErrors = Partial<
  Record<AutomationEditorField, string>
>;

/** 数据源脚本解释器候选项。 */
export interface AutomationInterpreterOption {
  key: string;
  path: string;
  installed: boolean;
}

/** Webhook 区块的五种状态。 */
export type AutomationWebhookStatus =
  | "logged_out"
  | "unsaved"
  | "loading"
  | "failed"
  | "ready";

/** Webhook 区块端口（由宿主接 server 接口）。 */
export interface AutomationWebhookPort {
  status: AutomationWebhookStatus;
  /** 未登录时的原因说明；未传时使用默认文案。 */
  loggedOutReason?: string;
  /** ready 态的完整 Webhook 地址。 */
  url?: string;
  /** ready 态是否已设置签名密钥（密文永不回传）。 */
  hasSecret?: boolean;
  /** failed 态的错误详情。 */
  error?: AutomationLoadError | null;
  /** failed 态重试回调。 */
  onRetry?: () => void;
  /** 重新生成地址（二次确认后触发）。 */
  onRegenerate?: () => void | Promise<void>;
  /** 设置或替换签名密钥。 */
  onSetSecret?: (secret: string) => void | Promise<void>;
  /** 清除签名密钥。 */
  onClearSecret?: () => void | Promise<void>;
  /** Webhook 写操作进行中。 */
  busy?: boolean;
}

/** 试运行产出的单条条目。 */
export interface AutomationDryRunItem {
  title: string;
  dedupeKey: string;
  /** true = 新条目，false = 已处理过（命中去重）。 */
  isNew: boolean;
}

/** 试运行结果。 */
export interface AutomationDryRunResult {
  ok: boolean;
  exitCode: number;
  durationMs: number;
  items: AutomationDryRunItem[];
  prompt: string;
  timedOut?: boolean;
  stderr?: string;
  stdout?: string;
  parseError?: string;
  error?: string;
}

/** 试运行端口（桌面端执行设备上可用；网页端或非执行设备上 available=false 并给出原因）。 */
export interface AutomationDryRunPort {
  available: boolean;
  unavailableReason?: string;
  running?: boolean;
  result?: AutomationDryRunResult | null;
  onRun: () => void | Promise<void>;
}

/** 共享自动化设置编辑器的 props / ports 契约。 */
export interface AutomationEditorProps {
  draft: AutomationDraft;
  onChange: (next: AutomationDraft) => void;
  onSave: () => void;
  saving?: boolean;
  busy?: boolean;
  errors?: AutomationFieldErrors;

  /** null 表示未登录，执行设备字段隐藏。 */
  execDevices: AutomationExecDeviceView[] | null;
  /** 定时 cron 表达式是否可解析（由宿主计算，包内不引入 cron 解析库）。默认 true。 */
  cronValid?: boolean;
  /** 可选自定义时区清单；不传时使用 AUTOMATION_TIMEZONES。 */
  timezones?: readonly string[];

  interpreters: AutomationInterpreterOption[];
  projects: ScopeProjectNode[];
  agentOptions: BoardAgentOption[];
  enginePort?: EngineProfilePort;
  devicePort?: DevicePort;
  modelTargetPort?: ModelTargetPort;

  /** 可选权限模式清单；不传时使用 PERMISSION_MODE_META_UI 的默认档位。 */
  permissionModes?: readonly PermissionMode[];
  /** 当前引擎配置默认权限模式（用于在「跟随引擎配置」选项里展示生效档名）。 */
  defaultPermissionMode?: PermissionMode;

  webhook: AutomationWebhookPort;
  dryRun: AutomationDryRunPort;
  /** 网页端传 false：密钥值不可见也不可编辑，但键名与密钥开关仍可编辑。默认 true。 */
  secretsEditable?: boolean;

  /** 下次定时触发时间（unix ms，0 表示无）。 */
  nextRunAt?: number;
  /** 数据源上次检查时间（unix ms，0 表示从未）。 */
  lastCheckedAt?: number;
  /** 当前时间戳（unix ms），用于相对时间格式化；测试可固定传入。 */
  now?: number;
}
