import {
  Clock,
  CornerDownRight,
  Hourglass,
  ImageIcon,
  Loader2,
  Lock,
  MoreHorizontal,
  SkipForward,
  Trash2,
  TriangleAlert,
  Undo2,
  X,
  Zap,
  type LucideIcon,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { formatTurnOrigin } from "../transcript/turn-origin";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";
import type { QueuedItem } from "./steer-queue";

type Props = {
  queued: QueuedItem[];
  /** 用户点单条 chip 上的 X（删除，不放回输入框）。由父组件去撤。 */
  onCancel: (id: string) => void;
  /**
   * 用户点单条 chip 上的「撤回到输入框」。宿主负责撤回、对端确认移除之后把原文追加进
   * 输入框。可选：不接的宿主只有删除那一颗，与从前一样。
   */
  onWithdraw?: (id: string) => void;
  /**
   * 用户点行首图标，在「插入当前轮」与「完成后发送」之间切换。只在 `canSwitchMode` 且还
   * 撤得回的条目上可点。请求在途时条目带着 `changing`，连点不会发两次。
   */
  onModeChange?: (id: string, mode: "insert" | "after_turn") => void;
  /** 用户点「立即」。只在 `canSendNow` 的条目上给出；在途标记同上。 */
  onSendNow?: (id: string) => void;
  /** 输入框正在编辑一条历史消息：撤回下来的字会被当成对它的修改，所以先不让撤。 */
  withdrawDisabled?: boolean;
  /** 用户点 header「清空」。清空整条队列由父组件负责。 */
  onClearAll: () => void;
  /** 出错或停止之后没有送到的。空或 null 不渲染；可以与 queued 同时有，横幅在上。 */
  dropped?: QueuedItem[] | null;
  /** 点「恢复为草稿」：领回内容放进输入框由宿主负责。 */
  onRestoreDropped?: () => void;
  /** 点「丢弃」。宿主负责把暂存的那一份扔掉。 */
  onDiscardDropped?: () => void;
  /**
   * 触屏档：没有悬停可看，操作收进一颗 44px 的菜单键，送达方式与每个操作都以文字写在菜单
   * 里；撤回禁用的原因以可见文字出现在条内。
   */
  inputMode?: "touch";
  /**
   * 轮末没送到、已被宿主放回输入框的插话：画成一行「N 条插话没送到，已放回输入框 · 清掉」。
   * 何时显示由宿主定；count 为 0 或不传不渲染。点「清掉」走 onClear（宿主撤掉那次追加）。
   */
  undeliveredNotice?: { count: number; onClear: () => void } | null;
};

// chip 上几颗按钮同一个样式。禁用态（请求在途、编辑中）让出指针，悬停落到外面那一格上。
const chipButtonClass = cn(
  "inline-flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground",
  "disabled:pointer-events-none disabled:opacity-50",
);

const chipIconClass =
  "inline-flex size-5 shrink-0 items-center justify-center text-muted-foreground";

/** 悬停 / 聚焦提示。挂在按钮外面那一格上：禁用的按钮不派发指针事件，理由就看不到了。 */
function Tip({ text, children }: { text: string; children: React.ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className="inline-flex shrink-0 has-disabled:cursor-not-allowed">
          {children}
        </span>
      </TooltipTrigger>
      <TooltipContent side="top">{text}</TooltipContent>
    </Tooltip>
  );
}

function ChipButton({
  icon: Icon,
  label,
  tip = label,
  busy = false,
  disabled,
  onClick,
}: {
  icon: LucideIcon;
  label: string;
  tip?: string;
  /** 正是这颗按钮的请求在途。 */
  busy?: boolean;
  disabled?: boolean;
  onClick: () => void;
}) {
  return (
    <Tip text={tip}>
      <button
        type="button"
        aria-label={label}
        disabled={disabled}
        onClick={onClick}
        className={chipButtonClass}
      >
        {busy ? (
          <Loader2
            className="size-3 animate-spin motion-reduce:animate-none"
            aria-hidden="true"
          />
        ) : (
          <Icon className="size-3" aria-hidden="true" />
        )}
      </button>
    </Tip>
  );
}

/** 一条的来源与正文：带图片的在文字前画图片图标，只有图片的写明几张。放不下时先截短正文。 */
function ItemText({
  item,
  className,
}: {
  item: QueuedItem;
  className: string;
}) {
  const { t } = useUiTranslation();
  const count = item.imageCount ?? item.images?.length ?? 0;
  const source =
    item.source &&
    ("device" in item.source
      ? t("chat.message.fromDevice", { device: item.source.device })
      : formatTurnOrigin(item.source.origin, t));
  const imagesLabel = t("queuedMessages.images", { count });
  return (
    <>
      {source ? (
        <span
          title={source}
          className="max-w-1/2 shrink-0 truncate text-2xs text-muted-foreground"
        >
          {source}
        </span>
      ) : null}
      {count > 0 ? (
        <ImageIcon
          className="size-3 shrink-0 text-muted-foreground"
          {...(item.text
            ? { role: "img", "aria-label": imagesLabel }
            : { "aria-hidden": true })}
        />
      ) : null}
      <span
        data-selectable-text="true"
        title={item.text || undefined}
        className={cn("min-w-0 flex-1 truncate text-xs", className)}
      >
        {item.text || (count > 0 ? imagesLabel : "")}
      </span>
    </>
  );
}

type RowPorts = Pick<
  Props,
  "onCancel" | "onWithdraw" | "onModeChange" | "onSendNow"
> & { withdrawDisabled: boolean; touch: boolean };

/** 还排着的一条。桌面档：行首方式图标 · 正文 · 立即 / 撤回 / 删除（或锁）。 */
function QueuedRow({
  item: q,
  touch,
  withdrawDisabled,
  onCancel,
  onWithdraw,
  onModeChange,
  onSendNow,
}: RowPorts & { item: QueuedItem }) {
  const { t } = useUiTranslation();
  const busy = !!q.withdrawing || !!q.changing;
  const locked = !q.cancellable && !q.pending;

  const nowLabel = q.nowKeepsCommands
    ? t("queuedMessages.nowInsert")
    : t("queuedMessages.nowStop");
  const NowIcon = q.nowKeepsCommands ? Zap : SkipForward;
  const sendNow =
    onSendNow && q.canSendNow && !q.pending && q.mode !== "now"
      ? () => onSendNow(q.id)
      : undefined;

  const otherMode =
    q.mode === "insert"
      ? "after_turn"
      : q.mode === "after_turn"
        ? "insert"
        : undefined;
  const switchMode =
    onModeChange && otherMode && q.canSwitchMode && q.cancellable
      ? () => onModeChange(q.id, otherMode)
      : undefined;

  // 送达方式那一句。桌面档可点时补上「点击改为…」；触屏档点的是菜单，只说状态。
  const inline = !!switchMode && !touch;
  let LeadIcon: LucideIcon = Hourglass;
  let modeLabel = "";
  if (q.mode === "insert") {
    LeadIcon = CornerDownRight;
    modeLabel = inline
      ? t("queuedMessages.mode.insertSwitch")
      : t("queuedMessages.mode.insert");
  } else if (q.mode === "after_turn") {
    LeadIcon = Clock;
    modeLabel = inline
      ? t("queuedMessages.mode.afterTurnSwitch")
      : q.imagesBlockInsert
        ? t("queuedMessages.mode.imagesAfterTurn")
        : t("queuedMessages.mode.afterTurn");
  } else if (q.mode === "now") {
    LeadIcon = NowIcon;
    modeLabel = nowLabel;
  }
  if (q.mode && locked && q.state === "sent") {
    modeLabel = t("queuedMessages.mode.sent");
  }

  const leadIcon = (
    <span
      className={chipIconClass}
      {...(modeLabel
        ? { role: "img", "aria-label": modeLabel }
        : { "aria-hidden": true })}
    >
      <LeadIcon className="size-3" aria-hidden="true" />
    </span>
  );
  // 这一条自己那句说明优先：撤回被拒时它讲的是**这一条**为什么撤不动。
  const lockLabel = q.note ?? t("queuedMessages.locked");
  const lock = (
    <span role="img" aria-label={lockLabel} className={chipIconClass}>
      <Lock className="size-3" aria-hidden="true" />
    </span>
  );

  let actions: React.ReactNode;
  if (q.pending) {
    actions = (
      <span
        role="img"
        aria-label={t("chatComposer.sending")}
        className={chipIconClass}
      >
        <Loader2
          className="size-3 animate-spin motion-reduce:animate-none"
          aria-hidden="true"
        />
      </span>
    );
  } else if (touch) {
    const labelClass = "text-xs font-normal text-muted-foreground";
    actions = (
      <>
        {locked ? lock : null}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              aria-label={t("queuedMessages.actions")}
              disabled={busy}
              className={cn(chipButtonClass, "size-11")}
            >
              {busy ? (
                <Loader2
                  className="size-4 animate-spin motion-reduce:animate-none"
                  aria-hidden="true"
                />
              ) : (
                <MoreHorizontal className="size-4" aria-hidden="true" />
              )}
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" touch className="max-w-72">
            {modeLabel ? (
              <DropdownMenuLabel className={labelClass}>
                {modeLabel}
              </DropdownMenuLabel>
            ) : null}
            {locked ? (
              <DropdownMenuLabel className={labelClass}>
                {lockLabel}
              </DropdownMenuLabel>
            ) : null}
            {switchMode ? (
              <DropdownMenuItem onSelect={switchMode}>
                {otherMode === "insert" ? <CornerDownRight /> : <Clock />}
                {otherMode === "insert"
                  ? t("queuedMessages.mode.toInsert")
                  : t("queuedMessages.mode.toAfterTurn")}
              </DropdownMenuItem>
            ) : null}
            {sendNow ? (
              <DropdownMenuItem onSelect={sendNow}>
                <NowIcon />
                {nowLabel}
              </DropdownMenuItem>
            ) : null}
            {q.cancellable && onWithdraw ? (
              <DropdownMenuItem
                disabled={withdrawDisabled}
                onSelect={() => onWithdraw(q.id)}
              >
                <Undo2 />
                {t("queuedMessages.withdrawOne")}
              </DropdownMenuItem>
            ) : null}
            {q.cancellable ? (
              <DropdownMenuItem onSelect={() => onCancel(q.id)}>
                <X />
                {t("common.delete")}
              </DropdownMenuItem>
            ) : null}
          </DropdownMenuContent>
        </DropdownMenu>
      </>
    );
  } else {
    actions = (
      <>
        {sendNow ? (
          <ChipButton
            icon={NowIcon}
            label={nowLabel}
            busy={q.changing === "now"}
            disabled={busy}
            onClick={sendNow}
          />
        ) : null}
        {q.cancellable && onWithdraw ? (
          <ChipButton
            icon={Undo2}
            label={t("queuedMessages.withdrawOne")}
            tip={
              withdrawDisabled
                ? t("queuedMessages.withdrawDisabledEditing")
                : t("queuedMessages.withdrawOneTitle")
            }
            busy={q.withdrawing}
            disabled={busy || withdrawDisabled}
            onClick={() => onWithdraw(q.id)}
          />
        ) : null}
        {q.cancellable ? (
          <ChipButton
            icon={X}
            label={t("queuedMessages.cancelOne")}
            tip={t("queuedMessages.cancelOneTitle")}
            disabled={busy}
            onClick={() => onCancel(q.id)}
          />
        ) : (
          <Tip text={lockLabel}>{lock}</Tip>
        )}
      </>
    );
  }

  return (
    <li className="flex items-center gap-1.5 rounded-sm bg-card py-1 pr-2 pl-1">
      {inline ? (
        <ChipButton
          icon={LeadIcon}
          label={modeLabel}
          busy={q.changing === "mode"}
          disabled={busy}
          onClick={switchMode}
        />
      ) : modeLabel && !touch ? (
        <Tip text={modeLabel}>{leadIcon}</Tip>
      ) : (
        leadIcon
      )}
      <ItemText item={q} className="text-foreground" />
      <span className="flex shrink-0 items-center gap-0.5">{actions}</span>
    </li>
  );
}

// QueuedMessagesBar 显示这条会话此刻还没被 AI 取走的排队消息。
// 挂在 ChatComposer 内的 card 顶部（编辑模式 banner 同位，走 topSlot），样式上用
// muted 区分于 input 主区，让用户一眼看到「这是缓冲，不是正常输入」。
//
// 空列表时 render null —— 这是组件契约：宿主不必判空，QueuedMessagesBar
// 自己决定可见性。这样 ChatComposer 的 topSlot 一直传 <QueuedMessagesBar/>
// 也不会留空 DOM。
//
// 状态迁移不在这里：队列与本页正在发送的几条怎么合成一份，归两个宿主共用的 ./message-queue。
// 这里只画它算出来的那一份。
export function QueuedMessagesBar({
  queued,
  onCancel,
  onWithdraw,
  onModeChange,
  onSendNow,
  withdrawDisabled = false,
  onClearAll,
  dropped,
  onRestoreDropped,
  onDiscardDropped,
  inputMode,
  undeliveredNotice,
}: Props) {
  const { t } = useUiTranslation();
  const touch = inputMode === "touch";
  const notice =
    undeliveredNotice && undeliveredNotice.count > 0 ? (
      <div
        data-testid="undelivered-notice"
        className="flex items-center gap-2 bg-muted px-3 py-2 text-2xs text-muted-foreground"
      >
        <span className="min-w-0">
          {t("queuedMessages.undelivered.notice", {
            count: undeliveredNotice.count,
          })}
        </span>
        <span aria-hidden="true">·</span>
        <button
          type="button"
          onClick={undeliveredNotice.onClear}
          className={cn(
            "cursor-pointer text-foreground underline-offset-2 hover:underline",
            touch && "inline-flex min-h-11 items-center",
          )}
        >
          {t("queuedMessages.undelivered.clear")}
        </button>
      </div>
    ) : null;
  const droppedBanner =
    dropped && dropped.length > 0 ? (
      <div
        role="alert"
        aria-label={t("queuedMessages.dropped.title", {
          count: dropped.length,
        })}
        className="flex flex-col gap-1.5 bg-destructive-soft px-3 py-2"
      >
        <div className="flex items-center gap-2">
          <TriangleAlert
            className="size-3 shrink-0 text-status-error"
            aria-hidden="true"
          />
          <span className="text-2xs font-semibold text-destructive-text">
            {t("queuedMessages.dropped.title", {
              count: dropped.length,
            })}
          </span>
          <div className="min-w-0 flex-1" />
          <button
            type="button"
            aria-label={t("queuedMessages.dropped.discard")}
            onClick={onDiscardDropped}
            className={cn(
              "inline-flex h-6 cursor-pointer items-center gap-1 rounded-sm bg-destructive/10 px-2 text-2xs font-medium text-destructive-text transition-colors hover:bg-destructive/20 hover:text-destructive-text",
              touch && "min-h-11 shrink-0",
            )}
          >
            {t("queuedMessages.dropped.discard")}
          </button>
          <button
            type="button"
            aria-label={t("queuedMessages.dropped.restore")}
            onClick={onRestoreDropped}
            className={cn(
              "inline-flex h-6 cursor-pointer items-center gap-1 rounded-sm bg-button-fill px-2 text-2xs font-medium text-foreground transition-colors hover:bg-button-fill-hover hover:text-foreground",
              touch && "min-h-11 shrink-0",
            )}
          >
            {t("queuedMessages.dropped.restore")}
          </button>
        </div>
        <ul className="flex flex-col gap-1">
          {dropped.map((q) => (
            <li
              key={q.id}
              className="flex items-center gap-2 rounded-sm bg-card px-2 py-1"
            >
              <TriangleAlert
                className="size-3 shrink-0 text-status-error"
                aria-hidden="true"
              />
              <ItemText item={q} className="text-destructive-text" />
            </li>
          ))}
        </ul>
      </div>
    ) : null;
  if (queued.length === 0) return droppedBanner ?? notice;
  const anyCancellable = queued.some((q) => q.cancellable);

  const showWithdrawReason = touch && !!onWithdraw && withdrawDisabled;

  return (
    <TooltipProvider delayDuration={200}>
      {droppedBanner ?? notice}
      <div
        role="region"
        aria-label={t("queuedMessages.aria")}
        className="flex flex-col gap-1.5 bg-muted px-3 py-2"
      >
        <div className="flex items-center gap-2">
          <Hourglass
            className="size-3 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <span className="text-2xs font-semibold text-foreground">
            {t("queuedMessages.count", { count: queued.length })}
          </span>
          <div className="min-w-0 flex-1" />
          <button
            type="button"
            disabled={!anyCancellable}
            aria-label={t("queuedMessages.clearAria")}
            title={
              anyCancellable
                ? t("queuedMessages.clearTitle")
                : t("queuedMessages.locked")
            }
            onClick={onClearAll}
            className={cn(
              "inline-flex h-6 cursor-pointer items-center gap-1 rounded-sm bg-button-fill px-2 text-2xs font-medium transition-colors",
              "hover:bg-button-fill-hover hover:text-foreground",
              "disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:bg-button-fill",
            )}
          >
            <Trash2 className="size-3" aria-hidden="true" />
            {t("queuedMessages.clear")}
          </button>
        </div>
        <ul className="flex flex-col gap-1">
          {queued.map((q) => (
            <QueuedRow
              key={q.id}
              item={q}
              touch={touch}
              withdrawDisabled={withdrawDisabled}
              onCancel={onCancel}
              onWithdraw={onWithdraw}
              onModeChange={onModeChange}
              onSendNow={onSendNow}
            />
          ))}
        </ul>
        {showWithdrawReason ? (
          <p
            data-testid="withdraw-disabled-reason"
            className="text-2xs text-muted-foreground"
          >
            {t("queuedMessages.withdrawDisabledEditing")}
          </p>
        ) : null}
      </div>
    </TooltipProvider>
  );
}
