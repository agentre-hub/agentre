// Direct-DOM horizontal tab-strip drag-and-drop & keyboard sorting.
//
// Why not @dnd-kit here? Real WKWebView profiling showed @dnd-kit triggered
// 64–96 SortableTab renders, 38–43 getBoundingClientRect() (up to 27ms forced
// layout), 350–370 getComputedStyle(), and a body-portaled DragOverlay mount
// on every pickup — causing 60–165ms pickup freezes and silent drag drops.
//
// Single-axis tab sorting needs none of that:
// - Snapshot slot rects ONCE on pickup (0 getComputedStyle, 0 portal mount).
// - Mutate `transform: translate3d(x, 0, 0)` directly on the real DOM shells
//   during pointermove (0 React renders throughout the drag).
// - Suppress sibling hover/pointer-events via `data-dragging-tabs="true"` so
//   sweeping across tabs never triggers WebKit :hover style/layout thrash.
// - Commit `moveTab(from, to)` ONCE on drop with `flushSync` before clearing
//   inline transforms so there is zero 1-frame jump.
import * as React from "react";
import { flushSync } from "react-dom";

import {
  clampDragDelta,
  computeDraggedTargetOffset,
  computeSlotOffset,
  computeTargetIndex,
  type TabSlotRect,
} from "./tab-drag-geometry";
import type { HoverCardGate } from "./tab-tooltip";

const DRAG_ACTIVATION_PX = 4;
const SIBLING_TRANSITION = "transform 150ms cubic-bezier(0.2, 0, 0, 1)";
const DROP_TRANSITION = "transform 150ms ease-out";
const DROP_FALLBACK_MS = 180;
const AUTO_SCROLL_EDGE_PX = 48;
const AUTO_SCROLL_MIN_STEP = 4;
const AUTO_SCROLL_MAX_STEP = 14;

function prefersReducedMotion(): boolean {
  return (
    window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false
  );
}

type DragSlotNode = {
  id: string;
  el: HTMLElement;
  rect: TabSlotRect;
};

type ActivePointerDrag = {
  pointerId: number;
  startClientX: number;
  startClientY: number;
  latestClientX: number;
  tabId: string;
  activated: boolean;
  startScrollLeft: number;
  scrollLeft: number;
  maxScroll: number;
  scrollerRect: DOMRect | null;
  slots: DragSlotNode[];
  slotRects: TabSlotRect[];
  fromIndex: number;
  targetIndex: number;
  clampedDx: number;
  reducedMotion: boolean;
  autoScrollRaf: number | null;
};

type PendingDrop = {
  finalize: () => void;
};

export type TabShellDragHandlers = {
  role: "button";
  tabIndex: 0;
  "aria-pressed"?: "true";
  draggable: false;
  onPointerDown: (e: React.PointerEvent<HTMLSpanElement>) => void;
  onDragStart: (e: React.DragEvent<HTMLSpanElement>) => void;
  onKeyDown: (e: React.KeyboardEvent<HTMLSpanElement>) => void;
  onBlur: (e: React.FocusEvent<HTMLSpanElement>) => void;
};

