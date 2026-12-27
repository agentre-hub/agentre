import type * as React from "react";

import { edgeTabbable, neighbourTabbable } from "./focus";
import type { FrameSlots } from "./frame-slots";
import { clipPathFor, intersect, type Box } from "./geometry";

/** 画面上要放某份内容的一处占位。 */
export type Claim = {
  id: string;
  /** 离开画面后保留多久；没有就活到没有占位也没有宿主保留它为止。 */
  idleMs: number | undefined;
  /** 占位所在的骨架此刻摆在用户眼前。 */
  shown: boolean;
  content: React.ReactNode;
  slots: FrameSlots | null;
  element: HTMLElement | null;
  /** 越大越晚出现在画面上：同一份内容有几处要放时，归最晚的一处。 */
  order: number;
};

/** 常驻层要渲染的一份内容。 */
export type KeepAliveView = {
  id: string;
  /** 占位用它把内容认领为自己的子内容（aria-owns）。 */
  domId: string;
  content: React.ReactNode;
  slots: FrameSlots | null;
  visible: boolean;
};

type Entry = KeepAliveView & {
  idleMs: number | undefined;
  claim: Claim | null;
  item: HTMLElement | null;
  /** 会裁掉占位的祖先；内容不在它们里面，要自己照着裁。 */
  clippers: Element[];
  expiry: ReturnType<typeof setTimeout> | undefined;
};

/** 布局不再变化后继续跟这么久，盖住没有事件的收尾（动画的最后几帧、异步渲染）。 */
const SETTLE_MS = 250;

/** 这些事件之后布局可能在变。占位与祖先的大小变化由 ResizeObserver 另外报。 */
const LAYOUT_EVENTS = [
  "scroll",
  "pointerdown",
  "pointermove",
  "pointerup",
  "keydown",
  "focusin",
  "transitionrun",
  "animationstart",
] as const;

/** 常驻层里的内容 → 它此刻所在的占位。 */
const homes = new WeakMap<Element, () => HTMLElement | null>();

/** 节点在常驻层的内容里时换成它的占位，这样「在哪个窗口里」照常用 contains / closest 判。 */
export function keepAliveHome(node: Node | null): Node | null {
  const el = node instanceof Element ? node : node?.parentElement;
  const item = el?.closest("[data-keep-alive-item]");
  return item ? (homes.get(item)?.() ?? node) : node;
}

let domIdSeq = 0;

/**
 * 常驻层的状态：哪些内容活着、各归哪处占位、什么时候回收，以及把内容摆到占位上。
 * 摆放直接写 DOM，不经 React——拖动时每帧都要跟上。
 */
export class KeepAliveStore {
  private readonly claims = new Set<Claim>();
  private readonly holds = new Map<string, number>();
  private readonly entries = new Map<string, Entry>();
  private readonly listeners = new Set<() => void>();
  private views: KeepAliveView[] = [];
  private root: HTMLElement | null = null;
  private resizeObserver: ResizeObserver | null = null;
  private orderSeq = 0;
  private started = false;
  private trackUntil = 0;
  private trackFrame: number | undefined;
  private focusSync: ReturnType<typeof setTimeout> | undefined;
  /** 焦点此刻所在的那份内容。 */
  private focused: string | null = null;
  /** 焦点只是被放到接缝上，随后由浏览器自己往前走，接缝不要再转走它。 */
  private handingOver = false;

  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  readonly getViews = (): KeepAliveView[] => this.views;

  /** 这处占位此刻放着的那份内容的 DOM id；内容在别处或还没有时为 null。 */
  placedIn(claim: Claim): string | null {
    const entry = this.entries.get(claim.id);
    return entry?.claim === claim ? entry.domId : null;
  }

  // ── 占位与保留 ──

  claim(claim: Claim): () => void {
    claim.order = ++this.orderSeq;
    this.claims.add(claim);
    this.observe();
    this.settle(claim.id);
    return () => {
      this.claims.delete(claim);
      this.observe();
      this.settle(claim.id);
    };
  }

