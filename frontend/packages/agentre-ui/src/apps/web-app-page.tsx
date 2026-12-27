import { SandboxFrame } from "../sandbox/sandbox-frame";
import { useContentVisible } from "../tool-window/keep-alive/frame-slots";

import { useAppKeyboard } from "./app-keyboard";
import type { AppView, AppsPort } from "./types";

/** 网页应用的页面。隔离框按内容高度自报高度、自身不滚动：短页面撑满，长页面由外层滚动。 */
export function WebAppPage({
  app,
  allow,
  onMessage,
  openExternalUrl,
}: {
  app: AppView;
  /** 给它的浏览器权限（iframe 的 allow）；缺省一项都不给。 */
  allow?: string;
  /** 页面把文字交给对话；不给就没有这个能力。 */
  onMessage?: (text: string) => void;
  openExternalUrl?: AppsPort["openExternalUrl"];
}) {
  const visible = useContentVisible();
  const { areaRef, release, mark } = useAppKeyboard();
  return (
    <div
      ref={areaRef}
      tabIndex={-1}
      className="flex w-full flex-[1_0_auto] flex-col outline-none"
    >
      {mark}
      <SandboxFrame
        html={app.html ?? ""}
        title={app.name}
        minHeight={240}
        className="flex w-full flex-[1_0_auto] flex-col [&>iframe]:flex-[1_0_auto]"
        allow={allow}
        visible={visible}
        onReleaseFocus={release}
        onMessage={onMessage}
        onOpenLink={(url) => {
          if (openExternalUrl) openExternalUrl(url);
          else window.open(url, "_blank", "noopener,noreferrer");
        }}
      />
    </div>
  );
}
