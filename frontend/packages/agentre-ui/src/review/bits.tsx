// 列表与详情共用的小件：状态、git 宿主、人（我 / agent）、分支对、关联任务签。
import {
  CircleCheck,
  CircleDot,
  CircleX,
  Cloud,
  FilePen,
  GitMerge,
  Laptop,
  Server,
  SquareKanban,
  ChevronDown,
  ChevronRight,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { FailureDetail } from "../transcript/failure-detail";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";

import { TOUCH_ICON_BUTTON } from "./touch-classes";
import type {
  DeliveryResult,
  Person,
  ReviewHost,
  ReviewStatus,
  ReviewTaskLink,
  UpstreamErrorCode,
} from "./types";

const STATUS_META: Record<
  ReviewStatus,
  { icon: typeof CircleDot; cls: string; iconCls: string }
> = {
  pending: {
    icon: CircleDot,
    cls: "bg-primary/12 text-primary-text",
    iconCls: "text-primary-text",
  },
  changes: {
    icon: FilePen,
    cls: "bg-status-waiting-bg text-status-waiting-text",
    iconCls: "text-status-waiting-text",
  },
  approved: {
    icon: CircleCheck,
    cls: "bg-status-running-bg text-status-running-text",
    iconCls: "text-status-running-text",
  },
  merged: {
    icon: GitMerge,
    cls: "bg-button-fill text-foreground",
    iconCls: "text-foreground",
  },
  closed: {
    icon: CircleX,
    cls: "bg-button-fill text-muted-foreground",
    iconCls: "text-muted-foreground",
  },
};

export function StatusIcon({
  status,
  className,
}: {
  status: ReviewStatus;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const { icon: Icon, iconCls } = STATUS_META[status];
  return (
    <Icon
      aria-label={t(`review.status.${status}`)}
      className={cn("size-4 shrink-0", iconCls, className)}
    />
  );
}

export function StatusBadge({
  status,
  className,
}: {
  status: ReviewStatus;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const { icon: Icon, cls } = STATUS_META[status];
  return (
    <span
      data-testid="review-status"
      data-status={status}
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1 rounded-full px-2 text-2xs font-medium",
        cls,
        className,
      )}
    >
      <Icon className="size-3" aria-hidden="true" />
      {t(`review.status.${status}`)}
    </span>
  );
}

/**
 * 「本机」相对观看者而言：桌面端看本机项目显示「本机」；网页端看同一台桌面机显示设备名。
 * 宿主在根部通过本 Context 声明，默认按桌面端处理。
 */
export const ReviewViewerContext = React.createContext<{
  localIsViewer: boolean;
}>({ localIsViewer: true });

export function useHostLabel(): (host: ReviewHost) => string {
  const { t } = useUiTranslation();
  const { localIsViewer } = React.useContext(ReviewViewerContext);
  return (host) =>
    host.kind === "server"
      ? t("review.host.server")
      : host.kind === "local" && localIsViewer
        ? t("review.host.local")
        : (host.deviceName ?? t("review.host.device"));
}

export function HostChip({
  host,
  className,
}: {
  host: ReviewHost;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const Icon =
    host.kind === "server" ? Cloud : host.kind === "local" ? Laptop : Server;
  const label = useHostLabel()(host);
  return (
    <span
      data-testid="review-host"
      data-host={host.kind}
      title={host.online ? label : `${label} · ${t("review.host.offline")}`}
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1 rounded bg-muted px-1.5 text-3xs text-muted-foreground",
        className,
      )}
    >
      <Icon className="size-3" aria-hidden="true" />
      <span className="truncate">{label}</span>
      {host.online ? null : (
        <>
          <span
            aria-hidden="true"
            className="size-1.5 rounded-full bg-border-strong"
          />
          <span>{t("review.host.offline")}</span>
        </>
      )}
    </span>
  );
}

export function PersonAvatar({
  person,
  size = "xs",
  className,
}: {
  person: Person;
  size?: "xs" | "sm";
  className?: string;
}) {
  const { t } = useUiTranslation();
  if (person.kind === "me") {
    const me = t("review.me");
    return (
      <AgentAvatar
        name={me}
        initials={me}
        color="neutral"
        size={size}
        className={cn(
          "!bg-foreground/12 !text-foreground ring-1 ring-inset ring-border/70",
          className,
        )}
      />
    );
  }
  return (
    <AgentAvatar
      name={person.name}
      color={person.color}
      iconKey={person.avatarIcon}
      avatarDataUrl={person.avatarDataUrl}
      size={size}
      className={className}
    />
  );
}

