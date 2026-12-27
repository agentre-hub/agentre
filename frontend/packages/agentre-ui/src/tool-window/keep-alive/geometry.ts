/** 视口坐标里的矩形。 */
export type Box = { left: number; top: number; right: number; bottom: number };

/** 两个矩形的交集；不相交时为 null。 */
export function intersect(a: Box, b: Box): Box | null {
  const box = {
    left: Math.max(a.left, b.left),
    top: Math.max(a.top, b.top),
    right: Math.min(a.right, b.right),
    bottom: Math.min(a.bottom, b.bottom),
  };
  return box.left < box.right && box.top < box.bottom ? box : null;
}

/** a 去掉 b 之后剩下的部分，切成互不重叠的矩形。 */
function subtract(a: Box, b: Box): Box[] {
  const hit = intersect(a, b);
  if (hit === null) return [a];
  return [
    { ...a, bottom: hit.top },
    { ...a, top: hit.bottom },
    { ...hit, left: a.left, right: hit.left },
    { ...hit, left: hit.right, right: a.right },
  ].filter((r) => r.left < r.right && r.top < r.bottom);
}

/**
 * 只留下 box 里没被裁掉、也没被 covers 盖住的部分（CSS clip-path，坐标相对 box）。
 * 整块都看得见时为空串。被剪掉的部分也不接指针。
 */
export function clipPathFor(
  box: Box,
  clip: Box | null,
  covers: readonly Box[],
): string {
  const shown = clip === null ? box : intersect(box, clip);
  if (shown === null) return "inset(100%)";
  // evenodd 里两个洞重叠的部分会翻回可见，所以后面的洞先减去前面的。
  const holes: Box[] = [];
  for (const cover of covers) {
    const hole = intersect(shown, cover);
    if (hole === null) continue;
    holes.push(
      ...holes.reduce<Box[]>(
        (rest, taken) => rest.flatMap((r) => subtract(r, taken)),
        [hole],
      ),
    );
  }
  const whole =
    shown.left === box.left &&
    shown.top === box.top &&
    shown.right === box.right &&
    shown.bottom === box.bottom;
  if (whole && holes.length === 0) return "";
  const at = (x: number, y: number) => `${x - box.left}px ${y - box.top}px`;
  const ring = (r: Box) => [
    at(r.left, r.top),
    at(r.right, r.top),
    at(r.right, r.bottom),
    at(r.left, r.bottom),
    at(r.left, r.top),
  ];
  // 每画完一个洞回到外框起点，连线来回重合、不占面积。
  const start = at(shown.left, shown.top);
  const points = [...ring(shown), ...holes.flatMap((h) => [...ring(h), start])];
  return `polygon(evenodd, ${points.join(", ")})`;
}
