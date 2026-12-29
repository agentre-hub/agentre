import * as React from "react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";
import type { SurfaceConversation } from "./conversation";
import { createSurfaceDraftWriter } from "./draft-writer";
import type { SurfaceReply } from "./history";
import { useHoldRow } from "./keep-mounted";
import type {
  SurfaceDraftsPort,
  SurfaceFailure,
  SurfacePlugin,
  SurfacesPort,
} from "./port";
import type {
  SurfaceClaim,
  SurfacePlacement,
  SurfacePluginEntry,
} from "./registry";
import { surfaceFilesOf } from "./surface-files";
import { surfaceContentId, type SurfaceIdentity } from "./identity";
import type { SurfaceSendRequest, SurfaceValues } from "./protocol";
import { SurfaceFrame, type SurfaceFrameLabels } from "./surface-frame";

/** 页面报告高度之前占的高度，与隔离框的默认高度一致。 */
const UNKNOWN_HEIGHT = 120;
/** 离可视区多远就算靠近：提前创建，滚到时已经画好。 */
const NEAR_MARGIN = "800px 0px";
/** 回话离开队列后，等它那条用户消息进对话多久：两者分别推来，隔着执行端写库的时间。 */
const LANDING_GRACE_MS = 1000;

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
  drafts?: SurfaceDraftsPort;
  conversation: SurfaceConversation;
  /** 这一段在对话里的位置；内容变化时不变。 */
  slotKey: string;
  messageId: number;
  placement: SurfacePlacement;
  name: string;
  /** `登记位置:名称`，见 `SurfaceIdentity.surface`。 */
  surface: string;
  index: number;
  digest: string;
  rowKey: string;
  sessionId: number;
  plugin: SurfacePluginEntry<SurfacePlugin>;
  content: string;
  complete: boolean;
  streaming: boolean;
  readOnly?: boolean;
  /** 标明当前这份内容，随 `onUnrecognized` 交回。 */
  attempt: string;
  onUnrecognized: (slotKey: string, surface: string, attempt: string) => void;
  onOpenLink?: (url: string) => void | Promise<void>;
  /** 对话里已经有一条用户消息回答了这一段。 */
  reply?: SurfaceReply;
  /** 回答这一段的消息还排着队。 */
  queuedReply?: SurfaceReply;
  /** 此刻不能发送的原因；为空表示可以。 */
  cannotSendReason?: string;
  /** 完成表示消息已被接收，交回随消息保存的那一份。 */
  onSend: (
    identity: SurfaceIdentity,
    request: SurfaceSendRequest,
  ) => Promise<SurfaceReply>;
}

/**
 * 这一段此刻的已发送结果。对话里的用户消息说了算；消息还没有出现的这段时间，用排队中的或
 * 刚从这里发出去的那一份顶上，行被虚拟列表卸下再挂回也还在。
 */
function useSettledReply({
  conversation,
  slotKey,
  surface,
  digest,
  reply,
  queuedReply,
}: SurfaceSlotProps): SurfaceReply | undefined {
  const [, rerender] = React.useReducer((count: number) => count + 1, 0);
  const replied = conversation.repliedOf(slotKey, digest);
  React.useEffect(() => {
    if (reply) return conversation.forgetReplied(slotKey);
    if (queuedReply) {
      conversation.rememberReplied(slotKey, surface, queuedReply, true);
      return;
    }
    if (!conversation.repliedOf(slotKey, digest)?.queued) return;
    // 离开了队列：那条用户消息过一会儿还没进对话，就是被撤回了。
    const timer = setTimeout(() => {
      conversation.forgetReplied(slotKey);
      rerender();
    }, LANDING_GRACE_MS);
    return () => clearTimeout(timer);
  }, [conversation, slotKey, surface, digest, reply, queuedReply]);
  return reply ?? queuedReply ?? replied?.reply;
}

function readValues(values: unknown): SurfaceValues {
  return typeof values === "object" && values !== null && !Array.isArray(values)
    ? (values as SurfaceValues)
    : {};
}

