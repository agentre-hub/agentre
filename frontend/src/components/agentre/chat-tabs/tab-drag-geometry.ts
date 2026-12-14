// Pure geometry helpers for single-axis horizontal tab-strip drag sorting.
// All calculations run against the immutable pickup snapshot (`slots`) so
// variable tab widths (168px active vs 120px inactive) swap crisply at each
// neighbor's midpoint with zero dead zone and zero oscillation.

export type TabSlotRect = {
  id: string;
  /** Left edge in scroller content coordinates. */
  left: number;
  width: number;
};

/**
 * Clamp drag horizontal delta so the dragged tab stays within the first and
 * last tab slot bounds.
 */
export function clampDragDelta(
  slots: readonly TabSlotRect[],
  fromIndex: number,
  dx: number,
): number {
  if (slots.length === 0 || fromIndex < 0 || fromIndex >= slots.length) {
    return 0;
  }
  const active = slots[fromIndex];
  const first = slots[0];
  const last = slots[slots.length - 1];
  const minDx = first.left - active.left;
  const maxDx = last.left + last.width - (active.left + active.width);
  if (dx < minDx) return minDx;
  if (dx > maxDx) return maxDx;
  return dx;
}

/**
 * Compute target insertion index using leading-edge midpoint crossing (Chrome /
 * VS Code tab-strip feel): moving right crosses neighbor midpoints with the
 * dragged tab's right edge; moving left crosses neighbor midpoints with its
 * left edge.
 */
export function computeTargetIndex(
  slots: readonly TabSlotRect[],
  fromIndex: number,
  dx: number,
): number {
  const len = slots.length;
  if (len <= 1 || fromIndex < 0 || fromIndex >= len) return fromIndex;

  const active = slots[fromIndex];
  let target = fromIndex;

  if (dx > 0) {
    const draggedRight = active.left + active.width + dx;
    for (let i = fromIndex + 1; i < len; i++) {
      const mid = slots[i].left + slots[i].width / 2;
      if (draggedRight > mid) {
        target = i;
      } else {
        break;
      }
    }
  } else if (dx < 0) {
    const draggedLeft = active.left + dx;
    for (let i = fromIndex - 1; i >= 0; i--) {
      const mid = slots[i].left + slots[i].width / 2;
      if (draggedLeft < mid) {
        target = i;
      } else {
        break;
      }
    }
  }

  return target;
}

/**
 * Horizontal translation offset for a sibling tab at `index` while the tab
 * picked up at `fromIndex` currently targets `targetIndex`.
 */
export function computeSlotOffset(
  slots: readonly TabSlotRect[],
  fromIndex: number,
  targetIndex: number,
  index: number,
): number {
  if (
    fromIndex === targetIndex ||
    index === fromIndex ||
    fromIndex < 0 ||
    fromIndex >= slots.length
  ) {
    return 0;
  }
  const activeWidth = slots[fromIndex].width;
  if (targetIndex > fromIndex) {
    return index > fromIndex && index <= targetIndex ? -activeWidth : 0;
  }
  return index >= targetIndex && index < fromIndex ? activeWidth : 0;
}

/**
 * Exact horizontal translation offset where the dragged tab should settle so
 * that committing `moveTab(fromIndex, targetIndex)` produces zero visual jump.
 */
export function computeDraggedTargetOffset(
  slots: readonly TabSlotRect[],
  fromIndex: number,
  targetIndex: number,
): number {
  if (
    fromIndex === targetIndex ||
    fromIndex < 0 ||
    fromIndex >= slots.length ||
    targetIndex < 0 ||
    targetIndex >= slots.length
  ) {
    return 0;
  }
  const from = slots[fromIndex];
  const to = slots[targetIndex];
  if (targetIndex > fromIndex) {
    return to.left + to.width - (from.left + from.width);
  }
  return to.left - from.left;
}
