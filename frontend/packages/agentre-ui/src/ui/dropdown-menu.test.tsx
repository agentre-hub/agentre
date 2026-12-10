import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "./dialog";

import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "./dropdown-menu";

/**
 * 合并后的唯一一份 DropdownMenu。
 *
 * 三份副本里 agentre-server 那份是**精简版**：没有子菜单 / 勾选项 / 单选项，也
 * 没有碰撞避让与最大高度——菜单一长就顶出视口。合并取结构上的超集（桌面端与包内
 * 那份），阴影取 token 化的 shadow-overlay。
 *
 * 逐项的交互（cursor、hover 高亮）由桌面端既有的
 * src/components/ui/__tests__/dropdown-menu.test.tsx 盖着，那份在本仓改成转发之后
 * 验的就是这里这一份，所以这里不重复。
 */
function openMenu() {
  render(
    <DropdownMenu open>
      <DropdownMenuTrigger>更多</DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuItem>重命名</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>,
  );

  const content = document.querySelector('[data-slot="dropdown-menu-content"]');
  if (!content) {
    throw new Error("菜单没有渲染出来");
  }
  return content;
}

describe("DropdownMenu", () => {
  it("被限制在可用高度内，且内部可滚 —— 长菜单不越出视口", () => {
    // agentre-server 那份两条都没有，控制台里但凡菜单长一点就被截断在屏幕外。
    const content = openMenu();

    expect(content).toHaveClass(
      "max-h-(--radix-dropdown-menu-content-available-height)",
    );
    expect(content).toHaveClass("overflow-y-auto");
  });

  it("阴影走 token，不用 Tailwind 内建的 shadow-md", () => {
    // 三份里只有 agentre-server 那份是 shadow-overlay。合并取它。
    const content = openMenu();

    expect(content).toHaveClass("shadow-overlay");
    expect(content).not.toHaveClass("shadow-md");
  });

  it("默认最小宽度是通用的那一档，宽菜单由调用点自己要", () => {
    // agentre-server 控制台那几处要 212px，但那是它那几屏的局部设计、不是通用
    // 默认；让调用点传 className 即可，不给包加一个只有一个宿主用的 size variant。
    const content = openMenu();

    expect(content).toHaveClass("min-w-[8rem]");
  });

  it("uses a pointer cursor for actionable menu entries", () => {
    render(
      <DropdownMenu open>
        <DropdownMenuTrigger>打开菜单</DropdownMenuTrigger>
        <DropdownMenuContent>
          <DropdownMenuItem>重命名</DropdownMenuItem>
          <DropdownMenuCheckboxItem checked>显示归档</DropdownMenuCheckboxItem>
          <DropdownMenuRadioGroup value="compact">
            <DropdownMenuRadioItem value="compact">
              紧凑视图
            </DropdownMenuRadioItem>
          </DropdownMenuRadioGroup>
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>更多</DropdownMenuSubTrigger>
            <DropdownMenuSubContent>
              <DropdownMenuItem>导出</DropdownMenuItem>
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        </DropdownMenuContent>
      </DropdownMenu>,
    );

    expect(screen.getByRole("menuitem", { name: "重命名" })).toHaveClass(
      "cursor-pointer",
    );
    expect(
      screen.getByRole("menuitemcheckbox", { name: "显示归档" }),
    ).toHaveClass("cursor-pointer");
    expect(screen.getByRole("menuitemradio", { name: "紧凑视图" })).toHaveClass(
      "cursor-pointer",
    );
    expect(screen.getByRole("menuitem", { name: "更多" })).toHaveClass(
      "cursor-pointer",
    );
  });

  it("highlights actionable menu entries on hover", () => {
    render(
      <DropdownMenu open>
        <DropdownMenuTrigger>打开菜单</DropdownMenuTrigger>
        <DropdownMenuContent>
          <DropdownMenuItem>重命名</DropdownMenuItem>
          <DropdownMenuItem variant="destructive">删除</DropdownMenuItem>
          <DropdownMenuCheckboxItem checked>显示归档</DropdownMenuCheckboxItem>
          <DropdownMenuRadioGroup value="compact">
            <DropdownMenuRadioItem value="compact">
              紧凑视图
            </DropdownMenuRadioItem>
          </DropdownMenuRadioGroup>
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>更多</DropdownMenuSubTrigger>
          </DropdownMenuSub>
        </DropdownMenuContent>
      </DropdownMenu>,
    );

    expect(screen.getByRole("menuitem", { name: "重命名" })).toHaveClass(
      "hover:bg-accent",
      "hover:text-accent-foreground",
    );
    expect(screen.getByRole("menuitem", { name: "删除" })).toHaveClass(
      "data-[variant=destructive]:hover:bg-destructive/10",
      "data-[variant=destructive]:hover:text-destructive-text",
    );
    expect(
      screen.getByRole("menuitemcheckbox", { name: "显示归档" }),
    ).toHaveClass("hover:bg-accent", "hover:text-accent-foreground");
    expect(screen.getByRole("menuitemradio", { name: "紧凑视图" })).toHaveClass(
      "hover:bg-accent",
      "hover:text-accent-foreground",
    );
    expect(screen.getByRole("menuitem", { name: "更多" })).toHaveClass(
      "hover:bg-accent",
      "hover:text-accent-foreground",
    );
  });
});

