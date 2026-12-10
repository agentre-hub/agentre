import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "./dialog";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "./hover-card";

describe("HoverCard 在模态 Dialog 内滚动", () => {
  it("允许 HoverCardContent 内的滚轮与触摸滚动，不触发外层 Dialog 滚动锁", () => {
    const onWheel = vi.fn();
    render(
      <Dialog open>
        <DialogContent>
          <DialogTitle>配置</DialogTitle>
          <DialogDescription>说明</DialogDescription>
          <HoverCard open>
            <HoverCardTrigger asChild>
              <button type="button">详情</button>
            </HoverCardTrigger>
            <HoverCardContent onWheel={onWheel}>
              <div data-testid="hover-card-body">长说明内容</div>
            </HoverCardContent>
          </HoverCard>
        </DialogContent>
      </Dialog>,
    );

    const body = screen.getByTestId("hover-card-body");
    const wheelEvent = new WheelEvent("wheel", {
      deltaY: 120,
      bubbles: true,
      cancelable: true,
    });
    body.dispatchEvent(wheelEvent);
    const touchEvent = new Event("touchmove", {
      bubbles: true,
      cancelable: true,
    });
    body.dispatchEvent(touchEvent);

    expect(wheelEvent.defaultPrevented).toBe(false);
    expect(touchEvent.defaultPrevented).toBe(false);
    expect(onWheel).toHaveBeenCalledOnce();
  });

  it("不在模态 Dialog 内时不拦截冒泡到 document 的滚轮事件", () => {
    const onDocWheel = vi.fn();
    document.addEventListener("wheel", onDocWheel);
    try {
      render(
        <HoverCard open>
          <HoverCardTrigger asChild>
            <button type="button">详情</button>
          </HoverCardTrigger>
          <HoverCardContent>
            <div data-testid="standalone-hover-card">内容</div>
          </HoverCardContent>
        </HoverCard>,
      );

      screen.getByTestId("standalone-hover-card").dispatchEvent(
        new WheelEvent("wheel", {
          deltaY: 120,
          bubbles: true,
          cancelable: true,
        }),
      );
      expect(onDocWheel).toHaveBeenCalledOnce();
    } finally {
      document.removeEventListener("wheel", onDocWheel);
    }
  });
});
