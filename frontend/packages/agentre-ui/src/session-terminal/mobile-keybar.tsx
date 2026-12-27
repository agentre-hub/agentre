import * as React from "react";
import { ArrowDown, ArrowLeft, ArrowRight, ArrowUp } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import type { TerminalTransport } from "../terminal/transport";

/**
 * Apply sticky Ctrl to a single ASCII character written to a terminal.
 * Maps `@`..`_` (64..95) and `a`..`z` (97..122) to control codes 0..31.
 * Returns null if the data cannot be modified by Ctrl.
 */
export function applyCtrlModifier(data: string): string | null {
  if (data.length !== 1) return null;
  const code = data.charCodeAt(0);
  if (code >= 0x61 && code <= 0x7a) {
    return String.fromCharCode(code - 0x60);
  }
  if (code >= 0x40 && code <= 0x5f) {
    return String.fromCharCode(code - 0x40);
  }
  return null;
}

/**
 * Wrap a TerminalTransport so that when sticky Ctrl is armed, the next single
 * character written via `write` is converted to its control code and Ctrl is
 * automatically disarmed.
 */
export function wrapTransportWithCtrl(
  transport: TerminalTransport,
  ctrlArmedRef: React.RefObject<boolean>,
  disarmCtrl: () => void,
): TerminalTransport {
  return {
    ...transport,
    write(terminalId, data) {
      if (ctrlArmedRef.current) {
        const modified = applyCtrlModifier(data);
        disarmCtrl();
        return transport.write(terminalId, modified ?? data);
      }
      return transport.write(terminalId, data);
    },
  };
}

export interface TerminalMobileKeybarProps {
  ctrlArmed: boolean;
  onToggleCtrl: () => void;
  onSendSequence: (seq: string) => void;
}

/**
 * Touch-only terminal keybar (Esc, Tab, sticky Ctrl, Arrow keys).
 * Every button is at least 44x44px (min-h-11 min-w-11), has an accessible name,
 * and prevents default on pointer/mouse down so the terminal keeps focus and
 * the mobile soft keyboard does not collapse.
 */
export function TerminalMobileKeybar({
  ctrlArmed,
  onToggleCtrl,
  onSendSequence,
}: TerminalMobileKeybarProps) {
  const { t } = useUiTranslation();

  const keepFocus = (e: React.SyntheticEvent) => {
    e.preventDefault();
  };

  const send = (seq: string) => {
    onSendSequence(seq);
  };

  const baseKey =
    "inline-flex min-h-11 min-w-11 shrink-0 items-center justify-center rounded-md px-2 text-xs font-medium text-foreground transition-colors active:bg-accent focus-visible:focus-outline";

  return (
    <div
      role="toolbar"
      aria-label={t("sessionTerminal.mobileKeys.toolbar")}
      className="flex shrink-0 items-center gap-1 overflow-x-auto bg-chrome px-1.5 py-1 pb-[max(0.25rem,env(safe-area-inset-bottom))]"
    >
      <button
        type="button"
        aria-label={t("sessionTerminal.mobileKeys.esc")}
        onMouseDown={keepFocus}
        onPointerDown={keepFocus}
        onClick={() => send("\x1b")}
        className={cn(baseKey, "bg-button-fill/60 hover:bg-button-fill")}
      >
        {t("sessionTerminal.mobileKeys.esc")}
      </button>
      <button
        type="button"
        aria-label={t("sessionTerminal.mobileKeys.tab")}
        onMouseDown={keepFocus}
        onPointerDown={keepFocus}
        onClick={() => send("\t")}
        className={cn(baseKey, "bg-button-fill/60 hover:bg-button-fill")}
      >
        {t("sessionTerminal.mobileKeys.tab")}
      </button>
      <button
        type="button"
        aria-label={t("sessionTerminal.mobileKeys.ctrl")}
        aria-pressed={ctrlArmed}
        onMouseDown={keepFocus}
        onPointerDown={keepFocus}
        onClick={onToggleCtrl}
        className={cn(
          baseKey,
          ctrlArmed
            ? "bg-primary text-primary-foreground"
            : "bg-button-fill/60 hover:bg-button-fill",
        )}
      >
        {t("sessionTerminal.mobileKeys.ctrl")}
      </button>
      <div className="ml-auto flex shrink-0 items-center gap-1">
        <button
          type="button"
          aria-label={t("sessionTerminal.mobileKeys.left")}
          onMouseDown={keepFocus}
          onPointerDown={keepFocus}
          onClick={() => send("\x1b[D")}
          className={cn(baseKey, "bg-button-fill/60 hover:bg-button-fill")}
        >
          <ArrowLeft className="size-4" aria-hidden="true" />
        </button>
        <button
          type="button"
          aria-label={t("sessionTerminal.mobileKeys.down")}
          onMouseDown={keepFocus}
          onPointerDown={keepFocus}
          onClick={() => send("\x1b[B")}
          className={cn(baseKey, "bg-button-fill/60 hover:bg-button-fill")}
        >
          <ArrowDown className="size-4" aria-hidden="true" />
        </button>
        <button
          type="button"
          aria-label={t("sessionTerminal.mobileKeys.up")}
          onMouseDown={keepFocus}
          onPointerDown={keepFocus}
          onClick={() => send("\x1b[A")}
          className={cn(baseKey, "bg-button-fill/60 hover:bg-button-fill")}
        >
          <ArrowUp className="size-4" aria-hidden="true" />
        </button>
        <button
          type="button"
          aria-label={t("sessionTerminal.mobileKeys.right")}
          onMouseDown={keepFocus}
          onPointerDown={keepFocus}
          onClick={() => send("\x1b[C")}
          className={cn(baseKey, "bg-button-fill/60 hover:bg-button-fill")}
        >
          <ArrowRight className="size-4" aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}