  update(claim: Claim, next: Partial<Claim>): void {
    const changed = (Object.keys(next) as (keyof Claim)[]).some(
      (key) => claim[key] !== next[key],
    );
    if (!changed) return;
    if (next.shown && !claim.shown) claim.order = ++this.orderSeq;
    Object.assign(claim, next);
    if (this.claims.has(claim)) this.settle(claim.id);
  }

  /** 把内容从同时在画面上的另一处拿过来。 */
  take(claim: Claim): void {
    claim.order = ++this.orderSeq;
    this.settle(claim.id);
  }

  /** 宿主还列着这份内容：没有占位也不回收。 */
  hold(id: string): () => void {
    this.holds.set(id, (this.holds.get(id) ?? 0) + 1);
    return () => {
      const left = (this.holds.get(id) ?? 1) - 1;
      if (left > 0) this.holds.set(id, left);
      else this.holds.delete(id);
      this.settle(id);
    };
  }

  /** 占位或保留变了：重定这份内容归谁、看不看得见、要不要开始计时。 */
  private settle(id: string): void {
    let claim: Claim | null = null;
    for (const c of this.claims) {
      if (c.id !== id) continue;
      if (
        claim === null ||
        (c.shown === claim.shown ? c.order > claim.order : c.shown)
      ) {
        claim = c;
      }
    }
    const visible = claim?.shown ?? false;
    let entry = this.entries.get(id);
    if (entry === undefined) {
      if (claim === null || !visible) return;
      entry = {
        id,
        domId: `keep-alive-${++domIdSeq}`,
        content: null,
        slots: null,
        visible: false,
        idleMs: undefined,
        claim: null,
        item: null,
        clippers: [],
        expiry: undefined,
      };
      this.entries.set(id, entry);
    }
    if (entry.claim !== claim) {
      entry.clippers = claim?.element ? clippersOf(claim.element) : [];
    }
    entry.claim = claim;
    entry.visible = visible;
    entry.slots = claim?.slots ?? null;
    if (claim !== null) {
      entry.content = claim.content;
      entry.idleMs = claim.idleMs;
    }
    this.scheduleExpiry(entry);
    this.emit();
  }

  private scheduleExpiry(entry: Entry): void {
    if (entry.visible) {
      clearTimeout(entry.expiry);
      entry.expiry = undefined;
    } else if (entry.idleMs !== undefined) {
      if (!this.started) return;
      entry.expiry ??= setTimeout(() => this.drop(entry), entry.idleMs);
    } else {
      // 换位置时旧占位先卸、新占位在同一次提交里挂上：等这次提交做完再判断。
      queueMicrotask(() => {
        if (entry.claim === null && !this.holds.has(entry.id)) this.drop(entry);
      });
    }
  }

  private drop(entry: Entry): void {
    if (this.entries.get(entry.id) !== entry) return;
    this.entries.delete(entry.id);
    this.emit();
  }

  private emit(): void {
    this.views = Array.from(
      this.entries.values(),
      ({ id, domId, content, slots, visible }) => ({
        id,
        domId,
        content,
        slots,
        visible,
      }),
    );
    for (const listener of this.listeners) listener();
  }

  // ── 摆放 ──

  start(): () => void {
    this.started = true;
    for (const entry of this.entries.values()) this.scheduleExpiry(entry);
    for (const type of LAYOUT_EVENTS) {
      document.addEventListener(type, this.onLayoutEvent, true);
    }
    document.addEventListener("pointercancel", this.onPointerEnd, true);
    document.addEventListener("focusin", this.syncFocus);
    document.addEventListener("keydown", this.onTab);
    window.addEventListener("resize", this.track);
    window.addEventListener("blur", this.onWindowBlur);
    if (typeof ResizeObserver !== "undefined") {
      this.resizeObserver = new ResizeObserver(this.track);
      this.observe();
    }
    return () => {
      this.started = false;
      for (const entry of this.entries.values()) {
        clearTimeout(entry.expiry);
        entry.expiry = undefined;
      }
      for (const type of LAYOUT_EVENTS) {
        document.removeEventListener(type, this.onLayoutEvent, true);
      }
      document.removeEventListener("pointercancel", this.onPointerEnd, true);
      document.removeEventListener("focusin", this.syncFocus);
      document.removeEventListener("keydown", this.onTab);
      window.removeEventListener("resize", this.track);
      window.removeEventListener("blur", this.onWindowBlur);
      this.resizeObserver?.disconnect();
      this.resizeObserver = null;
      clearTimeout(this.focusSync);
      if (this.trackFrame !== undefined) cancelAnimationFrame(this.trackFrame);
      this.trackFrame = undefined;
    };
  }

