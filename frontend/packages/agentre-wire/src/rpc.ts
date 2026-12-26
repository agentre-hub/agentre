import {
  create,
  fromBinary,
  toBinary,
  type MessageInitShape,
} from "@bufbuild/protobuf";
import * as pb from "./gen/agentre/wire/wire_pb";
import {
  decodeTypedMethodFrame,
  encodeRpcMethodResponse,
  type AnyRpcMethod,
  type TypedMethodFrame,
} from "./rpc-methods";

import {
  RpcFrameSchema,
  CancelSchema,
  RpcNotificationSchema,
  RuntimeEventNotificationSchema,
  TextDeltaSchema,
  ThinkingDeltaSchema,
  OutputActivitySchema,
  PermissionModeChangedSchema,
  RetrySchema,
  ContextWindowUpdatedSchema,
  CompactBoundarySchema,
  RuntimeStatusSchema,
  DoneSchema,
  ErrorEventSchema,
  UserMessageSchema,
  UsageSchema,
  RunResultDoneNotificationSchema,
  AutonomousTurnStartedNotificationSchema,
  TurnStartedNotificationSchema,
  BackgroundWorkNotificationSchema,
  MessageQueueNotificationSchema,
  SessionHintNotificationSchema,
} from "./gen/agentre/wire/wire_pb";

export interface RuntimeEventNotificationFrame {
  case: "runtimeEventNotification";
  conversationId: string;
  seq: number;
  /**
   * 这是一条**预览帧**:逐片段增量(textDelta / thinkingDelta)与过场状态
   * (retry / runtimeStatus)。它不带 seq、不落库、不参与游标推进与去重,丢失即
   * 丢失 —— 存在只为即时呈现生成过程。为假时是**持久帧**:块级帧与消息级派生帧
   * (usageUpdate / done),带 seq,参与补齐与镜像;覆盖同一内容时以它为准。
   *
   * 判别只能看这一格,不能看 seq:消费方把「seq 不大于游标」当重复丢弃,而预览帧
   * 本就不带 seq。见 wire.proto 上 RuntimeEventNotification 的注释。
   */
  preview: boolean;
  event:
    | { case: "textDelta"; text: string }
    | { case: "thinkingDelta"; text: string }
    | { case: "outputActivity" }
    | { case: "permissionModeChanged"; mode: string }
    | {
        case: "retry";
        message: string;
        details: string;
        attempt: number;
        max: number;
      }
    | {
        case: "contextWindowUpdated";
        /** 后端自己报的窗口；0 且带 model = 它没有自己的数字，由读的一方去查。 */
        tokens: number;
        model?: string;
      }
    | {
        case: "compactBoundary";
        preTokens: number;
        postTokens: number;
        trigger: string;
        durationMs: number;
      }
    | { case: "runtimeStatus"; status: string }
    | {
        case: "done";
        model: string;
        durationMs: number;
        firstTokenMs: number;
        tokensPerSec: number;
      }
    | { case: "error"; message: string }
    | {
        case: "userMessage";
        text: string;
        sourceDevice: string;
        sourceDeviceName: string;
        /** 见 wire.proto 的 ConsumedSteer.note;空 = 没有注记。 */
        note?: string;
        origin?: { kind: string; name: string; person: string };
        /** 没有时不出这一格。 */
        surfaceReplies?: SurfaceReplyValue[];
      }
    | StructuredRuntimeEvent;
}

/** 见 wire.proto 的 SurfaceReply；`values` 是一个 JSON 对象的 UTF-8 字节。 */
export interface SurfaceReplyValue {
  message: number;
  surface: string;
  index: number;
  digest: string;
  values: Uint8Array;
  text: string;
}

export type StructuredRuntimeEvent = {
  case:
    | "toolCall"
    | "toolResult"
    | "steerConsumed"
    | "userAskRequest"
    | "userAskResolved"
    | "toolPermissionRequest"
    | "toolPermissionResolved"
    | "execApprovalRequested"
    | "execApprovalResolved"
    | "toolApprovalRequested"
    | "toolApprovalResolved"
    | "pluginPage"
    | "pluginNotice"
    | "subagentStarted"
    | "subagentProgress"
    | "subagentDone"
    | "subagentModel"
    | "usageUpdate"
    | "planUpdated"
    | "unrecognizedBlock"
    | "image"
    | "unsupportedRequestNotice"
    | "usageRecorded";
} & Record<string, unknown>;

