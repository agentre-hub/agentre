import * as React from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { Plus } from "lucide-react";

import { useUiTranslation } from "../../i18n";
import { cn } from "../../lib/utils";
import {
  Dialog,
  DialogOverlay,
  DialogPortal,
  DialogTitle,
  OpenerKeeper,
  focusOpenerOnClose,
} from "../../ui/dialog";
import { useTouch } from "../../ui/touch";
import type { ToolWindowDefinition } from "../types";

/** 弹层里的一格应用：字段与工具窗定义一致，只是还没有要渲染的内容。 */
export type ToolWindowSheetApp = Pick<
  ToolWindowDefinition,
  "id" | "label" | "icon" | "count" | "countBadge" | "alert" | "running"
>;

export type ToolWindowSheetProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  windows: ToolWindowDefinition[];
  apps?: ToolWindowSheetApp[];
  onSelect: (id: string) => void;
  onAddApp?: () => void;
  /** 关闭后把焦点还给打开弹层的按钮；触屏档没有它时退回最近按下的控件。 */
  triggerRef?: React.RefObject<HTMLElement | null>;
  /** 触屏档，跟随最近的 TouchProvider。 */
  touch?: boolean;
};

type SheetTile = ToolWindowSheetApp;

const TILE_CLASS =
  "relative flex min-h-11 min-w-11 flex-col items-center justify-center gap-1.5 rounded-xl bg-field-fill px-1 py-2 text-xs text-foreground transition-colors hover:bg-field-fill-hover focus-visible:focus-outline motion-reduce:transition-none";

/** 手机页头的「工具」底部弹层：全部窗口与应用各一格，带计数、提醒与运行中标记。 */
export function ToolWindowSheet({
  open,
  onOpenChange,
  windows,
  apps,
  onSelect,
  onAddApp,
  triggerRef,
  touch,
}: ToolWindowSheetProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch(touch);
  const openerRef = React.useRef<HTMLElement | null>(null);
  const select = (id: string) => {
    onSelect(id);
    onOpenChange(false);
  };
  const hasApps = (apps && apps.length > 0) || onAddApp !== undefined;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogPortal>
        {isTouch ? <OpenerKeeper openerRef={openerRef} /> : null}
        <DialogOverlay />
        <DialogPrimitive.Content
          data-slot="tool-window-sheet"
          aria-describedby={undefined}
          onCloseAutoFocus={(event) => {
            const trigger = triggerRef?.current;
            if (trigger && document.contains(trigger)) {
              event.preventDefault();
              trigger.focus();
              return;
            }
            focusOpenerOnClose(event, openerRef);
          }}
          className={cn(
            "fixed inset-x-0 bottom-0 z-50 flex max-h-[90dvh] w-full flex-col overflow-hidden rounded-t-2xl bg-popover pb-[max(0.5rem,env(safe-area-inset-bottom))] text-popover-foreground shadow-overlay outline-none",
            "motion-safe:data-[state=open]:animate-in motion-safe:data-[state=open]:fade-in-0 motion-safe:data-[state=open]:slide-in-from-bottom",
            "motion-safe:data-[state=closed]:animate-out motion-safe:data-[state=closed]:fade-out-0 motion-safe:data-[state=closed]:slide-out-to-bottom",
          )}
        >
          <DialogTitle className="sr-only">
            {t("toolWindowSheet.title")}
          </DialogTitle>
          <div
            aria-hidden="true"
            data-slot="tool-window-sheet-grip"
            className="flex shrink-0 justify-center pt-2"
          >
            <span className="h-1 w-9 rounded-full bg-border-strong" />
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 pt-2">
            {windows.length > 0 ? (
              <div
                role="group"
                aria-label={t("toolWindowSheet.windows")}
                className="grid grid-cols-4 gap-2"
              >
                {windows.map((w) => (
                  <Tile key={w.id} item={w} onSelect={select} />
                ))}
              </div>
            ) : null}
            {hasApps ? (
              <div
                role="group"
                aria-label={t("toolWindowSheet.apps")}
                className="mt-3 grid grid-cols-4 gap-2"
              >
                {apps?.map((app) => (
                  <Tile key={app.id} item={app} onSelect={select} />
                ))}
                {onAddApp ? (
                  <button
                    type="button"
                    onClick={onAddApp}
                    className={cn(TILE_CLASS, "text-muted-foreground")}
                  >
                    <Plus className="size-5" aria-hidden="true" />
                    <span className="max-w-full truncate">
                      {t("toolWindowSheet.addApp")}
                    </span>
                  </button>
                ) : null}
              </div>
            ) : null}
          </div>
        </DialogPrimitive.Content>
      </DialogPortal>
    </Dialog>
  );
}

function Tile({
  item,
  onSelect,
}: {
  item: SheetTile;
  onSelect: (id: string) => void;
}) {
  const { t } = useUiTranslation();
  const countId = React.useId();
  const runningId = React.useId();
  const alertId = React.useId();
  const Icon = item.icon;
  const badge =
    item.countBadge !== false && item.count != null && item.count > 0
      ? item.count
      : null;
  const running = item.running === true;
  const alerting = item.alert === true;
  const describedBy =
    [
      badge !== null ? countId : null,
      running ? runningId : null,
      alerting ? alertId : null,
    ]
      .filter(Boolean)
      .join(" ") || undefined;

  return (
    <button
      type="button"
      onClick={() => onSelect(item.id)}
      aria-label={item.label}
      aria-describedby={describedBy}
      className={TILE_CLASS}
    >
      <Icon className="size-5" aria-hidden="true" />
      <span className="max-w-full truncate">{item.label}</span>
      {badge !== null || running || alerting ? (
        <span
          aria-hidden="true"
          className="absolute top-1 right-1 flex items-center gap-0.5"
        >
          {badge !== null ? (
            <span
              data-testid="tool-window-sheet-badge"
              className="grid h-4 min-w-4 place-items-center rounded-full bg-primary px-1 text-3xs font-semibold text-primary-foreground tabular-nums"
            >
              {badge}
            </span>
          ) : null}
          {running ? (
            <span
              data-testid="tool-window-sheet-running"
              className="size-2 rounded-full bg-status-running"
            />
          ) : null}
          {alerting ? (
            <span
              data-testid="tool-window-sheet-alert"
              className="size-2 rounded-full bg-status-waiting"
            />
          ) : null}
        </span>
      ) : null}
      {badge !== null ? (
        <span id={countId} className="sr-only">
          {t("toolWindowSheet.count", { count: badge })}
        </span>
      ) : null}
      {running ? (
        <span id={runningId} className="sr-only">
          {t("toolWindowSheet.running")}
        </span>
      ) : null}
      {alerting ? (
        <span id={alertId} className="sr-only">
          {t("toolWindowSheet.alert")}
        </span>
      ) : null}
    </button>
  );
}
