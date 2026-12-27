import "@testing-library/jest-dom/vitest";

import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

const toastMocks = vi.hoisted(() => ({
  error: vi.fn(),
  success: vi.fn(),
}));
vi.mock("sonner", () => ({ toast: toastMocks }));

import {
  OutlinePanel,
  RelationsPanel,
  SessionInfoPanel,
  deriveOutline,
  useRelations,
  type OutlineItem,
  type OutlineMessageInput,
  type OutlineSource,
  type RelationDispatchedByItem,
  type RelationDispatchedItem,
  type RelationLinkedTask,
  type RelationSharingItem,
  type RelationTaskCandidate,
  type RelationsPort,
  type SessionInfoView,
} from "./index";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function createFakeRelationsPort(
  overrides: Partial<RelationsPort> = {},
): RelationsPort & {
  listTasks: ReturnType<typeof vi.fn<RelationsPort["listTasks"]>>;
  listDispatchedBy: ReturnType<typeof vi.fn<RelationsPort["listDispatchedBy"]>>;
  listDispatched: ReturnType<typeof vi.fn<RelationsPort["listDispatched"]>>;
  listSharing: ReturnType<typeof vi.fn<RelationsPort["listSharing"]>>;
  openTask: ReturnType<typeof vi.fn<RelationsPort["openTask"]>>;
  openSession: ReturnType<typeof vi.fn<RelationsPort["openSession"]>>;
  searchTasks: ReturnType<typeof vi.fn<RelationsPort["searchTasks"]>>;
  linkTask: ReturnType<typeof vi.fn<RelationsPort["linkTask"]>>;
  createLinkedTask: ReturnType<typeof vi.fn<RelationsPort["createLinkedTask"]>>;
  unlinkTask: ReturnType<typeof vi.fn<RelationsPort["unlinkTask"]>>;
} {
  return {
    listTasks: vi.fn<RelationsPort["listTasks"]>(
      overrides.listTasks ?? (async (): Promise<RelationLinkedTask[]> => []),
    ),
    listDispatchedBy: vi.fn<RelationsPort["listDispatchedBy"]>(
      overrides.listDispatchedBy ??
        (async (): Promise<RelationDispatchedByItem[]> => []),
    ),
    listDispatched: vi.fn<RelationsPort["listDispatched"]>(
      overrides.listDispatched ??
        (async (): Promise<RelationDispatchedItem[]> => []),
    ),
    listSharing: vi.fn<RelationsPort["listSharing"]>(
      overrides.listSharing ?? (async (): Promise<RelationSharingItem[]> => []),
    ),
    openTask: vi.fn<RelationsPort["openTask"]>(
      overrides.openTask ?? (() => {}),
    ),
    openSession: vi.fn<RelationsPort["openSession"]>(
      overrides.openSession ?? (() => {}),
    ),
    searchTasks: vi.fn<RelationsPort["searchTasks"]>(
      overrides.searchTasks ??
        (async (): Promise<RelationTaskCandidate[]> => []),
    ),
    linkTask: vi.fn<RelationsPort["linkTask"]>(
      overrides.linkTask ?? (async () => {}),
    ),
    createLinkedTask: vi.fn<RelationsPort["createLinkedTask"]>(
      overrides.createLinkedTask ?? (async () => {}),
    ),
    unlinkTask: vi.fn<RelationsPort["unlinkTask"]>(
      overrides.unlinkTask ?? (async () => {}),
    ),
    ...(overrides.supportsFileOverlap !== undefined
      ? { supportsFileOverlap: overrides.supportsFileOverlap }
      : {}),
  };
}

function RelationsHarness({
  port,
  scopeKey = "sess-1",
  refreshSignal = 0,
}: {
  port: RelationsPort;
  scopeKey?: string;
  refreshSignal?: number;
}) {
  const relations = useRelations({ port, scopeKey, refreshSignal });
  return (
    <div>
      <div data-testid="rel-count">{relations.count}</div>
      <div data-testid="rel-alert">{String(relations.overlapAlert)}</div>
      <RelationsPanel port={port} relations={relations} />
    </div>
  );
}