  setRoot(root: HTMLElement | null): void {
    this.root = root;
  }

  setItem(id: string, item: HTMLElement | null): void {
    const entry = this.entries.get(id);
    if (entry === undefined) return;
    entry.item = item;
    if (item) homes.set(item, () => entry.claim?.element ?? null);
  }

  /** 立刻摆好，再跟到布局停下来。 */
  readonly track = (): void => {
    if (!this.started) return;
    this.place();
    this.trackUntil = performance.now() + SETTLE_MS;
    this.trackFrame ??= requestAnimationFrame(this.onFrame);
  };

  private readonly onFrame = (): void => {
    this.trackFrame = undefined;
    const now = performance.now();
    if (this.place()) this.trackUntil = now + SETTLE_MS;
    if (now < this.trackUntil) {
      this.trackFrame = requestAnimationFrame(this.onFrame);
    }
  };

  /** 把看得见的内容摆到各自的占位上；有变化返回 true。 */
  private place(): boolean {
    if (this.root === null) return false;
    let origin: DOMRect | null = null;
    let changed = false;
    for (const { item, claim, visible, clippers } of this.entries.values()) {
      const slot = claim?.element;
      if (!visible || !item || !slot) continue;
      origin ??= this.root.getBoundingClientRect();
      const box = snap(slot.getBoundingClientRect());
      let clip: Box | null = null;
      for (const el of clippers) {
        const rect = snap(el.getBoundingClientRect());
        clip = clip === null ? rect : (intersect(clip, rect) ?? NOWHERE);
      }
      const next = {
        left: `${box.left - origin.left}px`,
        top: `${box.top - origin.top}px`,
        width: `${box.right - box.left}px`,
        height: `${box.bottom - box.top}px`,
        clipPath: clipPathFor(box, clip, coversOf(slot)),
      };
      for (const key of Object.keys(next) as (keyof typeof next)[]) {
        if (item.style[key] === next[key]) continue;
        item.style[key] = next[key];
        changed = true;
      }
    }
    return changed;
  }

  private observe(): void {
    const observer = this.resizeObserver;
    if (observer === null) return;
    observer.disconnect();
    for (const { element } of this.claims) {
      for (let el: Element | null = element; el; el = el.parentElement) {
        observer.observe(el);
      }
    }
  }

  private readonly onLayoutEvent = (event: Event): void => {
    if (event.type === "pointerdown") {
      // 从内容外面按下（拖分隔条、拖标题栏、选文字）：指针滑到内嵌页面上时事件会被它
      // 收走，拖动就断了。松手前让指针穿过去。
      const target = event.target;
      const inside =
        target instanceof Element && target.closest("[data-keep-alive-item]");
      if (!inside && this.root) this.root.style.pointerEvents = "none";
    } else if (event.type === "pointerup") {
      this.onPointerEnd();
    } else if (
      event.type === "pointermove" &&
      (event as PointerEvent).buttons === 0
    ) {
      return;
    }
    this.track();
  };

  private readonly onPointerEnd = (): void => {
    if (this.root) this.root.style.pointerEvents = "";
  };

  // ── 键盘焦点 ──

  private readonly syncFocus = (): void => {
    const active = document.activeElement;
    this.focused = null;
    for (const entry of this.entries.values()) {
      if (entry.item?.contains(active)) this.focused = entry.id;
    }
  };

