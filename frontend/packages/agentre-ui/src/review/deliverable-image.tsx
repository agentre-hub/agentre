// 图片交付物卡：限高显示、点图（或键盘按钮）放置编号标点（百分比坐标，缩放不跑）、
// 按创建顺序编号、旧版本标点留在旧图只读并列为「已过时」+「第 N 轮的图」、
// 点开 agentre-ui 的 ImageViewer 看大图；「自上一轮以来」时新旧两版并排（窄屏上下叠）。
import { Image as ImageIcon, MapPin, Maximize2 } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { ImageViewer, type ViewerImage } from "../image-viewer/image-viewer";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";

import { AttachmentPortsContext, formatFileSize } from "./attachments";
import {
  DeliverableCardHeader,
  DeliverableUnavailable,
} from "./deliverable-file";
import { isThreadOnPrevVersion, resolveDeliverableThread } from "./outdated";
import { CommentEditor, ThreadCard, type ThreadUi } from "./thread";
import type {
  Attachment,
  DeliverableAttachment,
  DiffRange,
  LiveSessionsMap,
  ReplyThreadInput,
  ReviewThread,
} from "./types";

type PinDraft = {
  id?: string;
  x: number;
  y: number;
  pin: number;
  text: string;
  attachments: Attachment[];
};

function ImageCanvas({
  src,
  alt,
  pins,
  draftPin,
  readOnly,
  highlightedId,
  onHoverPin,
  onSelectPin,
  onPlacePin,
  onOpenViewer,
  viewerBtnRef,
  testId,
}: {
  src: string;
  alt: string;
  pins: {
    id: string;
    x: number;
    y: number;
    pin: number;
    resolved?: boolean;
    draft?: boolean;
  }[];
  draftPin?: { x: number; y: number; pin: number } | null;
  readOnly: boolean;
  highlightedId: string | null;
  onHoverPin: (id: string | null) => void;
  onSelectPin: (id: string) => void;
  onPlacePin?: (x: number, y: number) => void;
  onOpenViewer: () => void;
  viewerBtnRef?: React.RefObject<HTMLButtonElement | null>;
  testId?: string;
}) {
  const { t } = useUiTranslation();
  const imgRef = React.useRef<HTMLImageElement>(null);

  const handleImageClick = (e: React.MouseEvent<HTMLDivElement>) => {
    if (readOnly || !onPlacePin || !imgRef.current) return;
    if ((e.target as HTMLElement).closest("button")) return;
    const rect = imgRef.current.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;
    const x =
      Math.round(
        Math.max(
          2,
          Math.min(98, ((e.clientX - rect.left) / rect.width) * 100),
        ) * 10,
      ) / 10;
    const y =
      Math.round(
        Math.max(
          2,
          Math.min(98, ((e.clientY - rect.top) / rect.height) * 100),
        ) * 10,
      ) / 10;
    onPlacePin(x, y);
  };

  return (
    <div className="relative flex items-center justify-center rounded-lg bg-field-fill p-3">
      <div
        data-testid={testId ?? "image-pin-canvas"}
        title={
          !readOnly && onPlacePin
            ? t("review.deliverable.clickToPin")
            : undefined
        }
        onClick={handleImageClick}
        className={cn(
          "relative inline-block max-w-full",
          !readOnly && onPlacePin && "cursor-crosshair",
        )}
      >
        <img
          ref={imgRef}
          src={src}
          alt={alt}
          draggable={false}
          className="block max-h-[420px] max-w-full rounded object-contain select-none"
        />
        {pins.map((p) => {
          const active = highlightedId === p.id;
          return (
            <button
              key={p.id}
              type="button"
              data-testid="image-pin"
              data-pin={p.pin}
              data-thread-id={p.id}
              data-readonly={readOnly ? "true" : undefined}
              aria-label={t("review.comment.pinLabel", { pin: p.pin })}
              style={{ left: `${p.x}%`, top: `${p.y}%` }}
              onMouseEnter={() => onHoverPin(p.id)}
              onMouseLeave={() => onHoverPin(null)}
              onFocus={() => onHoverPin(p.id)}
              onBlur={() => onHoverPin(null)}
              onClick={(e) => {
                e.stopPropagation();
                onSelectPin(p.id);
              }}
              className={cn(
                "absolute flex size-6 -translate-x-1/2 -translate-y-1/2 cursor-pointer items-center justify-center rounded-full font-mono text-2xs font-bold shadow-[0_0_0_2px_var(--background),0_2px_6px_rgba(0,0,0,0.28)] transition-transform focus-visible:focus-outline",
                p.resolved
                  ? "bg-muted-foreground text-background opacity-75"
                  : "bg-primary text-primary-foreground",
                active && "z-20 scale-115",
              )}
            >
              {p.pin}
            </button>
          );
        })}
        {draftPin ? (
          <span
            data-testid="image-pin-draft"
            style={{ left: `${draftPin.x}%`, top: `${draftPin.y}%` }}
            className="pointer-events-none absolute z-20 flex size-6 -translate-x-1/2 -translate-y-1/2 scale-110 items-center justify-center rounded-full bg-primary font-mono text-2xs font-bold text-primary-foreground shadow-[0_0_0_2px_var(--background),0_2px_8px_rgba(0,0,0,0.3)]"
          >
            {draftPin.pin}
          </span>
        ) : null}
      </div>
      <TooltipProvider delayDuration={300}>
        <div className="absolute top-2 right-2 flex items-center gap-1">
          {!readOnly && onPlacePin ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  type="button"
                  variant="secondary"
                  size="icon-xs"
                  data-testid="image-add-pin-kb"
                  aria-label={t("review.deliverable.addPinKeyboard")}
                  onClick={(e) => {
                    e.stopPropagation();
                    onPlacePin(50, 50);
                  }}
                  className="cursor-pointer shadow-xs"
                >
                  <MapPin className="size-3.5" aria-hidden="true" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="left">
                {t("review.deliverable.addPinKeyboard")}
              </TooltipContent>
            </Tooltip>
          ) : null}
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                ref={viewerBtnRef}
                type="button"
                variant="secondary"
                size="icon-xs"
                data-testid="image-open-viewer"
                aria-label={t("review.deliverable.openViewer")}
                onClick={(e) => {
                  e.stopPropagation();
                  onOpenViewer();
                }}
                className="cursor-pointer shadow-xs"
              >
                <Maximize2 className="size-3.5" aria-hidden="true" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="left">
              {t("review.deliverable.openViewer")}
            </TooltipContent>
          </Tooltip>
        </div>
      </TooltipProvider>
    </div>
  );
}

