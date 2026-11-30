import "@testing-library/jest-dom/vitest";

import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

const gitChangesMock = vi.fn();
vi.mock("@/../wailsjs/runtime/runtime", async () => ({
  ...(await vi.importActual("@/../wailsjs/runtime/runtime")),
  EventsOn: vi.fn(() => () => {}),
}));

vi.mock("@/../wailsjs/go/app/App", () => ({
  WorkspaceFsWorkRoots: () => Promise.resolve([]),
  WorkspaceFsGitState: () => Promise.resolve({ notARepo: true }),
  OpenPath: vi.fn(),
  RevealPath: vi.fn(),
  WorkspaceFsListDir: () =>
    Promise.resolve({ path: "", entries: [], truncated: false }),
  WorkspaceFsGitChanges: () => gitChangesMock(),
}));

import { useChatSidebarStore } from "@/stores/chat-sidebar-store";
import {
  selectActivePreviewTab,
  useFilePreviewTabsStore,
} from "@/stores/file-preview-tabs-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { ChatContextToolWindows } from "../index";

import { showOnly } from "./tool-window-helpers";

const CWD = "/Users/me/proj";

type Seed = {
  path: string;
  status?: string;
  added?: number;
  deleted?: number;
  binary?: boolean;
  oldPath?: string;
};

function changesView(
  seeds: Seed[],
  extra: { notARepo?: boolean; truncated?: boolean } = {},
) {
  return {
    notARepo: false,
    baseRef: "",
    truncated: false,
    ...extra,
    changes: seeds.map((seed) => ({
      oldPath: "",
      status: "modified",
      added: 0,
      deleted: 0,
      binary: false,
      ...seed,
    })),
  };
}

const SEEDS: Seed[] = [
  { path: "README.md", added: 9, deleted: 2 },
  { path: "internal/service/theme/theme.go", added: 48, deleted: 6 },
  { path: "src/hooks/use-theme.ts", status: "untracked", added: 31 },
  { path: "src/main.ts", added: 1 },
  { path: "src/logo.png", status: "added", added: 5, binary: true },
];

function sidebar(sessionId = 7, cwd = CWD) {
  return (
    <ChatContextToolWindows
      sessionId={sessionId}
      messages={[]}
      activeMessageId={null}
      onJumpToMessage={() => {}}
      cwd={cwd}
      remote={false}
    />
  );
}

const changesWindow = () =>
  within(screen.getByRole("region", { name: "Changes" }));
const tree = () => screen.findByRole("tree", { name: "Git changed files" });

/** 可见行：「层级 名字」，按渲染顺序；目录行取 title（合并的目录链是整条）。 */
function visibleRows(): string[] {
  return within(screen.getByRole("tree", { name: "Git changed files" }))
    .getAllByRole("treeitem")
    .map(
      (row) =>
        `${row.getAttribute("aria-level")} ${row.getAttribute(row.hasAttribute("aria-expanded") ? "title" : "data-name")}`,
    );
}

const EXPANDED = [
  "1 internal/service/theme",
  "2 theme.go",
  "1 src",
  "2 hooks",
  "3 use-theme.ts",
  "2 logo.png",
  "2 main.ts",
  "1 README.md",
];

beforeEach(() => {
  localStorage.clear();
  showOnly("changes");
  useChatSidebarStore.setState({ changesView: "tree" });
  useFilePreviewTabsStore.setState({ previewTabsBySession: {} });
  useSessionStatusStore.getState().__reset();
  gitChangesMock.mockReset();
  gitChangesMock.mockResolvedValue(changesView(SEEDS));
});