export function PersonChip({
  person,
  className,
}: {
  person: Person;
  className?: string;
}) {
  const { t } = useUiTranslation();
  return (
    <span
      className={cn(
        "inline-flex min-w-0 items-center gap-1.5 text-xs",
        className,
      )}
    >
      <PersonAvatar person={person} />
      <span className="truncate">
        {person.kind === "me" ? t("review.me") : person.name}
      </span>
    </span>
  );
}

export function personName(p: Person, me: string): string {
  return p.kind === "me" ? me : p.name;
}

/** 展示用短哈希：取前 8 位，完整哈希放在 title 属性中供悬停查看。 */
export function shortSha(sha: string): string {
  return sha.slice(0, 8);
}

const KNOWN_UPSTREAM_CODES = new Set<string>([
  "diverged",
  "authFailed",
  "network",
  "rejected",
]);

export function isKnownUpstreamCode(code?: string): code is UpstreamErrorCode {
  return Boolean(code && KNOWN_UPSTREAM_CODES.has(code));
}

/** 根据写操作返回的投递状态弹 toast：queued / failed 覆盖默认成功提示，sent 或未提供时走原有提示。 */
export function notifyDelivery(
  delivery: DeliveryResult | undefined,
  t: (key: string) => string,
  onSent?: () => void,
): void {
  if (delivery?.state === "queued") {
    toast.info(t("review.delivery.queued"));
    return;
  }
  if (delivery?.state === "failed") {
    toast.error(
      t("review.delivery.failed"),
      delivery.error
        ? { description: <FailureDetail detail={delivery.error} /> }
        : undefined,
    );
    return;
  }
  onSent?.();
}

export function BranchPair({
  source,
  base,
  className,
}: {
  source: string;
  base: string;
  className?: string;
}) {
  return (
    <span
      data-selectable-text="true"
      className={cn(
        "inline-flex min-w-0 items-center gap-1 font-mono text-2xs text-muted-foreground",
        className,
      )}
    >
      <span className="truncate text-foreground">{source}</span>
      <span aria-hidden="true">→</span>
      <span className="truncate">{base}</span>
    </span>
  );
}

/**
 * 关联的看板任务：可选 `#number` + 标题 · 所在列。
 * 传入 `onOpen` 时渲染为按钮（详情页头），否则为静态签（列表行内避免按钮套按钮）。
 */
export function TaskChip({
  task,
  onOpen,
  className,
}: {
  task: ReviewTaskLink;
  onOpen?: () => void;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const body = (
    <>
      <SquareKanban className="size-3 shrink-0" aria-hidden="true" />
      {task.number != null ? (
        <span className="shrink-0 font-mono text-primary-text">
          #{task.number}
        </span>
      ) : null}
      <span className="min-w-0 truncate text-foreground">{task.title}</span>
      <span aria-hidden="true">·</span>
      <span className="shrink-0">{t(`board.stages.${task.stage}`)}</span>
    </>
  );
  const cls = cn(
    "inline-flex h-5 min-w-0 max-w-[18rem] shrink items-center gap-1 rounded bg-muted px-1.5 text-3xs text-muted-foreground",
    className,
  );
  return onOpen ? (
    <button
      type="button"
      data-testid="review-task-chip"
      data-task-id={task.id}
      title={t("review.task.chipTitle", { title: task.title })}
      onClick={onOpen}
      className={cn(
        isTouch && TOUCH_HIT_AREA,
        cls,
        "cursor-pointer transition-colors hover:bg-accent focus-visible:focus-outline",
      )}
    >
      {body}
    </button>
  ) : (
    <span data-testid="review-row-task" data-task-id={task.id} className={cls}>
      {body}
    </span>
  );
}

/** 文件 / 交付物卡头最左边的折叠键：看过的收起，点一下再展开。 */
export function CollapseToggle({
  collapsed,
  onToggle,
}: {
  collapsed: boolean;
  onToggle: () => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const Icon = collapsed ? ChevronRight : ChevronDown;
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-xs"
      aria-label={
        collapsed ? t("review.diff.expandFile") : t("review.diff.collapseFile")
      }
      onClick={onToggle}
      className={cn(
        "size-5 rounded text-muted-foreground hover:text-muted-foreground dark:hover:bg-accent",
        isTouch && TOUCH_ICON_BUTTON,
      )}
    >
      <Icon className="size-3.5" aria-hidden="true" />
    </Button>
  );
}
