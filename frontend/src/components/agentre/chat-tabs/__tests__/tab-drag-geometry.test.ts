import { describe, expect, it } from "vitest";

import {
  clampDragDelta,
  computeDraggedTargetOffset,
  computeSlotOffset,
  computeTargetIndex,
  type TabSlotRect,
} from "../tab-drag-geometry";

function slotsFromWidths(widths: number[], startLeft = 20): TabSlotRect[] {
  let left = startLeft;
  return widths.map((width, i) => {
    const slot = { id: `t${i}`, left, width };
    left += width;
    return slot;
  });
}

describe("tab-drag-geometry", () => {
  describe("computeTargetIndex", () => {
    it("Given 等宽 Tab（120px）, When 向右拖动超过相邻 Tab 中点（>60px）, Then 立即切换到下一格，无需拖满 160px", () => {
      const slots = slotsFromWidths([120, 120, 120, 120]);

      expect(computeTargetIndex(slots, 0, 59)).toBe(0);
      expect(computeTargetIndex(slots, 0, 61)).toBe(1);
      expect(computeTargetIndex(slots, 0, 179)).toBe(1);
      expect(computeTargetIndex(slots, 0, 181)).toBe(2);
      expect(computeTargetIndex(slots, 0, 301)).toBe(3);
    });

    it("Given 活动 Tab（168px）与非活动 Tab（120px）混排, When 向右拖活动 Tab 过非活动 Tab 中点（60px）, Then 立即换位且无死区", () => {
      const slots = slotsFromWidths([168, 120, 120]);

      expect(computeTargetIndex(slots, 0, 59)).toBe(0);
      expect(computeTargetIndex(slots, 0, 61)).toBe(1);
      expect(computeTargetIndex(slots, 0, 181)).toBe(2);
    });

    it("Given 非活动 Tab（120px）在活动 Tab（168px）右侧, When 向左拖过活动 Tab 中点（84px）, Then 立即换位", () => {
      const slots = slotsFromWidths([168, 120, 120]);

      expect(computeTargetIndex(slots, 1, -83)).toBe(1);
      expect(computeTargetIndex(slots, 1, -85)).toBe(0);
    });

    it("Given 向左跨越多个 Tab, When 依次越过各格中点, Then 逐格单调递减、不跳格不抖动", () => {
      const slots = slotsFromWidths([120, 120, 120, 168]);

      expect(computeTargetIndex(slots, 3, -59)).toBe(3);
      expect(computeTargetIndex(slots, 3, -61)).toBe(2);
      expect(computeTargetIndex(slots, 3, -181)).toBe(1);
      expect(computeTargetIndex(slots, 3, -301)).toBe(0);
    });

    it("Given 非法 fromIndex 或单格列表, When 计算目标下标, Then 原样返回不越界", () => {
      const single = slotsFromWidths([168]);
      expect(computeTargetIndex(single, 0, 200)).toBe(0);
      expect(computeTargetIndex([], 0, 50)).toBe(0);
    });
  });

  describe("computeSlotOffset & computeDraggedTargetOffset", () => {
    it("Given 活动 Tab（168px）从 0 拖到 2（越过两格 120px）, Then 1/2 左移 168px、0 落点右移 240px，拼合后严丝合缝", () => {
      const slots = slotsFromWidths([168, 120, 120, 120]);

      expect(computeSlotOffset(slots, 0, 2, 0)).toBe(0);
      expect(computeSlotOffset(slots, 0, 2, 1)).toBe(-168);
      expect(computeSlotOffset(slots, 0, 2, 2)).toBe(-168);
      expect(computeSlotOffset(slots, 0, 2, 3)).toBe(0);
      expect(computeDraggedTargetOffset(slots, 0, 2)).toBe(240);
    });

    it("Given 非活动 Tab（120px）从 2 拖到 0（越过 168px 和 120px）, Then 0/1 右移 120px、2 落点左移 288px", () => {
      const slots = slotsFromWidths([168, 120, 120]);

      expect(computeSlotOffset(slots, 2, 0, 0)).toBe(120);
      expect(computeSlotOffset(slots, 2, 0, 1)).toBe(120);
      expect(computeSlotOffset(slots, 2, 0, 2)).toBe(0);
      expect(computeDraggedTargetOffset(slots, 2, 0)).toBe(-288);
    });

    it("Given 目标位等于原位, Then 所有位移与落点偏移均为 0", () => {
      const slots = slotsFromWidths([168, 120, 120]);
      expect(computeSlotOffset(slots, 1, 1, 0)).toBe(0);
      expect(computeSlotOffset(slots, 1, 1, 2)).toBe(0);
      expect(computeDraggedTargetOffset(slots, 1, 1)).toBe(0);
    });
  });

  describe("clampDragDelta", () => {
    it("Given 拖到超出首尾边界, When 夹紧位移, Then 被拖 Tab 停在首尾格的边界内", () => {
      const slots = slotsFromWidths([168, 120, 120], 20);
      // Tab 1: [188, 308], strip: [20, 428] -> min dx = -168, max dx = +120
      expect(clampDragDelta(slots, 1, -500)).toBe(-168);
      expect(clampDragDelta(slots, 1, 500)).toBe(120);
      expect(clampDragDelta(slots, 1, 40)).toBe(40);
    });
  });
});