  /** 焦点进入 iframe 时父文档只收到窗口 blur，activeElement 常常要到随后一拍才变。 */
  private readonly onWindowBlur = (): void => {
    this.onPointerEnd();
    this.syncFocus();
    clearTimeout(this.focusSync);
    this.focusSync = setTimeout(this.syncFocus, 0);
  };

  /**
   * 这次 Tab 会走到占位的边上：先把焦点放到内容那一头的接缝上，再由浏览器按默认动作
   * 往里走一步。脚本 focus() 只能停在 iframe 整体上，浏览器自己走才进得到页面里的第一个
   * （最后一个）控件。
   */
  private readonly onTab = (event: KeyboardEvent): void => {
    if (event.key !== "Tab" || event.defaultPrevented) return;
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    const active = document.activeElement;
    if (active === null || active.closest("[data-keep-alive-item]")) return;
    const stop = neighbourTabbable(
      active,
      event.shiftKey ? "previous" : "next",
      true,
    );
    for (const { id, claim, visible, item } of this.entries.values()) {
      if (!visible || !item || !stop || !claim?.element?.contains(stop)) {
        continue;
      }
      const guard = event.shiftKey
        ? item.lastElementChild
        : item.firstElementChild;
      this.handingOver = true;
      (guard as HTMLElement).focus();
      this.handingOver = false;
      this.focused = id;
    }
  };

  /** Tab 走到了占位的边上：接着走进内容；内容里没有可停的就越过去。 */
  enter(claim: Claim, slotEdge: Element, edge: "first" | "last"): void {
    const entry = this.entries.get(claim.id);
    const inside =
      entry?.claim === claim && entry.item
        ? edgeTabbable(entry.item, edge)
        : null;
    if (inside) {
      this.focused = claim.id;
      inside.focus();
      return;
    }
    neighbourTabbable(
      slotEdge,
      edge === "first" ? "next" : "previous",
    )?.focus();
  }

  /**
   * Tab 走到了内容的边上。从里面出来的，接着走占位之后（之前）的元素；按文档次序从外面
   * 撞上来的，整层越过。
   */
  leave(id: string, itemEdge: Element, edge: "first" | "last"): void {
    if (this.handingOver) return;
    const slot = this.entries.get(id)?.claim?.element;
    const fromInside = this.focused === id;
    const direction = (edge === "last") === fromInside ? "next" : "previous";
    neighbourTabbable(fromInside && slot ? slot : itemEdge, direction)?.focus();
  }
}

const NOWHERE: Box = { left: 0, top: 0, right: 0, bottom: 0 };

/** 对齐到设备像素，免得内嵌页面的字落在半个像素上发虚。 */
function snap(rect: DOMRect): Box {
  const dpr = window.devicePixelRatio || 1;
  const round = (v: number) => Math.round(v * dpr) / dpr;
  return {
    left: round(rect.left),
    top: round(rect.top),
    right: round(rect.right),
    bottom: round(rect.bottom),
  };
}

function clippersOf(slot: Element): Element[] {
  const out: Element[] = [];
  for (let el = slot.parentElement; el; el = el.parentElement) {
    // body / html 的 overflow 作用在视口上，不按它们自己的盒子裁。
    if (el === document.body) break;
    const { overflowX, overflowY } = getComputedStyle(el);
    if (isClipping(overflowX) || isClipping(overflowY)) out.push(el);
  }
  return out;
}

function isClipping(overflow: string): boolean {
  return overflow !== "" && overflow !== "visible";
}

/** 同一块骨架里画在占位上面的东西：浮动窗、最大化的窗口、拖动高亮。文档次序就是叠放次序。 */
function coversOf(slot: Element): Box[] {
  const scope = slot.closest("[data-keep-alive-scope]");
  if (scope === null) return [];
  return Array.from(scope.querySelectorAll("[data-keep-alive-cover]"))
    .filter(
      (el) =>
        (slot.compareDocumentPosition(el) &
          Node.DOCUMENT_POSITION_FOLLOWING) !==
        0,
    )
    .map((el) => snap(el.getBoundingClientRect()));
}