describe("deriveOutline & OutlinePanel", () => {
  it("Given minimal messages with string ids, When deriveOutline runs, Then it produces string messageIds, edit counts, error flags, and readable mentions", () => {
    const messages: OutlineMessageInput[] = [
      {
        id: "msg-1",
        role: "user",
        createtime: 1000,
        blocks: [
          { type: "text", text: 'ping <agent id="1">Architect</agent> now' },
        ],
      },
      {
        id: "msg-2",
        role: "assistant",
        errorText: "boom",
        blocks: [
          {
            type: "tool_use",
            toolName: "Edit",
            toolInput: { file_path: "a.ts" },
          },
          {
            type: "tool_use",
            toolName: "write_file",
            toolInput: { path: "b.ts" },
          },
          {
            type: "tool_use",
            toolName: "read_file",
            toolInput: { path: "c.ts" },
          },
        ],
      },
    ];

    const out = deriveOutline(messages);
    expect(out).toEqual([
      {
        messageId: "msg-1",
        turn: 1,
        text: "ping @Architect now",
        time: 1000,
        edits: 2,
        err: true,
      },
    ]);
  });

  it("Given an OutlineSource, When rendered and clicked, Then it highlights activeMessageId and calls onSelect with the string id", async () => {
    const onSelect = vi.fn();
    const items: OutlineItem[] = [
      {
        messageId: "m-1",
        turn: 1,
        text: "First prompt",
        time: 1700000000000,
        edits: 2,
        err: false,
      },
      {
        messageId: "m-2",
        turn: 2,
        text: "Second prompt",
        time: 1700000060000,
        edits: 0,
        err: true,
      },
    ];
    const source: OutlineSource = {
      items,
      activeMessageId: "m-2",
      onSelect,
    };

    render(<OutlinePanel source={source} />);

    const first = screen.getByText("First prompt").closest("button")!;
    const second = screen.getByText("Second prompt").closest("button")!;
    expect(second).toHaveAttribute("aria-current", "true");
    expect(first).not.toHaveAttribute("aria-current");
    expect(within(first).getByTestId("outline-edits")).toHaveTextContent("2");
    expect(within(second).getByText(/error/i)).toBeInTheDocument();

    await userEvent.setup().click(first);
    expect(onSelect).toHaveBeenCalledWith("m-1");
  });

  it("Given an empty OutlineSource, When rendered, Then it shows the empty state", () => {
    render(
      <OutlinePanel
        source={{ items: [], activeMessageId: null, onSelect: () => {} }}
      />,
    );
    expect(
      screen.getByText(/No messages in this session/i),
    ).toBeInTheDocument();
  });

  it("Given an item without a turn, When rendered, Then the row omits the turn and its separator without leaving a slot", () => {
    render(
      <OutlinePanel
        source={{
          items: [
            {
              messageId: "m-1",
              turn: undefined,
              text: "Earlier prompt",
              time: 1700000000000,
              edits: 0,
              err: false,
            },
          ],
          activeMessageId: null,
          onSelect: () => {},
        }}
      />,
    );
    const row = screen
      .getByText("Earlier prompt")
      .closest("[data-outline-message-id]") as HTMLElement;
    expect(row).not.toHaveTextContent(/turn/i);
    expect(row.getAttribute("aria-label") ?? "").not.toMatch(/turn/i);
    expect(within(row).queryByText("·")).toBeNull();
    const timeRow = within(row).getByTestId("outline-time-row");
    expect(timeRow.children).toHaveLength(1);
  });

  it("Given an OutlineSource with earlier turns, When rendered, Then the load row sits above the items and clicking it calls onLoad", async () => {
    const onLoad = vi.fn();
    const onSelect = vi.fn();
    render(
      <OutlinePanel
        source={{
          items: [
            {
              messageId: "m-2",
              text: "Loaded prompt",
              time: 1700000000000,
              edits: 0,
              err: false,
            },
          ],
          activeMessageId: null,
          onSelect,
          earlier: { loading: false, failed: false, onLoad },
        }}
      />,
    );
    const load = screen.getByRole("button", { name: /Load earlier/i });
    const item = screen.getByRole("button", { name: /Loaded prompt/i });
    expect(
      load.compareDocumentPosition(item) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).not.toBe(0);
    await userEvent.setup().click(load);
    expect(onLoad).toHaveBeenCalledTimes(1);
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("Given earlier load failed, When the retry row is clicked, Then it calls onLoad again", async () => {
    const onLoad = vi.fn();
    render(
      <OutlinePanel
        source={{
          items: [],
          activeMessageId: null,
          onSelect: () => {},
          earlier: { loading: false, failed: true, onLoad },
        }}
      />,
    );
    expect(screen.queryByText(/No messages in this session/i)).toBeNull();
    const retry = screen.getByRole("button", { name: /Retry/i });
    await userEvent.setup().click(retry);
    expect(onLoad).toHaveBeenCalledTimes(1);
  });

  it("Given earlier turns are loading, When rendered, Then the row is disabled and announces loading", async () => {
    const onLoad = vi.fn();
    render(
      <OutlinePanel
        source={{
          items: [],
          activeMessageId: null,
          onSelect: () => {},
          earlier: { loading: true, failed: false, onLoad },
        }}
      />,
    );
    const loading = screen.getByRole("button", { name: /Loading earlier/i });
    expect(loading).toBeDisabled();
    expect(loading).toHaveAttribute("aria-busy", "true");
    expect(screen.queryByText(/No messages in this session/i)).toBeNull();
    await userEvent.setup().click(loading);
    expect(onLoad).not.toHaveBeenCalled();
  });

  it("Given no earlier source, When rendered, Then no load control appears", () => {
    render(
      <OutlinePanel
        source={{
          items: [
            {
              messageId: "m-1",
              turn: 1,
              text: "Only prompt",
              time: 1700000000000,
              edits: 0,
              err: false,
            },
          ],
          activeMessageId: null,
          onSelect: () => {},
        }}
      />,
    );
    expect(screen.queryByRole("button", { name: /earlier/i })).toBeNull();
  });

  it("Given the user scrolled down, When earlier items are prepended, Then the visible position does not jump", () => {
    const item = (id: string, text: string): OutlineItem => ({
      messageId: id,
      text,
      time: 1700000000000,
      edits: 0,
      err: false,
    });
    const firstSource: OutlineSource = {
      items: [item("m-2", "Second prompt")],
      activeMessageId: null,
      onSelect: () => {},
      earlier: { loading: false, failed: false, onLoad: () => {} },
    };
    const { container, rerender } = render(
      <OutlinePanel source={firstSource} />,
    );
    const scrollEl = container.firstElementChild as HTMLElement;
    let height = 100;
    Object.defineProperty(scrollEl, "scrollHeight", {
      configurable: true,
      get: () => height,
    });
    // 重新提交同一批条目，让滚动锚点记下当前高度。
    rerender(
      <OutlinePanel
        source={{ ...firstSource, items: [...firstSource.items] }}
      />,
    );
    scrollEl.scrollTop = 40;
    height = 180;
    rerender(
      <OutlinePanel
        source={{
          items: [item("m-1", "First prompt"), item("m-2", "Second prompt")],
          activeMessageId: null,
          onSelect: () => {},
        }}
      />,
    );
    expect(scrollEl.scrollTop).toBe(120);
  });

  it("Given the load row has focus, When it disappears after prepending, Then focus lands on the first loaded item", async () => {
    const item = (id: string, text: string): OutlineItem => ({
      messageId: id,
      text,
      time: 1700000000000,
      edits: 0,
      err: false,
    });
    const { rerender } = render(
      <OutlinePanel
        source={{
          items: [item("m-2", "Second prompt")],
          activeMessageId: null,
          onSelect: () => {},
          earlier: { loading: false, failed: false, onLoad: () => {} },
        }}
      />,
    );
    await userEvent.setup().tab();
    expect(screen.getByRole("button", { name: /Load earlier/i })).toHaveFocus();
    rerender(
      <OutlinePanel
        source={{
          items: [item("m-1", "First prompt"), item("m-2", "Second prompt")],
          activeMessageId: null,
          onSelect: () => {},
        }}
      />,
    );
    expect(
      document.activeElement?.getAttribute("data-outline-message-id"),
    ).toBe("m-1");
  });
});

describe("SessionInfoPanel", () => {
  const fullView: SessionInfoView = {
    agent: {
      name: "Architect",
      color: "agent-3",
    },
    engineProfileName: "My Claude",
    deviceLabel: "build-box",
    modelLabel: "claude-opus-4",
    reasoningEffort: "high",
    permissionMode: "acceptEdits",
    contextUsage: { used: 50_000, max: 200_000 },
    usage: { input: 1200, output: 340, cacheHits: 800 },
    carriedMemory: [["Agent", "[m1] likes short answers"]],
    location: { name: "repo", isWorktree: false, otherWorktrees: 2 },
    createdAt: new Date("2026-11-20T08:30:00").getTime(),
    turns: 4,
    cliSessionId: "cli-session-abc",
    onCopyLaunchCommand: vi.fn(),
  };

  it("Given a complete SessionInfoView, When rendered, Then every row appears and Copy Launch Command works", async () => {
    const onCopy = vi.fn();
    render(
      <SessionInfoPanel view={{ ...fullView, onCopyLaunchCommand: onCopy }} />,
    );

    expect(screen.getByTestId("session-info-row-agent")).toHaveTextContent(
      "Architect",
    );
    expect(screen.getByTestId("session-info-row-engine")).toHaveTextContent(
      "My Claude · build-box",
    );
    expect(screen.getByTestId("session-info-row-model")).toHaveTextContent(
      "claude-opus-4 · high",
    );
    expect(screen.getByTestId("session-info-row-permission")).toHaveTextContent(
      "Accept Edits",
    );
    expect(screen.getByTestId("session-info-row-context")).toHaveTextContent(
      "50.0k / 200k",
    );
    expect(screen.getByTestId("session-info-row-usage")).toHaveTextContent(
      "Input 1.2k · Output 340 · Cache hits 800",
    );
    expect(screen.getByTestId("session-info-row-memory")).toHaveTextContent(
      "1 entry",
    );
    expect(screen.getByTestId("session-info-row-location")).toHaveTextContent(
      "repo · Main repo · 2 other worktrees",
    );
    expect(screen.getByTestId("session-info-row-created")).toHaveTextContent(
      "4 turns",
    );
    expect(screen.getByTestId("session-info-row-cliSession")).toHaveTextContent(
      "cli-session-abc",
    );

    await userEvent
      .setup()
      .click(screen.getByRole("button", { name: "Copy Launch Command" }));
    expect(onCopy).toHaveBeenCalledTimes(1);
  });

  it("Given a minimal SessionInfoView with omitted fields, When rendered, Then omitted rows and launch command button are absent", () => {
    render(
      <SessionInfoPanel
        view={{
          agent: { name: "Solo" },
        }}
      />,
    );

    expect(screen.getByTestId("session-info-row-agent")).toHaveTextContent(
      "Solo",
    );
    for (const key of [
      "engine",
      "model",
      "permission",
      "context",
      "usage",
      "memory",
      "location",
      "created",
      "cliSession",
    ]) {
      expect(screen.queryByTestId(`session-info-row-${key}`), key).toBeNull();
    }
    expect(
      screen.queryByRole("button", { name: "Copy Launch Command" }),
    ).toBeNull();
  });

  it("Given view is null, When rendered, Then nothing is rendered", () => {
    const { container } = render(<SessionInfoPanel view={null} />);
    expect(container.firstChild).toBeNull();
  });
});

describe("RelationsPanel & useRelations", () => {
  it("Given one group fails with a raw machine error while others succeed, When rendered, Then other groups stay visible, raw error text is hidden, and retrying only reloads the failed group", async () => {
    const port = createFakeRelationsPort({
      listTasks: async () => [
        {
          id: "task-uuid-12",
          displayNumber: "12",
          title: "Dark mode",
          stage: "doing",
          otherSessionCount: 1,
        },
      ],
      listSharing: async () => {
        throw new Error("ECONNREFUSED 127.0.0.1:8443");
      },
    });

    render(<RelationsHarness port={port} />);

    expect(
      await screen.findByRole("button", { name: /#12.*Dark mode/ }),
    ).toBeInTheDocument();
    expect(screen.queryByText(/ECONNREFUSED/)).toBeNull();

    const retryBtn = await screen.findByRole("button", { name: /Retry/i });
    const tasksCallsBefore = port.listTasks.mock.calls.length;

    port.listSharing.mockResolvedValueOnce([
      {
        sessionId: "sess-8",
        title: "Safari fix",
        agentName: "Codex",
        status: "running",
      },
    ]);

    await userEvent.setup().click(retryBtn);

    expect(
      await screen.findByRole("button", { name: /Safari fix/ }),
    ).toBeInTheDocument();
    expect(port.listTasks.mock.calls.length).toBe(tasksCallsBefore);
  });

  it("Given port does not support file overlap, When sharing items have overlap data, Then no overlap alert or placeholder appears", async () => {
    const port = createFakeRelationsPort({
      listSharing: async () => [
        {
          sessionId: "sess-8",
          title: "Parallel work",
          agentName: "Codex",
          status: "running",
          overlapFirst: "src/index.ts",
          overlapCount: 2,
        },
      ],
    });

    render(<RelationsHarness port={port} />);

    const row = await screen.findByRole("button", { name: /Parallel work/ });
    expect(row).not.toHaveAttribute("data-alert");
    expect(screen.queryByText(/Also edited/)).toBeNull();
    expect(screen.getByTestId("rel-alert")).toHaveTextContent("false");
  });

  it("Given port supports file overlap, When sharing item has overlapCount > 0, Then overlap alert and warning text appear", async () => {
    const port = createFakeRelationsPort({
      supportsFileOverlap: true,
      listSharing: async () => [
        {
          sessionId: "sess-8",
          title: "Parallel work",
          agentName: "Codex",
          status: "running",
          overlapFirst: "src/index.ts",
          overlapCount: 1,
        },
      ],
    });

    render(<RelationsHarness port={port} />);

    const row = await screen.findByRole("button", { name: /Parallel work/ });
    expect(row).toHaveAttribute("data-alert", "true");
    expect(row).toHaveTextContent("Also edited src/index.ts");
    expect(screen.getByTestId("rel-alert")).toHaveTextContent("true");
  });

  it("Given a dispatched item is marked not saved to account, When rendered and clicked, Then it shows Not saved to account, is disabled for screen readers, and does not open a session", async () => {
    const port = createFakeRelationsPort({
      listDispatchedBy: async () => [
        {
          dispatchId: "d-1",
          title: "Local parent",
          agentName: "Boss",
          method: "agent_call",
          createdAt: Date.now() - 60_000,
          savedToAccount: false,
        },
      ],
      listDispatched: async () => [
        {
          dispatchId: "d-2",
          title: "Local child",
          agentName: "Worker",
          method: "agrctl_send",
          status: "completed",
          durationMs: 12_000,
          savedToAccount: false,
        },
      ],
    });

    render(<RelationsHarness port={port} />);

    const parentRow = await screen.findByRole("button", {
      name: /Local parent/,
    });
    const childRow = await screen.findByRole("button", { name: /Local child/ });

    expect(parentRow).toBeDisabled();
    expect(parentRow).toHaveAttribute("aria-disabled", "true");
    expect(parentRow).toHaveTextContent("Not saved to account");

    expect(childRow).toBeDisabled();
    expect(childRow).toHaveAttribute("aria-disabled", "true");
    expect(childRow).toHaveTextContent("Not saved to account");

    await userEvent.setup().click(parentRow);
    await userEvent.setup().click(childRow);
    expect(port.openSession).not.toHaveBeenCalled();
  });

  it("Given 派发我的带着状态与耗时, When rendered, Then 这一行与「我派发的」一样说出状态与耗时；宿主不给时两样都不出现", async () => {
    const port = createFakeRelationsPort({
      listDispatchedBy: async () => [
        {
          dispatchId: "d-1",
          sessionId: "s-1",
          title: "Parent with status",
          method: "agent_call",
          createdAt: 0,
          status: "completed",
          durationMs: 65_000,
        },
        {
          dispatchId: "d-2",
          sessionId: "s-2",
          title: "Parent without status",
          method: "agent_call",
          createdAt: 0,
        },
      ],
    });

    render(<RelationsHarness port={port} />);

    const row = await screen.findByRole("button", {
      name: /Parent with status/,
    });
    expect(row).toHaveTextContent("1m 05s");
    expect(row.querySelector('[data-state="done"]')).not.toBeNull();

    const bare = screen.getByRole("button", { name: /Parent without status/ });
    expect(bare.querySelector("[data-state]")).toBeNull();
    expect(bare).toHaveTextContent(/^Parent without status[^·]*$/);
  });

  it("Given 新建还没答复, When 连点「新建任务」, Then 只建一个，答复之后还能再建", async () => {
    let settle = () => {};
    const port = createFakeRelationsPort({
      createLinkedTask: vi.fn(
        () => new Promise<void>((resolve) => (settle = resolve)),
      ),
    });
    render(<RelationsHarness port={port} />);

    const user = userEvent.setup();
    const button = await screen.findByRole("button", { name: "New task" });
    await user.dblClick(button);
    expect(port.createLinkedTask).toHaveBeenCalledTimes(1);

    await act(async () => settle());
    await user.click(button);
    expect(port.createLinkedTask).toHaveBeenCalledTimes(2);
  });

  it("Given 已保存的会话还没有标题, When rendered, Then 三组都不说「未保存到账号」且仍可打开", async () => {
    const port = createFakeRelationsPort({
      listDispatchedBy: async () => [
        {
          dispatchId: "d-1",
          sessionId: "s-parent",
          title: "",
          agentName: "Boss",
          method: "agent_call",
          createdAt: 0,
        },
      ],
      listDispatched: async () => [
        {
          dispatchId: "d-2",
          sessionId: "s-child",
          title: "",
          agentName: "Worker",
          method: "agrctl_send",
          status: "running",
        },
      ],
      listSharing: async () => [
        {
          sessionId: "s-same",
          title: "",
          agentName: "Peer",
          status: "running",
        },
      ],
    });

    render(<RelationsHarness port={port} />);

    const user = userEvent.setup();
    for (const name of [/Boss/, /Worker/, /Peer/]) {
      await user.click(await screen.findByRole("button", { name }));
    }
    expect(port.openSession.mock.calls).toEqual([
      ["s-parent"],
      ["s-child"],
      ["s-same"],
    ]);
    expect(screen.queryByText(/Not saved to account/)).toBeNull();
  });

  it("Given a stale response resolves after scopeKey changes, When rendered, Then the stale response is discarded", async () => {
    const first = deferred<RelationLinkedTask[]>();
    const second = deferred<RelationLinkedTask[]>();
    let callCount = 0;
    const port = createFakeRelationsPort({
      listTasks: () => {
        callCount += 1;
        return callCount === 1 ? first.promise : second.promise;
      },
    });

    const { rerender } = render(
      <RelationsHarness port={port} scopeKey="sess-1" />,
    );
    rerender(<RelationsHarness port={port} scopeKey="sess-2" />);

    second.resolve([
      {
        id: "t-2",
        displayNumber: "2",
        title: "New session task",
        stage: "todo",
      },
    ]);
    expect(
      await screen.findByRole("button", { name: /New session task/ }),
    ).toBeInTheDocument();

    first.resolve([
      { id: "t-1", displayNumber: "1", title: "Stale task", stage: "todo" },
    ]);
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: /Stale task/ })).toBeNull();
    });
  });

  it("Given task link/unlink/create actions, When triggered via RelationsPanel, Then port callbacks run with string IDs and errors show localized toast", async () => {
    toastMocks.error.mockReset();
    const port = createFakeRelationsPort({
      listTasks: async () => [
        {
          id: "task-a",
          displayNumber: "12",
          title: "Dark mode",
          stage: "doing",
        },
      ],
      searchTasks: async () => [
        {
          id: "task-a",
          displayNumber: "12",
          title: "Dark mode",
          stage: "doing",
          linked: true,
        },
        {
          id: "task-b",
          displayNumber: "18",
          title: "Contrast",
          stage: "todo",
          linked: false,
        },
      ],
      createLinkedTask: async () => {
        throw new Error("SQLITE_BUSY: database is locked");
      },
    });

    const user = userEvent.setup();
    render(<RelationsHarness port={port} />);

    const taskBtn = await screen.findByRole("button", { name: /#12/ });
    await user.click(taskBtn);
    expect(port.openTask).toHaveBeenCalledWith("task-a");

    await user.click(screen.getByRole("button", { name: "Link task" }));
    const opt = await screen.findByRole("option", { name: /#18/ });
    await user.click(opt);
    await waitFor(() => expect(port.linkTask).toHaveBeenCalledWith("task-b"));

    await user.click(screen.getByRole("button", { name: "New task" }));
    await waitFor(() => expect(toastMocks.error).toHaveBeenCalled());
    const toastArg = toastMocks.error.mock.calls[0]?.[0];
    expect(String(toastArg)).not.toContain("SQLITE_BUSY");
  });
});

describe("RelationsPanel task numbering", () => {
  const consoleId = "01JGD9X4Z8K3N2M5P7Q1R6S0TV";

  it("Given a linked task has no displayNumber, When rendered, Then neither number nor id appears in the row, tooltip, or accessible name", async () => {
    const port = createFakeRelationsPort({
      listTasks: async () => [
        { id: consoleId, title: "Console task", stage: "doing" },
      ],
    });
    render(<RelationsHarness port={port} />);

    const row = await screen.findByRole("button", { name: /Console task/ });
    expect(row).toHaveAttribute("title", "Open task on the board");
    expect(row.textContent).not.toContain("#");
    expect(row.textContent).not.toContain(consoleId);
    expect(row.getAttribute("aria-label") ?? "").not.toContain(consoleId);

    await userEvent.setup().click(row);
    expect(port.openTask).toHaveBeenCalledWith(consoleId);
  });

  it("Given an empty displayNumber, When rendered, Then the row shows no number while a present one still does", async () => {
    const port = createFakeRelationsPort({
      listTasks: async () => [
        {
          id: "task-blank",
          displayNumber: "",
          title: "Blank number",
          stage: "todo",
        },
        {
          id: "task-12",
          displayNumber: "12",
          title: "Numbered task",
          stage: "doing",
        },
      ],
    });
    render(<RelationsHarness port={port} />);

    const blank = await screen.findByRole("button", {
      name: /Blank number/,
    });
    expect(blank).toHaveAttribute("title", "Open task on the board");
    expect(blank.textContent).not.toContain("#");
    expect(blank.textContent).not.toContain("task-blank");

    const numbered = screen.getByRole("button", {
      name: /#12.*Numbered task/,
    });
    expect(numbered).toHaveAttribute("title", "Open task #12 on the board");
  });

  it("Given search results without a displayNumber, When the picker opens, Then options omit the number and id", async () => {
    const port = createFakeRelationsPort({
      searchTasks: async () => [
        {
          id: consoleId,
          title: "Console match",
          stage: "review",
          linked: false,
        },
        {
          id: "task-empty",
          displayNumber: "",
          title: "Blank match",
          stage: "todo",
          linked: false,
        },
      ],
    });
    render(<RelationsHarness port={port} />);
    await screen.findByText("Nothing related yet");
    await userEvent
      .setup()
      .click(screen.getByRole("button", { name: "Link task" }));

    const list = await screen.findByRole("listbox");
    const first = await within(list).findByRole("option", {
      name: /Console match/,
    });
    expect(first.textContent).not.toContain("#");
    expect(first.textContent).not.toContain(consoleId);

    const second = within(list).getByRole("option", { name: /Blank match/ });
    expect(second.textContent).not.toContain("#");
    expect(second.textContent).not.toContain("task-empty");
  });
});