export function useTabStripDrag({
  scrollerRef,
  tabIds,
  hoverCards,
  onMoveTab,
}: {
  scrollerRef: React.RefObject<HTMLDivElement | null>;
  tabIds: readonly string[];
  hoverCards: HoverCardGate;
  onMoveTab: (fromIndex: number, toIndex: number) => void;
}) {
  const [keyboardGrab, setKeyboardGrab] = React.useState<{
    id: string;
    originIndex: number;
  } | null>(null);

  // Latest values read inside long-lived window listeners without re-binding.
  const latestRef = React.useRef({
    tabIds,
    hoverCards,
    onMoveTab,
  });
  React.useLayoutEffect(() => {
    latestRef.current = {
      tabIds,
      hoverCards,
      onMoveTab,
    };
  }, [tabIds, hoverCards, onMoveTab]);

  const dragRef = React.useRef<ActivePointerDrag | null>(null);
  const pendingDropRef = React.useRef<PendingDrop | null>(null);
  const suppressClickCleanupRef = React.useRef<(() => void) | null>(null);
  const windowCleanupRef = React.useRef<(() => void) | null>(null);

  const clearClickSuppression = React.useCallback(() => {
    suppressClickCleanupRef.current?.();
    suppressClickCleanupRef.current = null;
  }, []);

  const installClickSuppression = React.useCallback(() => {
    clearClickSuppression();
    const stopClick = (e: MouseEvent) => {
      e.preventDefault();
      e.stopPropagation();
      clearClickSuppression();
    };
    window.addEventListener("click", stopClick, true);
    const timer = window.setTimeout(() => clearClickSuppression(), 300);
    suppressClickCleanupRef.current = () => {
      window.removeEventListener("click", stopClick, true);
      window.clearTimeout(timer);
    };
  }, [clearClickSuppression]);

  const stopAutoScroll = (drag: ActivePointerDrag) => {
    if (drag.autoScrollRaf != null) {
      cancelAnimationFrame(drag.autoScrollRaf);
      drag.autoScrollRaf = null;
    }
  };

  const cleanupStyles = (
    scroller: HTMLElement | null,
    slots: readonly DragSlotNode[],
  ) => {
    for (const s of slots) {
      s.el.style.transform = "";
      s.el.style.transition = "";
      delete s.el.dataset.dragging;
    }
    if (scroller) {
      delete scroller.dataset.draggingTabs;
    }
  };

  const detachWindowListeners = React.useCallback(() => {
    windowCleanupRef.current?.();
    windowCleanupRef.current = null;
  }, []);

  const cancelPointerDrag = React.useCallback(
    (restoreStyles: boolean) => {
      const drag = dragRef.current;
      if (!drag) return;
      dragRef.current = null;
      stopAutoScroll(drag);
      detachWindowListeners();
      if (!drag.activated) return;
      if (restoreStyles) {
        cleanupStyles(scrollerRef.current, drag.slots);
      }
      latestRef.current.hoverCards.setClosed(false);
    },
    [detachWindowListeners, scrollerRef],
  );

  // Unmount safety: clean up any active gesture or pending drop timer.
  React.useEffect(() => {
    return () => {
      pendingDropRef.current?.finalize();
      cancelPointerDrag(true);
      clearClickSuppression();
    };
  }, [cancelPointerDrag, clearClickSuppression]);

  const applyPositions = React.useCallback(
    (drag: ActivePointerDrag, clientX: number) => {
      // Zero layout reads during pointermove: use cached slotRects and scrollLeft.
      const slotRects = drag.slotRects;
      const scrollDelta = drag.scrollLeft - drag.startScrollLeft;
      const rawDx = clientX - drag.startClientX + scrollDelta;
      const clampedDx = clampDragDelta(slotRects, drag.fromIndex, rawDx);
      drag.clampedDx = clampedDx;

      const draggedNode = drag.slots[drag.fromIndex];
      draggedNode.el.style.transform = `translate3d(${clampedDx}px, 0px, 0)`;

      const nextTarget = computeTargetIndex(
        slotRects,
        drag.fromIndex,
        clampedDx,
      );
      if (nextTarget !== drag.targetIndex) {
        drag.targetIndex = nextTarget;
        for (let i = 0; i < drag.slots.length; i++) {
          if (i === drag.fromIndex) continue;
          const offset = computeSlotOffset(
            slotRects,
            drag.fromIndex,
            nextTarget,
            i,
          );
          drag.slots[i].el.style.transform =
            offset === 0 ? "" : `translate3d(${offset}px, 0px, 0)`;
        }
      }
    },
    [],
  );

  const updateAutoScroll = React.useCallback(
    (drag: ActivePointerDrag) => {
      const scroller = scrollerRef.current;
      const rect = drag.scrollerRect;
      // Use cached maxScroll & scrollLeft: reading scroller.scrollWidth right after
      // mutating el.style.transform forces a synchronous WebKit layout on every pointermove.
      if (!scroller || !rect || drag.maxScroll <= 0) {
        stopAutoScroll(drag);
        return;
      }

      const computeStep = (x: number): number => {
        const leftDist = x - rect.left;
        const rightDist = rect.right - x;
        if (leftDist < AUTO_SCROLL_EDGE_PX && drag.scrollLeft > 0) {
          const ratio = Math.min(
            1,
            Math.max(0, (AUTO_SCROLL_EDGE_PX - leftDist) / AUTO_SCROLL_EDGE_PX),
          );
          return -(
            AUTO_SCROLL_MIN_STEP +
            ratio * (AUTO_SCROLL_MAX_STEP - AUTO_SCROLL_MIN_STEP)
          );
        }
        if (
          rightDist < AUTO_SCROLL_EDGE_PX &&
          drag.scrollLeft < drag.maxScroll
        ) {
          const ratio = Math.min(
            1,
            Math.max(
              0,
              (AUTO_SCROLL_EDGE_PX - rightDist) / AUTO_SCROLL_EDGE_PX,
            ),
          );
          return (
            AUTO_SCROLL_MIN_STEP +
            ratio * (AUTO_SCROLL_MAX_STEP - AUTO_SCROLL_MIN_STEP)
          );
        }
        return 0;
      };

      const stepNow = computeStep(drag.latestClientX);
      if (stepNow === 0) {
        stopAutoScroll(drag);
        return;
      }
      if (drag.autoScrollRaf != null) return;

      const tick = () => {
        if (dragRef.current !== drag || !drag.activated) {
          drag.autoScrollRaf = null;
          return;
        }
        const step = computeStep(drag.latestClientX);
        if (step === 0) {
          drag.autoScrollRaf = null;
          return;
        }
        const nextScroll = Math.min(
          drag.maxScroll,
          Math.max(0, drag.scrollLeft + step),
        );
        if (nextScroll !== drag.scrollLeft) {
          drag.scrollLeft = nextScroll;
          scroller.scrollLeft = nextScroll;
          applyPositions(drag, drag.latestClientX);
        }
        drag.autoScrollRaf = requestAnimationFrame(tick);
      };
      drag.autoScrollRaf = requestAnimationFrame(tick);
    },
    [applyPositions, scrollerRef],
  );

  const activatePointerDrag = React.useCallback(
    (drag: ActivePointerDrag) => {
      const scroller = scrollerRef.current;
      if (!scroller) return false;

      // Batch ALL layout reads ONCE on pickup before ANY style writes.
      const scrollerRect = scroller.getBoundingClientRect();
      const startScrollLeft = scroller.scrollLeft;
      const maxScroll = Math.max(
        0,
        scroller.scrollWidth - scroller.clientWidth,
      );
      const shellNodes = Array.from(
        scroller.querySelectorAll<HTMLElement>("[data-tab-id]"),
      );

      const slots: DragSlotNode[] = [];
      for (const el of shellNodes) {
        const id = el.dataset.tabId;
        if (!id) continue;
        const r = el.getBoundingClientRect();
        slots.push({
          id,
          el,
          rect: {
            id,
            left: r.left - scrollerRect.left + startScrollLeft,
            width: r.width,
          },
        });
      }
      const fromIndex = slots.findIndex((s) => s.id === drag.tabId);
      if (fromIndex < 0) return false;

      const reducedMotion = prefersReducedMotion();
      drag.activated = true;
      drag.startScrollLeft = startScrollLeft;
      drag.scrollLeft = startScrollLeft;
      drag.maxScroll = maxScroll;
      drag.scrollerRect = scrollerRect;
      drag.slots = slots;
      drag.slotRects = slots.map((s) => s.rect);
      drag.fromIndex = fromIndex;
      drag.targetIndex = fromIndex;
      drag.reducedMotion = reducedMotion;

      // Single batched write pass: zero body.style mutations (avoiding full-document
      // inherited style recalc across hidden ChatPanels).
      latestRef.current.hoverCards.setClosed(true);
      window.getSelection()?.removeAllRanges();
      scroller.dataset.draggingTabs = "true";
      slots[fromIndex].el.dataset.dragging = "true";
      slots[fromIndex].el.style.transition = "none";
      for (let i = 0; i < slots.length; i++) {
        if (i === fromIndex) continue;
        slots[i].el.style.transition = reducedMotion
          ? "none"
          : SIBLING_TRANSITION;
      }

      return true;
    },
    [scrollerRef],
  );

  const finishPointerDrag = React.useCallback(
    (drag: ActivePointerDrag) => {
      dragRef.current = null;
      stopAutoScroll(drag);
      detachWindowListeners();
      if (!drag.activated) return;

      installClickSuppression();

      const scroller = scrollerRef.current;
      const slotRects = drag.slotRects;
      const { fromIndex, targetIndex, clampedDx, reducedMotion } = drag;
      const targetOffset = computeDraggedTargetOffset(
        slotRects,
        fromIndex,
        targetIndex,
      );
      const draggedEl = drag.slots[fromIndex].el;

      let committed = false;
      let timer: number | null = null;
      const onTransitionEnd = (e: TransitionEvent) => {
        if (e.target !== draggedEl || e.propertyName !== "transform") return;
        finalize();
      };

      const finalize = () => {
        if (committed) return;
        committed = true;
        if (pendingDropRef.current?.finalize === finalize) {
          pendingDropRef.current = null;
        }
        if (timer != null) {
          window.clearTimeout(timer);
          timer = null;
        }
        draggedEl.removeEventListener("transitionend", onTransitionEnd);

        // Disable transitions first, commit reorder synchronously via flushSync,
        // then clear inline transforms BEFORE browser paint (zero 1-frame jump).
        for (const s of drag.slots) {
          s.el.style.transition = "none";
        }
        if (fromIndex !== targetIndex) {
          flushSync(() => {
            latestRef.current.onMoveTab(fromIndex, targetIndex);
          });
        }
        cleanupStyles(scroller, drag.slots);
        latestRef.current.hoverCards.setClosed(false);
      };

      const needsAnimation =
        !reducedMotion && Math.abs(clampedDx - targetOffset) >= 1;
      if (!needsAnimation) {
        finalize();
        return;
      }

      pendingDropRef.current = { finalize };
      draggedEl.style.transition = DROP_TRANSITION;
      draggedEl.style.transform = `translate3d(${targetOffset}px, 0px, 0)`;
      draggedEl.addEventListener("transitionend", onTransitionEnd);
      timer = window.setTimeout(finalize, DROP_FALLBACK_MS);
    },
    [detachWindowListeners, installClickSuppression, scrollerRef],
  );

  const handlePointerDown = React.useCallback(
    (tabId: string, e: React.PointerEvent<HTMLSpanElement>) => {
      // Only primary mouse/pen/touch press without modifier keys; ignore clicks on
      // nested buttons (e.g. close ×) so clicking × never starts a drag.
      if (e.button !== 0 || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) {
        return;
      }
      if ((e.target as Element | null)?.closest("button")) {
        return;
      }

      // If a previous drop settle animation is still finishing, commit it right now
      // so back-to-back rapid drags never lose input or read stale transforms.
      pendingDropRef.current?.finalize();
      if (dragRef.current) {
        cancelPointerDrag(true);
      }

      const drag: ActivePointerDrag = {
        pointerId: e.pointerId,
        startClientX: e.clientX,
        startClientY: e.clientY,
        latestClientX: e.clientX,
        tabId,
        activated: false,
        startScrollLeft: 0,
        scrollLeft: 0,
        maxScroll: 0,
        scrollerRect: null,
        slots: [],
        slotRects: [],
        fromIndex: -1,
        targetIndex: -1,
        clampedDx: 0,
        reducedMotion: false,
        autoScrollRaf: null,
      };
      dragRef.current = drag;

      const onPointerMove = (ev: PointerEvent) => {
        if (dragRef.current !== drag || ev.pointerId !== drag.pointerId) return;
        drag.latestClientX = ev.clientX;
        if (!drag.activated) {
          const dist = Math.hypot(
            ev.clientX - drag.startClientX,
            ev.clientY - drag.startClientY,
          );
          if (dist < DRAG_ACTIVATION_PX) return;
          if (!activatePointerDrag(drag)) {
            cancelPointerDrag(false);
            return;
          }
        }
        if (ev.cancelable) ev.preventDefault();
        applyPositions(drag, ev.clientX);
        updateAutoScroll(drag);
      };

      const onPointerUp = (ev: PointerEvent) => {
        if (dragRef.current !== drag || ev.pointerId !== drag.pointerId) return;
        finishPointerDrag(drag);
      };

      const onPointerCancel = (ev: PointerEvent) => {
        if (dragRef.current !== drag || ev.pointerId !== drag.pointerId) return;
        cancelPointerDrag(true);
      };

      const onKeyDown = (ev: KeyboardEvent) => {
        if (ev.key === "Escape" && dragRef.current === drag) {
          ev.preventDefault();
          cancelPointerDrag(true);
        }
      };

      const onBlur = () => {
        if (dragRef.current === drag) {
          cancelPointerDrag(true);
        }
      };

      window.addEventListener("pointermove", onPointerMove, { passive: false });
      window.addEventListener("pointerup", onPointerUp);
      window.addEventListener("pointercancel", onPointerCancel);
      window.addEventListener("keydown", onKeyDown);
      window.addEventListener("blur", onBlur);

      windowCleanupRef.current = () => {
        window.removeEventListener("pointermove", onPointerMove);
        window.removeEventListener("pointerup", onPointerUp);
        window.removeEventListener("pointercancel", onPointerCancel);
        window.removeEventListener("keydown", onKeyDown);
        window.removeEventListener("blur", onBlur);
      };
    },
    [
      activatePointerDrag,
      applyPositions,
      cancelPointerDrag,
      finishPointerDrag,
      updateAutoScroll,
    ],
  );

  const handleKeyDown = React.useCallback(
    (tabId: string, e: React.KeyboardEvent<HTMLSpanElement>) => {
      const ids = latestRef.current.tabIds;
      const idx = ids.indexOf(tabId);
      if (idx < 0) return;

      if (e.key === " " || e.code === "Space") {
        e.preventDefault();
        setKeyboardGrab((prev) => {
          if (prev?.id === tabId) {
            latestRef.current.hoverCards.setClosed(false);
            return null;
          }
          latestRef.current.hoverCards.setClosed(true);
          return { id: tabId, originIndex: idx };
        });
        return;
      }

      if (!keyboardGrab || keyboardGrab.id !== tabId) return;

      if (e.key === "Enter") {
        e.preventDefault();
        latestRef.current.hoverCards.setClosed(false);
        setKeyboardGrab(null);
        return;
      }

      if (e.key === "Escape") {
        e.preventDefault();
        if (idx !== keyboardGrab.originIndex) {
          latestRef.current.onMoveTab(idx, keyboardGrab.originIndex);
        }
        latestRef.current.hoverCards.setClosed(false);
        setKeyboardGrab(null);
        return;
      }

      if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
        e.preventDefault();
        const nextIdx =
          e.key === "ArrowLeft"
            ? Math.max(0, idx - 1)
            : Math.min(ids.length - 1, idx + 1);
        if (nextIdx !== idx) {
          const shell = e.currentTarget;
          latestRef.current.onMoveTab(idx, nextIdx);
          queueMicrotask(() => shell.focus());
        }
      }
    },
    [keyboardGrab],
  );

  const handleBlur = React.useCallback(
    (tabId: string, e: React.FocusEvent<HTMLSpanElement>) => {
      if (keyboardGrab?.id !== tabId) return;
      if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
      latestRef.current.hoverCards.setClosed(false);
      setKeyboardGrab(null);
    },
    [keyboardGrab],
  );

  return {
    keyboardGrabId: keyboardGrab?.id ?? null,
    onPointerDown: handlePointerDown,
    onKeyDown: handleKeyDown,
    onBlur: handleBlur,
  };
}
