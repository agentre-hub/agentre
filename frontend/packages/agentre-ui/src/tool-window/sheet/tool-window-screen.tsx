import * as React from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { ArrowLeft, LayoutGrid } from "lucide-react";

import { useUiTranslation } from "../../i18n";
import {
  Dialog,
  DialogPortal,
  DialogTitle,
  OpenerKeeper,
  focusOpenerOnClose,
} from "../../ui/dialog";
import { cn } from "../../lib/utils";
import { useTouch } from "../../ui/touch";
import { renderToolWindowContent } from "../keep-alive";
import { useIsolatedScreen } from "../keep-alive/isolate";
import type { ToolWindowDefinition } from "../types";

export type ToolWindowScreenProps = {
  window: ToolWindowDefinition;
  onClose: () => void;
  /** 页头「切换窗口」：由宿主再次打开底部弹层。 */
  onSwitchWindow: () => void;
  /** 标题栏里窗口名后面的附加内容（如设备名）。 */
  titleBarExtra?: React.ReactNode;
  /** 关闭后把焦点还给打开窗口的按钮；触屏档没有它时退回最近按下的控件。 */
  triggerRef?: React.RefObject<HTMLElement | null>;
  /** 触屏档，跟随最近的 TouchProvider。 */
  touch?: boolean;
  /** 宿主算出的可视区域（软键盘以上）；给了就按它定高定位，null 时用整屏。 */
  viewport?: { height: number; top: number } | null;
};

/**
 * 手机上的单个工具窗：占满一屏（或按宿主给的可视区域），页头可返回或换窗口，
 * 内容区自己滚动并让出顶部与底部安全区。
 *
 * 常驻内容挂在弹窗之外的常驻层里，模态弹窗会连它一起挡住，所以这里是非模态的，背后的
 * 页面由 useIsolatedScreen 挡住。
 */
export function ToolWindowScreen({
  window: w,
  onClose,
  onSwitchWindow,
  titleBarExtra,
  triggerRef,
  touch,
  viewport,
}: ToolWindowScreenProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch(touch);
  const openerRef = React.useRef<HTMLElement | null>(null);
  const [content, setContent] = React.useState<HTMLElement | null>(null);
  useIsolatedScreen(content);
  // 键盘盖住了 home 条，这时底部再留安全区只会挡住按键。
  const keyboardUp =
    viewport != null && viewport.height + viewport.top < window.innerHeight;
  const viewportStyle =
    viewport != null
      ? {
          height: `${viewport.height}px`,
          top: `${viewport.top}px`,
          bottom: "auto",
        }
      : undefined;

  return (
    <Dialog
      open
      modal={false}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogPortal>
        {isTouch ? <OpenerKeeper openerRef={openerRef} /> : null}
        <DialogPrimitive.Content
          ref={setContent}
          style={viewportStyle}
          data-slot="tool-window-screen"
          aria-describedby={undefined}
          // 占满一屏，没有「点外面关闭」：落在外面的只会是常驻内容或盖在上面的弹层。
          onInteractOutside={(event) => event.preventDefault()}
          onCloseAutoFocus={(event) => {
            const trigger = triggerRef?.current;
            if (trigger && document.contains(trigger)) {
              event.preventDefault();
              trigger.focus();
              return;
            }
            focusOpenerOnClose(event, openerRef);
          }}
          className="fixed inset-0 z-40 flex h-dvh w-full flex-col overflow-hidden bg-sheet text-foreground outline-none motion-safe:data-[state=open]:animate-in motion-safe:data-[state=open]:fade-in-0 motion-safe:data-[state=open]:slide-in-from-right-2 motion-safe:data-[state=closed]:animate-out motion-safe:data-[state=closed]:fade-out-0 motion-safe:data-[state=closed]:slide-out-to-right-2"
        >
          <header
            data-slot="tool-window-screen-header"
            className="flex shrink-0 items-center gap-1 px-1 pt-[max(0.25rem,env(safe-area-inset-top))] pb-1"
          >
            <button
              type="button"
              onClick={onClose}
              aria-label={t("toolWindowSheet.back")}
              className="inline-flex size-11 shrink-0 items-center justify-center rounded-md text-foreground transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:focus-outline motion-reduce:transition-none"
            >
              <ArrowLeft className="size-5" aria-hidden="true" />
            </button>
            <DialogTitle className="min-w-0 flex-1 truncate text-sm font-semibold text-foreground">
              {w.label}
            </DialogTitle>
            {titleBarExtra ? (
              <div className="shrink-0">{titleBarExtra}</div>
            ) : null}
            <button
              type="button"
              onClick={onSwitchWindow}
              aria-label={t("toolWindowSheet.switchWindow")}
              className="inline-flex size-11 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:focus-outline motion-reduce:transition-none"
            >
              <LayoutGrid className="size-5" aria-hidden="true" />
            </button>
          </header>
          <div
            data-slot="tool-window-screen-content"
            className={cn(
              "flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain",
              w.keepAlive
                ? !keyboardUp && "pb-[env(safe-area-inset-bottom)]"
                : keyboardUp
                  ? "px-4 py-3"
                  : "px-4 py-3 pb-[max(0.75rem,env(safe-area-inset-bottom))]",
            )}
          >
            {renderToolWindowContent(w)}
          </div>
        </DialogPrimitive.Content>
      </DialogPortal>
    </Dialog>
  );
}
