import * as React from "react";

import { cn } from "../../../lib/utils";
import { useShortcutHintsHidden } from "./shortcut-hints";

// 焦点在可输入元素里(输入框/选择框/contenteditable)时不抢键盘。
function isTypingTarget(el: Element | null): boolean {
  if (!(el instanceof HTMLElement)) return false;
  return (
    el.tagName === "INPUT" ||
    el.tagName === "TEXTAREA" ||
    el.tagName === "SELECT" ||
    el.isContentEditable
  );
}

/**
 * 审批卡共用的键盘:Enter 允许 / Esc 拒绝。只在焦点位于本卡内时响应(多张待批卡并存时
 * 只有持焦点的那张动作);输入法组词中、输入框内、以及其它按钮上的 Enter(原生即触发它
 * 自己)不接管。`allowRef` 挂到主按钮上,`cardProps` 展开到卡片外壳。
 */
export function useApprovalKeys({
  pending,
  busy,
  onAllow,
  onDeny,
}: {
  /** 还等着用户决定。false 时既不抢焦点也不响应按键。 */
  pending: boolean;
  busy: boolean;
  onAllow: () => void;
  onDeny: () => void;
}) {
  const allowRef = React.useRef<HTMLButtonElement>(null);

  // 卡片出现且用户不在打字(输入框/另一张审批卡已持有焦点)时,焦点落到「允许」。
  React.useEffect(() => {
    if (!pending) return;
    const active = document.activeElement;
    if (isTypingTarget(active)) return;
    if (active?.closest("[data-approval-card]")) return;
    allowRef.current?.focus({ preventScroll: true });
  }, [pending]);

  const onKeyDown = (event: React.KeyboardEvent<HTMLElement>) => {
    if (!pending || busy || event.defaultPrevented) return;
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    const target = event.target as Element;
    if (isTypingTarget(target)) return;
    if (event.key === "Escape") {
      event.preventDefault();
      onDeny();
    } else if (event.key === "Enter") {
      if (!allowRef.current) return;
      if (target.closest("button") && target !== allowRef.current) return;
      event.preventDefault();
      onAllow();
    }
  };

  return {
    allowRef,
    cardProps: {
      "data-approval-card": pending ? "" : undefined,
      onKeyDown,
    },
  };
}

/** 按钮上的键帽;宿主用 ShortcutHintsProvider 关掉时不画。 */
export function ApprovalKeycap({
  children,
  primary = false,
}: {
  children: React.ReactNode;
  /** 画在主按钮上:底色随主按钮的前景色走。 */
  primary?: boolean;
}) {
  if (useShortcutHintsHidden()) return null;
  return (
    <kbd
      aria-hidden="true"
      className={cn(
        "ml-1 rounded-sm bg-button-fill px-1 font-mono text-2xs text-muted-foreground",
        primary && "text-primary-foreground/80 bg-primary-foreground/15",
      )}
    >
      {children}
    </kbd>
  );
}