describe("「变更」· 树", () => {
  it("Given 没选过显示方式, When 打开「变更」, Then 是全部展开的树，单层目录合并成一行，目录在前", async () => {
    render(sidebar());

    await tree();
    expect(visibleRows()).toEqual(EXPANDED);
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("Given 树, When 看一行, Then 文件行有状态与行数但不带目录路径，目录行有文件数，二进制没有行数", async () => {
    render(sidebar());
    const list = within(await tree());
    const row = (name: string) =>
      list
        .getAllByRole("treeitem")
        .find((el) => el.getAttribute("data-name") === name)!;

    const theme = row("theme.go");
    expect(theme.querySelector("[data-status-letter]")).toHaveTextContent("M");
    expect(within(theme).getByText("Modified")).toHaveClass("sr-only");
    expect(within(theme).getByText("+48")).toBeInTheDocument();
    expect(within(theme).getByText("−6")).toBeInTheDocument();
    expect(theme).not.toHaveTextContent("internal/service");
    expect(theme).toHaveAttribute("title", "internal/service/theme/theme.go");

    expect(row("logo.png")).not.toHaveTextContent("+5");

    // 文件数对读屏也要有：行内主按钮的可访问名带上它。
    expect(
      within(row("src")).getByRole("button", {
        name: "Collapse src, 3 changed files",
      }),
    ).toHaveTextContent("3");
  });

  it("Given 树里的文件行, When 单击, Then 打开的预览与列表里单击同一文件一样", async () => {
    render(sidebar());
    const list = within(await tree());

    await userEvent.click(list.getByRole("button", { name: /theme\.go/ }));

    expect(
      selectActivePreviewTab(useFilePreviewTabsStore.getState(), 7),
    ).toMatchObject({
      path: "internal/service/theme/theme.go",
      sourceMode: "git",
    });
  });

  it("Given 焦点在目录行, When 按 ← / →, Then 收起 / 展开它", async () => {
    const user = userEvent.setup();
    render(sidebar());
    const list = within(await tree());
    const src = list
      .getAllByRole("treeitem")
      .find((el) => el.getAttribute("data-name") === "src")!;

    act(() => src.focus());
    await user.keyboard("{ArrowLeft}");
    expect(visibleRows()).toEqual([
      "1 internal/service/theme",
      "2 theme.go",
      "1 src",
      "1 README.md",
    ]);
    expect(src).toHaveAttribute("aria-expanded", "false");

    await user.keyboard("{ArrowRight}");
    expect(visibleRows()).toEqual(EXPANDED);
  });

  it("Given 变动文件被截断, When 是树, Then 同样注明只列了多少个", async () => {
    gitChangesMock.mockResolvedValue(changesView(SEEDS, { truncated: true }));
    render(sidebar());

    expect(
      await screen.findByText(/showing the first 5 changed files/i),
    ).toBeInTheDocument();
    expect(await tree()).toBeInTheDocument();
  });
});

describe("「变更」· 树的收起状态", () => {
  async function collapse(name: string) {
    await userEvent.click(
      changesWindow().getByRole("button", {
        name: new RegExp(`^Collapse ${name},`),
      }),
    );
  }

  it("Given 收起了一个目录, When 轮次结束重新取数（中间经过加载态）, Then 它仍收起，新出现的目录是展开的", async () => {
    render(sidebar());
    await tree();
    await collapse("src");

    let resolve: (v: unknown) => void = () => {};
    gitChangesMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    act(() => useSessionStatusStore.getState().bumpDone(7, { kind: "done" }));
    await waitFor(() => expect(screen.queryByRole("tree")).toBeNull());
    await act(async () =>
      resolve(changesView([...SEEDS, { path: "docs/guide.md" }])),
    );

    await tree();
    expect(visibleRows()).toEqual([
      "1 docs",
      "2 guide.md",
      "1 internal/service/theme",
      "2 theme.go",
      "1 src",
      "1 README.md",
    ]);
  });

  it("Given 收起了一个目录, When 切到列表再切回树, Then 它仍收起", async () => {
    render(sidebar());
    await tree();
    await collapse("src");

    await userEvent.click(
      changesWindow().getByRole("tab", { name: "View as list" }),
    );
    await userEvent.click(
      changesWindow().getByRole("tab", { name: "View as tree" }),
    );

    expect(visibleRows()).not.toContain("2 main.ts");
  });

  it.each([
    ["会话", 8, CWD],
    ["工作目录", 7, "/Users/me/other"],
  ])(
    "Given 收起了一个目录, When 换%s, Then 恢复全部展开",
    async (_what, nextSession, nextCwd) => {
      const { rerender } = render(sidebar());
      await tree();
      await collapse("src");
      expect(visibleRows()).not.toContain("2 main.ts");

      rerender(sidebar(nextSession, nextCwd));

      await waitFor(() => expect(gitChangesMock).toHaveBeenCalledTimes(2));
      await tree();
      expect(visibleRows()).toEqual(EXPANDED);
    },
  );
});

describe("「变更」· 切换树 / 列表", () => {
  it("Given 树, When 在标题栏切到列表, Then 变成带目录后缀的扁平列表，另一个会话也是列表", async () => {
    const { unmount } = render(sidebar());
    await tree();
    const win = changesWindow();
    expect(win.getByRole("tab", { name: "View as tree" })).toHaveAttribute(
      "aria-selected",
      "true",
    );

    await userEvent.click(win.getByRole("tab", { name: "View as list" }));

    const list = win.getByRole("listbox", { name: "Git changed files" });
    expect(within(list).getAllByRole("option")).toHaveLength(SEEDS.length);
    expect(
      within(list).getByText("internal/service/theme"),
    ).toBeInTheDocument();
    expect(screen.queryByRole("tree")).toBeNull();

    unmount();
    render(sidebar(8));
    expect(
      await screen.findByRole("listbox", { name: "Git changed files" }),
    ).toBeInTheDocument();
  });

  it("Given 切换控件, When 看它在哪, Then 在标题栏里而不是内容顶部多占一行", async () => {
    render(sidebar());
    await tree();

    const control = changesWindow().getByRole("tablist", { name: "View as" });
    expect(control.closest("[data-tool-window-title-bar]")).toBeInTheDocument();
  });

  it("Given 不是 git 仓库, When 打开「变更」, Then 不显示切换控件", async () => {
    gitChangesMock.mockResolvedValue(changesView([], { notARepo: true }));
    render(sidebar());

    await screen.findByText(/isn't a git repository/i);
    expect(screen.queryByRole("tablist", { name: "View as" })).toBeNull();
  });
});
