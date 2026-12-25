import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { QueuedMessagesBar } from "./queued-messages-bar";
import type { QueuedItem } from "./steer-queue";
import { edgeClasses } from "../lib/__testing__/edge-classes";

function renderBar(queued: QueuedItem[]) {
  return render(
    <QueuedMessagesBar
      queued={queued}
      onCancel={vi.fn()}
      onClearAll={vi.fn()}
    />,
  );
}

const shot = {
  dataUrl: "data:image/png;base64,AAAA",
  mediaType: "image/png",
  name: "shot.png",
};

/** 键盘停到这颗按钮上时读到的提示。 */
async function tipOf(name: string | RegExp): Promise<string> {
  const target = screen.getByRole("button", { name });
  fireEvent.focus(target);
  const tip = await screen.findByRole("tooltip");
  const text = tip.textContent ?? "";
  fireEvent.blur(target);
  return text;
}

describe("QueuedMessagesBar", () => {
  it("renders nothing when there are no queued messages", () => {
    const { container } = renderBar([]);
    expect(container.firstChild).toBeNull();
  });

  it("renders each queued message text", () => {
    renderBar([
      { id: "a", text: "第一条排队消息", cancellable: true },
      { id: "b", text: "second queued message", cancellable: false },
    ]);
    expect(screen.getByText("第一条排队消息")).toBeInTheDocument();
    expect(screen.getByText("second queued message")).toBeInTheDocument();
  });

  // 撤回被对端拒了之后,这条 chip 留在原位并转成锁住 —— 悬停要讲**这一条**为什么
  // 撤不动(对端那句已本地化的原话),而不是那句通用的「已送出，撤不回」。
  it("shows the item's own note on the lock when cancelling was refused", async () => {
    renderBar([
      {
        id: "a",
        text: "撤不掉的这条",
        cancellable: false,
        note: "这条已经被取走了",
      },
    ]);
    await userEvent.hover(screen.getByLabelText("这条已经被取走了"));
    expect(await screen.findByRole("tooltip")).toHaveTextContent(
      "这条已经被取走了",
    );
  });

  // 真实诉求:排队中的消息是用户刚写的原文,得能选中复制(比如复制到别处重发)。
  // body 全局 user-select:none,只有挂 data-selectable-text='true' 的子树才放开。
  it("marks queued message text as selectable for copying", () => {
    renderBar([{ id: "a", text: "可被选中复制的排队文字", cancellable: true }]);
    const textEl = screen.getByText("可被选中复制的排队文字");
    expect(textEl.closest("[data-selectable-text='true']")).not.toBeNull();
  });
});

describe("QueuedMessagesBar dropped banner", () => {
  const dropped: QueuedItem[] = [
    { id: "a", text: "第一条未发送消息", cancellable: true },
    { id: "b", text: "second unsent message", cancellable: false },
  ];

  function renderDropped(
    overrides: {
      dropped?: QueuedItem[] | null;
      onRestoreDropped?: () => void;
      onDiscardDropped?: () => void;
    } = {},
  ) {
    const onRestoreDropped = vi.fn();
    const onDiscardDropped = vi.fn();
    return render(
      <QueuedMessagesBar
        queued={[]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        dropped={overrides.dropped === undefined ? dropped : overrides.dropped}
        onRestoreDropped={overrides.onRestoreDropped ?? onRestoreDropped}
        onDiscardDropped={overrides.onDiscardDropped ?? onDiscardDropped}
      />,
    );
  }

  it("renders the dropped banner with count, item texts and restore/discard actions", () => {
    renderDropped();
    expect(
      screen.getByText("2 message(s) were not sent when the turn ended"),
    ).toBeInTheDocument();
    expect(screen.getByText("第一条未发送消息")).toBeInTheDocument();
    expect(screen.getByText("second unsent message")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Restore as draft" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Discard" })).toBeInTheDocument();
  });

  it("restore calls onRestoreDropped and discard calls onDiscardDropped", () => {
    const onRestoreDropped = vi.fn();
    const onDiscardDropped = vi.fn();
    renderDropped({ onRestoreDropped, onDiscardDropped });

    fireEvent.click(screen.getByRole("button", { name: "Restore as draft" }));
    expect(onRestoreDropped).toHaveBeenCalledOnce();
    expect(onDiscardDropped).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    expect(onDiscardDropped).toHaveBeenCalledOnce();
  });

  it("renders nothing when dropped is null even if callbacks are wired", () => {
    const { container } = renderDropped({ dropped: null });
    expect(container.firstChild).toBeNull();
  });

  it("Given some messages are undelivered and others are still queued, When rendered, Then both show and the queued one can still be withdrawn", () => {
    const onCancel = vi.fn();
    render(
      <QueuedMessagesBar
        queued={[{ id: "q", text: "behind /compact", cancellable: true }]}
        onCancel={onCancel}
        onClearAll={vi.fn()}
        dropped={dropped}
        onRestoreDropped={vi.fn()}
        onDiscardDropped={vi.fn()}
      />,
    );

    const banner = screen.getByRole("alert");
    const queue = screen.getByRole("region");
    expect(banner).toHaveTextContent("第一条未发送消息");
    expect(banner).not.toHaveTextContent("behind /compact");
    expect(queue).toHaveTextContent("behind /compact");
    expect(
      banner.compareDocumentPosition(queue) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    fireEvent.click(
      screen.getByRole("button", { name: "Delete this queued message" }),
    );
    expect(onCancel).toHaveBeenCalledExactlyOnceWith("q");
  });

  it("dropped banner shows without a queue", () => {
    // queued 为 [] 但 dropped 有内容:必须渲染丢弃横幅,而不是返回 null。
    renderDropped();
    expect(screen.getByRole("alert")).toBeInTheDocument();
  });

  it("keeps item text selectable for copying", () => {
    renderDropped();
    const textEl = screen.getByText("第一条未发送消息");
    expect(textEl.closest("[data-selectable-text='true']")).not.toBeNull();
  });
});

