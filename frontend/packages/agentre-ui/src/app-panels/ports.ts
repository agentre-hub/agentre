import type { AppView, AppsPort } from "../apps/types";
import type { PluginsPort } from "../plugins/types";

/** 取内嵌地址的结果。 */
export type AppOpenResult =
  | {
      kind: "page";
      /** 只接受 http(s)。地址可能只能用一次，每次加载都重新取。 */
      url: string;
      /**
       * 浏览器到达这个地址时通知（可以晚到）。给了就以它为准：迟迟不到说明这台电脑在界面里
       * 打不开它。不给就以页面加载完为准。
       */
      onArrived?: (listener: () => void) => () => void;
    }
  /** 这台电脑在界面里放不下它，只能到外面打开。 */
  | { kind: "cannot_embed" };

/** 应用给的地址不是 http(s)，openExternal 用它拒绝。 */
export class AppAddressError extends Error {}

/** 把一个运行中的程序应用放进界面要用到的宿主能力。 */
export interface AppFramePort {
  /** 取一个能放进内嵌框的地址。出错时抛出带 `code` 的错误（与 AppsPort 相同）。 */
  openApp(app: AppView): Promise<AppOpenResult>;
  /** 在 Agentre 之外打开这个应用。 */
  openExternal(app: AppView): Promise<void>;
  /** openExternal 打开到哪里，只影响按钮文案。 */
  externalTarget: "browser" | "newTab";
}

/** 应用面板的宿主端口。应用的 id、错误与 AppsPort 是同一套。 */
export interface AppPanelsPort
  extends
    AppFramePort,
    Pick<
      AppsPort,
      | "listApps"
      | "listDevices"
      | "controlApp"
      | "getAppLog"
      | "openExternalUrl"
    > {
  /** 应用或设备变了就通知，随后会重新读清单。宿主收不到推送时自己轮询。 */
  onChanged(listener: () => void): () => void;
  /** 从市场装到缺少它的设备上；缺省时不提供安装。 */
  market?: PluginsPort;
  /**
   * 这个宿主整体上打不开程序应用的内嵌页面：没有开启端口转发，或转发域名与界面不同站。
   * 缺省 = 能打开。
   */
  hosting?: "forwarding_disabled" | "cross_site";
  /** 去开启端口转发；不给就是此人没有权限，只显示说明。 */
  openForwardingSettings?: () => void;
}