export interface RpcNotificationFrame {
  id: bigint;
  body: RpcNotificationBody;
}

export interface RpcErrorFrame {
  id: bigint;
  body: {
    case: "error";
    code: number;
    message: string;
    details: Uint8Array;
  };
}

export interface RpcCancelFrame {
  id: bigint;
  body: { case: "cancel"; requestId: bigint };
}

export interface RpcUsage {
  promptTokens: number;
  completionTokens: number;
  reasoningTokens: number;
  cachedTokens: number;
  cacheCreationTokens: number;
  totalTokens: number;
}
export interface RunResultDoneNotificationFrame {
  case: "runResultDoneNotification";
  conversationId: string;
  seq: number;
  providerSessionId: string;
  usage?: RpcUsage;
  userAnchor: string;
  model: string;
  contextWindow: number;
  turnToken: bigint;
  stopErrorMessage: string;
  stopErrorCode: number;
  durationMs: number;
  firstTokenMs: number;
  tokensPerSec: number;
  /** 这一轮是为了给一条「立即」的消息让路而停下的，不是出错也不是用户点了停止。 */
  preempted?: boolean;
}
export interface RpcConsumedSteer {
  queuedId: string;
  text: string;
  sourcePeer: string;
  sourceName: string;
  images: {
    mediaType: string;
    source?: { url: string; inline: Uint8Array };
  }[];
  note: string;
}
export interface AutonomousTurnStartedNotificationFrame {
  case: "autonomousTurnStartedNotification";
  conversationId: string;
  seq: number;
  trigger: string;
  turnToken: bigint;
  /** 引擎开这一轮要回答的排队消息；不带 = 这一轮不是为排队消息开的。 */
  queued?: RpcConsumedSteer[];
}
/**
 * 客户端要的那一轮开始了。自主续轮那一路一直有开始通知，客户端发起的这一路没有，
 * 而不是自己发起这一轮的订阅者（账号镜像、第二台桌面端、手机）因此只看得到轮次
 * 结束 —— 整轮里都把这条对话显示成闲着。
 */
export interface TurnStartedNotificationFrame {
  case: "turnStartedNotification";
  conversationId: string;
  seq: number;
}
export interface AutonomousTurnEventNotificationFrame extends Omit<
  RuntimeEventNotificationFrame,
  "case"
> {
  case: "autonomousTurnEventNotification";
}
export interface AutonomousTurnDoneNotificationFrame extends Omit<
  RunResultDoneNotificationFrame,
  "case"
> {
  case: "autonomousTurnDoneNotification";
}
/**
 * 主对话之外还在跑的工作，总是完整的当前值（0/0 = 没有了）。它没有 seq：不补发，
 * 对端每次重新接上时重发一遍。
 */
export interface BackgroundWorkNotificationFrame {
  case: "backgroundWorkNotification";
  conversationId: string;
  agents: number;
  commands: number;
}
/** 插件调用的三种通知，两个方向相同；往来的约定见 wire.proto 的 PluginCallOpenRequest。 */
export interface PluginCallMessagesNotificationFrame {
  case: "pluginCallMessagesNotification";
  callId: string;
  messages: { seq: number; type: string; data: Uint8Array }[];
}
export interface PluginCallAckNotificationFrame {
  case: "pluginCallAckNotification";
  callId: string;
  bytes: number;
  messages: number;
}
export interface PluginCallEndNotificationFrame {
  case: "pluginCallEndNotification";
  callId: string;
  reason: string;
  message: string;
  resultJson: Uint8Array;
  isError: boolean;
  messages: number;
}
/** 见 wire.proto 的 QueuedMessage。`textTruncated` 时 `text` 只有开头一段。 */
export interface QueuedMessageValue {
  queuedId: string;
  text: string;
  textTruncated: boolean;
  imageCount: number;
  sourceDevice: string;
  sourceDeviceName: string;
  origin?: { kind: string; name: string; person: string };
  mode: string;
  state: string;
  cancellable: boolean;
  canSendNow: boolean;
  canSwitchMode: boolean;
  nowKeepsCommands: boolean;
  imagesBlockInsert: boolean;
  surfaceReplies: SurfaceReplyValue[];
}
/**
 * 一条会话此刻排队中与未发送的消息，总是完整的一份。没有 seq：不补发，对端每次重新接上时
 * 重发一遍。`revision` 在同一个 `hostRunId` 内只增不减，比手里那份小的丢掉。
 */
