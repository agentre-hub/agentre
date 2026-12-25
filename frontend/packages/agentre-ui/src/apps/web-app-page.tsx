import { SandboxFrame } from "../sandbox/sandbox-frame";
import type { AppView, AppsPort } from "./types";

/** 网页应用的页面。隔离框按内容高度自报高度、自身不滚动：短页面撑满，长页面由外层滚动。 */
export function WebAppPage({
  app,
  onMessage,
  openExternalUrl,
}: {
  app: AppView;
  /** 页面把文字交给对话；不给就没有这个能力。 */
  onMessage?: (text: string) => void;
  openExternalUrl?: AppsPort["openExternalUrl"];
}) {
  return (
    <SandboxFrame
      html={app.html ?? ""}
      title={app.name}
      minHeight={240}
      className="flex w-full flex-[1_0_auto] flex-col [&>iframe]:flex-[1_0_auto]"
      onMessage={onMessage}
      onOpenLink={(url) => {
        if (openExternalUrl) openExternalUrl(url);
        else window.open(url, "_blank", "noopener,noreferrer");
      }}
    />
  );
}
