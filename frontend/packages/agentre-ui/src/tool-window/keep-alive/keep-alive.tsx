import * as React from "react";

import { useUiTranslation } from "../../i18n";
import { Button } from "../../ui/button";

import { ContentShownContext, FrameSlotsContext } from "./frame-slots";
import {
  KeepAliveStore,
  type Claim,
  type KeepAliveView,
} from "./keep-alive-store";
import type { ToolWindowDefinition } from "../types";

const StoreContext = React.createContext<KeepAliveStore | null>(null);

/** 所在的骨架此刻是否摆在用户眼前；宿主只藏起、不卸载的骨架传 false。 */
export const KeepAliveShownContext = React.createContext(true);

/**
 * 常驻层：iframe 一换父节点就重新加载，所以要保住的内容固定渲染在这一层，占位
 * （KeepAlive）在哪里出现，就把内容摆到哪里盖住它。已经在某个常驻层里时原样渲染
 * children，用外面那一层——层放得越高，内容能跨过的卸载越多（换会话、关标签）。
 *
 * 内容在这一层的 React 位置上渲染：只读得到层以上的 context，层以下的要经 props 传。
 * 层叠在 z-45：放占位的界面要低于它（手机的整屏窗口在 z-40），弹层（z-50）照常盖在
 * 它上面。
 */
export function KeepAliveProvider({ children }: { children: React.ReactNode }) {
  const outer = React.useContext(StoreContext);
  return outer ? <>{children}</> : <OwnLayer>{children}</OwnLayer>;
}

function OwnLayer({ children }: { children: React.ReactNode }) {
  const [store] = React.useState(() => new KeepAliveStore());
  React.useLayoutEffect(() => store.start(), [store]);
  return (
    <StoreContext.Provider value={store}>
      {children}
      <Layer store={store} />
    </StoreContext.Provider>
  );
}

function Layer({ store }: { store: KeepAliveStore }) {
  const views = React.useSyncExternalStore(store.subscribe, store.getViews);
  // 画出来之前就摆好，新窗口的第一帧里内容已经在位。
  React.useLayoutEffect(() => store.track(), [store, views]);
  const setRoot = React.useCallback(
    (el: HTMLDivElement | null) => store.setRoot(el),
    [store],
  );
  return (
    <div
      ref={setRoot}
      data-keep-alive-layer=""
      className="fixed top-0 left-0 z-45 size-0"
    >
      {views.map((view) => (
        <Item key={view.id} store={store} view={view} />
      ))}
    </div>
  );
}

function Item({ store, view }: { store: KeepAliveStore; view: KeepAliveView }) {
  const { id, domId, content, slots, visible } = view;
  const setItem = React.useCallback(
    (el: HTMLDivElement | null) => store.setItem(id, el),
    [store, id],
  );
  const [hovered, setHovered] = React.useState(false);
  // 指针没动、内容换到了另一个窗口外壳里：新外壳也要知道。
  React.useEffect(() => {
    if (!hovered || slots === null) return;
    slots.setContentHovered(true);
    return () => slots.setContentHovered(false);
  }, [hovered, slots]);

  return (
    <div
      ref={setItem}
      id={domId}
      data-keep-alive-item=""
      inert={!visible}
      style={{ visibility: visible ? undefined : "hidden" }}
      onKeyDown={(e) => slots?.handleKey(e.nativeEvent)}
      onPointerEnter={() => setHovered(true)}
      onPointerLeave={() => setHovered(false)}
      className="absolute flex flex-col overflow-auto"
    >
      <Guard onReach={(el) => store.leave(id, el, "first")} />
      <FrameSlotsContext.Provider value={slots}>
        <ContentShownContext.Provider value={visible}>
          {content}
        </ContentShownContext.Provider>
      </FrameSlotsContext.Provider>
      <Guard onReach={(el) => store.leave(id, el, "last")} />
    </div>
  );
}