export interface MessageQueueNotificationFrame {
  case: "messageQueueNotification";
  conversationId: string;
  hostRunId: string;
  revision: number;
  queued: QueuedMessageValue[];
  undelivered: QueuedMessageValue[];
}
/** CLI 在轮次之间报出的提示，恰有一格非空。没有 seq，不补发。 */
export interface SessionHintNotificationFrame {
  case: "sessionHintNotification";
  conversationId: string;
  promptSuggestion?: string;
  title?: string;
}
/** 终端 PTY 原始输出字节块，不转文本；解码侧拷贝出独立缓冲，不与输入帧共享内存。 */
export interface TerminalDataNotificationFrame {
  case: "terminalDataNotification";
  terminalId: string;
  data: Uint8Array;
}
/** 终端进程退出通知。 */
export interface TerminalExitNotificationFrame {
  case: "terminalExitNotification";
  terminalId: string;
  code: number;
  reason: string;
  message: string;
}
export type RpcNotificationBody =
  | PluginCallMessagesNotificationFrame
  | PluginCallAckNotificationFrame
  | PluginCallEndNotificationFrame
  | RuntimeEventNotificationFrame
  | RunResultDoneNotificationFrame
  | AutonomousTurnStartedNotificationFrame
  | AutonomousTurnEventNotificationFrame
  | AutonomousTurnDoneNotificationFrame
  | TurnStartedNotificationFrame
  | BackgroundWorkNotificationFrame
  | MessageQueueNotificationFrame
  | SessionHintNotificationFrame
  | TerminalDataNotificationFrame
  | TerminalExitNotificationFrame;

export type ProtobufRpcFrame =
  | RpcNotificationFrame
  | RpcErrorFrame
  | RpcCancelFrame
  | TypedMethodFrame;

export function encodeRpcCancel(id: bigint, requestId: bigint): Uint8Array {
  return toBinary(
    RpcFrameSchema,
    create(RpcFrameSchema, {
      id,
      body: {
        case: "cancel",
        value: create(CancelSchema, { requestId }),
      },
    }),
  );
}

function encodeStructuredEvent(event: StructuredRuntimeEvent) {
  switch (event.case) {
    case "toolCall":
      return {
        case: event.case,
        value: create(pb.ToolCallSchema, event as never),
      };
    case "toolResult":
      return {
        case: event.case,
        value: create(pb.ToolResultSchema, event as never),
      };
    case "steerConsumed":
      return {
        case: event.case,
        value: create(pb.SteerConsumedSchema, event as never),
      };
    case "userAskRequest":
      return {
        case: event.case,
        value: create(pb.UserAskRequestSchema, event as never),
      };
    case "userAskResolved":
      return {
        case: event.case,
        value: create(pb.UserAskResolvedSchema, event as never),
      };
    case "toolPermissionRequest":
      return {
        case: event.case,
        value: create(pb.ToolPermissionRequestSchema, event as never),
      };
    case "toolPermissionResolved":
      return {
        case: event.case,
        value: create(pb.ToolPermissionResolvedSchema, event as never),
      };
    case "execApprovalRequested":
      return {
        case: event.case,
        value: create(pb.ExecApprovalRequestedSchema, {
          ...event,
          createdAtMs: BigInt(event.createdAtMs as number),
          expiresAtMs: BigInt(event.expiresAtMs as number),
        } as never),
      };
    case "execApprovalResolved":
      return {
        case: event.case,
        value: create(pb.ExecApprovalResolvedSchema, {
          ...event,
          resolvedAtMs: BigInt(event.resolvedAtMs as number),
        } as never),
      };
    case "toolApprovalRequested":
      return {
        case: event.case,
        value: create(pb.ToolApprovalRequestedSchema, event as never),
      };
    case "toolApprovalResolved":
      return {
        case: event.case,
        value: create(pb.ToolApprovalResolvedSchema, event as never),
      };
    case "pluginPage":
      return {
        case: event.case,
        value: create(pb.PluginPageSchema, event as never),
      };
    case "pluginNotice":
      return {
        case: event.case,
        value: create(pb.PluginNoticeSchema, event as never),
      };
    case "subagentStarted":
      return {
        case: event.case,
        value: create(pb.SubagentEventSchema, event as never),
      };
    case "subagentProgress":
      return {
        case: event.case,
        value: create(pb.SubagentEventSchema, event as never),
      };
    case "subagentDone":
      return {
        case: event.case,
        value: create(pb.SubagentEventSchema, event as never),
      };
    case "subagentModel":
      return {
        case: event.case,
        value: create(pb.SubagentModelSchema, event as never),
      };
    case "usageUpdate":
      return {
        case: event.case,
        value: create(pb.UsageUpdateSchema, event as never),
      };
    case "planUpdated":
      return {
        case: event.case,
        value: create(pb.PlanUpdatedSchema, event as never),
      };
    case "unrecognizedBlock":
      return {
        case: event.case,
        value: create(pb.UnrecognizedBlockSchema, event as never),
      };
    case "image":
      return {
        case: event.case,
        value: create(pb.ImageBlockSchema, event as never),
      };
    case "unsupportedRequestNotice":
      return {
        case: event.case,
        value: create(pb.UnsupportedRequestNoticeSchema, event as never),
      };
    case "usageRecorded":
      return {
        case: event.case,
        value: create(pb.UsageRecordedSchema, {
          ...event,
          ...mapFields(event, usageRecordedInt64Fields, (value) =>
            BigInt((value as number | undefined) ?? 0),
          ),
        } as never),
      };
  }
}