describe("QueuedMessagesBar · 无边框", () => {
  it("Given queued messages, When rendered, Then the bar, its button and its items are fills without edges", () => {
    render(
      <QueuedMessagesBar
        queued={[{ id: "q1", text: "hello", cancellable: true }]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
      />,
    );

    expect(edgeClasses(screen.getByRole("region"))).toEqual([]);
  });

  it("Given dropped messages, When rendered, Then the banner, its buttons and its items are fills without edges", () => {
    render(
      <QueuedMessagesBar
        queued={[]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        dropped={[{ id: "d1", text: "lost", cancellable: true }]}
        onRestoreDropped={vi.fn()}
        onDiscardDropped={vi.fn()}
      />,
    );

    expect(edgeClasses(screen.getByRole("alert"))).toEqual([]);
  });
});

describe("QueuedMessagesBar · 撤回到输入框", () => {
  function renderWithdraw(
    queued: QueuedItem[],
    extra: { withdrawDisabled?: boolean } = {},
  ) {
    const onWithdraw = vi.fn();
    const onCancel = vi.fn();
    render(
      <QueuedMessagesBar
        queued={queued}
        onCancel={onCancel}
        onClearAll={vi.fn()}
        onWithdraw={onWithdraw}
        withdrawDisabled={extra.withdrawDisabled}
      />,
    );
    return { onWithdraw, onCancel };
  }

  it("Given the host wired withdraw, When a cancellable item is shown, Then it offers both move-back and delete, each reporting its own id", () => {
    const { onWithdraw, onCancel } = renderWithdraw([
      { id: "a", text: "first", cancellable: true },
      { id: "b", text: "second", cancellable: true },
    ]);

    fireEvent.click(
      screen.getAllByRole("button", { name: "Move back to input" })[1],
    );
    expect(onWithdraw).toHaveBeenCalledWith("b");
    expect(onCancel).not.toHaveBeenCalled();

    fireEvent.click(
      screen.getAllByRole("button", { name: "Delete this queued message" })[0],
    );
    expect(onCancel).toHaveBeenCalledWith("a");
    expect(onWithdraw).toHaveBeenCalledTimes(1);
  });

  it("Given the host did not wire withdraw, When rendered, Then only delete is offered", () => {
    renderBar([{ id: "a", text: "first", cancellable: true }]);

    expect(
      screen.queryByRole("button", { name: "Move back to input" }),
    ).toBeNull();
    expect(
      screen.getByRole("button", { name: "Delete this queued message" }),
    ).toBeInTheDocument();
  });

  it("Given an item is being withdrawn, When rendered, Then both of its buttons are disabled and the other items stay usable", () => {
    renderWithdraw([
      { id: "a", text: "first", cancellable: true, withdrawing: true },
      { id: "b", text: "second", cancellable: true },
    ]);

    const moveBack = screen.getAllByRole("button", {
      name: "Move back to input",
    });
    const del = screen.getAllByRole("button", {
      name: "Delete this queued message",
    });
    expect(moveBack[0]).toBeDisabled();
    expect(del[0]).toBeDisabled();
    expect(moveBack[1]).toBeEnabled();
    expect(del[1]).toBeEnabled();
  });

  it("Given the composer is editing a message, When rendered, Then move-back is disabled with a reason while delete still works", async () => {
    const { onCancel } = renderWithdraw(
      [{ id: "a", text: "first", cancellable: true }],
      { withdrawDisabled: true },
    );

    const moveBack = screen.getByRole("button", { name: "Move back to input" });
    expect(moveBack).toBeDisabled();
    // 禁用的按钮不派发指针事件，提示挂在它外面那一格上。
    await userEvent.hover(moveBack.parentElement!);
    expect(await screen.findByRole("tooltip")).toHaveTextContent(
      "Finish or cancel editing first",
    );

    fireEvent.click(
      screen.getByRole("button", { name: "Delete this queued message" }),
    );
    expect(onCancel).toHaveBeenCalledWith("a");
  });

  it("Given the backend cannot cancel this item, When rendered, Then neither move-back nor delete is offered", () => {
    renderWithdraw([{ id: "a", text: "first", cancellable: false }]);

    expect(
      screen.queryAllByRole("button", { name: /Move back|Delete/ }),
    ).toEqual([]);
  });
});

describe("QueuedMessagesBar · touch", () => {
  const items: QueuedItem[] = [{ id: "a", text: "排队的", cancellable: true }];

  async function openMenu() {
    await userEvent.click(screen.getByRole("button", { name: "Actions" }));
    return screen.findByRole("menu");
  }

  it("Given a queued message, When its menu is opened, Then every action is there as visible text with a 44px target and reports its id", async () => {
    const onModeChange = vi.fn();
    const onSendNow = vi.fn();
    const onWithdraw = vi.fn();
    const onCancel = vi.fn();
    render(
      <QueuedMessagesBar
        queued={[
          {
            id: "a",
            text: "排队的",
            cancellable: true,
            mode: "insert",
            state: "waiting_step",
            canSwitchMode: true,
            canSendNow: true,
          },
        ]}
        onCancel={onCancel}
        onWithdraw={onWithdraw}
        onModeChange={onModeChange}
        onSendNow={onSendNow}
        onClearAll={vi.fn()}
        inputMode="touch"
      />,
    );

    const row = screen.getByRole("listitem");
    expect(within(row).getAllByRole("button")).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Actions" })).toHaveClass(
      "size-11",
    );

    for (const [name, callback, args] of [
      ["Send after it finishes", onModeChange, ["a", "after_turn"]],
      ["Stop this step and send", onSendNow, ["a"]],
      ["Move back to input", onWithdraw, ["a"]],
      ["Delete", onCancel, ["a"]],
    ] as const) {
      const menu = await openMenu();
      expect(menu).toHaveTextContent("Inserted after the current step");
      const item = within(menu).getByRole("menuitem", { name });
      expect(item).toHaveClass("min-h-11");
      await userEvent.click(item);
      expect(callback).toHaveBeenCalledExactlyOnceWith(...args);
    }
  });

  it("Given a message that was sent and has nothing left to do, When its menu is opened, Then it says so in visible text and offers no action", async () => {
    render(
      <QueuedMessagesBar
        queued={[
          {
            id: "a",
            text: "排队的",
            cancellable: false,
            mode: "insert",
            state: "sent",
          },
        ]}
        onCancel={vi.fn()}
        onWithdraw={vi.fn()}
        onModeChange={vi.fn()}
        onSendNow={vi.fn()}
        onClearAll={vi.fn()}
        inputMode="touch"
      />,
    );

    const menu = await openMenu();
    expect(menu).toHaveTextContent("Sent, waiting for the AI to read it");
    expect(menu).toHaveTextContent("Already sent, can't be withdrawn");
    expect(within(menu).queryAllByRole("menuitem")).toEqual([]);
  });

  it("Given an action is in flight, When rendered, Then the menu cannot be opened", () => {
    render(
      <QueuedMessagesBar
        queued={[{ ...items[0], mode: "insert", changing: "now" }]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        onSendNow={vi.fn()}
        inputMode="touch"
      />,
    );

    expect(screen.getByRole("button", { name: "Actions" })).toBeDisabled();
  });

  it("keeps today's 20px buttons without the prop", () => {
    render(
      <QueuedMessagesBar
        queued={items}
        onCancel={vi.fn()}
        onWithdraw={vi.fn()}
        onClearAll={vi.fn()}
      />,
    );
    expect(
      screen.getByRole("button", { name: /Delete this|删除/ }).className,
    ).toContain("size-5");
  });

  it("shows the withdraw-disabled reason as visible text in touch mode only", () => {
    const { rerender } = render(
      <QueuedMessagesBar
        queued={items}
        onCancel={vi.fn()}
        onWithdraw={vi.fn()}
        withdrawDisabled
        onClearAll={vi.fn()}
        inputMode="touch"
      />,
    );
    expect(screen.getByTestId("withdraw-disabled-reason")).toBeVisible();
    rerender(
      <QueuedMessagesBar
        queued={items}
        onCancel={vi.fn()}
        onWithdraw={vi.fn()}
        withdrawDisabled
        onClearAll={vi.fn()}
      />,
    );
    expect(screen.queryByTestId("withdraw-disabled-reason")).toBeNull();
  });

  it("renders the notice line and fires onClear, independent of the queue", () => {
    const onClear = vi.fn();
    render(
      <QueuedMessagesBar
        queued={[]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        undeliveredNotice={{ count: 2, onClear }}
      />,
    );
    const line = screen.getByTestId("undelivered-notice");
    expect(line.textContent).toMatch(/2/);
    fireEvent.click(screen.getByRole("button", { name: /清掉|Dismiss/ }));
    expect(onClear).toHaveBeenCalledTimes(1);
  });

  it("words the notice in the singular for one steer and the plural for more", () => {
    const { rerender } = render(
      <QueuedMessagesBar
        queued={[]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        undeliveredNotice={{ count: 1, onClear: vi.fn() }}
      />,
    );
    expect(screen.getByTestId("undelivered-notice").textContent).toContain(
      "1 steer not delivered, put back in the input",
    );
    rerender(
      <QueuedMessagesBar
        queued={[]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        undeliveredNotice={{ count: 2, onClear: vi.fn() }}
      />,
    );
    expect(screen.getByTestId("undelivered-notice").textContent).toContain(
      "2 steers not delivered, put back in the input",
    );
  });

  it("renders nothing for a zero-count notice with an empty queue", () => {
    const { container } = render(
      <QueuedMessagesBar
        queued={[]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        undeliveredNotice={{ count: 0, onClear: vi.fn() }}
      />,
    );
    expect(container.firstChild).toBeNull();
  });
});

describe("QueuedMessagesBar · 送达方式", () => {
  const base: QueuedItem = {
    id: "a",
    text: "先别改数据库",
    cancellable: true,
    mode: "insert",
    state: "waiting_step",
    canSwitchMode: true,
    canSendNow: true,
  };

  function renderModes(...queued: QueuedItem[]) {
    const ports = {
      onCancel: vi.fn(),
      onWithdraw: vi.fn(),
      onClearAll: vi.fn(),
      onModeChange: vi.fn(),
      onSendNow: vi.fn(),
    };
    render(<QueuedMessagesBar queued={queued} {...ports} />);
    return ports;
  }

  it("Given the header, When messages are queued, Then it shows the count and no line about when they arrive", () => {
    renderModes(base);
    const region = screen.getByRole("region");
    expect(region).toHaveTextContent("Queued · 1");
    expect(region).not.toHaveTextContent(/after AI|cannot cancel/i);
  });

  it("Given a message to insert, When its mode icon is clicked, Then the host is asked to send it after the turn, and the other way round", async () => {
    const { onModeChange } = renderModes(base, {
      ...base,
      id: "b",
      mode: "after_turn",
      state: "after_turn",
    });
    const toAfter =
      "Inserted after the current step. Click to send after it finishes";
    const toInsert = "Sent after it finishes. Click to insert into this turn";

    fireEvent.click(screen.getByRole("button", { name: toAfter }));
    expect(onModeChange).toHaveBeenLastCalledWith("a", "after_turn");
    fireEvent.click(screen.getByRole("button", { name: toInsert }));
    expect(onModeChange).toHaveBeenLastCalledWith("b", "insert");
    expect(await tipOf(toAfter)).toBe(toAfter);
  });

  it("Given a message whose mode cannot change now, When rendered, Then the mode icon says when it arrives but is not a button", () => {
    renderModes({
      ...base,
      mode: "after_turn",
      state: "after_turn",
      canSwitchMode: false,
    });
    expect(screen.getByLabelText("Sent after it finishes").tagName).not.toBe(
      "BUTTON",
    );
    expect(screen.queryByRole("button", { name: /Click to/ })).toBeNull();
  });

  it("Given an image kept the message out of this turn, When rendered, Then the mode icon says so", () => {
    renderModes({
      ...base,
      mode: "after_turn",
      state: "after_turn",
      canSwitchMode: false,
      images: [shot],
      imagesBlockInsert: true,
    });
    expect(
      screen.getByLabelText(
        "Images can't go into the current turn. Sent after it finishes",
      ),
    ).toBeInTheDocument();
  });

  it("Given now keeps commands running or stops them, When rendered, Then the two are worded and drawn differently, each reporting its own id", async () => {
    const { onSendNow } = renderModes(
      { ...base, nowKeepsCommands: true },
      { ...base, id: "b" },
    );
    const keep = screen.getByRole("button", { name: "Insert now" });
    const stop = screen.getByRole("button", {
      name: "Stop this step and send",
    });
    expect(keep.querySelector("svg")?.getAttribute("class")).not.toBe(
      stop.querySelector("svg")?.getAttribute("class"),
    );

    fireEvent.click(stop);
    expect(onSendNow).toHaveBeenCalledExactlyOnceWith("b");
    expect(await tipOf("Insert now")).toBe("Insert now");
  });

  it("Given now is not offered or was already asked for, When rendered, Then there is no now button", () => {
    renderModes(
      { ...base, canSendNow: false },
      { ...base, id: "b", mode: "now", state: "waiting_step" },
    );
    expect(
      screen.queryByRole("button", { name: /Stop this step|Insert now/ }),
    ).toBeNull();
  });

  it("Given a sent message that cannot be withdrawn, When rendered, Then it is locked with only now left", () => {
    renderModes({ ...base, cancellable: false, state: "sent" });

    expect(
      screen.getByLabelText("Sent, waiting for the AI to read it"),
    ).toBeInTheDocument();
    expect(
      screen.getByLabelText("Already sent, can't be withdrawn"),
    ).toBeInTheDocument();
    const row = screen.getByRole("listitem");
    expect(
      within(row)
        .getAllByRole("button")
        .map((b) => b.getAttribute("aria-label")),
    ).toEqual(["Stop this step and send"]);
    expect(
      screen.getByRole("button", { name: "Clear queued messages" }),
    ).toBeDisabled();
  });

  it.each(["now", "mode"] as const)(
    "Given a %s request is in flight, When its row is clicked again, Then nothing more is sent and the other rows stay usable",
    (changing) => {
      const ports = renderModes(
        { ...base, changing },
        { ...base, id: "b", mode: "after_turn", state: "after_turn" },
      );
      const [busy, idle] = screen.getAllByRole("listitem");
      for (const button of within(busy).getAllByRole("button")) {
        expect(button).toBeDisabled();
        fireEvent.click(button);
      }
      expect(busy.querySelectorAll(".animate-spin")).toHaveLength(1);
      expect(ports.onSendNow).not.toHaveBeenCalled();
      expect(ports.onModeChange).not.toHaveBeenCalled();
      expect(ports.onCancel).not.toHaveBeenCalled();
      expect(ports.onWithdraw).not.toHaveBeenCalled();
      for (const button of within(idle).getAllByRole("button")) {
        expect(button).toBeEnabled();
      }
    },
  );

  it("Given a message the host has not confirmed yet, When rendered, Then it shows it is being sent, not that it is locked", () => {
    renderModes({ ...base, cancellable: false, pending: true });

    const row = screen.getByRole("listitem");
    expect(within(row).getByLabelText("Sending…")).toBeInTheDocument();
    expect(within(row).queryAllByRole("button")).toEqual([]);
    expect(
      within(row).queryByLabelText("Already sent, can't be withdrawn"),
    ).toBeNull();
  });

  it("Given messages with images, When rendered, Then the image mark comes before the text and an image-only one says how many", () => {
    renderModes(
      { ...base, images: [shot] },
      { ...base, id: "b", text: "", images: [shot, shot] },
    );
    const [withText, imageOnly] = screen.getAllByRole("listitem");
    const mark = within(withText).getByRole("img", { name: "1 image" });
    expect(
      mark.compareDocumentPosition(within(withText).getByText(base.text)) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(within(imageOnly).getByText("2 images")).toBeVisible();
  });

  it("Given a dropped message with images, When the banner shows, Then the images are visible there too", () => {
    render(
      <QueuedMessagesBar
        queued={[]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        dropped={[{ id: "d", text: "", cancellable: false, images: [shot] }]}
      />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent("1 image");
  });

  it("Given a host that wired neither mode nor now, When rendered, Then no such buttons appear", () => {
    renderBar([base]);
    expect(
      screen.queryByRole("button", { name: /Click to|Stop this step/ }),
    ).toBeNull();
  });
});

describe("QueuedMessagesBar sources", () => {
  const LONG = "a rather long message ".repeat(20).trim();
  const base: QueuedItem = { id: "a", text: LONG, cancellable: true };

  it.each<[QueuedItem["source"], string]>([
    [{ device: "Phone" }, "From Phone"],
    [{ origin: { kind: "app", name: "Board" } }, 'From "Board"'],
    [{ origin: { kind: "plugin", name: "Telegram" } }, "From Telegram"],
    [
      { origin: { kind: "plugin", name: "Telegram", person: "Alice" } },
      "From Telegram · Alice",
    ],
    [{ origin: { kind: "agrctl", name: "" } }, "From agrctl"],
  ])(
    "Given a message from %j, When queued or undelivered, on pointer or touch, Then the source comes before the text as its own element",
    (source, label) => {
      for (const inputMode of [undefined, "touch"] as const) {
        const { unmount } = render(
          <QueuedMessagesBar
            queued={[{ ...base, source }]}
            dropped={[{ ...base, id: "b", source }]}
            onCancel={vi.fn()}
            onClearAll={vi.fn()}
            inputMode={inputMode}
          />,
        );
        const rows = screen.getAllByRole("listitem");
        expect(rows).toHaveLength(2);
        for (const row of rows) {
          const from = within(row).getByText(label);
          const text = within(row).getByText(LONG);
          expect(
            from.compareDocumentPosition(text) &
              Node.DOCUMENT_POSITION_FOLLOWING,
          ).toBeTruthy();
          // 窄屏先截短正文：只有正文那一格会收缩。
          expect(from).toHaveClass("shrink-0");
          expect(text).toHaveClass("min-w-0", "truncate");
          expect(text).not.toHaveClass("shrink-0");
        }
        unmount();
      }
    },
  );

  it("Given a touch screen, When the undelivered banner shows, Then its two actions are full-size touch targets", () => {
    render(
      <QueuedMessagesBar
        queued={[]}
        dropped={[base]}
        onCancel={vi.fn()}
        onClearAll={vi.fn()}
        inputMode="touch"
      />,
    );
    for (const name of ["Discard", "Restore as draft"]) {
      expect(screen.getByRole("button", { name })).toHaveClass("min-h-11");
    }
  });

  it("Given no source, When rendered, Then no source label appears", () => {
    renderBar([base]);
    expect(screen.queryByText(/^From/)).toBeNull();
  });

  it("Given only the number of images is known, When rendered, Then it is shown the same way", () => {
    renderBar([
      { ...base, text: "", imageCount: 2 },
      { ...base, id: "b", imageCount: 1 },
    ]);
    expect(screen.getByText("2 images")).toBeVisible();
    expect(screen.getByRole("img", { name: "1 image" })).toBeInTheDocument();
  });

  it("Given the user is typing, When the undelivered banner goes away because it was handled elsewhere, Then the input keeps the focus", () => {
    const ui = (dropped: QueuedItem[]) => (
      <>
        <QueuedMessagesBar
          queued={[base]}
          dropped={dropped}
          onCancel={vi.fn()}
          onClearAll={vi.fn()}
        />
        <textarea aria-label="composer" />
      </>
    );
    const { rerender } = render(ui([{ ...base, id: "b" }]));
    const input = screen.getByRole("textbox", { name: "composer" });
    input.focus();

    rerender(ui([]));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(input).toHaveFocus();
  });
});