/** Tab 次序的接缝：占位与内容不在 DOM 的同一处，焦点走到边上时由它转过去。 */
function Guard({ onReach }: { onReach: (guard: HTMLElement) => void }) {
  return (
    <span
      tabIndex={0}
      aria-hidden="true"
      data-keep-alive-guard=""
      onFocus={(e) => {
        // 焦点只是路过，不让外面按「焦点落在了这里」处理。
        e.stopPropagation();
        onReach(e.currentTarget);
      }}
      className="pointer-events-none absolute size-px opacity-0"
    />
  );
}

/**
 * 需要保住的内容放在这里：换父节点、换窗口外壳都不重新挂载，同一个 id 是同一份。
 * 给了 idleMs 时，离开画面这么久后回收；没给就随最后一处占位（或 useKeepAliveHold）
 * 一起结束。外面没有常驻层时原地渲染。
 */
export function KeepAlive({
  id,
  idleMs,
  children,
}: {
  id: string;
  idleMs?: number;
  children: React.ReactNode;
}) {
  const store = React.useContext(StoreContext);
  if (store === null) return <>{children}</>;
  return (
    <Placeholder key={id} store={store} id={id} idleMs={idleMs}>
      {children}
    </Placeholder>
  );
}

function Placeholder({
  store,
  id,
  idleMs,
  children,
}: {
  store: KeepAliveStore;
  id: string;
  idleMs: number | undefined;
  children: React.ReactNode;
}) {
  const { t } = useUiTranslation();
  const shown = React.useContext(KeepAliveShownContext);
  const slots = React.useContext(FrameSlotsContext);
  const ref = React.useRef<HTMLDivElement>(null);
  const [claim] = React.useState<Claim>(() => ({
    id,
    idleMs,
    shown,
    content: children,
    slots,
    element: null,
    order: 0,
  }));
  React.useLayoutEffect(() => {
    store.update(claim, {
      idleMs,
      shown,
      content: children,
      slots,
      element: ref.current,
    });
  });
  React.useLayoutEffect(() => store.claim(claim), [store, claim]);

  const placed = React.useSyncExternalStore(store.subscribe, () =>
    store.placedIn(claim),
  );
  return (
    // 四周留 4px：外壳的圆角、焦点描边和贴边的分隔条都在这一圈里，内容盖不到它们。
    <div
      ref={ref}
      aria-owns={placed ?? undefined}
      className="mx-1 mb-1 flex min-h-0 min-w-0 flex-1 items-center justify-center"
    >
      {placed !== null ? (
        <>
          <Guard onReach={(el) => store.enter(claim, el, "first")} />
          <Guard onReach={(el) => store.enter(claim, el, "last")} />
        </>
      ) : shown ? (
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={() => store.take(claim)}
        >
          {t("keepAlive.showHere")}
        </Button>
      ) : null}
    </div>
  );
}

/** 一个工具窗的内容；声明了 keepAlive 的放进常驻层。 */
export function renderToolWindowContent(
  window: ToolWindowDefinition,
): React.ReactNode {
  if (window.keepAlive === undefined) return window.content;
  const { key, idleMs } = window.keepAlive;
  return (
    <KeepAlive id={key} idleMs={idleMs}>
      {window.content}
    </KeepAlive>
  );
}

/** 宿主还列着这些内容：离开画面也不回收，从列表里去掉才结束。 */
export function useKeepAliveHold(ids: readonly string[]): void {
  const store = React.useContext(StoreContext);
  const key = JSON.stringify(ids);
  React.useLayoutEffect(() => {
    if (store === null) return;
    const releases = (JSON.parse(key) as string[]).map((id) => store.hold(id));
    return () => releases.forEach((release) => release());
  }, [store, key]);
}

/** 骨架里的窗口换了位置或叠放：重新摆一遍。 */
export function useKeepAliveTracking(...deps: unknown[]): void {
  const store = React.useContext(StoreContext);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- 由调用方给出会移动窗口的值
  React.useLayoutEffect(() => store?.track(), [store, ...deps]);
}