/** `UsageRecorded` 里的 int64 字段：wire 上是 bigint，本包的事件形态一律用 number。 */
const usageRecordedInt64Fields = [
  "recordedAtMs",
  "inputTokens",
  "outputTokens",
  "cacheReadTokens",
  "cacheWrite5mTokens",
  "cacheWrite1hTokens",
] as const;

function mapFields(
  fields: Record<string, unknown>,
  names: readonly string[],
  convert: (value: unknown, name: string) => unknown,
): Record<string, unknown> {
  return Object.fromEntries(
    names.map((name) => [name, convert(fields[name], name)]),
  );
}

function plainProto(value: unknown): unknown {
  if (value instanceof Uint8Array) return value;
  if (Array.isArray(value)) return value.map(plainProto);
  if (typeof value !== "object" || value === null) return value;
  const out: Record<string, unknown> = {};
  for (const [key, item] of Object.entries(value)) {
    if (key !== "$typeName") out[key] = plainProto(item);
  }
  return out;
}

function encodeRuntimeEvent(value: RuntimeEventNotificationFrame) {
  const event = value.event;
  let encodedEvent;
  switch (event.case) {
    case "textDelta":
      encodedEvent = {
        case: event.case,
        value: create(TextDeltaSchema, event),
      };
      break;
    case "thinkingDelta":
      encodedEvent = {
        case: event.case,
        value: create(ThinkingDeltaSchema, event),
      };
      break;
    case "outputActivity":
      encodedEvent = { case: event.case, value: create(OutputActivitySchema) };
      break;
    case "permissionModeChanged":
      encodedEvent = {
        case: event.case,
        value: create(PermissionModeChangedSchema, event),
      };
      break;
    case "retry":
      encodedEvent = { case: event.case, value: create(RetrySchema, event) };
      break;
    case "contextWindowUpdated":
      encodedEvent = {
        case: event.case,
        value: create(ContextWindowUpdatedSchema, event),
      };
      break;
    case "compactBoundary":
      encodedEvent = {
        case: event.case,
        value: create(CompactBoundarySchema, event),
      };
      break;
    case "runtimeStatus":
      encodedEvent = {
        case: event.case,
        value: create(RuntimeStatusSchema, event),
      };
      break;
    case "done":
      encodedEvent = { case: event.case, value: create(DoneSchema, event) };
      break;
    case "error":
      encodedEvent = {
        case: event.case,
        value: create(ErrorEventSchema, event),
      };
      break;
    case "userMessage":
      encodedEvent = {
        case: event.case,
        value: create(UserMessageSchema, event),
      };
      break;
    default: {
      encodedEvent = encodeStructuredEvent(event);
      break;
    }
  }
  return create(RpcNotificationSchema, {
    payload: {
      case: "runtimeEvent",
      value: create(RuntimeEventNotificationSchema, {
        conversationId: value.conversationId,
        seq: BigInt(value.seq),
        preview: value.preview,
        event: encodedEvent,
      }),
    },
  });
}

