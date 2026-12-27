export interface SessionInfoAgent {
  name: string;
  color?: string;
  iconKey?: string;
  avatarDataUrl?: string;
}

export interface SessionInfoContextUsage {
  used: number;
  max: number;
}

export interface SessionUsageTotals {
  input: number;
  output: number;
  cacheHits: number;
}

export interface SessionInfoLocation {
  name: string;
  isWorktree?: boolean;
  otherWorktrees?: number;
}

/**
 * 会话信息窗要显示的数据（宿主无关）。某项缺失 / 为 null 时整行不显示。
 * 引擎配置名由宿主查好传入；「复制启动命令」是可选回调。
 */
export interface SessionInfoView {
  agent?: SessionInfoAgent | null;
  engineProfileName?: string | null;
  deviceLabel?: string | null;
  modelLabel?: string | null;
  reasoningEffort?: string | null;
  permissionMode?: string | null;
  contextUsage?: SessionInfoContextUsage | null;
  usage?: SessionUsageTotals | null;
  /** 每层为 [层标题, 条目…]；传 undefined/null 不显示该行，传 [] 显示「无」。 */
  carriedMemory?: ReadonlyArray<readonly string[]> | null;
  location?: SessionInfoLocation | null;
  /** 会话创建时间（毫秒时间戳）；<= 0 或缺失时不显示。 */
  createdAt?: number | null;
  /** 轮数 = 用户消息数；与 createdAt 同行显示。 */
  turns?: number | null;
  cliSessionId?: string | null;
  /** 可选回调：传入时显示「复制启动命令」按钮。 */
  onCopyLaunchCommand?: () => void;
}
