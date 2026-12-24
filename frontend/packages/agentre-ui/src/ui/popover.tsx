import * as React from "react";
import { Popover as PopoverPrimitive } from "radix-ui";

import { cn } from "../lib/utils";
import { releasePortalScrollLock } from "./scroll-lock";

const PopoverModalContext = React.createContext(false);

function Popover({
  modal = false,
  ...props
}: React.ComponentProps<typeof PopoverPrimitive.Root>) {
  return (
    <PopoverModalContext.Provider value={modal}>
      <PopoverPrimitive.Root modal={modal} {...props} />
    </PopoverModalContext.Provider>
  );
}
const PopoverTrigger = PopoverPrimitive.Trigger;
const PopoverAnchor = PopoverPrimitive.Anchor;

/**
 * 浮层退场动画放完才「还焦点」。这段时间里人可能已经点进输入框打字，再抢回来就会丢字：
 * 焦点已经落在浮层以外的地方时，就留在那里。
 */
function keepMovedFocus(event: Event) {
  if (event.defaultPrevented) return;
  const active = document.activeElement;
  if (!active || active === document.body) return;
  if ((event.currentTarget as Node | null)?.contains(active)) return;
  event.preventDefault();
}

function PopoverContent({
  className,
  align = "start",
  sideOffset = 6,
  onWheel,
  onTouchMove,
  onCloseAutoFocus,
  ...props
}: React.ComponentProps<typeof PopoverPrimitive.Content>) {
  const modal = React.useContext(PopoverModalContext);
  return (
    <PopoverPrimitive.Portal>
      <PopoverPrimitive.Content
        align={align}
        sideOffset={sideOffset}
        className={cn(
          "z-50 overscroll-contain rounded-lg bg-popover p-3 text-popover-foreground shadow-md outline-none",
          "motion-safe:data-[state=open]:animate-in motion-safe:data-[state=open]:fade-in-0 motion-safe:data-[state=open]:zoom-in-95",
          "motion-safe:data-[state=closed]:animate-out motion-safe:data-[state=closed]:fade-out-0 motion-safe:data-[state=closed]:zoom-out-95",
          className,
        )}
        onCloseAutoFocus={(event) => {
          onCloseAutoFocus?.(event);
          keepMovedFocus(event);
        }}
        onWheel={(event) => {
          onWheel?.(event);
          releasePortalScrollLock(event, modal);
        }}
        onTouchMove={(event) => {
          onTouchMove?.(event);
          releasePortalScrollLock(event, modal);
        }}
        {...props}
      />
    </PopoverPrimitive.Portal>
  );
}

export { Popover, PopoverTrigger, PopoverAnchor, PopoverContent };
