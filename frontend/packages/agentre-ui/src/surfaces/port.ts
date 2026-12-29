import type { SandboxErrorPhase } from "../sandbox/protocol";
import type { SurfaceIdentity } from "./identity";
import type { SurfaceAction, SurfaceValues } from "./protocol";
import type {
  SurfaceClaim,
  SurfacePluginEntry,
  SurfaceRegistry,
} from "./registry";
import type { SurfaceCallHandle } from "./surface-frame";
import type { SurfaceReply } from "./history";

/** 一个已启用插件的界面部分，随登记表交给转录。 */
export interface SurfacePlugin {
  /** 清单声明的动作。 */
  actions: readonly SurfaceAction[];
  /** 清单声明并经确认的 https 源。 */
  domains: readonly string[];
  /** 附带文件：清单里的路径 → 内容哈希。 */
  assets: Readonly<Record<string, string>>;
  /** 用户填写的普通配置，不含密钥。 */
  config: Record<string, unknown>;
}

export interface OpenSurfaceCallInput {
  sessionId: number;
  plugin: SurfacePluginEntry<SurfacePlugin>;
  /** 发起调用的那段被接管内容（位置、名称与内容稳定标识）。 */
  surface: SurfaceClaim & { contentId: string };
  tool: string;
  arguments: Record<string, unknown>;
  userActivated: boolean;
}

/** 一段被接管的内容没能显示。 */
export interface SurfaceFailure {
  sessionId: number;
  messageId: number;
  pluginKey: string;
  version: string;
  /** `登记位置:名称`，见 `SurfaceIdentity.surface`。 */
  surface: string;
  /** `load` 是没取到页面文件，其余是页面自己报告的错误出在哪个阶段。 */
  stage: "load" | SandboxErrorPhase;
  /** 原始错误，只供排查，不给用户看。 */
  message: string;
}

/** 可订阅的登记表；没有变化时 `getSnapshot` 要返回同一个对象。 */
export interface SurfaceRegistrySource {
  getSnapshot(): SurfaceRegistry<SurfacePlugin>;
  subscribe(listener: () => void): () => void;
}

/**
 * 界面插件的宿主接入。转录按这个对象缓存取到的文件，宿主要保持它是同一个对象；
 * 换账号这类需要丢弃缓存的情形，换一个新对象。
 */
export interface SurfacesPort {
  /** 只含已启用、且当前版本支持的插件；安装、停用、更新与改配置时通知。 */
  registry: SurfaceRegistrySource;
  /** 按内容哈希取入口网页或附带文件；取不到时 reject，下次仍会再取。 */
  loadFile(
    plugin: SurfacePluginEntry<SurfacePlugin>,
    hash: string,
  ): Promise<ArrayBuffer>;
  /** 打开一次插件调用；不提供时页面的调用请求被拒绝。 */
  openCall?(input: OpenSurfaceCallInput): SurfaceCallHandle;
  /** 每次显示失败时调一次，供宿主写日志。 */
  reportFailure?(failure: SurfaceFailure): void;
}

export interface SendSurfaceReplyInput {
  sessionId: number;
  /** `reply.text` 就是要发出的用户消息；其余随消息保存。 */
  reply: SurfaceReply;
}

/** 界面插件发出用户消息的宿主接入，每个会话一份。 */
export interface SurfaceRepliesPort {
  /** 此刻不能发送的真实原因（已本地化），原样交给页面；能发送时不给。 */
  unavailableReason?: string;
  /** 按会话此刻的状态直接发送或排队；完成表示消息已被接收，没有发出去要 reject。 */
  send(input: SendSurfaceReplyInput): Promise<void>;
  /**
   * 已经接收、还排着队没有进入对话的回话。被取走、撤回或丢弃的要从这里消失；没有变化时
   * `getSnapshot` 要返回同一个数组。
   */
  queued?: {
    getSnapshot(sessionId: number): readonly SurfaceReply[];
    subscribe(listener: () => void): () => void;
  };
}

/** 界面插件未发送值的本机草稿存储；宿主按设备持久化（如 localStorage），不同步到其他设备。 */
export interface SurfaceDraftsPort {
  /** 读取一段内容的未发送草稿；不存在、损坏或存储不可用时返回 undefined。 */
  load(sessionId: number, identity: SurfaceIdentity): SurfaceValues | undefined;
  /** 保存或清除一段内容的未发送草稿；`values` 为 null 时清除。 */
  save(
    sessionId: number,
    identity: SurfaceIdentity,
    values: SurfaceValues | null,
  ): void;
}
