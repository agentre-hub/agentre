import * as React from "react";

/**
 * 哪些转录行此刻不能从虚拟列表里卸下。
 *
 * 行在虚拟列表里面，决定卸不卸的虚拟器在外面，中间隔着各宿主自己的组件，所以放在模块级，
 * 以行 key 对应。同一个对话开在两处时会多留一行，没有别的影响。
 */
const holds = new Map<string, number>();
const listeners = new Set<() => void>();
let heldKeys: ReadonlySet<string> = new Set();

function change(rowKey: string, by: 1 | -1) {
  const count = (holds.get(rowKey) ?? 0) + by;
  if (count > 0) holds.set(rowKey, count);
  else holds.delete(rowKey);
  if (heldKeys.has(rowKey) === holds.has(rowKey)) return;
  heldKeys = new Set(holds.keys());
  listeners.forEach((listener) => listener());
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

const getHeldKeys = () => heldKeys;

/** `active` 期间保住 `rowKey` 这一行。 */
export function useHoldRow(rowKey: string, active: boolean): void {
  React.useEffect(() => {
    if (!active) return;
    change(rowKey, 1);
    return () => change(rowKey, -1);
  }, [active, rowKey]);
}

type AddKeptRows = (indexes: number[]) => number[];

const addNothing: AddKeptRows = (indexes) => indexes;

/**
 * 给宿主虚拟器的 `rangeExtractor` 用：在算出的行下标里补上不能卸下的行，保持升序。
 * 需要留下的行变化时返回新函数，虚拟器据此重算。
 */
export function useKeepMountedRows(
  rows: readonly { readonly key: string }[],
): AddKeptRows {
  const held = React.useSyncExternalStore(subscribe, getHeldKeys, getHeldKeys);
  return React.useMemo(() => {
    if (held.size === 0) return addNothing;
    const kept = rows.flatMap((row, index) =>
      held.has(row.key) ? [index] : [],
    );
    if (kept.length === 0) return addNothing;
    return (indexes) =>
      [...new Set([...indexes, ...kept])].sort((a, b) => a - b);
  }, [held, rows]);
}
