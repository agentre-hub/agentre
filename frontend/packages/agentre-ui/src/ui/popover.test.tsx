import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "./dialog";
import {
  DialogShell,
  DialogShellBody,
  DialogShellHeader,
} from "./dialog-shell";
import { Popover, PopoverContent, PopoverTrigger } from "./popover";

function makeScrollable(el: HTMLElement) {
  el.style.overflowY = "auto";
  Object.defineProperty(el, "clientHeight", { value: 200, configurable: true });
  Object.defineProperty(el, "scrollHeight", { value: 600, configurable: true });
  Object.defineProperty(el, "scrollTop", {
    value: 0,
    writable: true,
    configurable: true,
  });
}

function dispatchWheel(target: HTMLElement, deltaY = 120): WheelEvent {
  const event = new WheelEvent("wheel", {
    deltaY,
    bubbles: true,
    cancelable: true,
  });
  target.dispatchEvent(event);
  return event;
}

function dispatchTouchMove(target: HTMLElement): Event {
  const event = new Event("touchmove", { bubbles: true, cancelable: true });
  target.dispatchEvent(event);
  return event;
}

describe("Popover inside modal Dialog", () => {
  it("允许在 Dialog 内的 Popover 可滚列表中滚轮向下滚动", () => {
    render(
      <Dialog open>
        <DialogContent>
          <DialogTitle>配置</DialogTitle>
          <DialogDescription>说明</DialogDescription>
          <Popover open>
            <PopoverTrigger asChild>
              <button type="button">选择模型</button>
            </PopoverTrigger>
            <PopoverContent>
              <div data-testid="popover-scroll">
                <button type="button">模型 A</button>
              </div>
            </PopoverContent>
          </Popover>
        </DialogContent>
      </Dialog>,
    );

    const scroller = screen.getByTestId("popover-scroll");
    makeScrollable(scroller);

    const item = screen.getByRole("button", { name: "模型 A" });
    const event = dispatchWheel(item, 120);

    // 回归：Dialog 的 RemoveScroll 挂在 document 上，只放行 DialogContent；
    // portal 到 document.body 的 Popover 此前会被整块拦掉滚轮（defaultPrevented === true）。
    expect(event.defaultPrevented).toBe(false);
  });

  it("允许在 DialogShell 内的 Popover 可滚列表中滚轮与触摸滚动", () => {
    render(
      <DialogShell open onOpenChange={() => {}}>
        <DialogShellHeader title="新建引擎配置" subtitle="配置说明" />
        <DialogShellBody>
          <Popover open>
            <PopoverTrigger asChild>
              <button type="button">选择模型</button>
            </PopoverTrigger>
            <PopoverContent>
              <div data-testid="shell-popover-scroll">
                <button type="button">glm-5.2</button>
              </div>
            </PopoverContent>
          </Popover>
        </DialogShellBody>
      </DialogShell>,
    );

    const scroller = screen.getByTestId("shell-popover-scroll");
    makeScrollable(scroller);

    const item = screen.getByRole("button", { name: "glm-5.2" });
    expect(dispatchWheel(item, 120).defaultPrevented).toBe(false);
    expect(dispatchTouchMove(item).defaultPrevented).toBe(false);
  });

  it("不把外层 Dialog 隐藏出可访问性树，触发器与子元素 onWheel 照常生效", () => {
    const onChildWheel = vi.fn();
    const onContentWheel = vi.fn();
    render(
      <DialogShell open onOpenChange={() => {}}>
        <DialogShellHeader title="新建引擎配置" subtitle="配置说明" />
        <DialogShellBody>
          <Popover>
            <PopoverTrigger asChild>
              <button type="button">选择模型</button>
            </PopoverTrigger>
            <PopoverContent onWheel={onContentWheel}>
              <div data-testid="opened-scroll" onWheel={onChildWheel}>
                <button type="button">glm-5.2</button>
              </div>
            </PopoverContent>
          </Popover>
        </DialogShellBody>
      </DialogShell>,
    );

    const trigger = screen.getByRole("button", { name: "选择模型" });
    fireEvent.click(trigger);

    const scroller = screen.getByTestId("opened-scroll");
    makeScrollable(scroller);

    // 外层 Dialog 与触发器仍可见，不被 modal hideOthers 标成 aria-hidden。
    expect(
      screen.getByRole("dialog", { name: "新建引擎配置" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "选择模型" }),
    ).toBeInTheDocument();

    const event = dispatchWheel(
      screen.getByRole("button", { name: "glm-5.2" }),
      120,
    );
    expect(event.defaultPrevented).toBe(false);
    expect(onChildWheel).toHaveBeenCalledOnce();
    expect(onContentWheel).toHaveBeenCalledOnce();

    // 再次点击触发器可收起弹层。
    fireEvent.click(trigger);
    expect(screen.queryByTestId("opened-scroll")).not.toBeInTheDocument();
  });

  it("不在模态 Dialog 内时不拦截冒泡到 document 的滚轮事件", () => {
    const onDocWheel = vi.fn();
    document.addEventListener("wheel", onDocWheel);
    try {
      render(
        <Popover open>
          <PopoverTrigger asChild>
            <button type="button">选择模型</button>
          </PopoverTrigger>
          <PopoverContent>
            <div data-testid="standalone-popover">内容</div>
          </PopoverContent>
        </Popover>,
      );

      dispatchWheel(screen.getByTestId("standalone-popover"), 120);
      expect(onDocWheel).toHaveBeenCalledOnce();
    } finally {
      document.removeEventListener("wheel", onDocWheel);
    }
  });
});

describe("Popover 关闭后的焦点", () => {
  function renderPopover() {
    render(
      <>
        <Popover>
          <PopoverTrigger asChild>
            <button type="button">选择模型</button>
          </PopoverTrigger>
          <PopoverContent>
            <input aria-label="搜索" />
          </PopoverContent>
        </Popover>
        <textarea aria-label="消息" />
      </>,
    );
    const trigger = screen.getByRole("button", { name: "选择模型" });
    fireEvent.click(trigger);
    return trigger;
  }
  const settle = () =>
    act(() => new Promise<void>((resolve) => setTimeout(resolve, 20)));

  it("Given 浮层里有焦点, When 按 Esc 关闭, Then 焦点还给触发按钮", async () => {
    const trigger = renderPopover();
    screen.getByRole("textbox", { name: "搜索" }).focus();
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    await settle();
    expect(trigger).toHaveFocus();
  });

  it("Given 浮层正在收起, When 人已经把焦点放进别的输入框, Then 不抢回来", async () => {
    renderPopover();
    fireEvent.keyDown(screen.getByRole("textbox", { name: "搜索" }), {
      key: "Escape",
    });
    const editor = screen.getByRole("textbox", { name: "消息" });
    act(() => editor.focus());
    await settle();
    expect(editor).toHaveFocus();
  });
});
