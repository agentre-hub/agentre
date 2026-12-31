import * as React from "react";
import { Dialog as DialogPrimitive } from "radix-ui";

import { cn } from "../lib/utils";

/**
 * 触屏的底部面板：贴底满宽、上圆角、拖动条，最高 85dvh，只有内容滚。
 *
 * - 打开时不聚焦任何输入：键盘一升起就盖住列表。
 * - 开着时焦点被圈在面板里。宿主在「选中」的那一刻要求的焦点（例如放回输入框）会被抢
 *   回来，所以先记下，收起后兑现；没有这样的要求就还给触发按钮。
 */
export function BottomSheet({
  open,
  onOpenChange,
  trigger,
  title,
  testId,
  className,
  onEscapeKeyDown,
  onKeyDown,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** 触发按钮：单个能转发 ref 的元素。 */
  trigger: React.ReactElement;
  title: React.ReactNode;
  testId?: string;
  className?: string;
  onEscapeKeyDown?: (event: KeyboardEvent) => void;
  onKeyDown?: (event: React.KeyboardEvent<HTMLElement>) => void;
  children: React.ReactNode;
}) {
  const contentRef = React.useRef<HTMLDivElement>(null);
  const requestedRef = React.useRef<HTMLElement | null>(null);

  React.useEffect(() => {
    if (!open) return;
    requestedRef.current = null;
    const remember = (event: FocusEvent) => {
      const target = event.target;
      if (
        target instanceof HTMLElement &&
        contentRef.current &&
        !contentRef.current.contains(target)
      )
        requestedRef.current = target;
    };
    // 捕获阶段：要赶在面板把焦点抢回来之前记下。
    document.addEventListener("focusin", remember, true);
    return () => document.removeEventListener("focusin", remember, true);
  }, [open]);

  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Trigger asChild>{trigger}</DialogPrimitive.Trigger>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay
          data-slot="bottom-sheet-overlay"
          className="fixed inset-0 z-50 bg-scrim motion-safe:data-[state=open]:animate-in motion-safe:data-[state=open]:fade-in-0 motion-safe:data-[state=closed]:animate-out motion-safe:data-[state=closed]:fade-out-0"
        />
        <DialogPrimitive.Content
          ref={contentRef}
          data-testid={testId}
          aria-describedby={undefined}
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            // 焦点落在面板自身：按键与读屏都在里面，又不升键盘。
            contentRef.current?.focus({ preventScroll: true });
          }}
          onCloseAutoFocus={(event) => {
            const requested = requestedRef.current;
            requestedRef.current = null;
            if (!requested?.isConnected) return;
            event.preventDefault();
            requested.focus();
          }}
          onEscapeKeyDown={onEscapeKeyDown}
          onKeyDown={onKeyDown}
          className={cn(
            "fixed inset-x-0 bottom-0 z-50 flex max-h-[85dvh] flex-col overflow-hidden rounded-t-2xl bg-popover pb-[env(safe-area-inset-bottom)] text-popover-foreground shadow-overlay outline-none",
            "motion-safe:data-[state=open]:animate-in motion-safe:data-[state=open]:slide-in-from-bottom motion-safe:data-[state=closed]:animate-out motion-safe:data-[state=closed]:slide-out-to-bottom",
            className,
          )}
        >
          <div aria-hidden="true" className="flex shrink-0 justify-center pt-2">
            <span className="h-1 w-9 rounded-full bg-border-strong" />
          </div>
          <DialogPrimitive.Title className="shrink-0 px-4 pt-2 pb-1 text-sm font-semibold text-foreground">
            {title}
          </DialogPrimitive.Title>
          {children}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