function decodeRuntimeEvent(
  value: ReturnType<typeof encodeRuntimeEvent>,
): RuntimeEventNotificationFrame {
  if (value.payload.case !== "runtimeEvent") {
    throw new TypeError("wire: 未知 RPC 通知");
  }
  const event = value.payload.value.event;
  let decodedEvent: RuntimeEventNotificationFrame["event"];
  switch (event.case) {
    case "textDelta":
      decodedEvent = { case: event.case, text: event.value.text };
      break;
    case "thinkingDelta":
      decodedEvent = { case: event.case, text: event.value.text };
      break;
    case "outputActivity":
      decodedEvent = { case: event.case };
      break;
    case "permissionModeChanged":
      decodedEvent = { case: event.case, mode: event.value.mode };
      break;
    case "retry":
      decodedEvent = {
        case: event.case,
        message: event.value.message,
        details: event.value.details,
        attempt: event.value.attempt,
        max: event.value.max,
      };
      break;
    case "contextWindowUpdated":
      decodedEvent = {
        case: event.case,
        tokens: event.value.tokens,
        model: event.value.model,
      };
      break;
    case "compactBoundary":
      decodedEvent = {
        case: event.case,
        preTokens: event.value.preTokens,
        postTokens: event.value.postTokens,
        trigger: event.value.trigger,
        durationMs: event.value.durationMs,
      };
      break;
    case "runtimeStatus":
      decodedEvent = { case: event.case, status: event.value.status };
      break;
    case "done":
      decodedEvent = {
        case: event.case,
        model: event.value.model,
        durationMs: event.value.durationMs,
        firstTokenMs: event.value.firstTokenMs,
        tokensPerSec: event.value.tokensPerSec,
      };
      break;
    case "error":
      decodedEvent = { case: event.case, message: event.value.message };
      break;
    case "userMessage":
      decodedEvent = {
        case: event.case,
        text: event.value.text,
        sourceDevice: event.value.sourceDevice,
        sourceDeviceName: event.value.sourceDeviceName,
        note: event.value.note,
        ...(event.value.origin
          ? {
              origin: {
                kind: event.value.origin.kind,
                name: event.value.origin.name,
                person: event.value.origin.person,
              },
            }
          : {}),
        ...(event.value.surfaceReplies.length > 0
          ? {
              surfaceReplies: event.value.surfaceReplies.map(
                ({ message, surface, index, digest, values, text }) => ({
                  message,
                  surface,
                  index,
                  digest,
                  values,
                  text,
                }),
              ),
            }
          : {}),
      };
      break;
    default: {
      const fields = plainProto(event.value) as Record<string, unknown>;
      if (event.case === "execApprovalRequested") {
        fields.createdAtMs = safeNumber(
          fields.createdAtMs as bigint,
          "created_at_ms",
        );
        fields.expiresAtMs = safeNumber(
          fields.expiresAtMs as bigint,
          "expires_at_ms",
        );
      } else if (event.case === "execApprovalResolved") {
        fields.resolvedAtMs = safeNumber(
          fields.resolvedAtMs as bigint,
          "resolved_at_ms",
        );
      } else if (event.case === "usageRecorded") {
        Object.assign(
          fields,
          mapFields(fields, usageRecordedInt64Fields, (value, name) =>
            safeNumber(value as bigint, name),
          ),
        );
      }
      decodedEvent = {
        case: event.case,
        ...fields,
      } as StructuredRuntimeEvent;
      break;
    }
  }
  return {
    case: "runtimeEventNotification",
    conversationId: value.payload.value.conversationId,
    seq: safeNumber(value.payload.value.seq, "seq"),
    preview: value.payload.value.preview,
    event: decodedEvent,
  };
}

