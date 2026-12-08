import { fireEvent, render, screen, within } from "@testing-library/react";
import i18next from "i18next";
import { describe, expect, it, vi } from "vitest";

// 复制走剪贴板副作用；这里只关心图标组本身。
vi.mock("../lib/clipboard-toast", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/clipboard-toast")>()),
  copyTextWithToast: () => Promise.resolve(true),
}));

import { AGENTRE_UI_NAMESPACE } from "../i18n";
import { TouchProvider } from "../ui/touch";
import { TooltipProvider } from "../ui/tooltip";
import {
  TranscriptRenderContext,
  type TranscriptRenderContextValue,
  TranscriptRowView,
} from "./transcript-row-view";
import type { TranscriptRow } from "./transcript-rows";

// 期望文案按 key 算：包测试独立跑与跑在宿主 vitest 里，默认语言不同。
const t = (key: string) => i18next.t(key, { ns: AGENTRE_UI_NAMESPACE });

function assistantRow(
  message: Partial<Record<string, unknown>> = {},
  row: Partial<Record<string, unknown>> = {},
): TranscriptRow {
  return {
    key: "message:9:text:0",
    messageId: 9,
    message: {
      id: 9,
      role: "assistant",
      blocks: [{ type: "text", text: "done" }],
      createtime: 0,
      durationMs: 4500,
      model: "claude-sonnet-4",
      promptTokens: 1200,
      completionTokens: 340,
      cachedTokens: 0,
      cacheCreationTokens: 0,
      reasoningTokens: 0,
      errorText: "",
      ...message,
    },
    item: { type: "text", uiStateKey: "message:9:text:0", text: "done" },
    isFirstOfMessage: true,
    isLastOfMessage: true,
    autonomous: false,
    ...row,
  } as unknown as TranscriptRow;
}

function userRow(): TranscriptRow {
  return {
    key: "message:3:text:0",
    messageId: 3,
    message: {
      id: 3,
      role: "user",
      blocks: [{ type: "text", text: "hi" }],
      createtime: 0,
      durationMs: 0,
      model: "",
      promptTokens: 0,
      completionTokens: 0,
      cachedTokens: 0,
      cacheCreationTokens: 0,
      reasoningTokens: 0,
      errorText: "",
    },
    item: { type: "text", uiStateKey: "message:3:text:0", text: "hi" },
    isFirstOfMessage: true,
    isLastOfMessage: true,
    autonomous: false,
  } as unknown as TranscriptRow;
}

function renderRow(
  row: TranscriptRow,
  options: {
    ctx?: Partial<TranscriptRenderContextValue>;
    touch?: boolean;
    turnRunning?: boolean;
  } = {},
) {
  const tree = (
    <TooltipProvider>
      <TranscriptRenderContext.Provider
        value={{
          agentName: "Agentre",
          agentAvatar: <span />,
          sessionId: 42,
          ...options.ctx,
        }}
      >
        <TranscriptRowView
          row={row}
          liveTail=""
          liveBlocks={undefined}
          liveRetry={null}
          showIndicator={false}
          compacting={false}
          reconnecting={false}
          turnRunning={options.turnRunning}
        />
      </TranscriptRenderContext.Provider>
    </TooltipProvider>
  );
  return render(options.touch ? <TouchProvider>{tree}</TouchProvider> : tree);
}

function actionButtons(): HTMLElement[] {
  return within(screen.getByTestId("message-action-icons")).getAllByRole(
    "button",
  );
}

function actionNames(): (string | null)[] {
  return actionButtons().map((button) => button.getAttribute("aria-label"));
}

