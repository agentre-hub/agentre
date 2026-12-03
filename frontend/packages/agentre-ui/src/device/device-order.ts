// 设备顺序（即账号设备顺序）的纯排序辅助：拖动与拖动柄上的方向键共用它，两条路径产出
// 同一个结果。不碰 DOM / dnd-kit。

/**
 * 把下标 from 的设备挪到下标 to。`pinned` 是固定在第一位的那台（「本机始终排第一」开着
 * 时的本机）：它自己不动，别的设备也不能挪到它前面。越界、原地不动或被固定挡住时原样
 * 返回（引用不变，调用方据 `next === order` 判断是不是 no-op）。
 */
export function moveDeviceOrder<T>(
  order: readonly T[],
  from: number,
  to: number,
  pinned?: T,
): readonly T[] {
  if (
    from === to ||
    from < 0 ||
    from >= order.length ||
    to < 0 ||
    to >= order.length
  ) {
    return order;
  }
  if (pinned !== undefined && order[0] === pinned) {
    if (from === 0 || to === 0) return order;
  }
  const next = order.slice();
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item);
  return next;
}
