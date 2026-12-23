import * as React from "react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";
import type { SurfaceConversation } from "./conversation";
import { useHoldRow } from "./keep-mounted";
import type { SurfacePlugin, SurfacesPort } from "./port";
import type { SurfacePluginEntry } from "./registry";
import { surfaceFilesOf } from "./surface-files";
import { SurfaceFrame, type SurfaceFrameLabels } from "./surface-frame";

/** 页面报告高度之前占的高度，与隔离框的默认高度一致。 */
const UNKNOWN_HEIGHT = 120;
/** 离可视区多远就算靠近：提前创建，滚到时已经画好。 */
const NEAR_MARGIN = "800px 0px";

function scrollParentOf(element: Element): Element | null {
  for (let node = element.parentElement; node; node = node.parentElement) {
    if (node === document.body) return null;
    const { overflowY } = getComputedStyle(node);
    if (overflowY === "auto" || overflowY === "scroll") return node;
  }
  return null;
}

function useNearViewport(ref: React.RefObject<Element | null>): boolean {
  const supported = typeof IntersectionObserver !== "undefined";
  const [near, setNear] = React.useState(!supported);
  React.useEffect(() => {
    const element = ref.current;
    if (!supported || !element) return;
    const observer = new IntersectionObserver(
      (entries) => setNear(entries.at(-1)?.isIntersecting ?? false),
      // rootMargin 只对 root 生效：滚动发生在对话容器里，不指明它就得不到提前量。
      { root: scrollParentOf(element), rootMargin: NEAR_MARGIN },
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, [ref, supported]);
  return near;
}

export interface SurfaceSlotProps {
  port: SurfacesPort;
  conversation: SurfaceConversation;
  /** 这一段在对话里的位置；内容变化时不变。 */
  slotKey: string;
  surface: string;
  rowKey: string;
  sessionId: number;
  plugin: SurfacePluginEntry<SurfacePlugin>;
  content: string;
  complete: boolean;
  /** 标明当前这份内容，随 `onUnrecognized` 交回。 */
  attempt: string;
  onUnrecognized: (slotKey: string, surface: string, attempt: string) => void;
  onOpenLink?: (url: string) => void | Promise<void>;
}

/** 一段被接管内容的位置：靠近可视区才有隔离框，离远了收回并留住高度。 */
export const SurfaceSlot = React.memo(function SurfaceSlot(
  props: SurfaceSlotProps,
) {
  const { conversation, slotKey, surface, rowKey } = props;
  const ref = React.useRef<HTMLDivElement>(null);
  const near = useNearViewport(ref);
  const [openCalls, setOpenCalls] = React.useState(0);
  const calling = openCalls > 0;
  useHoldRow(rowKey, calling);
  const shown = near || calling;

  return (
    <div
      ref={ref}
      data-surface={surface}
      style={
        shown
          ? undefined
          : { height: conversation.heightOf(slotKey) ?? UNKNOWN_HEIGHT }
      }
    >
      {shown ? (
        <SurfaceContent {...props} onOpenCallCountChange={setOpenCalls} />
      ) : null}
    </div>
  );
});

function SurfaceContent({
  port,
  conversation,
  slotKey,
  surface,
  sessionId,
  plugin: current,
  content,
  complete,
  attempt,
  onUnrecognized,
  onOpenLink,
  onOpenCallCountChange,
}: SurfaceSlotProps & { onOpenCallCountChange: (count: number) => void }) {
  const { t } = useUiTranslation();
  const plugin = conversation.open(slotKey, surface, current);
  const files = surfaceFilesOf(port);
  const [page, setPage] = React.useState(() =>
    files.cachedPage(plugin.entryHash),
  );
  const [failed, setFailed] = React.useState(false);

  React.useEffect(() => {
    if (page !== undefined || failed) return;
    let alive = true;
    files.loadPage(plugin).then(
      (loaded) => alive && setPage(loaded),
      () => alive && setFailed(true),
    );
    return () => {
      alive = false;
    };
  }, [failed, files, page, plugin]);

  const labels = React.useMemo<SurfaceFrameLabels>(
    () => ({
      collapse: t("surface.collapse"),
      sent: t("surface.sent"),
      sendFailed: t("surface.sendFailed"),
    }),
    [t],
  );
  const { actions, domains, assets } = plugin.ref;
  const assetPaths = React.useMemo(() => Object.keys(assets), [assets]);
  const height = conversation.heightOf(slotKey);

  if (failed) {
    return (
      <div
        role="alert"
        className="flex items-center gap-2 rounded-lg bg-field-fill px-3 py-2 text-aux text-muted-foreground"
      >
        <span>{t("surface.loadFailed")}</span>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          onClick={() => setFailed(false)}
        >
          {t("common.retry")}
        </Button>
      </div>
    );
  }

  if (page === undefined) {
    return (
      <div
        role="status"
        aria-busy="true"
        aria-label={t("surface.loading")}
        style={{ height: height ?? UNKNOWN_HEIGHT }}
      >
        <Skeleton className="size-full rounded-lg" />
      </div>
    );
  }

  const { openCall } = port;
  return (
    <SurfaceFrame
      html={page}
      title={t("surface.title")}
      actions={actions}
      domains={domains}
      assets={assetPaths}
      loadAsset={(path) => files.load(plugin, assets[path]!)}
      content={content}
      complete={complete}
      canSend={false}
      config={current.ref.config}
      labels={labels}
      initialHeight={height}
      onError={() => setFailed(true)}
      onUnrecognized={() => onUnrecognized(slotKey, surface, attempt)}
      onHeightChange={(next) =>
        conversation.rememberHeight(slotKey, surface, next)
      }
      onOpenLink={onOpenLink}
      onOpenCall={
        openCall
          ? (tool, args, { userActivated }) =>
              openCall.call(port, {
                sessionId,
                plugin,
                tool,
                arguments: args,
                userActivated,
              })
          : undefined
      }
      onOpenCallCountChange={onOpenCallCountChange}
    />
  );
}