export function DeliverableImageCard({
  item,
  round,
  range,
  threads,
  ui,
  live,
  seen = false,
  readOnly,
  compact,
  bare,
  onToggleViewed,
  onRetry,
  onAddPinThread,
  onUpdateDraft,
  onDeleteDraft,
  onReply,
  onResolve,
  onSwitchToIncremental,
}: {
  item: DeliverableAttachment;
  round: number;
  range: DiffRange;
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  seen?: boolean;
  readOnly: boolean;
  compact?: boolean;
  bare?: boolean;
  onToggleViewed?: () => void;
  onRetry: () => void;
  onAddPinThread: (
    pin: { x: number; y: number; pin: number },
    body: string,
    attachments?: Attachment[],
  ) => Promise<unknown> | void;
  onUpdateDraft: (
    threadId: string,
    body: string,
    attachments?: Attachment[],
  ) => Promise<unknown> | void;
  onDeleteDraft: (threadId: string) => void;
  onReply: (
    threadId: string,
    input: ReplyThreadInput,
  ) => void | Promise<unknown>;
  onResolve: (threadId: string, resolved: boolean) => void | Promise<unknown>;
  onSwitchToIncremental?: () => void;
}) {
  const { t } = useUiTranslation();
  const attPorts = React.useContext(AttachmentPortsContext);
  const [resolvedUrl, setResolvedUrl] = React.useState<string | undefined>(
    item.url,
  );
  const [selectedOldVersion, setSelectedOldVersion] = React.useState<{
    attachmentId: string;
    round: number;
  } | null>(null);
  const [oldVersionUrls, setOldVersionUrls] = React.useState<
    Record<string, string>
  >({});
  const [editing, setEditing] = React.useState<PinDraft | null>(null);
  const [hoveredId, setHoveredId] = React.useState<string | null>(null);
  const [viewerIndex, setViewerIndex] = React.useState<number | null>(null);
  const viewerBtnRef = React.useRef<HTMLButtonElement | null>(null);

  React.useEffect(() => {
    setSelectedOldVersion(null);
  }, [item.id, range.kind]);

  React.useEffect(() => {
    setResolvedUrl(item.url);
    if (item.url || !attPorts.attachmentUrl || item.unavailable) return;
    let alive = true;
    void attPorts
      .attachmentUrl({
        id: item.id,
        sha256: item.sha256,
        name: item.name,
        size: item.size,
        mime: item.mime,
      })
      .then((u) => {
        if (alive) setResolvedUrl(u);
      })
      .catch(() => {
        // 加载失败时保持空 URL
      });
    return () => {
      alive = false;
    };
  }, [attPorts, item]);

  const selectedMatchesPrev = Boolean(
    selectedOldVersion &&
    item.prevUrl &&
    (item.prevId
      ? selectedOldVersion.attachmentId === item.prevId
      : item.status === "modified" &&
        selectedOldVersion.round === Math.max(1, round - 1)),
  );

  React.useEffect(() => {
    if (!selectedOldVersion || selectedMatchesPrev) return;
    const targetId = selectedOldVersion.attachmentId;
    if (!targetId || oldVersionUrls[targetId] || !attPorts.attachmentUrl) {
      return;
    }
    let alive = true;
    void attPorts
      .attachmentUrl({
        id: targetId,
        sha256: targetId,
        name: item.name,
        size: 0,
        mime: item.mime,
      })
      .then((u) => {
        if (alive && u) {
          setOldVersionUrls((prev) => ({ ...prev, [targetId]: u }));
        }
      })
      .catch(() => {
        // 历史版本取不到 URL 时保持当前展示
      });
    return () => {
      alive = false;
    };
  }, [
    attPorts,
    item.mime,
    item.name,
    oldVersionUrls,
    selectedMatchesPrev,
    selectedOldVersion,
  ]);

  const defaultIncrementalCompare =
    range.kind === "incremental" &&
    item.status === "modified" &&
    Boolean(item.prevUrl);

  const compareLeftUrl = selectedOldVersion
    ? selectedMatchesPrev
      ? item.prevUrl
      : oldVersionUrls[selectedOldVersion.attachmentId]
    : defaultIncrementalCompare
      ? item.prevUrl
      : undefined;

  const compareLeftRound = selectedOldVersion
    ? selectedOldVersion.round
    : Math.max(1, round - 1);

  const compareMode = Boolean(compareLeftUrl) && Boolean(resolvedUrl);

  // 当前版本的标点按创建时间排在前面，旧版本的已过时标点按创建时间排在后面；序号沿用宿主分配的 anchor.pin。
  const orderedPins = React.useMemo(() => {
    const raw = threads
      .filter((th) => th.anchor.kind === "imagePin")
      .map((th) => {
        const a = th.anchor as Extract<typeof th.anchor, { kind: "imagePin" }>;
        const res = resolveDeliverableThread(th, {
          item,
          shownRound: round,
        });
        return {
          thread: th,
          anchor: a,
          resolved: res,
          isOld: Boolean(res.oldImageRound) || res.outdated,
        };
      });
    const byTime = (a: (typeof raw)[number], b: (typeof raw)[number]) =>
      (a.thread.messages[0]?.at ?? 0) - (b.thread.messages[0]?.at ?? 0) ||
      a.anchor.pin - b.anchor.pin;
    const curr = raw.filter((x) => !x.isOld).sort(byTime);
    const old = raw.filter((x) => x.isOld).sort(byTime);
    return [...curr, ...old];
  }, [item, round, threads]);

  const pinThreads = React.useMemo(
    () => orderedPins.map((x) => x.thread),
    [orderedPins],
  );
  const unresolved = pinThreads.filter((c) => !c.resolved).length;
  const maxPin = orderedPins.reduce((m, x) => Math.max(m, x.anchor.pin), 0);

  const oldPins = orderedPins
    .filter((x) => {
      if (!x.isOld || x.resolved.removed) return false;
      if (selectedOldVersion) {
        return x.anchor.attachmentId === selectedOldVersion.attachmentId;
      }
      return isThreadOnPrevVersion(x.thread, item, round);
    })
    .map((x) => ({
      id: x.thread.id,
      x: x.anchor.x,
      y: x.anchor.y,
      pin: x.anchor.pin,
      resolved: x.thread.resolved,
      draft: x.thread.draft,
    }));

  const currPins = orderedPins
    .filter((x) => !x.isOld && !x.resolved.removed)
    .map((x) => ({
      id: x.thread.id,
      x: x.anchor.x,
      y: x.anchor.y,
      pin: x.anchor.pin,
      resolved: x.thread.resolved,
      draft: x.thread.draft,
    }));

  const viewerImages: ViewerImage[] = React.useMemo(() => {
    const list: ViewerImage[] = [];
    if (compareMode && compareLeftUrl) {
      list.push({
        dataUrl: compareLeftUrl,
        mediaType: item.mime,
        name: `${item.name} (${t("review.deliverable.compareLeft", { n: compareLeftRound })})`,
      });
    }
    if (resolvedUrl) {
      list.push({
        dataUrl: resolvedUrl,
        mediaType: item.mime,
        name: compareMode
          ? `${item.name} (${t("review.deliverable.compareRight", { n: round })})`
          : item.name,
      });
    }
    return list;
  }, [
    compareLeftRound,
    compareLeftUrl,
    compareMode,
    resolvedUrl,
    item.mime,
    item.name,
    round,
    t,
  ]);

  const scrollToThread = (tid: string) => {
    setHoveredId(tid);
    const escaped =
      typeof CSS !== "undefined" && typeof CSS.escape === "function"
        ? CSS.escape(tid)
        : tid;
    const el = document.querySelector<HTMLElement>(
      `[data-testid="review-thread"][data-thread-id="${escaped}"]`,
    );
    el?.scrollIntoView({ block: "nearest" });
  };

  const hasThreadsPane = pinThreads.length > 0 || editing !== null;

  const renderPinThreads = (inCompare: boolean) => (
    <>
      {orderedPins
        .filter((x) => x.thread.id !== editing?.id)
        .map(({ thread: th, anchor: a, resolved: res }) => {
          return (
            <ThreadCard
              key={th.id}
              compactPadding
              thread={th}
              ui={ui}
              live={live}
              readOnly={readOnly}
              highlighted={hoveredId === th.id}
              removed={res.removed}
              oldImageRound={res.oldImageRound}
              onSelectOldImageRound={
                res.oldImageRound
                  ? () => {
                      setSelectedOldVersion({
                        attachmentId: a.attachmentId,
                        round: res.oldImageRound!,
                      });
                      if (
                        !inCompare &&
                        item.status === "modified" &&
                        isThreadOnPrevVersion(th, item, round)
                      ) {
                        onSwitchToIncremental?.();
                      }
                      setHoveredId(th.id);
                    }
                  : undefined
              }
              onHoverChange={(h) => setHoveredId(h ? th.id : null)}
              onReply={(input) => onReply(th.id, input)}
              onResolve={(r) => onResolve(th.id, r)}
              onEditDraft={() =>
                setEditing({
                  id: th.id,
                  x: a.x,
                  y: a.y,
                  pin: a.pin,
                  text: th.messages[0]?.body ?? "",
                  attachments: th.messages[0]?.attachments ?? [],
                })
              }
              onDeleteDraft={() => onDeleteDraft(th.id)}
            />
          );
        })}
      {editing ? (
        <CommentEditor
          compactPadding
          anchor={{
            kind: "imagePin",
            attachmentId: item.id,
            name: item.name,
            x: editing.x,
            y: editing.y,
            pin: editing.pin,
          }}
          text={editing.text}
          attachments={editing.attachments}
          existing={Boolean(editing.id)}
          onChange={(text) => setEditing((e) => (e ? { ...e, text } : e))}
          onAttachmentsChange={(next) =>
            setEditing((e) =>
              e
                ? {
                    ...e,
                    attachments:
                      typeof next === "function" ? next(e.attachments) : next,
                  }
                : e,
            )
          }
          onCancel={() => setEditing(null)}
          onSubmit={() => {
            const e = editing;
            if (!e.text.trim() && e.attachments.length === 0) return;
            const atts = e.attachments.length > 0 ? e.attachments : undefined;
            const req = e.id
              ? onUpdateDraft(e.id, e.text.trim(), atts)
              : onAddPinThread(
                  { x: e.x, y: e.y, pin: e.pin },
                  e.text.trim(),
                  atts,
                );
            return Promise.resolve(req).then(() => {
              setEditing(null);
            });
          }}
        />
      ) : null}
    </>
  );

  return (
    <section
      data-review-deliverable={item.id}
      data-name={item.name}
      data-deliverable-kind="image"
      className="mb-2 bg-sheet"
    >
      {bare ? null : (
        <DeliverableCardHeader
          title={item.name}
          icon={<ImageIcon className="size-3.5" aria-hidden="true" />}
          status={item.status}
          meta={
            <span className="shrink-0 font-mono text-2xs text-muted-foreground">
              {item.width && item.height
                ? `${item.width}×${item.height} · `
                : ""}
              {formatFileSize(item.size)}
            </span>
          }
          unresolved={unresolved}
          seen={seen}
          onToggleViewed={onToggleViewed}
          copyText={item.name}
        />
      )}
      {seen ? null : item.status === "deleted" ? (
        <div className="bg-sheet">
          <div className="px-4 py-4 text-xs text-muted-foreground">
            {t("review.deliverable.deletedHint")}
          </div>
          {pinThreads.length > 0 ? (
            <div className="px-4 pb-3">{renderPinThreads(false)}</div>
          ) : null}
        </div>
      ) : item.unavailable ? (
        <DeliverableUnavailable
          name={item.name}
          unavailable={item.unavailable}
          onRetry={onRetry}
        />
      ) : (
        <div className="bg-sheet p-4">
          {compareMode ? (
            <div
              data-testid="image-compare"
              className="grid grid-cols-1 gap-3 min-[760px]:grid-cols-2"
            >
              <div className="flex min-w-0 flex-col gap-1.5">
                <span className="text-2xs font-medium text-muted-foreground">
                  {t("review.deliverable.compareLeft", {
                    n: compareLeftRound,
                  })}
                </span>
                <ImageCanvas
                  testId="image-compare-prev"
                  src={compareLeftUrl!}
                  alt={`${item.name} v${compareLeftRound}`}
                  pins={oldPins}
                  readOnly
                  highlightedId={hoveredId}
                  onHoverPin={setHoveredId}
                  onSelectPin={scrollToThread}
                  onOpenViewer={() => setViewerIndex(0)}
                />
              </div>
              <div className="flex min-w-0 flex-col gap-1.5">
                <span className="text-2xs font-medium text-muted-foreground">
                  {t("review.deliverable.compareRight", { n: round })}
                </span>
                <ImageCanvas
                  testId="image-compare-curr"
                  src={resolvedUrl!}
                  alt={`${item.name} v${round}`}
                  pins={currPins}
                  draftPin={
                    editing && !editing.id
                      ? { x: editing.x, y: editing.y, pin: editing.pin }
                      : null
                  }
                  readOnly={readOnly}
                  highlightedId={hoveredId}
                  onHoverPin={setHoveredId}
                  onSelectPin={scrollToThread}
                  onPlacePin={(x, y) =>
                    setEditing({
                      x,
                      y,
                      pin: maxPin + 1,
                      text: "",
                      attachments: [],
                    })
                  }
                  onOpenViewer={() => setViewerIndex(1)}
                  viewerBtnRef={viewerBtnRef}
                />
              </div>
            </div>
          ) : (
            <div
              className={cn(
                "grid grid-cols-1 gap-4",
                hasThreadsPane &&
                  !compact &&
                  "min-[960px]:grid-cols-[minmax(0,1fr)_340px]",
              )}
            >
              <div className="min-w-0">
                {resolvedUrl ? (
                  <ImageCanvas
                    src={resolvedUrl}
                    alt={item.name}
                    pins={currPins}
                    draftPin={
                      editing && !editing.id
                        ? { x: editing.x, y: editing.y, pin: editing.pin }
                        : null
                    }
                    readOnly={readOnly}
                    highlightedId={hoveredId}
                    onHoverPin={setHoveredId}
                    onSelectPin={scrollToThread}
                    onPlacePin={(x, y) =>
                      setEditing({
                        x,
                        y,
                        pin: maxPin + 1,
                        text: "",
                        attachments: [],
                      })
                    }
                    onOpenViewer={() => setViewerIndex(0)}
                    viewerBtnRef={viewerBtnRef}
                  />
                ) : null}
              </div>
              {hasThreadsPane ? (
                <div
                  data-testid="image-pin-threads"
                  className="flex min-w-0 flex-col gap-1"
                >
                  {renderPinThreads(false)}
                </div>
              ) : null}
            </div>
          )}

          {compareMode && hasThreadsPane ? (
            <div
              data-testid="image-pin-threads"
              className="mt-3 flex flex-col gap-1.5 pt-1"
            >
              {renderPinThreads(true)}
            </div>
          ) : null}
        </div>
      )}
      {viewerImages.length > 0 ? (
        <ImageViewer
          images={viewerImages}
          startIndex={viewerIndex ?? 0}
          open={viewerIndex !== null}
          onOpenChange={(open) => {
            if (!open) setViewerIndex(null);
          }}
          returnFocusTo={viewerBtnRef}
        />
      ) : null}
    </section>
  );
}
