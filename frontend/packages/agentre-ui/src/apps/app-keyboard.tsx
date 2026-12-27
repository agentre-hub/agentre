import * as React from "react";
import { Keyboard } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { ToolWindowTitleBarSlot } from "../tool-window";
import { watchEmbeddedFocus } from "../tool-window/embedded-focus";
import { FrameSlotsContext } from "../tool-window/keep-alive/frame-slots";

function focusedFrameIn(area: HTMLElement | null): HTMLIFrameElement | null {
  const active = document.activeElement;
  return active instanceof HTMLIFrameElement && area?.contains(active)
    ? active
    : null;
}

/** 键盘在不在应用的页面里，以及应用交还键盘时怎么办。 */
export function useAppKeyboard() {
  const { t } = useUiTranslation();
  const slots = React.useContext(FrameSlotsContext);
  /** 挂在页面外面那一圈上，它要能接焦点（tabIndex={-1}）。 */
  const areaRef = React.useRef<HTMLDivElement>(null);
  const focused = React.useSyncExternalStore(
    watchEmbeddedFocus,
    () => focusedFrameIn(areaRef.current) !== null,
    () => false,
  );

  /** 键盘确实在这个应用里才动它：应用不能借此从别处挪走焦点。 */
  const release = React.useCallback(() => {
    const frame = focusedFrameIn(areaRef.current);
    if (frame === null) return;
    slots?.releaseFocus();
    // 不在对话旁边，或那里没有输入框：停在应用外面这一圈。
    if (document.activeElement === frame) {
      areaRef.current?.focus({ preventScroll: true });
    }
  }, [slots]);

  const mark =
    focused && slots ? (
      <ToolWindowTitleBarSlot>
        <span className="flex min-w-0 items-center gap-1 px-1 text-2xs text-muted-foreground">
          <Keyboard className="size-3 shrink-0" aria-hidden="true" />
          <span className="truncate">{t("appPanels.keyboardInApp")}</span>
        </span>
      </ToolWindowTitleBarSlot>
    ) : null;

  return { areaRef, release, mark };
}
