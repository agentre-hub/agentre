import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { SessionGroup } from "./session-group";
import { TouchProvider } from "../ui/touch";
import { SessionRow } from "./session-row";
import type { SessionRowModel } from "./types";

/**
 * 行的**导航接缝**。
 *
 * 桌面端点一行是「开一个标签页」——没有地址可言，所以行是 `<button>`。浏览器宿主
 * （agentre-server）不一样：会话有 URL，行必须是真链接，否则中键 / ⌘ 点击 /
 * 右键「复制链接地址」会**静默**失效——点得动，只是少了三件事，不会有任何报错。
 *
 * 包刻意不收 react-router-dom（见 boundary.test.ts：跳转是外壳能力），所以 SPA 宿主
 * 通过 `renderLink` 把自己的 `<Link>` 注进来；不给就退化成原生 `<a>`。
 */
function row(
  id: number,
  extra: Partial<SessionRowModel> = {},
): SessionRowModel {
  return {
    id: String(id),
    status: "idle",
    title: `session-${id}`,
    trailingLabel: "5m ago",
    ...extra,
  };
}

describe("SessionRow keyboard focus", () => {
  it("Given a row flush against the index's clipped edge, When it takes keyboard focus, Then the ring is drawn inward so no side is cut off", () => {
    // 会话列表的容器是 overflow-hidden，行右侧贴边（余量 0px）。向外的环右边被裁。
    render(<SessionRow status="idle" title="session-1" trailingLabel="5m" />);

    const row = screen.getByRole("button", { name: /session-1/ });
    expect(row).toHaveClass("focus-visible:focus-outline-inset");
    expect(row).not.toHaveClass("focus-visible:focus-outline");
  });
});

describe("SessionRow fork mark", () => {
  it.each([undefined, "phone"] as const)(
    "Given a chat forked from another (variant %s), Then a mark sits before its title; other rows have none",
    (variant) => {
      const { rerender } = render(
        <SessionRow status="idle" title="Dark mode" variant={variant} forked />,
      );
      const mark = screen.getByRole("img", { name: "Forked chat" });
      expect(screen.getByText("Dark mode").firstChild).toBe(mark);

      rerender(
        <SessionRow status="idle" title="Dark mode" variant={variant} />,
      );
      expect(screen.queryByRole("img", { name: "Forked chat" })).toBeNull();
    },
  );
});

