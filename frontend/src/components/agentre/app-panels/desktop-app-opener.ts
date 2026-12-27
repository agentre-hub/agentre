import {
  AppAddressError,
  decodeProgramAppId,
  type AppFramePort,
  type AppView,
} from "@agentre-hub/agentre-ui";

import { parseAppErrorReason, toAppPortError } from "@/lib/app-page-errors";

import { OpenApp } from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

// 与 internal/service/app_svc 的 OpenMode* 和 AppEntryOpenedEvent 同名。
type OpenMode = "embed" | "browser" | "browser_loopback";
const APP_ENTRY_OPENED_EVENT = "apps:entry-opened";
// 与 internal/service/app_svc 的 ReasonAppCannotEmbed 同名。
const REASON_CANNOT_EMBED = "app_cannot_embed";

/** 系统浏览器这么久还没到本机入口，就当它解析不了 *.localhost。 */
const BROWSER_ARRIVAL_MS = 10_000;

/** 交给系统浏览器、还没到达的应用：第一次是什么时候，以及怎么停止等它。 */
const waiting = new Map<string, { since: number; stop: () => void }>();

function targetOf(app: AppView): { id: string; device: string } {
  const decoded = decodeProgramAppId(app.id);
  return {
    id: decoded?.rawAppId ?? app.id,
    device: decoded?.deviceFingerprint ?? app.deviceFingerprint ?? "",
  };
}

async function open(app: AppView, mode: OpenMode) {
  const { id, device } = targetOf(app);
  const res = await OpenApp(id, device, mode);
  return { url: res?.url?.trim() ?? "", openId: res?.openId ?? "" };
}

function onEntryOpened(openId: string, listener: () => void): () => void {
  return EventsOn(
    APP_ENTRY_OPENED_EVENT,
    (payload: { openId?: string } | undefined) => {
      if (payload?.openId === openId) listener();
    },
  );
}

/**
 * 桌面端打开程序应用。每次都现取一个地址：地址里的票据只能用一次，内嵌的地址本身就是会话，
 * 不能拿去给浏览器，也不能留在别处。
 */
export function createDesktopAppOpener(
  openUrl: (url: string) => void,
): AppFramePort {
  return {
    externalTarget: "browser",

    async openApp(app) {
      try {
        const { url, openId } = await open(app, "embed");
        return {
          kind: "page",
          url,
          onArrived: (listener) => onEntryOpened(openId, listener),
        };
      } catch (err) {
        if (parseAppErrorReason(err) === REASON_CANNOT_EMBED) {
          return { kind: "cannot_embed" };
        }
        throw toAppPortError(err);
      }
    },

    async openExternal(app) {
      const { id, device } = targetOf(app);
      const key = `${device}/${id}`;
      const last = waiting.get(key);
      const lost =
        last !== undefined && Date.now() - last.since >= BROWSER_ARRIVAL_MS;
      let opened;
      try {
        opened = await open(app, lost ? "browser_loopback" : "browser");
      } catch (err) {
        throw toAppPortError(err);
      }
      const { url, openId } = opened;
      if (!/^https?:\/\//i.test(url)) throw new AppAddressError();

      last?.stop();
      const off = onEntryOpened(openId, () => {
        off();
        waiting.delete(key);
      });
      waiting.set(key, { since: last?.since ?? Date.now(), stop: off });
      openUrl(url);
    },
  };
}