function encodeNotification(value: RpcNotificationBody) {
  if (value.case === "runtimeEventNotification")
    return encodeRuntimeEvent(value);
  if (value.case === "runResultDoneNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "runResultDone",
        value: create(RunResultDoneNotificationSchema, {
          ...value,
          conversationId: value.conversationId,
          seq: BigInt(value.seq),
          usage:
            value.usage === undefined
              ? undefined
              : create(UsageSchema, value.usage),
        }),
      },
    });
  }
  if (value.case === "autonomousTurnEventNotification") {
    const normal = encodeRuntimeEvent({
      ...value,
      case: "runtimeEventNotification",
    });
    if (normal.payload.case !== "runtimeEvent")
      throw new TypeError("wire: autonomous event 编码失败");
    return create(RpcNotificationSchema, {
      payload: { case: "autonomousTurnEvent", value: normal.payload.value },
    });
  }
  if (value.case === "autonomousTurnDoneNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "autonomousTurnDone",
        value: create(RunResultDoneNotificationSchema, {
          ...value,
          conversationId: value.conversationId,
          seq: BigInt(value.seq),
          usage:
            value.usage === undefined
              ? undefined
              : create(UsageSchema, value.usage),
        }),
      },
    });
  }
  if (value.case === "turnStartedNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "turnStarted",
        value: create(TurnStartedNotificationSchema, {
          conversationId: value.conversationId,
          seq: BigInt(value.seq),
        }),
      },
    });
  }
  if (value.case === "sessionHintNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "sessionHint",
        value: create(SessionHintNotificationSchema, {
          conversationId: value.conversationId,
          hint:
            value.title !== undefined
              ? { case: "title", value: value.title }
              : {
                  case: "promptSuggestion",
                  value: value.promptSuggestion ?? "",
                },
        }),
      },
    });
  }
  if (value.case === "messageQueueNotification") {
    const { conversationId, hostRunId, revision, queued, undelivered } = value;
    return create(RpcNotificationSchema, {
      payload: {
        case: "messageQueue",
        value: create(MessageQueueNotificationSchema, {
          conversationId,
          hostRunId,
          revision: BigInt(revision),
          queued,
          undelivered,
        }),
      },
    });
  }
  if (value.case === "backgroundWorkNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "backgroundWork",
        value: create(BackgroundWorkNotificationSchema, {
          conversationId: value.conversationId,
          work: { agents: value.agents, commands: value.commands },
        }),
      },
    });
  }
  if (value.case === "pluginCallMessagesNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "pluginCallMessages",
        value: create(pb.PluginCallMessagesNotificationSchema, {
          callId: value.callId,
          messages: value.messages.map((m) => ({ ...m, seq: BigInt(m.seq) })),
        }),
      },
    });
  }
  if (value.case === "pluginCallAckNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "pluginCallAck",
        value: create(pb.PluginCallAckNotificationSchema, {
          callId: value.callId,
          bytes: BigInt(value.bytes),
          messages: BigInt(value.messages),
        }),
      },
    });
  }
  if (value.case === "pluginCallEndNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "pluginCallEnd",
        value: create(pb.PluginCallEndNotificationSchema, {
          callId: value.callId,
          reason: value.reason,
          message: value.message,
          resultJson: value.resultJson,
          isError: value.isError,
          messages: BigInt(value.messages),
        }),
      },
    });
  }
  if (value.case === "terminalDataNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "terminalData",
        value: create(pb.TerminalDataNotificationSchema, {
          terminalId: value.terminalId,
          data: value.data,
        }),
      },
    });
  }
  if (value.case === "terminalExitNotification") {
    return create(RpcNotificationSchema, {
      payload: {
        case: "terminalExit",
        value: create(pb.TerminalExitNotificationSchema, {
          terminalId: value.terminalId,
          code: value.code,
          reason: value.reason,
          message: value.message,
        }),
      },
    });
  }
  return create(RpcNotificationSchema, {
    payload: {
      case: "autonomousTurnStarted",
      value: create(AutonomousTurnStartedNotificationSchema, {
        ...value,
        conversationId: value.conversationId,
        seq: BigInt(value.seq),
      }),
    },
  });
}