describe("SessionRow navigation seam", () => {
  it("Given no href, When the row renders, Then it stays a button (desktop opens a tab, there is no address)", () => {
    render(<SessionRow status="idle" title="session-1" trailingLabel="5m" />);

    expect(screen.getByRole("button", { name: /session-1/ })).toBeTruthy();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("Given an href and no renderLink, When the row renders, Then it is a real anchor carrying that href", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        href="/devices/7/sessions/1"
      />,
    );

    const link = screen.getByRole("link", { name: /session-1/ });
    expect(link.tagName).toBe("A");
    expect(link).toHaveAttribute("href", "/devices/7/sessions/1");
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("Given a host renderLink, When the row renders, Then the host element is used instead of a bare anchor (SPA navigation is not a full page load)", () => {
    const renderLink = vi.fn(({ href, className, children }) => (
      <a data-testid="host-link" data-to={href} className={className}>
        {children}
      </a>
    ));

    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        href="/devices/7/sessions/1"
        renderLink={renderLink}
      />,
    );

    const link = screen.getByTestId("host-link");
    expect(link).toHaveAttribute("data-to", "/devices/7/sessions/1");
    // 行自己的样式仍然由包给出——宿主只负责「用什么元素跳」，不负责长什么样。
    expect(link.className).toContain("rounded-md");
    expect(screen.getByText("session-1")).toBeTruthy();
    expect(screen.getByText("5m")).toBeTruthy();
  });

  it("Given a selected row rendered as a link, When it renders, Then aria-current survives the link path", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        href="/s/1"
        selected
      />,
    );

    expect(screen.getByRole("link", { name: /session-1/ })).toHaveAttribute(
      "aria-current",
      "true",
    );
  });

  it("Given a selected row, When it renders, Then selection is not carried by color alone", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        href="/s/1"
        selected
      />,
    );

    // WCAG 1.4.1：选中不能只靠一种颜色成立。此前担这个责的是行左边一条 3px 竖条；
    // 竖条撤掉后由三样共同承担，这里钉后两样（第一样是 --sidebar-selected-bg 与
    // hover 面**反向**偏离静止面，由 tokens.test.ts 的「选中面比 hover 面更强」守）：
    // 标题字重，以及 aria-current。
    const link = screen.getByRole("link", { name: /session-1/ });
    expect(link.getAttribute("aria-current")).toBe("true");
    expect(screen.getByText("session-1").parentElement?.className).toMatch(
      /font-medium/,
    );
  });

  it("Given a selected row, When the pointer hovers it, Then the selected fill is not overridden by the generic hover fill", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        href="/s/1"
        selected
      />,
    );

    // 这条钉的是一个真实存在过的 bug：`hover:bg-sidebar-active-bg` 与 `bg-primary-soft`
    // 同时挂在行上时，前者在编译产物里排在后面且多一个伪类，级联上必胜——鼠标一停，
    // 选中底色整块消失，只剩那条竖条。竖条撤掉后这个洞会直接露出来，所以选中行
    // **不再发出**那条通用 hover 类，而不是靠调色去压它。
    const className = screen.getByRole("link", { name: /session-1/ }).className;
    expect(className).toMatch(/(^|\s)bg-raised(\s|$)/);
    expect(className).not.toMatch(/bg-sidebar-selected-bg/);
    expect(className).not.toMatch(/(^|\s)hover:bg-/);
    expect(className).not.toMatch(/before:w-\[3px\]/);
  });

  it("Given a selected two-line row, When it renders, Then the quiet second line uses the muted role of the selected surface", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        href="/s/1"
        secondaryLabel="研究员 · 支付网关"
        selected
      />,
    );

    // --muted-foreground 是配 sidebar 调的，落到选中面上暗色只有 3.45。
    // 换了脚下的面，弱化文字就得换值（同 --status-*-text 的理由）。
    expect(screen.getByText("研究员 · 支付网关").className).toMatch(
      /text-muted-foreground/,
    );
  });

  it("Given a collapsed group, When its link rows render, Then they are not reachable by keyboard (a link has no disabled attribute to lean on)", () => {
    render(
      <SessionGroup
        defaultExpanded={false}
        sessions={[row(1, { href: "/s/1" })]}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const link = screen.getByText("session-1").closest("a");
    expect(link).not.toBeNull();
    expect(link).toHaveAttribute("aria-disabled", "true");
    expect(link).toHaveAttribute("tabindex", "-1");
  });

  it("Given rows carrying href inside a group, When a renderLink is supplied to the group, Then every row goes through it", () => {
    const renderLink = vi.fn(({ href, children, className }) => (
      <a data-testid={`host-link-${href}`} href={href} className={className}>
        {children}
      </a>
    ));

    render(
      <SessionGroup
        defaultExpanded
        sessions={[row(1, { href: "/s/1" }), row(2, { href: "/s/2" })]}
        renderLink={renderLink}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    expect(screen.getByTestId("host-link-/s/1")).toBeTruthy();
    expect(screen.getByTestId("host-link-/s/2")).toBeTruthy();
  });
});