/** 一段被接管内容的位置：靠近可视区才有隔离框，离远了收回并留住高度。 */
export const SurfaceSlot = React.memo(function SurfaceSlot(
  props: SurfaceSlotProps,
) {
  const {
    drafts,
    conversation,
    slotKey,
    messageId,
    surface,
    index,
    digest,
    rowKey,
    sessionId,
    onSend,
  } = props;
  const ref = React.useRef<HTMLDivElement>(null);
  const near = useNearViewport(ref);
  const [openCalls, setOpenCalls] = React.useState(0);
  // 排进队列的回话可能在应答之前就被撤回，那时可以再发一份：在途的不止一份。
  const [sending, setSending] = React.useState(0);
  const [, rerender] = React.useReducer((count: number) => count + 1, 0);
  // 页面收回就没有人接调用的消息与发送结果，也没有人记得正在发送。
  const busy = openCalls > 0 || sending > 0;
  useHoldRow(rowKey, busy);
  const shown = near || busy;
  const reply = useSettledReply(props);

  const identity = React.useMemo<SurfaceIdentity>(
    () => ({ message: messageId, surface, index, digest }),
    [messageId, surface, index, digest],
  );
  const draftWriter = React.useMemo(
    () => createSurfaceDraftWriter(drafts),
    [drafts],
  );
  React.useEffect(
    () => () => draftWriter.flush(),
    [draftWriter, sessionId, messageId, surface, index, digest],
  );

  // 已定格（包括其他设备回答）：立刻取消在途草稿写入并清掉本机草稿。
  React.useEffect(() => {
    if (!reply) return;
    conversation.forgetDraft(slotKey);
    draftWriter.clear(sessionId, identity);
  }, [conversation, draftWriter, identity, reply, sessionId, slotKey]);

  const send = async (request: SurfaceSendRequest) => {
    setSending((count) => count + 1);
    const outgoing = conversation.startReply(slotKey, surface);
    try {
      const sent = await onSend(identity, request);
      // 进过队列的由 useSettledReply 跟着队列走，此刻可能已经撤回、又在填了。
      if (outgoing.queued) return;
      conversation.forgetDraft(slotKey);
      draftWriter.clear(sessionId, identity);
      conversation.rememberReplied(slotKey, surface, sent, false);
      rerender();
    } finally {
      setSending((count) => count - 1);
    }
  };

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
        <SurfaceContent
          {...props}
          identity={identity}
          draftWriter={draftWriter}
          reply={reply}
          onSendRequest={send}
          onOpenCallCountChange={setOpenCalls}
        />
      ) : null}
    </div>
  );
});

function SurfaceContent({
  port,
  drafts,
  conversation,
  slotKey,
  placement,
  name,
  surface,
  digest,
  sessionId,
  plugin: current,
  content,
  complete,
  streaming,
  readOnly,
  attempt,
  onUnrecognized,
  onOpenLink,
  identity,
  draftWriter,
  reply,
  cannotSendReason,
  onSendRequest,
  onOpenCallCountChange,
}: SurfaceSlotProps & {
  identity: SurfaceIdentity;
  draftWriter: ReturnType<typeof createSurfaceDraftWriter>;
  onSendRequest: (request: SurfaceSendRequest) => Promise<void>;
  onOpenCallCountChange: (count: number) => void;
}) {
  const { t } = useUiTranslation();
  const plugin = conversation.open(slotKey, surface, current);
  const claim: SurfaceClaim = { placement, name };
  const files = surfaceFilesOf(port);
  const [page, setPage] = React.useState(() =>
    files.cachedPage(plugin.entryHash),
  );
  const [failed, setFailed] = React.useState(false);
  const fail = (stage: SurfaceFailure["stage"], message: string) => {
    setFailed(true);
    port.reportFailure?.({
      sessionId,
      messageId: identity.message,
      pluginKey: plugin.pluginKey,
      version: plugin.version,
      surface,
      stage,
      message,
    });
  };
  const failRef = React.useRef(fail);
  React.useLayoutEffect(() => {
    failRef.current = fail;
  });

  // 隔离框因滚远被回收时，先把防抖中的草稿落盘。
  React.useEffect(() => () => draftWriter.flush(), [draftWriter]);

  React.useEffect(() => {
    if (page !== undefined || failed) return;
    let alive = true;
    files.loadPage(plugin).then(
      (loaded) => alive && setPage(loaded),
      (error) => {
        if (!alive) return;
        failRef.current(
          "load",
          error instanceof Error ? error.message : String(error),
        );
      },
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
  const submitted = React.useMemo(
    () => (reply ? { values: readValues(reply.values) } : null),
    [reply],
  );
  // 流式未写完时内容摘要还在变化，不读写草稿；已定格的内容永不接收草稿。
  const canDraft = !(streaming && !complete) && !reply;
  const initialDraft = React.useMemo<SurfaceValues | null>(() => {
    if (!canDraft) return null;
    if (drafts) {
      try {
        const loaded = drafts.load(sessionId, identity);
        if (loaded !== undefined) return loaded;
      } catch {
        // 存储不可用或损坏时静默退回对话内内存态。
      }
    }
    return conversation.draftOf(slotKey, digest) ?? null;
  }, [canDraft, conversation, digest, drafts, identity, sessionId, slotKey]);

  const handleDraft = (values: SurfaceValues | null) => {
    if (!canDraft) return;
    if (values === null) {
      conversation.forgetDraft(slotKey);
      draftWriter.clear(sessionId, identity);
      return;
    }
    conversation.rememberDraft(slotKey, surface, digest, values);
    draftWriter.schedule(sessionId, identity, values);
  };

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
      claim={claim}
      content={content}
      complete={complete}
      canSend={!cannotSendReason}
      readOnly={readOnly}
      cannotSendReason={cannotSendReason}
      draft={initialDraft}
      reply={submitted}
      onDraft={handleDraft}
      onSend={onSendRequest}
      config={current.ref.config}
      labels={labels}
      initialHeight={height}
      onError={({ phase, message }) => fail(phase, message)}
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
                surface: {
                  ...claim,
                  contentId: surfaceContentId(identity),
                },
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