function decodeNotification(
  value: ReturnType<typeof encodeNotification>,
): RpcNotificationBody {
  if (value.payload.case === "runtimeEvent") return decodeRuntimeEvent(value);
  if (value.payload.case === "autonomousTurnEvent") {
    const normal = decodeRuntimeEvent(
      create(RpcNotificationSchema, {
        payload: { case: "runtimeEvent", value: value.payload.value },
      }),
    );
    return { ...normal, case: "autonomousTurnEventNotification" };
  }
  if (value.payload.case === "runResultDone") {
    const v = value.payload.value;
    return {
      case: "runResultDoneNotification",
      conversationId: v.conversationId,
      seq: safeNumber(v.seq, "seq"),
      providerSessionId: v.providerSessionId,
      ...(v.usage === undefined
        ? {}
        : {
            usage: {
              promptTokens: v.usage.promptTokens,
              completionTokens: v.usage.completionTokens,
              reasoningTokens: v.usage.reasoningTokens,
              cachedTokens: v.usage.cachedTokens,
              cacheCreationTokens: v.usage.cacheCreationTokens,
              totalTokens: v.usage.totalTokens,
            },
          }),
      userAnchor: v.userAnchor,
      model: v.model,
      contextWindow: v.contextWindow,
      turnToken: v.turnToken,
      stopErrorMessage: v.stopErrorMessage,
      stopErrorCode: v.stopErrorCode,
      durationMs: v.durationMs,
      firstTokenMs: v.firstTokenMs,
      tokensPerSec: v.tokensPerSec,
      ...(v.preempted ? { preempted: true } : {}),
    };
  }
  if (value.payload.case === "autonomousTurnStarted") {
    const v = value.payload.value;
    return {
      case: "autonomousTurnStartedNotification",
      conversationId: v.conversationId,
      seq: safeNumber(v.seq, "seq"),
      trigger: v.trigger,
      turnToken: v.turnToken,
      ...(v.queued.length === 0
        ? {}
        : { queued: plainProto(v.queued) as RpcConsumedSteer[] }),
    };
  }
  if (value.payload.case === "turnStarted") {
    const v = value.payload.value;
    return {
      case: "turnStartedNotification",
      conversationId: v.conversationId,
      seq: safeNumber(v.seq, "seq"),
    };
  }
  if (value.payload.case === "sessionHint") {
    const { conversationId, hint } = value.payload.value;
    return {
      case: "sessionHintNotification",
      conversationId,
      ...(hint.case === undefined ? {} : { [hint.case]: hint.value }),
    };
  }
  if (value.payload.case === "messageQueue") {
    const v = value.payload.value;
    return {
      case: "messageQueueNotification",
      conversationId: v.conversationId,
      hostRunId: v.hostRunId,
      revision: safeNumber(v.revision, "revision"),
      queued: plainProto(v.queued) as QueuedMessageValue[],
      undelivered: plainProto(v.undelivered) as QueuedMessageValue[],
    };
  }
  if (value.payload.case === "backgroundWork") {
    const v = value.payload.value;
    return {
      case: "backgroundWorkNotification",
      conversationId: v.conversationId,
      agents: v.work?.agents ?? 0,
      commands: v.work?.commands ?? 0,
    };
  }
  if (value.payload.case === "autonomousTurnDone") {
    const v = value.payload.value;
    return {
      case: "autonomousTurnDoneNotification",
      conversationId: v.conversationId,
      seq: safeNumber(v.seq, "seq"),
      providerSessionId: v.providerSessionId,
      ...(v.usage === undefined
        ? {}
        : { usage: plainProto(v.usage) as RpcUsage }),
      userAnchor: v.userAnchor,
      model: v.model,
      contextWindow: v.contextWindow,
      turnToken: v.turnToken,
      stopErrorMessage: v.stopErrorMessage,
      stopErrorCode: v.stopErrorCode,
      durationMs: v.durationMs,
      firstTokenMs: v.firstTokenMs,
      tokensPerSec: v.tokensPerSec,
      ...(v.preempted ? { preempted: true } : {}),
    };
  }
  if (value.payload.case === "pluginCallMessages") {
    const v = value.payload.value;
    return {
      case: "pluginCallMessagesNotification",
      callId: v.callId,
      messages: v.messages.map(({ seq, type, data }) => ({
        seq: safeNumber(seq, "seq"),
        type,
        data,
      })),
    };
  }
  if (value.payload.case === "pluginCallAck") {
    const v = value.payload.value;
    return {
      case: "pluginCallAckNotification",
      callId: v.callId,
      bytes: safeNumber(v.bytes, "bytes"),
      messages: safeNumber(v.messages, "messages"),
    };
  }
  if (value.payload.case === "pluginCallEnd") {
    const v = value.payload.value;
    return {
      case: "pluginCallEndNotification",
      callId: v.callId,
      reason: v.reason,
      message: v.message,
      resultJson: v.resultJson,
      isError: v.isError,
      messages: safeNumber(v.messages, "messages"),
    };
  }
  if (value.payload.case === "terminalData") {
    const v = value.payload.value;
    return {
      case: "terminalDataNotification",
      terminalId: v.terminalId,
      // fromBinary 返回输入缓冲的 subarray 视图；拷贝一份免得复用帧缓冲污染下游。
      data: v.data.slice(),
    };
  }
  if (value.payload.case === "terminalExit") {
    const v = value.payload.value;
    return {
      case: "terminalExitNotification",
      terminalId: v.terminalId,
      code: v.code,
      reason: v.reason,
      message: v.message,
    };
  }
  throw new TypeError("wire: 未知 RPC 通知");
}