describe("SessionRow slots", () => {
  it("Given a leading node, When the row renders, Then it sits between the status dot and the title", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        leading={<span data-testid="leading" />}
      />,
    );

    const button = screen.getByRole("button", { name: /session-1/ });
    const children = [...button.children];
    const leadingIndex = children.findIndex(
      (el) => el.getAttribute("data-testid") === "leading",
    );
    expect(leadingIndex).toBe(1);
  });

  it("Given no leading node, When the row renders, Then no empty slot is reserved (the other two axes must not gain a phantom gap)", () => {
    render(<SessionRow status="idle" title="session-1" trailingLabel="5m" />);

    expect(
      screen.getByRole("button", { name: /session-1/ }).children,
    ).toHaveLength(3);
  });

  it("Given a secondary label, When the row renders, Then it becomes a two-line row carrying both dimensions", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        secondaryLabel="设计师 · Agentre"
      />,
    );

    expect(screen.getByText("设计师 · Agentre")).toBeTruthy();
    expect(screen.getByText("session-1")).toBeTruthy();
  });

  it("Given a secondary label built from nodes, When the row renders, Then the host can hang glyphs on the second line", () => {
    // 桌面端「按时间」档的第二行是 `〔头像〕agent · 〔文件夹〕项目` —— 两维各自带
    // 着和其它档同一个字形。只收字符串的话宿主只能退回纯文字，同一条会话在三个
    // 档之间就长出三种样子。
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        secondaryLabel={
          <span data-testid="second-line">
            <span data-testid="agent-mark" aria-hidden="true" />
            设计师 · Agentre
          </span>
        }
      />,
    );

    expect(screen.getByTestId("agent-mark")).toBeTruthy();
    expect(screen.getByTestId("second-line").textContent).toContain("Agentre");
  });

  it("Given a secondary label on a link row, When it renders, Then the link still carries both lines", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        secondaryLabel="row two"
        href="/s/1"
      />,
    );

    const link = screen.getByRole("link", { name: /session-1/ });
    expect(link.textContent).toContain("row two");
  });
});

/**
 * 行尾的两个插槽。**它们是两个而不是一个，原因是硬的**：`<button>` 不能嵌在
 * `<a>` 里（HTML 不允许，浏览器行为也说不清），而 agentre-server 的行尾同时有
 * 「相对时间」这种可以在链接里的东西，和「关注开关」这种必须在链接外的按钮。
 *
 * 所以按**位置**分：`trailing` 在链接/按钮内（跟着行一起跳转），`rowActions` 在它外
 * （自己是可交互元素）。
 */
describe("SessionRow trailing slots", () => {
  it("Given a trailing node on a link row, When it renders, Then it sits inside the link (clicking it navigates like the rest of the row)", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        href="/s/1"
        trailing={<time dateTime="2026-08-17T00:00:00Z">5m ago</time>}
      />,
    );

    const link = screen.getByRole("link", { name: /session-1/ });
    expect(link.querySelector("time")).not.toBeNull();
  });

  it("Given row actions, When the row renders, Then they sit OUTSIDE the link — a button nested in an anchor is invalid HTML", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        href="/s/1"
        rowActions={
          <button type="button" aria-label="Follow">
            ★
          </button>
        }
      />,
    );

    const link = screen.getByRole("link", { name: /session-1/ });
    const follow = screen.getByRole("button", { name: "Follow" });
    expect(link.contains(follow)).toBe(false);
    expect(follow).toBeTruthy();
  });

  it("Given neither slot, When the row renders, Then the DOM keeps its old single-element shape (no wrapper for hosts that never asked for one)", () => {
    const { container } = render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        href="/s/1"
      />,
    );

    // 没有 rowActions 就不该多一层 flex 容器 —— 桌面端的行是 SessionGroup 直接
    // 排列的，凭空多一层会改变它的间距。
    expect(container.firstElementChild?.tagName).toBe("A");
  });

  it("Given no trailingLabel, When the row renders, Then no empty label span is emitted", () => {
    const { container } = render(
      <SessionRow status="idle" title="session-1" />,
    );

    expect(container.textContent).toBe("session-1");
  });
});

/**
 * 标题列的第三行。
 *
 * agentre-server 的移动端行是三行：Agent 名（自己一行，在标题**之上**）、状态点 +
 * 标题 + 时间、设备 · 后端。第一行不能用 `leading` —— 那是**行内**槽，在窄屏上会把
 * 标题挤没，而设计稿（48b / 屏 20）当初让它独占一行正是为了避免这件事。
 */
