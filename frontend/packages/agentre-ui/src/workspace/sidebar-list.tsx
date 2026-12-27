import * as React from "react";

export type SidebarRowActions = {
  /** 目录行的展开 ↔ 收起；文件行为 null。 */
  toggle: (() => void) | null;
  /** Enter 对文件行的动作（开预览）；不可预览的行为 null。 */
  activate: (() => void) | null;
  /** `Shift+F10` / 菜单键打开这一行的菜单；没有菜单的行为 null。 */
  openMenu: (() => void) | null;
};

type ListContext = {
  itemRole: "treeitem" | "option";
  register: (
    key: string,
    actions: React.RefObject<SidebarRowActions>,
  ) => () => void;
};

const SidebarListContext = React.createContext<ListContext | null>(null);

const ROW_SELECTOR = "[data-row-key]";

type Props = {
  variant: "tree" | "list";
  label: string;
  className?: string;
  children: React.ReactNode;
};

export function SidebarList({ variant, label, className, children }: Props) {
  const rootRef = React.useRef<HTMLDivElement>(null);
  const actionsByKey = React.useRef(
    new Map<string, React.RefObject<SidebarRowActions>>(),
  );
  const rovingKeyRef = React.useRef<string | null>(null);

  const register = React.useCallback(
    (key: string, actions: React.RefObject<SidebarRowActions>) => {
      actionsByKey.current.set(key, actions);
      return () => {
        if (actionsByKey.current.get(key) === actions) {
          actionsByKey.current.delete(key);
        }
      };
    },
    [],
  );

  const itemRole = variant === "tree" ? "treeitem" : "option";
  const context = React.useMemo<ListContext>(
    () => ({ itemRole, register }),
    [itemRole, register],
  );

  const rowsOf = React.useCallback(
    () =>
      Array.from(
        rootRef.current?.querySelectorAll<HTMLElement>(ROW_SELECTOR) ?? [],
      ),
    [],
  );

  const setRoving = React.useCallback(
    (key: string | null) => {
      rovingKeyRef.current = key;
      for (const el of rowsOf()) {
        el.setAttribute("tabindex", el.dataset.rowKey === key ? "0" : "-1");
      }
    },
    [rowsOf],
  );

  React.useLayoutEffect(() => {
    const items = rowsOf();
    if (items.length === 0) {
      rovingKeyRef.current = null;
      return;
    }
    const current = rovingKeyRef.current;
    const stillVisible =
      current !== null && items.some((el) => el.dataset.rowKey === current);
    setRoving(stillVisible ? current : (items[0].dataset.rowKey ?? null));
  });

  const focusRow = (el: HTMLElement) => {
    setRoving(el.dataset.rowKey ?? null);
    el.focus();
  };

  const handleKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    if (event.defaultPrevented) return;
    const row = (event.target as HTMLElement).closest<HTMLElement>(
      ROW_SELECTOR,
    );
    if (row === null) return;
    const items = rowsOf();
    const index = items.indexOf(row);
    if (index < 0) return;

    const actions = actionsByKey.current.get(row.dataset.rowKey ?? "")?.current;
    const expanded = row.getAttribute("aria-expanded");
    const level = Number(row.getAttribute("aria-level") ?? "1");

    switch (event.key) {
      case "ArrowDown":
        event.preventDefault();
        if (index + 1 < items.length) focusRow(items[index + 1]);
        return;
      case "ArrowUp":
        event.preventDefault();
        if (index > 0) focusRow(items[index - 1]);
        return;
      case "Home":
        event.preventDefault();
        focusRow(items[0]);
        return;
      case "End":
        event.preventDefault();
        focusRow(items[items.length - 1]);
        return;
      case "ArrowRight": {
        if (variant !== "tree") return;
        event.preventDefault();
        if (expanded === "false") actions?.toggle?.();
        else if (expanded === "true") {
          const next = items[index + 1];
          if (next && Number(next.getAttribute("aria-level") ?? "1") > level) {
            focusRow(next);
          }
        }
        return;
      }
      case "ArrowLeft": {
        if (variant !== "tree") return;
        event.preventDefault();
        if (expanded === "true") {
          actions?.toggle?.();
          return;
        }
        for (let i = index - 1; i >= 0; i--) {
          if (Number(items[i].getAttribute("aria-level") ?? "1") < level) {
            focusRow(items[i]);
            return;
          }
        }
        return;
      }
      case "Enter":
        event.preventDefault();
        if (actions?.toggle) actions.toggle();
        else actions?.activate?.();
        return;
      case "F10":
        if (!event.shiftKey) return;
        event.preventDefault();
        actions?.openMenu?.();
        return;
      case "ContextMenu":
        event.preventDefault();
        actions?.openMenu?.();
        return;
      default:
        return;
    }
  };

  return (
    <SidebarListContext.Provider value={context}>
      <div
        ref={rootRef}
        role={variant === "tree" ? "tree" : "listbox"}
        aria-label={label}
        className={className}
        onKeyDown={handleKeyDown}
        onFocus={(event) => {
          const row = (event.target as HTMLElement).closest<HTMLElement>(
            ROW_SELECTOR,
          );
          if (row) setRoving(row.dataset.rowKey ?? null);
        }}
      >
        {children}
      </div>
    </SidebarListContext.Provider>
  );
}

export function useSidebarListRow(
  rowKey: string,
  actions: SidebarRowActions,
): { role: "treeitem" | "option"; "data-row-key": string } | null {
  const context = React.useContext(SidebarListContext);
  const actionsRef = React.useRef(actions);
  React.useEffect(() => {
    actionsRef.current = actions;
  });

  const register = context?.register;
  React.useEffect(() => {
    if (!register) return;
    return register(rowKey, actionsRef);
  }, [register, rowKey]);

  if (context === null) return null;
  return { role: context.itemRole, "data-row-key": rowKey };
}
