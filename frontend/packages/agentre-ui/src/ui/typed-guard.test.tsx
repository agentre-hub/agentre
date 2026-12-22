import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import * as React from "react";
import { describe, expect, it, vi } from "vitest";

import { Dialog, DialogContent, DialogTitle } from "./dialog";
import {
  DialogShell,
  DialogShellBody,
  DialogShellHeader,
} from "./dialog-shell";

type HostProps = {
  onOpenChange: (open: boolean) => void;
  dirty?: boolean;
  children: React.ReactNode;
};

const hosts = [
  {
    name: "DialogContent",
    overlay: '[data-slot="dialog-overlay"]',
    Host: ({ onOpenChange, dirty, children }: HostProps) => (
      <Dialog open onOpenChange={onOpenChange}>
        <DialogContent dirty={dirty} aria-describedby={undefined}>
          <DialogTitle>表单</DialogTitle>
          {children}
        </DialogContent>
      </Dialog>
    ),
  },
  {
    name: "DialogShell",
    overlay: '[data-slot="dialog-shell-overlay"]',
    Host: ({ onOpenChange, dirty, children }: HostProps) => (
      <DialogShell open onOpenChange={onOpenChange} dirty={dirty}>
        <DialogShellHeader title="表单" />
        <DialogShellBody>{children}</DialogShellBody>
      </DialogShell>
    ),
  },
];

function type(label: string, value: string) {
  const input = screen.getByLabelText(label);
  fireEvent.focus(input);
  fireEvent.input(input, { target: { value } });
}

describe.each(hosts)(
  "$name：填过字就不让误点遮罩丢掉它",
  ({ Host, overlay }) => {
    // Radix 在打开后的下一拍才挂上 document 的 pointerdown 监听。
    async function clickOverlay() {
      await new Promise((resolve) => setTimeout(resolve, 0));
      fireEvent.pointerDown(document.querySelector(overlay)!, { button: 0 });
    }

    it("Given 没动过任何输入框 When 点遮罩 Then 照常关", async () => {
      const onOpenChange = vi.fn();
      render(
        <Host onOpenChange={onOpenChange}>
          <input aria-label="名称" defaultValue="原名" />
        </Host>,
      );
      fireEvent.focus(screen.getByLabelText("名称"));
      await clickOverlay();
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    it("Given 改过一格 When 点遮罩 Then 不关；When 按 Esc Then 照常关", async () => {
      const onOpenChange = vi.fn();
      render(
        <Host onOpenChange={onOpenChange}>
          <input aria-label="名称" defaultValue="原名" />
          <textarea aria-label="说明" />
        </Host>,
      );
      type("说明", "写了一段");
      await clickOverlay();
      expect(onOpenChange).not.toHaveBeenCalled();
      fireEvent.keyDown(document.body, { key: "Escape" });
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    it("Given 改了又改回原值 When 点遮罩 Then 照常关", async () => {
      const onOpenChange = vi.fn();
      render(
        <Host onOpenChange={onOpenChange}>
          <input aria-label="名称" defaultValue="原名" />
        </Host>,
      );
      type("名称", "新名");
      type("名称", "原名");
      await clickOverlay();
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    it("Given 只在搜索框里打过字 When 点遮罩 Then 照常关", async () => {
      const onOpenChange = vi.fn();
      render(
        <Host onOpenChange={onOpenChange}>
          <input type="search" aria-label="搜索" />
          <input
            role="combobox"
            aria-expanded="false"
            aria-controls="x"
            aria-label="命令"
          />
        </Host>,
      );
      type("搜索", "abc");
      type("命令", "abc");
      await clickOverlay();
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    it("Given 宿主明说没有草稿（即时保存） When 打过字再点遮罩 Then 照常关", async () => {
      const onOpenChange = vi.fn();
      render(
        <Host onOpenChange={onOpenChange} dirty={false}>
          <input aria-label="名称" />
        </Host>,
      );
      type("名称", "已经存下了");
      await clickOverlay();
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    it("Given 正在用输入法选字 When 按 Esc 取消候选 Then 弹窗不关", () => {
      const onOpenChange = vi.fn();
      render(
        <Host onOpenChange={onOpenChange}>
          <input aria-label="名称" />
        </Host>,
      );
      const input = screen.getByLabelText("名称");
      fireEvent.keyDown(input, { key: "Escape", isComposing: true });
      // WebKit 在候选取消之后才发这一下，isComposing 已经是 false，只能认 229。
      fireEvent.keyDown(input, { key: "Escape", keyCode: 229 });
      expect(onOpenChange).not.toHaveBeenCalled();
    });
  },
);
