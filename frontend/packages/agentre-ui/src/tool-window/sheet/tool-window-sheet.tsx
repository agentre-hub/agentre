import * as React from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { MoreHorizontal, Plus } from "lucide-react";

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
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "../../ui/dropdown-menu";
import { useTouch } from "../../ui/touch";
import { useLongPress } from "../long-press";
import { ToolWindowOwnMenuItems } from "../tool-window-menu";
import type { ToolWindowDefinition } from "../types";

/** 弹层里的一格应用：字段与工具窗定义一致，只是还没有要渲染的内容。 */
export type ToolWindowSheetApp = Pick<
  ToolWindowDefinition,
  | "id"
  | "label"
  | "icon"
  | "count"
  | "countBadge"
  | "alert"
  | "running"
  // 给了就能长按 / 右键弹出这份菜单。
  | "menuItems"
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

const TILE_CLASS =
  "relative flex min-h-11 w-full min-w-11 flex-col items-center justify-center gap-1.5 rounded-xl bg-field-fill px-1 py-2 text-xs text-foreground transition-colors hover:bg-field-fill-hover focus-visible:focus-outline motion-reduce:transition-none";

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
  const contentRef = React.useRef<HTMLDivElement>(null);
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
          ref={contentRef}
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
                  <AppTile
                    key={app.id}
                    item={app}
                    onSelect={select}
                    // 应用没了，焦点留在弹层里。
                    onGone={() => contentRef.current?.focus()}
                  />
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

/** 应用的一格：长按、右键，或键盘与读屏用的「选项」按钮，弹出它自己的菜单。 */
function AppTile({
  item,
  onSelect,
  onGone,
}: {
  item: ToolWindowSheetApp;
  onSelect: (id: string) => void;
  /** 菜单收起时这一格已经不在了。 */
  onGone: () => void;
}) {
  const { t } = useUiTranslation();
  const [menuOpen, setMenuOpen] = React.useState(false);
  const longPress = useLongPress(() => setMenuOpen(true));
  const tileRef = React.useRef<HTMLButtonElement>(null);
  if (!item.menuItems || item.menuItems.length === 0) {
    return <Tile item={item} onSelect={onSelect} />;
  }
  return (
    <div className="relative">
      <Tile
        ref={tileRef}
        item={item}
        onSelect={(id) => {
          if (!longPress.consumeClick()) onSelect(id);
        }}
        onPointerDown={longPress.start}
        onContextMenu={(event) => {
          event.preventDefault();
          setMenuOpen(true);
        }}
        // iOS 长按会选字并弹出系统菜单。
        className="select-none [-webkit-touch-callout:none]"
      />
      <DropdownMenu
        open={menuOpen}
        onOpenChange={(next) => {
          setMenuOpen(next);
          // 松手后没有跟来 click 时，别把下一次按键打开当成长按的那一次。
          if (!next) longPress.consumeClick();
        }}
      >
        <DropdownMenuTrigger asChild>
          <button
            type="button"
            aria-label={t("toolWindows.options", { name: item.label })}
            // 读屏的激活只有 click；手指与鼠标落在下面那一格上。
            onClick={() => setMenuOpen(true)}
            // 盖满整格，菜单才落在格子外面，不挡住应用名。
            className="group pointer-events-none absolute inset-0 rounded-xl focus-visible:focus-outline"
          >
            <span className="absolute top-0 left-0 grid size-6 place-items-center rounded-tl-xl rounded-br-md bg-popover opacity-0 group-focus-visible:opacity-100">
              <MoreHorizontal className="size-4" aria-hidden="true" />
            </span>
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="start"
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            if (tileRef.current) tileRef.current.focus();
            else onGone();
          }}
        >
          <ToolWindowOwnMenuItems items={item.menuItems} />
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}

function Tile({
  item,
  onSelect,
  className,
  ...props
}: {
  item: ToolWindowSheetApp;
  onSelect: (id: string) => void;
} & Omit<React.ComponentProps<"button">, "onSelect" | "children">) {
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
      {...props}
      type="button"
      onClick={() => onSelect(item.id)}
      aria-label={item.label}
      aria-describedby={describedBy}
      className={cn(TILE_CLASS, className)}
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
