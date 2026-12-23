// Capability 是后端 runtime 暴露的能力名(string),前端按 set membership 查。
// 文字列对齐 internal/pkg/agentruntime/capability/capability.go 里的 const。
// 加新 cap 时,后端先加,前端这里同步即可(不强制 — Set.has(unknown) 也是 false)。
export type Capability =
  | "steer"
  | "cancel_steer"
  | "drain_steer"
  | "abort"
  | "stop_background_task"
  | "image_input"
  | "set_permission_mode"
  | "answer_user_ask"
  | "tool_permission_gate"
  | "fork_session"
  | "report_context_window"
  | "compact"
  | "goal"
  | "mcp_tools"
  | "skills"
  | "reasoning_effort"
  | "prompt_suggestion"
  | "generate_title"
  | "rename_session";

// PermissionModeMeta 镜像后端 capability.PermissionModeMeta:
//   - allowedModes: runtime 接受的 mode 集合(claudecode = 4 档, codex = 2 档,
//     builtin/remote = 空)
//   - defaultMode: runtime 默认 mode(未传时使用)
//   - switchableDuringTurn: 是否允许在 turn 中切换(codex = false)
//   - order: pill cycle 顺序(allowedModes 的一个排列)
export type PermissionModeMeta = {
  allowedModes: string[];
  defaultMode: string;
  switchableDuringTurn: boolean;
  order: string[];
};

// DeliveryMode / SteerState 镜像后端 agentruntime 的同名类型。
export type DeliveryMode = "insert" | "after_turn" | "now";
export type SteerState = "waiting_step" | "after_turn" | "sent";

// DeliveryProfile 镜像 ipc.DeliveryProfile：AI 还在跑时发的消息能用哪些送达方式。
// 按会话回答（同一个后端的不同会话可以不同）；modes 为空 = 运行中发不了。
export type DeliveryProfile = {
  modes: DeliveryMode[];
  // 没点名时用的那一种；modes 为空时是空串。
  defaultMode: DeliveryMode | "";
  // 「立即」不会中止正在跑的命令。
  nowKeepsCommands: boolean;
  // 插进当前轮、还没被读到的消息撤得回来。
  withdrawInserted: boolean;
  // 引擎会报告 AI 读到了哪一条。
  receipts: boolean;
  // 图片可以插进当前轮。
  imagesMidTurn: boolean;
};

/** 后端的答复整成 DeliveryProfile；没给（null）时交回 null，调用方按不知道处理。 */
export function toDeliveryProfile(
  raw:
    | (Partial<Omit<DeliveryProfile, "modes" | "defaultMode">> & {
        modes?: string[] | null;
      })
    | null
    | undefined,
): DeliveryProfile | null {
  if (!raw) return null;
  const modes = (raw.modes ?? []) as DeliveryMode[];
  return {
    modes,
    defaultMode:
      (["insert", "after_turn"] as const).find((m) => modes.includes(m)) ?? "",
    nowKeepsCommands: raw.nowKeepsCommands ?? false,
    withdrawInserted: raw.withdrawInserted ?? false,
    receipts: raw.receipts ?? false,
    imagesMidTurn: raw.imagesMidTurn ?? false,
  };
}

// Capabilities 是 useSessionCapabilities() 返回的不可变对象。
// 不直接暴露内部 Set 是为了:
//   1. 强类型化的 has(cap) 接口(未知 cap 字面量直接 TS 报错)
//   2. PermissionModeMeta 保持 readonly 引用,组件可以放心放 dep array
export class Capabilities {
  constructor(
    private readonly set: ReadonlySet<string>,
    public readonly permissionModeMeta: PermissionModeMeta,
    // null = 后端没说（还没问到）。
    public readonly delivery: DeliveryProfile | null = null,
  ) {}
  has(c: Capability): boolean {
    return this.set.has(c);
  }
}

/** 后端答一次能力查询的形状；没有权限模式那一格的（对端会话）按空的算。 */
export type CapabilityResponse = {
  capabilities?: string[] | null;
  permissionModeMeta?: {
    allowedModes?: string[] | null;
    defaultMode?: string | null;
    switchableDuringTurn?: boolean | null;
    order?: string[] | null;
  } | null;
  delivery?: Parameters<typeof toDeliveryProfile>[0];
};

// previous 是同一条会话上一次的答复：没变的权限模式元数据沿用原来那个对象，下游按它的身份
// 判断要不要重置。
export function toCapabilities(
  resp: CapabilityResponse,
  previous: Capabilities | null,
): Capabilities {
  const meta: PermissionModeMeta = {
    allowedModes: resp?.permissionModeMeta?.allowedModes ?? [],
    defaultMode: resp?.permissionModeMeta?.defaultMode ?? "",
    switchableDuringTurn:
      resp?.permissionModeMeta?.switchableDuringTurn ?? false,
    order: resp?.permissionModeMeta?.order ?? [],
  };
  const known = previous?.permissionModeMeta;
  return new Capabilities(
    new Set(resp?.capabilities ?? []),
    known && JSON.stringify(known) === JSON.stringify(meta) ? known : meta,
    toDeliveryProfile(resp?.delivery),
  );
}