describe("assistant reply action icons", () => {
  it("Given a finished reply and a host with handlers, When the footer renders, Then copy · regenerate · fork appear in that order, named only by their aria-labels", () => {
    renderRow(assistantRow(), {
      ctx: { onRerun: vi.fn(), onEdit: vi.fn(), onFork: vi.fn() },
    });

    expect(actionNames()).toEqual([
      t("chat.actions.copyOutput"),
      t("chat.actions.regenerate"),
      t("chat.actions.fork"),
    ]);
    // 纯图标：页脚不再有「复制」「重新生成」这样的可见文字。
    expect(screen.getByTestId("message-action-icons").textContent).toBe("");
    for (const button of actionButtons()) {
      expect(button.getAttribute("data-size")).toBe("icon-xs");
    }
  });

  it("Given a host without a fork handler, When the footer renders, Then there is no fork icon", () => {
    renderRow(assistantRow(), { ctx: { onRerun: vi.fn() } });

    expect(actionNames()).not.toContain(t("chat.actions.fork"));
    expect(actionNames()).toEqual([
      t("chat.actions.copyOutput"),
      t("chat.actions.regenerate"),
    ]);
  });

  it("Given a backend that cannot fork this reply, When the footer renders, Then there is no fork icon", () => {
    renderRow(assistantRow(), {
      ctx: { onFork: vi.fn(), canFork: () => false },
    });

    expect(actionNames()).not.toContain(t("chat.actions.fork"));
  });

  it("Given a forkable reply and a canFork that agrees, When the footer renders, Then the fork icon is there", () => {
    const canFork = vi.fn(() => true);
    renderRow(assistantRow(), { ctx: { onFork: vi.fn(), canFork } });

    expect(actionNames()).toContain(t("chat.actions.fork"));
    expect(canFork).toHaveBeenCalledWith(9);
  });

  it("Given a reply that failed, When the footer renders, Then there is no fork icon", () => {
    renderRow(assistantRow({ errorText: "API error 500" }), {
      ctx: { onRerun: vi.fn(), onFork: vi.fn() },
    });

    expect(actionNames()).not.toContain(t("chat.actions.fork"));
  });

  it("Given the reply whose turn is still running, When the footer renders, Then there is no fork icon", () => {
    renderRow(assistantRow(), {
      ctx: { onFork: vi.fn() },
      turnRunning: true,
    });

    expect(actionNames()).not.toContain(t("chat.actions.fork"));
  });

  it("Given the fork icon, When it is clicked, Then the host receives the message id", () => {
    const onFork = vi.fn();
    renderRow(assistantRow(), { ctx: { onFork } });

    fireEvent.click(
      screen.getByRole("button", { name: t("chat.actions.fork") }),
    );

    expect(onFork).toHaveBeenCalledWith(9);
  });

  it("Given a reply with nothing to act on, When the footer renders, Then there is no icon group at all", () => {
    renderRow(assistantRow({ blocks: [], durationMs: 0, model: "" }));

    expect(screen.queryByTestId("message-action-icons")).toBeNull();
  });
});

describe("user message action icons", () => {
  it("Given an edit handler, When a user message renders, Then one pencil icon reaches the host with the message id", () => {
    const onEdit = vi.fn();
    renderRow(userRow(), { ctx: { onEdit } });

    const buttons = actionButtons();
    expect(buttons).toHaveLength(1);
    expect(buttons[0]?.getAttribute("aria-label")).toBe(t("common.edit"));
    expect(buttons[0]?.textContent).toBe("");

    fireEvent.click(buttons[0]!);
    expect(onEdit).toHaveBeenCalledWith(3);
  });

  it("Given an edit handler, When a user message renders, Then the pencil sits under the text in a footer that floats in the gap below and reserves no height", () => {
    const { container } = renderRow(userRow(), { ctx: { onEdit: vi.fn() } });

    const footer = screen.getByTestId("message-action-icons").parentElement!;
    expect(footer.previousElementSibling?.textContent).toBe("hi");
    expect(footer.classList.contains("absolute")).toBe(true);
    expect(footer.classList.contains("top-full")).toBe(true);
    expect(footer.parentElement?.classList.contains("relative")).toBe(true);
    expect(container.querySelector("div.mt-1")).not.toBeInTheDocument();
  });

  it("Given a user message split into rows, When its last row renders, Then the pencil floats under that row too", () => {
    renderRow({ ...userRow(), isFirstOfMessage: false } as TranscriptRow, {
      ctx: { onEdit: vi.fn() },
    });

    const footer = screen.getByTestId("message-action-icons").parentElement!;
    expect(footer.classList.contains("absolute")).toBe(true);
    expect(footer.parentElement?.classList.contains("relative")).toBe(true);
  });

  it("Given a user message split into rows, When an earlier row renders, Then it carries no pencil", () => {
    renderRow({ ...userRow(), isLastOfMessage: false } as TranscriptRow, {
      ctx: { onEdit: vi.fn() },
    });

    expect(screen.queryByTestId("message-action-icons")).toBeNull();
  });

  it("Given an assistant reply, When its footer renders, Then the footer stays in flow under the text", () => {
    renderRow(assistantRow(), { ctx: { onRerun: vi.fn() } });

    const footer = screen.getByTestId("message-action-icons").parentElement!;
    expect(footer.classList.contains("absolute")).toBe(false);
    expect(footer.classList.contains("mt-1")).toBe(true);
  });
});