describe("SessionRow capability-driven context menu", () => {
  async function openMenu(handlers: {
    onOpenInNewTab?: () => void;
    onRenameSession?: () => void;
    onDeleteSession?: () => void;
  }) {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(
      <SessionRow
        status="idle"
        title="session-1"
        trailingLabel="5m"
        {...handlers}
      />,
    );
    await user.pointer({
      keys: "[MouseRight]",
      target: screen.getByRole("button", { name: /session-1/ }),
    });
    return user;
  }

  it("Given only a delete handler, When the menu opens, Then delete is the only item and carries no leading separator", async () => {
    await openMenu({ onDeleteSession: vi.fn() });

    expect(
      await screen.findByRole("menuitem", { name: "Delete" }),
    ).toBeTruthy();
    // 缺 handler ≠ 禁用的能力，而是不存在的能力：按下没反应的死项比没有更糟。
    expect(screen.queryByRole("menuitem", { name: "Rename" })).toBeNull();
    expect(
      screen.queryByRole("menuitem", { name: "Open in new tab" }),
    ).toBeNull();
    // 分隔线只在它真的分开两项时才画。
    expect(screen.queryByRole("separator")).toBeNull();
    // 删除仍是破坏性呈现，且仍是最后一项。
    expect(screen.getByRole("menuitem", { name: "Delete" })).toHaveAttribute(
      "data-variant",
      "destructive",
    );
  });

  it("Given rename and delete but no open handler, When the menu opens, Then the missing action is absent and the separator still divides the present ones", async () => {
    await openMenu({ onRenameSession: vi.fn(), onDeleteSession: vi.fn() });

    expect(
      await screen.findByRole("menuitem", { name: "Rename" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("menuitem", { name: "Open in new tab" }),
    ).toBeNull();
    expect(screen.getByRole("separator")).toBeTruthy();
    // 顺序仍是「其余能力… → 删除」，删除保持破坏性呈现并在末尾。
    const items = screen.getAllByRole("menuitem");
    expect(items.map((item) => item.textContent)).toEqual(["Rename", "Delete"]);
    expect(items[1]).toHaveAttribute("data-variant", "destructive");
  });

  it("Given no handlers at all, When the row renders, Then no menu shell is emitted", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<SessionRow status="idle" title="session-1" trailingLabel="5m" />);

    await user.pointer({
      keys: "[MouseRight]",
      target: screen.getByRole("button", { name: /session-1/ }),
    });
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("Given a row identity, When the host link renderer runs, Then it receives the raw string id so the host can build its own navigation target", () => {
    const renderLink = vi.fn(({ href, className, children }) => (
      <a data-testid="host-link" data-to={href} className={className}>
        {children}
      </a>
    ));

    render(
      <SessionRow
        sessionId="device:3/session:42"
        status="idle"
        title="session-1"
        trailingLabel="5m"
        href="/s/42"
        renderLink={renderLink}
      />,
    );

    expect(renderLink).toHaveBeenCalledWith(
      expect.objectContaining({ sessionId: "device:3/session:42" }),
    );
  });
});

describe("SessionRow overline", () => {
  it("Given an overline, When the row renders, Then it sits above the title inside the title column, not inline with the status dot", () => {
    const { container } = render(
      <SessionRow
        status="idle"
        title="session-1"
        overline={<span data-testid="agent-line">后端 Agent</span>}
        secondaryLabel="调试机 · claude_code"
      />,
    );

    const agentLine = screen.getByTestId("agent-line");
    const title = screen.getByText("session-1");
    // 同一个标题列里，且排在标题前面。
    expect(agentLine.parentElement).toBe(title.parentElement);
    expect(
      agentLine.compareDocumentPosition(title) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    // 行内槽是另一个位置：overline 不该跑到状态点旁边去。
    const dot = container.querySelector('[aria-label$="status"]');
    expect(dot?.nextElementSibling).not.toBe(agentLine);
  });

  it("Given all three lines, When the row renders, Then they read overline → title → secondary in order", () => {
    render(
      <SessionRow
        status="idle"
        title="session-1"
        overline="后端 Agent"
        secondaryLabel="调试机 · claude_code"
      />,
    );

    const column = screen.getByText("session-1").parentElement!;
    expect(column.textContent).toBe(
      "后端 Agent" + "session-1" + "调试机 · claude_code",
    );
  });

  it("Given no overline, When the row renders, Then no empty line is reserved", () => {
    render(<SessionRow status="idle" title="session-1" />);

    expect(screen.getByText("session-1").parentElement!.childElementCount).toBe(
      1,
    );
  });
});

describe("SessionRow phone variant", () => {
  const agent = { name: "Reviewer", color: "agent-2" };

  it("Given variant phone with an agent, When it renders, Then a 44px avatar, a two-line body and a row at least 64px tall appear", () => {
    render(
      <SessionRow
        variant="phone"
        status="idle"
        title="Fix login"
        trailingLabel="5m"
        agent={agent}
        secondaryLabel="Reviewer · ~/code/app"
      />,
    );

    const row = screen.getByRole("button", { name: /Fix login/ });
    expect(row).toHaveClass("min-h-16");
    expect(row).toHaveClass("active:bg-field-fill-hover");
    expect(screen.getByRole("img", { name: "Reviewer" })).toHaveClass(
      "size-11",
    );
    expect(screen.getByText("5m")).toBeTruthy();
    expect(screen.getByText("Reviewer · ~/code/app")).toBeTruthy();
  });

  it("Given status waiting, When it renders, Then the badge reads Needs you", () => {
    render(<SessionRow variant="phone" status="waiting" title="t" />);
    expect(screen.getByText("Needs you")).toBeTruthy();
    expect(document.querySelector('[data-slot="status-mark"]')).toBeNull();
  });

  it.each([
    ["running", "Running"],
    ["error", "Error"],
  ] as const)(
    "Given status %s, When it renders, Then an icon named %s replaces the text pill",
    (status, name) => {
      render(<SessionRow variant="phone" status={status} title="t" />);
      const mark = screen.getByRole("img", { name });
      expect(mark).toHaveAttribute("data-slot", "status-mark");
      expect(mark).toHaveAttribute("data-state", status);
      expect(screen.queryByText(name)).toBeNull();
    },
  );

  it("Given a trailingMark on a phone row, When it renders, Then only one mark is drawn", () => {
    render(
      <SessionRow
        variant="phone"
        status="running"
        title="t"
        trailingMark="running"
      />,
    );
    expect(document.querySelectorAll('[data-slot="status-mark"]')).toHaveLength(
      1,
    );
  });

  it.each(["running", "error"] as const)(
    "Given a %s trailingMark on a desktop row, When it renders, Then the tail is the mark, not text",
    (state) => {
      render(<SessionRow status={state} title="t" trailingMark={state} />);
      const mark = document.querySelector('[data-slot="status-mark"]');
      expect(mark).toHaveAttribute("data-state", state);
      expect(screen.queryByText(state)).toBeNull();
    },
  );

  it("Given an idle unread row, Then it shows an unread dot and no status badge; read idle shows neither", () => {
    const { rerender } = render(
      <SessionRow variant="phone" status="idle" title="t" unread />,
    );
    expect(screen.getByLabelText("Unread")).toBeTruthy();
    expect(screen.queryByText("Running")).toBeNull();

    rerender(<SessionRow variant="phone" status="idle" title="t" />);
    expect(screen.queryByLabelText("Unread")).toBeNull();
  });

  it("Given a status badge and unread, Then the badge wins and no dot is drawn", () => {
    render(<SessionRow variant="phone" status="waiting" title="t" unread />);
    expect(screen.getByText("Needs you")).toBeTruthy();
    expect(screen.queryByLabelText("Unread")).toBeNull();
  });

  it("Given a highlight keyword, Then the matching part of the title is marked case-insensitively", () => {
    render(
      <SessionRow
        variant="phone"
        status="idle"
        title="Fix Login bug"
        highlight="login"
      />,
    );
    expect(screen.getByText("Login").tagName).toBe("MARK");
  });

  it("Given no highlight, Then the title has no mark", () => {
    const { container } = render(
      <SessionRow variant="phone" status="idle" title="Fix Login bug" />,
    );
    expect(container.querySelector("mark")).toBeNull();
  });

  it("Given the three optional callbacks, When the menu opens, Then each item shows and fires its own callback, with Delete kept", async () => {
    const onStopTurn = vi.fn();
    const onFilterAgent = vi.fn();
    const onFilterMachine = vi.fn();
    const onDeleteSession = vi.fn();
    render(
      <SessionRow
        variant="phone"
        status="running"
        title="t"
        onStopTurn={onStopTurn}
        onFilterAgent={onFilterAgent}
        onFilterMachine={onFilterMachine}
        onDeleteSession={onDeleteSession}
      />,
    );
    fireEvent.contextMenu(screen.getByRole("button", { name: /t/ }));
    expect(
      await screen.findByRole("menuitem", { name: "Delete" }),
    ).toBeTruthy();
    await userEvent.click(
      screen.getByRole("menuitem", { name: "Stop this turn" }),
    );
    expect(onStopTurn).toHaveBeenCalledTimes(1);
    expect(onFilterAgent).not.toHaveBeenCalled();
  });

  it("Given only a stop callback, When the menu opens, Then the other two items are absent", async () => {
    render(
      <SessionRow
        variant="phone"
        status="running"
        title="t"
        onStopTurn={vi.fn()}
      />,
    );
    fireEvent.contextMenu(screen.getByRole("button", { name: /t/ }));
    expect(
      await screen.findByRole("menuitem", { name: "Stop this turn" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("menuitem", { name: "Only this agent" }),
    ).toBeNull();
    expect(
      screen.queryByRole("menuitem", { name: "Only this machine" }),
    ).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Delete" })).toBeNull();
  });

  it("Given a phone row with an action, When it renders, Then the action sits at the end of the second line, inside the same 16px inset as the time, and the line leaves room for it", () => {
    render(
      <SessionRow
        variant="phone"
        status="running"
        title="t"
        trailingLabel="5m"
        secondaryLabel="Reviewer · ~/code/app"
        href="/chat/1"
        rowActions={<button type="button">Save</button>}
      />,
    );
    const link = screen.getByRole("link");
    const slot = screen.getByText("Save").parentElement!;
    // 仍是链接的兄弟，不嵌在里面；行占满整宽，时间列因此与没有按钮的行对齐。
    expect(link.contains(slot)).toBe(false);
    expect(link).toHaveClass("w-full");
    expect(slot).toHaveClass("absolute", "right-4", "w-14");
    const secondLine = screen.getByText("Reviewer · ~/code/app").parentElement!;
    expect(secondLine).toHaveClass("pr-16");
  });

  it("Given a phone row without an action, Then the second line keeps its full width", () => {
    render(
      <SessionRow
        variant="phone"
        status="idle"
        title="t"
        secondaryLabel="Reviewer"
      />,
    );
    expect(screen.getByText("Reviewer").parentElement).not.toHaveClass("pr-16");
  });

  it("Given a default row, Then none of the phone parts leak in", () => {
    render(<SessionRow status="idle" title="t" />);
    const row = screen.getByRole("button", { name: /t/ });
    expect(row).not.toHaveClass("min-h-16");
  });
});

describe("SessionRow touch long-press menu", () => {
  const box = (top: number, height: number) =>
    ({
      x: 0,
      y: top,
      left: 0,
      top,
      width: 390,
      height,
      right: 390,
      bottom: top + height,
      toJSON: () => ({}),
    }) as DOMRect;

  let original = HTMLElement.prototype.getBoundingClientRect;
  afterEach(() => {
    HTMLElement.prototype.getBoundingClientRect = original;
  });

  /** jsdom 没有布局：只给行与菜单一个矩形，菜单高 176。 */
  function mockRects(rowTop: number) {
    original = HTMLElement.prototype.getBoundingClientRect;
    HTMLElement.prototype.getBoundingClientRect = function () {
      if (this.getAttribute("data-testid") === "the-row") {
        return box(rowTop, 64);
      }
      if (this.getAttribute("data-slot") === "context-menu-content") {
        return box(0, 176);
      }
      return original.call(this);
    };
    Object.defineProperty(window, "innerHeight", {
      value: 844,
      configurable: true,
    });
  }

  async function openMenu(
    ui: React.ReactElement,
    link: "button" | "link" = "button",
  ) {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(ui);
    await user.pointer({
      keys: "[MouseRight]",
      target:
        link === "button"
          ? screen.getByRole("button", { name: /session-1/ })
          : screen.getByRole("link", { name: /session-1/ }),
    });
    await screen.findByRole("menuitem", { name: "Delete" });
    return document.querySelector(
      '[data-slot="context-menu-content"]',
    ) as HTMLElement;
  }

  const rowProps = {
    status: "idle" as const,
    title: "session-1",
    onDeleteSession: () => {},
    "data-testid": "the-row",
  };

  it("touch 入参：菜单锚在本行下方，行与菜单行 44px / 15px", async () => {
    mockRects(100);
    const content = await openMenu(<SessionRow {...rowProps} touch />);
    expect(content).toHaveAttribute("data-anchor-side", "below");
    expect(screen.getByRole("menuitem", { name: "Delete" })).toHaveClass(
      "min-h-11",
      "text-prose",
    );
  });

  it("touch：行贴近视口底时翻到本行上方", async () => {
    mockRects(760);
    const content = await openMenu(<SessionRow {...rowProps} touch />);
    expect(content).toHaveAttribute("data-anchor-side", "above");
  });

  it("没有 touch 入参但在 TouchProvider 内：同样锚定本行", async () => {
    mockRects(100);
    const content = await openMenu(
      <TouchProvider>
        <SessionRow {...rowProps} />
      </TouchProvider>,
    );
    expect(content).toHaveAttribute("data-anchor-side", "below");
  });

  it("touch 入参优先于 TouchProvider：touch={false} 不锚定", async () => {
    mockRects(100);
    const content = await openMenu(
      <TouchProvider>
        <SessionRow {...rowProps} touch={false} />
      </TouchProvider>,
    );
    expect(content).not.toHaveAttribute("data-anchor-side");
  });

  it("宿主 renderLink 渲染的行也锚定到那个行元素", async () => {
    mockRects(100);
    const content = await openMenu(
      <SessionRow
        {...rowProps}
        touch
        href="/s/1"
        renderLink={({ href, className, children, onClick }) => (
          <a
            data-testid="the-row"
            href={href}
            className={className}
            onClick={onClick}
          >
            {children}
          </a>
        )}
      />,
      "link",
    );
    expect(content).toHaveAttribute("data-anchor-side", "below");
  });

  it("不传 touch 也没有 TouchProvider：不锚定、菜单行不加触屏类", async () => {
    mockRects(100);
    const content = await openMenu(<SessionRow {...rowProps} />);
    expect(content).not.toHaveAttribute("data-anchor-side");
    expect(screen.getByRole("menuitem", { name: "Delete" })).not.toHaveClass(
      "min-h-11",
    );
  });
});

describe("SessionRow menu open state (host back-dismiss seam)", () => {
  const rowProps = {
    status: "idle" as const,
    title: "session-1",
    onDeleteSession: () => {},
  };

  async function openMenu() {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    await user.pointer({
      keys: "[MouseRight]",
      target: screen.getByRole("button", { name: /session-1/ }),
    });
    await screen.findByRole("menuitem", { name: "Delete" });
    return user;
  }

  it("onMenuOpenChange：菜单打开回 true，Esc 关闭回 false", async () => {
    const onMenuOpenChange = vi.fn();
    render(<SessionRow {...rowProps} onMenuOpenChange={onMenuOpenChange} />);
    const user = await openMenu();
    expect(onMenuOpenChange.mock.calls).toEqual([[true]]);
    await user.keyboard("{Escape}");
    await waitFor(() =>
      expect(screen.queryByRole("menuitem", { name: "Delete" })).toBeNull(),
    );
    expect(onMenuOpenChange.mock.calls).toEqual([[true], [false]]);
  });

  it("选中菜单项关闭菜单时同样回 false", async () => {
    const onMenuOpenChange = vi.fn();
    render(<SessionRow {...rowProps} onMenuOpenChange={onMenuOpenChange} />);
    const user = await openMenu();
    await user.click(screen.getByRole("menuitem", { name: "Delete" }));
    expect(onMenuOpenChange).toHaveBeenLastCalledWith(false);
  });

  it("menuOpen 由 true 变 false：宿主关掉已打开的菜单，并回调 false", async () => {
    const onMenuOpenChange = vi.fn();
    const { rerender } = render(
      <SessionRow
        {...rowProps}
        menuOpen={false}
        onMenuOpenChange={onMenuOpenChange}
      />,
    );
    await openMenu();
    rerender(
      <SessionRow {...rowProps} menuOpen onMenuOpenChange={onMenuOpenChange} />,
    );
    expect(screen.getByRole("menuitem", { name: "Delete" })).toBeTruthy();
    rerender(
      <SessionRow
        {...rowProps}
        menuOpen={false}
        onMenuOpenChange={onMenuOpenChange}
      />,
    );
    await waitFor(() =>
      expect(screen.queryByRole("menuitem", { name: "Delete" })).toBeNull(),
    );
    expect(onMenuOpenChange).toHaveBeenLastCalledWith(false);
  });

  it("menuOpen={false} 不阻止用户自己打开菜单（受控只管关闭）", async () => {
    render(<SessionRow {...rowProps} menuOpen={false} />);
    await openMenu();
    expect(screen.getByRole("menuitem", { name: "Delete" })).toBeTruthy();
  });

  it("两个入参都不传：DOM 与传了 menuOpen / onMenuOpenChange 时逐字节一致，右键菜单照常", async () => {
    const plain = render(<SessionRow {...rowProps} />);
    const bare = plain.container.innerHTML;
    plain.unmount();
    const wired = render(
      <SessionRow {...rowProps} menuOpen={false} onMenuOpenChange={() => {}} />,
    );
    expect(wired.container.innerHTML).toBe(bare);
    wired.unmount();
    render(<SessionRow {...rowProps} />);
    await openMenu();
    expect(screen.getByRole("menuitem", { name: "Delete" })).toBeTruthy();
  });
});

describe("SessionRow locate hook and transient reveal", () => {
  it("Given a sessionId, When the row renders, Then it exposes a stable data-session-id hook on both button and link variants", () => {
    const { rerender } = render(
      <SessionRow sessionId="42" status="idle" title="session-42" />,
    );
    expect(screen.getByRole("button", { name: /session-42/ })).toHaveAttribute(
      "data-session-id",
      "42",
    );

    rerender(
      <SessionRow
        sessionId="device:3/session:42"
        status="idle"
        title="session-42"
        href="/s/42"
      />,
    );
    expect(screen.getByRole("link", { name: /session-42/ })).toHaveAttribute(
      "data-session-id",
      "device:3/session:42",
    );
  });

  it("Given revealed is true, When the row renders, Then it marks data-revealed and tints the row, selected or not", () => {
    const { rerender } = render(
      <SessionRow sessionId="42" status="idle" title="session-42" revealed />,
    );
    const row = screen.getByRole("button", { name: /session-42/ });
    expect(row).toHaveAttribute("data-revealed", "true");
    expect(row).toHaveClass("bg-primary/15");

    rerender(
      <SessionRow
        sessionId="42"
        status="idle"
        title="session-42"
        selected
        revealed
      />,
    );
    const selectedRevealed = screen.getByRole("button", {
      name: /session-42/,
    });
    expect(selectedRevealed).toHaveAttribute("data-revealed", "true");
    expect(selectedRevealed).toHaveClass("bg-primary/15");
    expect(selectedRevealed).not.toHaveClass("bg-raised");

    rerender(
      <SessionRow sessionId="42" status="idle" title="session-42" selected />,
    );
    expect(
      screen.getByRole("button", { name: /session-42/ }),
    ).not.toHaveAttribute("data-revealed");
  });
});