describe("DropdownMenu 触屏档", () => {
  function row(touch?: boolean) {
    render(
      <DropdownMenu open>
        <DropdownMenuTrigger>更多</DropdownMenuTrigger>
        <DropdownMenuContent touch={touch}>
          <DropdownMenuItem>重命名</DropdownMenuItem>
          <DropdownMenuCheckboxItem checked>勾选</DropdownMenuCheckboxItem>
        </DropdownMenuContent>
      </DropdownMenu>,
    );
    return screen.getByRole("menuitem", { name: "重命名" });
  }

  it("touch：菜单行 44px 高、15px 字", () => {
    const item = row(true);
    expect(item).toHaveClass("min-h-11");
    expect(item).toHaveClass("text-prose");
    expect(screen.getByRole("menuitemcheckbox")).toHaveClass("min-h-11");
  });

  it("不传 touch：桌面行不变", () => {
    const item = row();
    expect(item).not.toHaveClass("min-h-11");
    expect(item).toHaveClass("text-sm");
  });
});

describe("DropdownMenu 在模态 Dialog 内滚动", () => {
  it("modal={false} 时允许滚轮与触摸滚动，不触发外层 Dialog 滚动锁", () => {
    const onWheel = vi.fn();
    render(
      <Dialog open>
        <DialogContent>
          <DialogTitle>配置</DialogTitle>
          <DialogDescription>说明</DialogDescription>
          <DropdownMenu open modal={false}>
            <DropdownMenuTrigger>更多</DropdownMenuTrigger>
            <DropdownMenuContent onWheel={onWheel}>
              <DropdownMenuItem>重命名</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </DialogContent>
      </Dialog>,
    );

    const item = screen.getByRole("menuitem", { name: "重命名" });
    const wheelEvent = new WheelEvent("wheel", {
      deltaY: 120,
      bubbles: true,
      cancelable: true,
    });
    item.dispatchEvent(wheelEvent);
    const touchEvent = new Event("touchmove", {
      bubbles: true,
      cancelable: true,
    });
    item.dispatchEvent(touchEvent);

    expect(wheelEvent.defaultPrevented).toBe(false);
    expect(touchEvent.defaultPrevented).toBe(false);
    expect(onWheel).toHaveBeenCalledOnce();
  });

  it("不在模态 Dialog 内时 modal={false} 不拦截冒泡到 document 的滚轮事件", () => {
    const onDocWheel = vi.fn();
    document.addEventListener("wheel", onDocWheel);
    try {
      render(
        <DropdownMenu open modal={false}>
          <DropdownMenuTrigger>更多</DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem>重命名</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>,
      );

      screen.getByRole("menuitem", { name: "重命名" }).dispatchEvent(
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