describe("action icon visibility", () => {
  it("Given the desktop density, When no pointer is on the message, Then the group keeps its space but stays invisible and reveals on message hover or keyboard focus", () => {
    const { container } = renderRow(assistantRow(), {
      ctx: { onRerun: vi.fn() },
    });

    const group = screen.getByTestId("message-action-icons");
    expect(group.className).toContain("opacity-0");
    expect(group.className).toContain("group-hover/msg:opacity-100");
    expect(group.className).toContain("focus-within:opacity-100");
    // 消息容器要认这个组名，悬停在页脚所在的那一段上才算悬停在消息上。
    expect(container.querySelector('[class*="group/msg"]')).toBeInTheDocument();
    for (const button of actionButtons()) {
      expect(button.classList.contains("size-11")).toBe(false);
    }
  });

  it("Given the desktop density, When the 24px icon group shares a line with the meta text or timestamp, Then negative block margins keep it from making that line taller", () => {
    renderRow(assistantRow(), { ctx: { onRerun: vi.fn() } });

    expect(
      screen.getByTestId("message-action-icons").classList.contains("-my-1"),
    ).toBe(true);
  });

  it("Given the desktop density on a device whose primary pointer cannot hover, When the footer renders, Then the group is always visible and every button gets the 44px hit area without growing the row", () => {
    renderRow(assistantRow(), {
      ctx: { onRerun: vi.fn(), onFork: vi.fn() },
    });

    const group = screen.getByTestId("message-action-icons");
    expect(group.classList.contains("[@media(hover:none)]:opacity-100")).toBe(
      true,
    );
    for (const button of actionButtons()) {
      expect(button.classList.contains("[@media(hover:none)]:size-11")).toBe(
        true,
      );
      expect(button.classList.contains("[@media(hover:none)]:-my-3")).toBe(
        true,
      );
    }
  });

  it("Given a touch host, When the footer renders, Then the group is always visible and every button has a 44px hit area that does not grow the row", () => {
    renderRow(assistantRow(), {
      ctx: { onRerun: vi.fn(), onFork: vi.fn() },
      touch: true,
    });

    const group = screen.getByTestId("message-action-icons");
    expect(group.className).not.toContain("opacity-0");
    for (const button of actionButtons()) {
      expect(button.className).toContain("size-11");
      expect(button.className).toContain("-my-3");
    }
  });

  it("Given the compact density, When the footer renders, Then the group is always visible and every button has a 44px hit area", () => {
    renderRow(assistantRow(), {
      ctx: { metaDensity: "compact", onRerun: vi.fn(), onFork: vi.fn() },
    });

    const group = screen.getByTestId("message-action-icons");
    expect(group.className).not.toContain("opacity-0");
    for (const button of actionButtons()) {
      expect(button.className).toContain("size-11");
    }
  });
});

describe("footer typography across segments", () => {
  it("Given a reply split into segments, When the footer renders on a continuation segment, Then it is not monospaced and the segment still reveals the icon group on hover", () => {
    const { container } = renderRow(
      assistantRow({}, { isFirstOfMessage: false }),
      { ctx: { onRerun: vi.fn() } },
    );

    const footer = container.querySelector("div.mt-1");
    expect(footer).toBeInTheDocument();
    expect(footer!.className).not.toContain("font-mono");
    expect(container.querySelector('[class*="group/msg"]')).toBeInTheDocument();
  });
});