function safeNumber(value: bigint, field: string): number {
  if (
    value > BigInt(Number.MAX_SAFE_INTEGER) ||
    value < BigInt(Number.MIN_SAFE_INTEGER)
  ) {
    throw new TypeError(`wire: ${field} 超出安全整数范围`);
  }
  return Number(value);
}

export const ProtobufRpcCodec = {
  encodeTypedMethodResponse<M extends AnyRpcMethod>(
    id: bigint,
    method: M,
    value: MessageInitShape<M["response"]>,
  ): Uint8Array {
    return encodeRpcMethodResponse(id, method, value);
  },
  encode(frame: ProtobufRpcFrame): Uint8Array {
    if (
      frame.body.case === "runtimeEventNotification" ||
      frame.body.case === "runResultDoneNotification" ||
      frame.body.case === "autonomousTurnStartedNotification" ||
      frame.body.case === "turnStartedNotification" ||
      frame.body.case === "backgroundWorkNotification" ||
      frame.body.case === "messageQueueNotification" ||
      frame.body.case === "sessionHintNotification" ||
      frame.body.case === "autonomousTurnEventNotification" ||
      frame.body.case === "autonomousTurnDoneNotification" ||
      frame.body.case === "pluginCallMessagesNotification" ||
      frame.body.case === "pluginCallAckNotification" ||
      frame.body.case === "pluginCallEndNotification" ||
      frame.body.case === "terminalDataNotification" ||
      frame.body.case === "terminalExitNotification"
    ) {
      return toBinary(
        RpcFrameSchema,
        create(RpcFrameSchema, {
          id: frame.id,
          body: { case: "notification", value: encodeNotification(frame.body) },
        }),
      );
    }
    if (
      frame.body.case === "typedMethodRequest" ||
      frame.body.case === "typedMethodResponse"
    ) {
      throw new TypeError(
        "wire: typed method frame 必须通过 encodeRpcMethodRequest/Response 编码",
      );
    }
    if (frame.body.case === "cancel") {
      return encodeRpcCancel(frame.id, frame.body.requestId);
    }
    if (frame.body.case === "error") {
      throw new TypeError("wire: RPC error frame 只能由应答端编码");
    }
    // 请求/应答的载荷只有 method_id + encoded_payload 一条路,由
    // encodeRpcMethodRequest/Response 负责;这里穷尽后应当无剩余分支。
    const unreachable: never = frame.body;
    throw new TypeError(
      `wire: 无法编码的 RPC frame ${JSON.stringify(unreachable)}`,
    );
  },
  decode(payload: Uint8Array): ProtobufRpcFrame {
    const frame = fromBinary(RpcFrameSchema, payload);
    const typed = decodeTypedMethodFrame(frame);
    if (typed !== undefined) return typed;
    if (frame.body.case === "error") {
      return {
        id: frame.id,
        body: {
          case: "error",
          code: frame.body.value.code,
          message: frame.body.value.message,
          details: frame.body.value.details,
        },
      };
    }
    if (frame.body.case === "cancel") {
      return {
        id: frame.id,
        body: { case: "cancel", requestId: frame.body.value.requestId },
      };
    }
    if (frame.body.case === "notification") {
      return { id: frame.id, body: decodeNotification(frame.body.value) };
    }
    // request / response 只在 method_id 为 0 时走到这里 —— 没有对端会那样发帧。
    throw new TypeError(
      `wire: 无法解码的 RPC frame ${frame.body.case === undefined ? "(空 body)" : frame.body.case}`,
    );
  },
};
