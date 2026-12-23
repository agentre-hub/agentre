// frontend/src/components/agentre/__tests__/session-index-page.test.tsx
//
// 单一会话索引的**页面级**测试（规格 2026-08-16）。
// 合并自已删除的 chat-page.test.tsx + project-page.test.tsx，两份里对同一行为的重复
// 断言在这里只剩一份。
//
// **这里不重复测的东西**（各自有更窄的家，别再搬回来）：
//   - 行投影（标题退化 / 尾标 / rank 键）      → index-row-model.test.ts
//   - 组装配、agent 排序、按需拉取的 scope      → use-index-groups.test.tsx
//   - 组内行、attention 气泡排序、选中锚点      → use-group-rows.test.tsx
//   - 项目组头六项菜单 / 右键四项 / 运行中高亮  → project-group-header.test.tsx
//   - AxisPicker / FreeGroupHeader / 行首槽位   → session-index-chrome.test.tsx
//   - 气泡去重 / 折叠动画 / 行右键菜单渲染      → packages/agentre-ui/src/session-index/*
//
// 留在这里的是**只有整页装起来才成立**的事：三个轴换出来的列表结构、搜索与 chips 的
// 组合、拖拽只在项目轴开、对话框接线、`?focus=` 深链、命令面板上下文桥接，以及三条
// 规格明写的守卫（无轮询 / 只剩一处 computeAttention / 320px 下 chips 不换行）。
import { readFileSync, readdirSync } from "node:fs";
import { join, relative, resolve } from "node:path";

import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type * as React from "react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  DeleteChatSession: vi.fn(),
  ListChatAgents: vi.fn(),
  ListChatIndexSessions: vi.fn(),
  ListChatSessionsByIDs: vi.fn(),
  MemoryCountOwned: vi.fn(),
  MemoryCountsByOwner: vi.fn(),
  ProjectCreate: vi.fn(),
  ProjectDelete: vi.fn(),
  ProjectDetectGitRepo: vi.fn(),
  ProjectGet: vi.fn(),
  ProjectListTree: vi.fn(),
  ProjectLocationList: vi.fn(),
  ProjectMerge: vi.fn(),
  ProjectMergePreview: vi.fn(),
  ProjectReorder: vi.fn(),
  ProjectSetLocalPath: vi.fn(),
  ProjectUpdate: vi.fn(),
  RemoteDeviceList: vi.fn(),
  RenameChatSession: vi.fn(),
  SelectDirectory: vi.fn(),
  ServerListDevices: vi.fn(),
  SetAgentPinned: vi.fn(),
}));

// 组件（经 use-remote-devices）间接 import wails runtime：per-file mock，
// importActual 后只覆盖用到的两个事件 API，别加全局 alias。
vi.mock("../../../../wailsjs/runtime/runtime", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  EventsOn: vi.fn(() => () => {}),
  EventsOff: vi.fn(),
}));
vi.mock("../../../../wailsjs/go/app/App", () => appMocks);

// dnd-kit 的指针拖拽在 happy-dom 里没有布局可言。沿用合并前项目页的做法：把
// DndContext 换成「记住 onDragEnd 的透明容器」，于是既能直接驱动落点回调，
// 又能用「回调有没有被登记」判断这一档到底挂没挂拖拽上下文。
const dndMocks = vi.hoisted(() => ({
  onDragEnd: null as null | ((event: unknown) => void),
  collisionDetection: undefined as
    | undefined
    | ((args: unknown) => { id: string }[]),
}));

vi.mock("@dnd-kit/core", async (importOriginal) => ({
  // 落点算法是纯函数，用真的：页面给 DndContext 配了哪一个，由用例直接喂矩形去问。
  closestCenter: (await importOriginal<typeof import("@dnd-kit/core")>())
    .closestCenter,
  rectIntersection: (await importOriginal<typeof import("@dnd-kit/core")>())
    .rectIntersection,
  DndContext: ({
    children,
    onDragEnd,
    collisionDetection,
  }: {
    children: React.ReactNode;
    onDragEnd: (event: unknown) => void;
    collisionDetection?: (args: unknown) => { id: string }[];
  }) => {
    dndMocks.onDragEnd = onDragEnd;
    dndMocks.collisionDetection = collisionDetection;
    return children;
  },
  KeyboardSensor: vi.fn(),
  PointerSensor: vi.fn(),
  useSensor: vi.fn(() => ({})),
  useSensors: vi.fn(() => []),
}));
import { rectIntersection } from "@dnd-kit/core";
vi.mock("@dnd-kit/sortable", () => ({
  SortableContext: ({ children }: { children: React.ReactNode }) => children,
  sortableKeyboardCoordinates: vi.fn(),
  useSortable: vi.fn(() => ({
    attributes: {},
    isDragging: false,
    listeners: {},
    setActivatorNodeRef: vi.fn(),
    setNodeRef: vi.fn(),
    transform: null,
    transition: undefined,
  })),
  verticalListSortingStrategy: {},
}));

import { __resetProjectTreeForTesting } from "@/hooks/use-project-tree";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useCommandPaletteStore } from "@/stores/command-palette-store";
import { useNewAgentIntentStore } from "@/stores/new-agent-intent-store";
import { useNewChatContextStore } from "@/stores/new-chat-context-store";
import { useSessionIndexFilterStore } from "@/stores/session-index-filter-store";
import { useSessionIndexStore } from "@/stores/session-index-store";
import {
  requestLocateSession,
  useSessionLocateStore,
} from "@/stores/session-locate-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import { useSidebarAxisStore } from "@/stores/sidebar-axis-store";
import { reloadSidebarSources } from "@/stores/sidebar-reload";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

import { SessionIndexPage } from "../session-index/index-page";
import { presetForKey } from "@agentre-hub/agentre-ui";
import type { app } from "../../../../wailsjs/go/models";

// ── 种子与渲染 ──────────────────────────────────────────────────────────────

type SeedSession = {
  id: number;
  title: string;
  agentId?: number;
  projectId?: number;
  execDeviceId?: number;
  status?: string;
  needsAttention?: boolean;
  bgRunning?: boolean;
  lastMessageAt?: number;
  lastReadAt?: number;
};

type SeedAgent = {
  id: number;
  name: string;
  avatarColor?: string;
  avatarIcon?: string;
  avatarDataUrl?: string;
  chattable?: boolean;
  blockReason?: string;
  pinned?: boolean;
  sessions?: SeedSession[];
  attentionSessions?: SeedSession[];
};

/**
 * ListChatIndexSessions 的假后端：一份会话表，按 scope 切视图，与真实实现同一口径
 * （recent = 全部按活动倒序，free = project_id 0，project / agent / machine = 该维），
 * 这样「哪个轴看得到哪条」是被真的分出来的，而不是喂给测试的。
 *
 * **分页与关键词也照做**：早先这个 fake 无视 limit 一次吐回全部会话，于是
 * 「搜索只在首屏那一页上做匹配」这个 bug 在测试里根本显不出来 —— 屏幕上本来就
 * 摆着全部会话。
 *
 * 关键词命中三个字段（会话标题 / agent 名 / 项目名），与 repo 的 SessionIndexFilter
 * 同一口径；名字两维由 seedAgents / seedTree 那两份种子解析。
 */
function seedIndexSessions(sessions: SeedSession[]) {
  const byActivity = [...sessions].sort(
    (a, b) => (b.lastMessageAt ?? 0) - (a.lastMessageAt ?? 0),
  );
  appMocks.ListChatSessionsByIDs.mockImplementation(
    async (req: { ids: number[] }) => {
      const wanted = new Set(req.ids ?? []);
      return {
        sessions: byActivity
          .filter((s) => wanted.has(s.id))
          .map((s) => ({
            bgRunning: false,
            execDeviceId: 0,
            lastMessageAt: 0,
            lastReadAt: 0,
            needsAttention: false,
            projectId: 0,
            status: "idle",
            ...s,
          })),
      };
    },
  );
  appMocks.ListChatIndexSessions.mockImplementation(
    async (req: {
      scope: string;
      projectId: number;
      deviceId: number;
      agentId: number;
      keyword: string;
      offset: number;
      limit: number;
    }) => {
      const inScope = byActivity.filter((s) => {
        if (req.scope === "recent") return true;
        if (req.scope === "free") return (s.projectId ?? 0) === 0;
        if (req.scope === "agent") return s.agentId === req.agentId;
        if (req.scope === "machine")
          return (s.execDeviceId ?? 0) === req.deviceId;
        return (s.projectId ?? 0) === req.projectId;
      });
      const kw = (req.keyword ?? "").toLowerCase();
      const matched = kw
        ? inScope.filter((s) =>
            [
              s.title,
              seededAgentName(s.agentId),
              seededProjectName(s.projectId ?? 0),
            ]
              .join("\n")
              .toLowerCase()
              .includes(kw),
          )
        : inScope;
      const offset = req.offset ?? 0;
      const limit = req.limit ?? 20;
      const rows = matched.slice(offset, offset + limit);
      return {
        sessions: rows.map((s) => ({
          bgRunning: false,
          execDeviceId: 0,
          lastMessageAt: 0,
          lastReadAt: 0,
          needsAttention: false,
          projectId: 0,
          status: "idle",
          ...s,
        })),
        total: matched.length,
        hasMore: offset + rows.length < matched.length,
      };
    },
  );
}

// 名字两维在真实实现里由 SQL 的 LEFT JOIN 取回；这里从同一批种子里读。
let seededAgentNames = new Map<number, string>();
let seededProjectNames = new Map<number, string>();
function seededAgentName(agentID: number | undefined): string {
  return seededAgentNames.get(agentID ?? 0) ?? "";
}
function seededProjectName(projectID: number): string {
  return seededProjectNames.get(projectID) ?? "";
}

function toChatSessionLite(s: SeedSession) {
  return {
    lastMessageAt: 0,
    lastReadAt: 0,
    needsAttention: false,
    projectId: 0,
    status: "idle",
    ...s,
  };
}

function seedAgents(agents: SeedAgent[]) {
  seededAgentNames = new Map(agents.map((a) => [a.id, a.name]));
  appMocks.ListChatAgents.mockResolvedValue({
    agents: agents.map((a) => ({
      activeCount: 0,
      avatarColor: "agent-1",
      backendType: "builtin",
      blockReason: "",
      chattable: true,
      pinned: false,
      recentCount: a.sessions?.length ?? 0,
      totalSessions: a.sessions?.length ?? 0,
      ...a,
      sessions: (a.sessions ?? []).map(toChatSessionLite),
      attentionSessions: (a.attentionSessions ?? []).map(toChatSessionLite),
    })),
  });
}

function projectNode(
  project: { id: number; name: string } & Partial<app.ProjectItem>,
  children: app.ProjectTreeNode[] = [],
): app.ProjectTreeNode {
  return {
    project: {
      color: "agent-1",
      icon: "folder",
      localPathMissing: false,
      parentID: 0,
      path: `/tmp/${project.name}`,
      ...project,
    },
    children,
  } as unknown as app.ProjectTreeNode;
}

function seedTree(nodes: app.ProjectTreeNode[]) {
  seededProjectNames = new Map();
  const walk = (node: app.ProjectTreeNode) => {
    const p = node.project;
    if (p) seededProjectNames.set(p.id, p.name);
    (node.children ?? []).forEach(walk);
  };
  nodes.forEach(walk);
  appMocks.ProjectListTree.mockResolvedValue(nodes);
}

/** 组默认折叠（项目组尤其）；行要可见就得先把展开偏好写进 localStorage。 */
function expandGroups(...keys: string[]) {
  for (const key of keys) {
    localStorage.setItem(`agentre.agentExpanded.${key}`, "1");
  }
}

function selectSessionTab(sessionId: number) {
  const tab = {
    id: `seed-${sessionId}`,
    meta: { kind: "session" as const, sessionId },
    isPreview: false,
    isPinned: false,
    pinAt: 0,
    openedAt: 0,
  };
  useChatTabsStore.setState({ tabs: [tab], activeTabId: tab.id });
}

function LocationProbe() {
  const location = useLocation();
  return (
    <>
      <output data-testid="location">{location.pathname}</output>
      <output data-testid="location-search">{location.search}</output>
    </>
  );
}

function renderIndex(path = "/chat") {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <LocationProbe />
      <SessionIndexPage />
    </MemoryRouter>,
  );
}

// Radix 菜单在 happy-dom 中需要关闭 pointerEvents 检查。
function setupUser() {
  return userEvent.setup({ pointerEventsCheck: 0 });
}

/** 会话行的可访问名里混着状态与尾标，用标题子串定位就够稳。 */
function sessionRow(title: string) {
  return screen.getByRole("button", { name: new RegExp(title) });
}

function querySessionRow(title: string) {
  return screen.queryByRole("button", { name: new RegExp(title) });
}

function resetAll() {
  vi.clearAllMocks();
  dndMocks.onDragEnd = null;
  dndMocks.collisionDetection = undefined;
  localStorage.clear();
  __resetProjectTreeForTesting();
  // axis 是模块级 store，清 localStorage 并不会把它拨回默认 —— 不重置的话上一条
  // 用例点过的轴会一路漏给后面所有用例。
  useSidebarAxisStore.getState().__reset();
  useSessionIndexFilterStore.getState().__reset();
  useSessionLocateStore.getState().__reset();
  useToolWindowLayout.setState({ sessionListCollapsed: false });
  useChatAgentsStore.getState().__reset();
  useSessionIndexStore.getState().__reset();
  useSessionMetaStore.getState().__reset();
  useSessionStatusStore.getState().__reset();
  useSessionReadStore.setState({ overrides: new Map() });
  useChatTabsStore.setState({ tabs: [], activeTabId: null });
  useCommandPaletteStore.setState({ open: false, initialQuery: "" });
  useNewChatContextStore.getState().clear();
  useNewAgentIntentStore.getState().consume();

  seedTree([]);
  seedAgents([]);
  seedIndexSessions([]);
  appMocks.ProjectGet.mockResolvedValue({
    project: null,
    directMembers: [],
    inheritedMembers: [],
  });
  appMocks.ProjectLocationList.mockResolvedValue([]);
  appMocks.MemoryCountOwned.mockResolvedValue(0);
  appMocks.MemoryCountsByOwner.mockResolvedValue([]);
  appMocks.RemoteDeviceList.mockResolvedValue([]);
  appMocks.ServerListDevices.mockResolvedValue([]);
  appMocks.ProjectReorder.mockResolvedValue(undefined);
  appMocks.SetAgentPinned.mockResolvedValue({ id: 0, pinned: false });
  appMocks.RenameChatSession.mockResolvedValue({});
  appMocks.DeleteChatSession.mockResolvedValue({});
}

beforeEach(resetAll);
afterEach(() => {
  localStorage.clear();
});

// ── 三个轴 ──────────────────────────────────────────────────────────────────

describe("SessionIndexPage grouping axes", () => {
  const tree = [
    projectNode({ id: 1, name: "Agentre" }, [
      projectNode({ id: 2, name: "backend", parentID: 1 }),
    ]),
  ];
  const sessions: SeedSession[] = [
    {
      id: 11,
      title: "Root work",
      agentId: 7,
      projectId: 1,
      lastMessageAt: 3000,
      lastReadAt: 3000,
    },
    {
      id: 22,
      title: "Backend work",
      agentId: 7,
      projectId: 2,
      lastMessageAt: 2000,
      lastReadAt: 2000,
    },
    {
      id: 33,
      title: "Quick question",
      agentId: 8,
      projectId: 0,
      lastMessageAt: 1000,
      lastReadAt: 1000,
    },
  ];

  beforeEach(() => {
    seedTree(tree);
    seedIndexSessions(sessions);
    seedAgents([
      { id: 7, name: "Eng", sessions: sessions.slice(0, 2) },
      { id: 8, name: "Designer", sessions: sessions.slice(2) },
    ]);
  });

  it("Given the project axis, When the index mounts, Then the tree becomes the groups, each project keeps its own sessions and 随手对话 sits last", async () => {
    expandGroups("project:1", "project:2", "free");
    renderIndex();

    expect(await screen.findByText("Agentre")).toBeInTheDocument();
    await screen.findByRole("button", { name: /Root work/ });

    // 组头顺序 = 深度优先的项目树，末尾常驻「随手对话」（决策 6）。
    const headers = screen
      .getAllByText(/^(Agentre|backend|Quick chats)$/)
      .map((el) => el.textContent);
    expect(headers).toEqual(["Agentre", "backend", "Quick chats"]);

    // 每条会话只落在自己项目的组里 —— 自由会话不混进项目组。
    expect(sessionRow("Backend work")).toBeInTheDocument();
    expect(sessionRow("Quick question")).toBeInTheDocument();
  });

  it("Given an Agent with a preset avatar, When the project axis renders, Then its session row shows the preset image", async () => {
    seedAgents([
      {
        id: 7,
        name: "Eng",
        avatarIcon: "preset:agent-assistant",
        sessions: sessions.slice(0, 2),
      },
    ]);
    expandGroups("project:1");
    renderIndex();

    await screen.findByRole("button", { name: /Root work/ });
    expect(
      document
        .querySelector("[data-testid='row-leading-slot'] img")
        ?.getAttribute("src"),
    ).toBe(presetForKey("preset:agent-assistant")?.src);
  });

  it("Given the project axis, When the picker switches to Agent, Then the list regroups by agent and the project chrome disappears", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByText("Agentre");

    await user.click(screen.getByTestId("axis-picker"));
    await user.click(await screen.findByTestId("axis-option-agent"));

    expect(await screen.findByText("Eng")).toBeInTheDocument();
    expect(screen.getByText("Designer")).toBeInTheDocument();
    expect(screen.queryByText("Agentre")).toBeNull();
    expect(screen.queryByTestId("free-group-header")).toBeNull();
  });

  it("Given an axis was chosen, When the index is mounted again, Then it comes back on that axis instead of the default", async () => {
    const user = setupUser();
    const first = renderIndex();
    await screen.findByText("Agentre");

    await user.click(screen.getByTestId("axis-picker"));
    await user.click(await screen.findByTestId("axis-option-agent"));
    await screen.findByText("Eng");
    expect(localStorage.getItem("agentre.sidebarAxis")).toBe("agent");

    first.unmount();
    renderIndex();

    expect(await screen.findByTestId("axis-picker")).toHaveAttribute(
      "data-axis",
      "agent",
    );
    expect(screen.queryByText("Agentre")).toBeNull();
  });

  it("Given the time axis, When the index renders, Then it is one flat list with no group header and each row carries both dimensions", async () => {
    useSidebarAxisStore.getState().setAxis("time");
    renderIndex();

    const row = await screen.findByRole("button", { name: /Root work/ });

    // 没有组头可点，两维只能落在行的第二行（决策 5）。
    expect(screen.queryByTestId("project-group-header")).toBeNull();
    expect(screen.queryByTestId("free-group-header")).toBeNull();
    expect(row).toHaveTextContent("Eng");
    expect(row).toHaveTextContent("Agentre");
    // 自由会话报的是「随手对话」——它有去处，只是那个去处不是项目（决策 7）。
    expect(sessionRow("Quick question")).toHaveTextContent("Designer");
    expect(sessionRow("Quick question")).toHaveTextContent("Quick chats");
  });
});

// ── 项目树的呈现（页面把 depth / 全局路径缺失态喂给组头） ─────────────────────

describe("SessionIndexPage project tree rendering", () => {
  it("Given nested projects, When they render, Then depth reaches the header: the root stays sans and the sub-project is the mono section label", async () => {
    seedTree([
      projectNode({ id: 1, name: "Agentre" }, [
        projectNode({ id: 2, name: "backend", parentID: 1 }),
      ]),
    ]);
    renderIndex();

    const root = await screen.findByText("Agentre");
    const sub = screen.getByText("backend");

    expect(root.className).not.toMatch(/font-mono/);
    expect(root.className).not.toMatch(/uppercase/);
    expect(sub.className).toMatch(/font-mono/);
    // 名字是用户起的，靠字体与字号分层，不改写大小写。
    expect(sub.className).not.toMatch(/uppercase/);
  });

  it("Given only some projects miss a local path, When the tree renders, Then just that row is badged and no name is greyed", async () => {
    seedTree([
      projectNode({ id: 1, name: "agentre" }),
      projectNode({
        id: 2,
        name: "agentre-hub",
        path: "",
        localPathMissing: true,
      }),
    ]);
    renderIndex();

    const missing = await screen.findByText("agentre-hub");
    // 角标现在是包里那枚**可点**的（规格 C 段）：不可点的话它只是个坏消息。
    expect(
      await screen.findByTestId("project-unconfigured-2"),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("project-unconfigured-1")).toBeNull();
    expect(missing.className).not.toContain("text-muted-foreground");
    expect(screen.getByText("agentre").className).not.toContain(
      "text-muted-foreground",
    );
  });

  it("Given every project misses a local path, When the tree renders, Then per-row badges give way to greyed names", async () => {
    seedTree([
      projectNode({ id: 1, name: "agentre", path: "", localPathMissing: true }),
      projectNode({
        id: 2,
        name: "agentre-hub",
        path: "",
        localPathMissing: true,
      }),
    ]);
    renderIndex();

    await screen.findByText("agentre-hub");
    expect(screen.queryByTestId("project-unconfigured-1")).toBeNull();
    expect(screen.queryByTestId("project-unconfigured-2")).toBeNull();
    expect(screen.getByText("agentre").className).toContain(
      "text-muted-foreground",
    );
    expect(screen.getByText("agentre-hub").className).toContain(
      "text-muted-foreground",
    );
  });

  it("Given a persisted sidebar width, When the index mounts, Then it reads the single merged key (decision 8)", async () => {
    localStorage.setItem("agentre.sidebarWidth.chat", "420");
    const { container } = renderIndex();

    const sidebar = await screen.findByRole("complementary", {
      name: "Session index",
    });
    expect(sidebar).toHaveStyle({ width: "420px" });
    // 侧栏就是 outlet 的根，右栏才能紧挨着它。
    expect(sidebar.parentElement).toBe(container);
  });
});

// ── 搜索与筛选 chips ────────────────────────────────────────────────────────

describe("SessionIndexPage compact group list", () => {
  it("Given the project axis, When the tree renders, Then every top-level group shares one compact list container instead of repeating the control area's spacing", async () => {
    seedTree([
      projectNode({ id: 1, name: "Agentre" }),
      projectNode({ id: 2, name: "Web" }),
    ]);
    const { container } = renderIndex();

    const list = await waitFor(() => {
      const el = container.querySelector<HTMLElement>(
        '[data-slot="session-group-list"]',
      );
      expect(el).not.toBeNull();
      return el!;
    });

    const project = (await screen.findByText("Agentre")).closest("article");
    const free = screen.getByText("Quick chats").closest("article");
    expect(list.contains(project)).toBe(true);
    expect(list.contains(free)).toBe(true);
    // 紧凑 = 容器不再叠加一层纵向间距；项目树、拖拽与组折叠都不受它接管。
    expect(list.className).not.toMatch(/(^|\s)gap-/);
    expect(list.className).not.toMatch(/space-y-/);
    expect(screen.getByText("Agentre")).toBeTruthy();
  });
});

describe("SessionIndexPage search and filter chips", () => {
  const sessions: SeedSession[] = [
    {
      id: 4,
      title: "Running one",
      agentId: 7,
      projectId: 1,
      status: "running",
      lastMessageAt: 3000,
      lastReadAt: 3000,
    },
    {
      id: 5,
      title: "Background done",
      agentId: 7,
      projectId: 1,
      lastMessageAt: 2000,
      lastReadAt: 0,
    },
    {
      id: 6,
      title: "Visual pass",
      agentId: 8,
      projectId: 1,
      lastMessageAt: 1000,
      lastReadAt: 1000,
    },
  ];

  beforeEach(() => {
    expandGroups("project:1", "free");
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(sessions);
    seedAgents([
      { id: 7, name: "Eng", sessions: sessions.slice(0, 2) },
      { id: 8, name: "Designer", sessions: sessions.slice(2) },
    ]);
  });

  // 这条是这次修复的回归用例。搜索此前只在**前端已加载的那一页**上做子串匹配，
  // 而每个项目组首屏只展开 GROUP_PAGE_SIZE 条 —— 于是库里更早的会话无论怎么搜都
  // 出不来（真实数据里 17 条标题含 happy 的会话，只有最近的一两条搜得到）。
  it("Given a matching session below the first page window, When it is searched, Then it is found rather than being invisible to the search box", async () => {
    const many: SeedSession[] = Array.from({ length: 8 }, (_, i) => ({
      id: 100 + i,
      title: i === 7 ? "看看 happy 是怎么实现中继的" : `filler ${i}`,
      agentId: 7,
      projectId: 1,
      lastMessageAt: 8000 - i * 100,
    }));
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(many);
    seedAgents([{ id: 7, name: "Eng", sessions: many.slice(0, 5) }]);

    const user = setupUser();
    renderIndex();
    await screen.findByRole("button", { name: /filler 0/ });
    // 首屏那一页里根本没有它 —— 这正是搜索必须走取数的理由。
    expect(querySessionRow("happy")).toBeNull();

    await user.type(
      screen.getByLabelText("Search sessions, projects or agents"),
      "happy",
    );

    expect(
      await screen.findByRole("button", { name: /happy/ }),
    ).toBeInTheDocument();
    expect(querySessionRow("filler 0")).toBeNull();
  });

  it("Given a query matching one session title, When it is typed, Then only that row survives and clearing brings the rest back", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByRole("button", { name: /Visual pass/ });

    await user.type(
      screen.getByLabelText("Search sessions, projects or agents"),
      "Visual",
    );

    // 搜索是一次取数（去抖 + RPC），不再是敲下去当帧就算完的前端过滤。
    // 同步点是**目标行出现**：去抖后 scope 先换掉、旧页整组清空，新页还在路上，
    // 只等旧行消失会在目标页提交之前读到空列表。两件事在同一个等待里判定。
    await waitFor(() => {
      expect(sessionRow("Visual pass")).toBeInTheDocument();
      expect(querySessionRow("Running one")).toBeNull();
    });

    await user.click(screen.getByRole("button", { name: "Clear search" }));
    expect(
      await screen.findByRole("button", { name: /Running one/ }),
    ).toBeInTheDocument();
  });

  it("Given a query matching an agent name, When it is typed, Then every session of that agent stays (decision 8 searches all three)", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByRole("button", { name: /Visual pass/ });

    await user.type(
      screen.getByLabelText("Search sessions, projects or agents"),
      "designer",
    );

    // 同步点与上面那条搜索用例同一个：去抖后旧页先清空、新页还在路上，只等旧行消失
    // 会在目标页提交之前读到空列表（CI 忙时这条曾以 364ms 红过一次）。
    await waitFor(() => {
      expect(sessionRow("Visual pass")).toBeInTheDocument();
      expect(querySessionRow("Running one")).toBeNull();
    });
    expect(querySessionRow("Background done")).toBeNull();
  });

  // 「查看全部 N」此前在搜索时被一并藏掉，理由是「翻页拿回来的是未过滤的下一页」。
  // 关键词进了取数之后这条理由不成立了：下一页同样是命中项，N 也是命中总数 ——
  // 继续藏着等于把首屏之外的命中锁死。
  it("Given a search with more hits than fit the first page, When the group renders, Then 「查看全部」 still reaches them", async () => {
    const many: SeedSession[] = Array.from({ length: 60 }, (_, i) => ({
      id: 200 + i,
      title: `happy ${i}`,
      agentId: 7,
      projectId: 1,
      lastMessageAt: 9000 - i,
    }));
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(many);
    seedAgents([{ id: 7, name: "Eng", sessions: many.slice(0, 5) }]);

    const user = setupUser();
    renderIndex();
    await screen.findByRole("button", { name: /happy 0/ });

    await user.type(
      screen.getByLabelText("Search sessions, projects or agents"),
      "happy",
    );

    // 60 条命中、首屏 SEARCH_PAGE_SIZE 条，入口写的是命中总数而不是项目总数。
    expect(await screen.findByText("View all 60 sessions")).toBeInTheDocument();
  });

  // 机器组的「查看全部 N」此前落进了 project 那一支，projectId 被填成 deviceID ——
  // 本机的 0 会被服务端当成漏传拒掉，那一组的弹层根本打不开。
  it("Given the machine axis, When 「查看全部」 opens, Then it queries that machine rather than a project", async () => {
    const many: SeedSession[] = Array.from({ length: 8 }, (_, i) => ({
      id: 300 + i,
      title: `on this box ${i}`,
      agentId: 7,
      projectId: 1,
      lastMessageAt: 9000 - i,
    }));
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(many);
    seedAgents([{ id: 7, name: "Eng", sessions: many.slice(0, 5) }]);
    expandGroups("machine:0");
    useSidebarAxisStore.getState().setAxis("machine");

    const user = setupUser();
    renderIndex();
    const viewAll = await screen.findByText("View all 8 sessions");
    // 组自己的首屏取数也命中 machine/0；清掉之后剩下的就只有弹层那一次。
    appMocks.ListChatIndexSessions.mockClear();

    await user.click(viewAll);

    await waitFor(() =>
      expect(appMocks.ListChatIndexSessions).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: "machine",
          deviceId: 0,
          projectId: 0,
        }),
      ),
    );
  });

  // 弹层的组头此前只认 agent / free / 项目三档，机器组落进项目那一支：deviceID 被
  // 当成项目 id 去查名字 —— 本机（0）查不到就成了空标题，恰好撞上某个项目 id 的
  // 机器则顶着那个项目的名字。
  it("Given the machine axis, When 「查看全部」 opens, Then the popover header names that machine", async () => {
    const many: SeedSession[] = Array.from({ length: 8 }, (_, i) => ({
      id: 400 + i,
      title: `on this box ${i}`,
      agentId: 7,
      projectId: 1,
      lastMessageAt: 9000 - i,
    }));
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(many);
    seedAgents([{ id: 7, name: "Eng", sessions: many.slice(0, 5) }]);
    expandGroups("machine:0");
    useSidebarAxisStore.getState().setAxis("machine");

    const user = setupUser();
    renderIndex();
    await user.click(await screen.findByText("View all 8 sessions"));

    const popover = await screen.findByRole("dialog");
    expect(within(popover).getByText("This machine")).toBeInTheDocument();
  });

  it("Given mixed statuses, When Running then Unread then All are picked, Then the rows narrow to that class and come back", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByRole("button", { name: /Visual pass/ });

    await user.click(screen.getByTestId("filter-chip-running"));
    expect(sessionRow("Running one")).toBeInTheDocument();
    expect(querySessionRow("Visual pass")).toBeNull();

    await user.click(screen.getByTestId("filter-chip-unread"));
    expect(sessionRow("Background done")).toBeInTheDocument();
    expect(querySessionRow("Running one")).toBeNull();

    await user.click(screen.getByTestId("filter-chip-all"));
    expect(sessionRow("Running one")).toBeInTheDocument();
    expect(sessionRow("Visual pass")).toBeInTheDocument();
  });

  it("Given unread sessions exist, When the chips render, Then the unread chip carries their count", async () => {
    renderIndex();
    await screen.findByRole("button", { name: /Background done/ });

    expect(screen.getByTestId("filter-chip-unread")).toHaveTextContent(
      /Unread\s*1/,
    );
    expect(
      screen.getByRole("group", { name: "Filter sessions" }),
    ).toContainElement(screen.getByTestId("filter-chip-all"));
  });

  it("Given a running filter and a search whose only hit is idle, When the index is empty, Then the shared filter reason wins and its restore port reveals the matching row", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByRole("button", { name: /Visual pass/ });

    await user.click(screen.getByTestId("filter-chip-running"));
    await user.type(
      screen.getByLabelText("Search sessions, projects or agents"),
      "Visual",
    );

    expect(await screen.findByText("No running sessions")).toBeInTheDocument();
    expect(screen.getByText("Agentre")).toBeInTheDocument();
    expect(screen.getByText("Quick chats")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "View all sessions" }));
    expect(
      await screen.findByRole("button", { name: /Visual pass/ }),
    ).toBeInTheDocument();
  });

  it("Given a search with no matches, When the shared empty-state action clears it, Then the host query and rows recover", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByRole("button", { name: /Visual pass/ });

    await user.type(
      screen.getByLabelText("Search sessions, projects or agents"),
      "missing",
    );

    const empty = await waitFor(() => {
      const element = document.querySelector<HTMLElement>(
        '[data-slot="session-index-empty"]',
      );
      expect(element).not.toBeNull();
      return element!;
    });
    expect(within(empty).getByRole("status")).toHaveAccessibleName(
      "No matching sessions",
    );

    await user.click(
      within(empty).getByRole("button", { name: "Clear search" }),
    );
    expect(
      await screen.findByRole("button", { name: /Visual pass/ }),
    ).toBeInTheDocument();
  });

  it("Given a status chip and a query together, When both are active, Then only rows satisfying both survive", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByRole("button", { name: /Visual pass/ });

    await user.click(screen.getByTestId("filter-chip-running"));
    await user.type(
      screen.getByLabelText("Search sessions, projects or agents"),
      "Visual",
    );

    // Visual pass 命中搜索但不是 running；Running one 是 running 但不命中搜索。
    await waitFor(() => expect(querySessionRow("Running one")).toBeNull());
    expect(querySessionRow("Visual pass")).toBeNull();
  });

  it("Given the 320px sidebar, When the filter row renders, Then the picker and three chips share one non-wrapping line (decision 3)", async () => {
    renderIndex();

    const group = await screen.findByRole("group", {
      name: "Filter sessions",
    });
    const row = group.parentElement!;
    // happy-dom 不做布局，所以守的是「能不能换行」这两个结构事实：外层仍只有
    // 轴选择器与共享 chip 组，组内固定三档，任一层都不允许折行。
    expect(row.className).not.toMatch(/flex-wrap/);
    expect(group.className).not.toMatch(/flex-wrap/);
    expect(row).toContainElement(screen.getByTestId("axis-picker"));
    expect(row).toContainElement(group);
    expect(group).toContainElement(screen.getByTestId("filter-chip-running"));
    expect(group).toContainElement(screen.getByTestId("filter-chip-unread"));
    expect(row.childElementCount).toBe(2);
    expect(group.childElementCount).toBe(3);
  });
});

// ── 页面级空态判据 ──────────────────────────────────────────────────────────

describe("SessionIndexPage empty-state ownership", () => {
  it("Given an account with no projects or sessions, When the project axis renders, Then the page-level true empty replaces the permanent Quick chats group", async () => {
    renderIndex();

    expect(
      await screen.findByRole("status", { name: "No conversations yet" }),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("free-group-header")).toBeNull();
  });

  it("Given a known empty project, When the project axis renders, Then its project and Quick chats context remain instead of claiming the whole account is empty", async () => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    renderIndex();

    expect(await screen.findByText("Agentre")).toBeInTheDocument();
    expect(screen.getByText("Quick chats")).toBeInTheDocument();
    expect(
      screen.queryByRole("status", { name: "No conversations yet" }),
    ).toBeNull();
  });

  it("Given a known empty Agent, When the Agent axis renders, Then its group remains available for starting a conversation", async () => {
    useSidebarAxisStore.getState().setAxis("agent");
    seedAgents([{ id: 7, name: "Eng" }]);
    renderIndex();

    expect(await screen.findByText("Eng")).toBeInTheDocument();
    expect(
      screen.queryByRole("status", { name: "No conversations yet" }),
    ).toBeNull();
  });

  it("Given the known local machine has no sessions, When the machine axis renders, Then its group remains instead of a page-level true empty", async () => {
    useSidebarAxisStore.getState().setAxis("machine");
    renderIndex();

    expect(await screen.findByText("This machine")).toBeInTheDocument();
    expect(
      screen.queryByRole("status", { name: "No conversations yet" }),
    ).toBeNull();
  });

  it("Given the time axis has no rows and no known groups, When it renders, Then it uses the page-level true empty", async () => {
    useSidebarAxisStore.getState().setAxis("time");
    renderIndex();

    expect(
      await screen.findByRole("status", { name: "No conversations yet" }),
    ).toBeInTheDocument();
  });
});

// ── 拖拽排序（决策 9：只在项目轴，且筛选生效时禁用） ─────────────────────────

describe("SessionIndexPage drag reorder", () => {
  beforeEach(() => {
    seedTree([
      projectNode({ id: 1, name: "Alpha" }),
      projectNode({ id: 2, name: "Beta" }),
      projectNode({ id: 3, name: "Gamma" }, [
        projectNode({ id: 4, name: "Child A", parentID: 3 }),
        projectNode({ id: 5, name: "Child B", parentID: 3 }),
      ]),
    ]);
  });

  it("Given root projects, When one is dropped before another, Then the new root order is persisted", async () => {
    renderIndex();
    await screen.findByText("Gamma");

    dndMocks.onDragEnd?.({
      active: { id: "project-3" },
      over: { id: "project-1" },
    });

    await waitFor(() => {
      expect(appMocks.ProjectReorder).toHaveBeenCalledWith({
        parentID: 0,
        orderedIDs: [3, 1, 2],
      });
    });
  });

  it("Given sub-projects, When one is dropped before its sibling, Then the order is persisted under their parent", async () => {
    renderIndex();
    await screen.findByText("Child B");

    dndMocks.onDragEnd?.({
      active: { id: "project-5" },
      over: { id: "project-4" },
    });

    await waitFor(() => {
      expect(appMocks.ProjectReorder).toHaveBeenCalledWith({
        parentID: 3,
        orderedIDs: [5, 4],
      });
    });
  });

  /**
   * 每个项目组把**整组**（组头 + 会话 + 子项目）登记成落点，子项目又各自登记一遍。
   * 把一个根项目往下拖时，它的矩形落进下一个根项目的范围里，同时正好压在那个根
   * 项目的子项目上 —— 默认算法挑重叠比例最高的，于是落点成了那个子项目，跨了层，
   * 被 `handleDragEnd` 悄悄丢掉：拖了一下，松手弹回，什么都没发生。真机上按
   * 空格 / ↓ / 空格复现过：`moved over droppable area project-3`。
   */
  it("Given a root project dragged onto a sibling that has an expanded subproject, When the drop target is resolved, Then it is the sibling, never the subproject underneath", async () => {
    renderIndex();
    await screen.findByText("Gamma");

    const rect = (top: number, height: number) => ({
      top,
      left: 64,
      width: 303,
      height,
      bottom: top + height,
      right: 367,
    });
    const droppable = (id: string, level: string) => ({
      id,
      disabled: false,
      data: { current: { sortable: { containerId: level } } },
    });
    // 根层 project-1 / project-2；project-3 是 project-2 展开着的子项目。
    const args = {
      active: { id: "project-1", data: droppable("project-1", "root").data },
      // 被拖的那一个此刻正好盖在子项目上。
      collisionRect: rect(252, 63),
      droppableRects: new Map([
        ["project-1", rect(144, 71)],
        ["project-2", rect(215, 100)],
        ["project-3", rect(252, 63)],
      ]),
      droppableContainers: [
        droppable("project-1", "root"),
        droppable("project-2", "root"),
        droppable("project-3", "nested"),
      ],
      pointerCoordinates: null,
    };

    const detect = dndMocks.collisionDetection ?? rectIntersection;
    expect((detect as (a: unknown) => { id: string }[])(args)[0]?.id).toBe(
      "project-2",
    );
  });

  it("Given a search is active, When a drop lands, Then nothing is persisted — order has no meaning in a filtered list", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByText("Gamma");

    await user.type(
      screen.getByLabelText("Search sessions, projects or agents"),
      "Al",
    );
    dndMocks.onDragEnd?.({
      active: { id: "project-2" },
      over: { id: "project-1" },
    });

    expect(appMocks.ProjectReorder).not.toHaveBeenCalled();
  });

  it("Given the agent axis, When the list renders, Then there is no drag context at all (decision 9)", async () => {
    useSidebarAxisStore.getState().setAxis("agent");
    seedAgents([{ id: 7, name: "Eng" }]);
    renderIndex();

    await screen.findByText("Eng");
    expect(dndMocks.onDragEnd).toBeNull();
  });
});

// ── 项目组头挂出来的对话框 / 副作用 ─────────────────────────────────────────

describe("SessionIndexPage project group actions", () => {
  beforeEach(() => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    appMocks.ProjectGet.mockResolvedValue({
      project: {
        color: "agent-1",
        description: "",
        icon: "folder",
        id: 1,
        name: "Agentre",
        parentID: 0,
        path: "/tmp/Agentre",
      },
      directMembers: [],
      inheritedMembers: [],
    });
  });

  async function openMore(user: ReturnType<typeof userEvent.setup>) {
    await user.click(
      await screen.findByRole("button", { name: "More actions for Agentre" }),
    );
  }

  it("Given the ⋮ menu, When Settings is picked, Then that project's settings dialog opens", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByText("Agentre");

    await openMore(user);
    await user.click(
      await screen.findByRole("menuitem", { name: "Project settings…" }),
    );

    expect(await screen.findByRole("dialog")).toBeInTheDocument();
  });

  it("Given the ⋮ menu, When New Terminal → Local is picked, Then a local terminal tab opens for that project", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByText("Agentre");

    await openMore(user);
    await user.hover(await screen.findByText("New Terminal"));
    // fireEvent 直接触发 Radix item 的 onSelect：userEvent.click 的 pointer-leave
    // 会先把子菜单关掉。
    fireEvent.click(await screen.findByText("Local"));

    await waitFor(() => {
      const state = useChatTabsStore.getState();
      const active = state.tabs.find((t) => t.id === state.activeTabId);
      expect(active?.meta).toMatchObject({
        kind: "terminal",
        projectId: 1,
        deviceId: "",
      });
    });
  });

  it("Given an unconfigured project, When 「未配置」 is clicked, Then settings opens straight at machines-and-paths", async () => {
    const user = setupUser();
    seedTree([
      projectNode({
        id: 1,
        name: "Agentre",
        path: "",
        localPathMissing: true,
      }),
      projectNode({ id: 2, name: "other" }),
    ]);
    renderIndex();
    await screen.findByText("Agentre");

    /*
      合并前这里点的是 ⋮ 里的「指定路径…」，它直接开一个原生目录对话框。那一条随
      四标签页一起没了（决策 4）：「某台机器上的项目路径」只有一个位置 —— 设置弹窗
      第三节那张表里的一行。角标与「机器与路径…」是同一个去处。
    */
    await user.click(await screen.findByTestId("project-unconfigured-1"));

    const paths = await screen.findByTestId("project-section-paths");
    expect(paths.dataset.focused).toBe("true");
  });

  it("Given an unconfigured project, When Merge into existing project… is picked, Then the dialog opens carrying the other projects as candidates", async () => {
    const user = setupUser();
    seedTree([
      projectNode({ id: 1, name: "Agentre" }),
      projectNode({
        id: 2,
        name: "agentre-hub",
        path: "",
        localPathMissing: true,
      }),
    ]);
    renderIndex();
    await screen.findByText("agentre-hub");

    await user.click(
      await screen.findByRole("button", {
        name: "More actions for agentre-hub",
      }),
    );
    await user.click(await screen.findByText("Merge into an existing project"));

    expect(
      await screen.findByText("Merge “agentre-hub” with another project"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("combobox", { name: "Merge with" }),
    ).toBeInTheDocument();
  });

  it("Given the merge dialog with a target picked, When the merge succeeds, Then the dialog closes and the surviving project is the one shown to the user", async () => {
    const user = setupUser();
    seedTree([
      projectNode({ id: 1, name: "Agentre" }),
      projectNode({
        id: 2,
        name: "agentre-hub",
        path: "",
        localPathMissing: true,
      }),
    ]);
    appMocks.ProjectMerge.mockImplementation(async () => {
      seedTree([projectNode({ id: 1, name: "Agentre" })]);
      return { id: 1, name: "Agentre" };
    });
    appMocks.ProjectMergePreview.mockResolvedValue({
      keep: { id: 1, name: "Agentre", parentPath: [], claimed: false },
      drop: { id: 2, name: "agentre-hub", parentPath: [], claimed: false },
    });
    renderIndex();
    await screen.findByText("agentre-hub");

    await user.click(
      await screen.findByRole("button", {
        name: "More actions for agentre-hub",
      }),
    );
    await user.click(await screen.findByText("Merge into an existing project"));
    await user.click(
      await screen.findByRole("combobox", { name: "Merge with" }),
    );
    await user.click(await screen.findByRole("option", { name: "Agentre" }));
    await user.click(
      await screen.findByRole("button", { name: "Merge as Agentre" }),
    );

    await waitFor(() =>
      expect(appMocks.ProjectMerge).toHaveBeenCalledWith({
        sourceID: 2,
        targetID: 1,
      }),
    );
    // 此前合并成了弹窗还开着、按钮重新可点，再点一次就是「项目不存在」。
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(
        screen.getByText("Agentre").closest("[data-project-id]"),
      ).toHaveAttribute("data-revealed", "true"),
    );
  });

  it("Given the ⋮ menu, When Delete Project is picked, Then the delete confirmation opens", async () => {
    const user = setupUser();
    renderIndex();
    await screen.findByText("Agentre");

    await openMore(user);
    await user.click(
      await screen.findByRole("menuitem", { name: "Delete project" }),
    );

    expect(await screen.findByRole("dialog")).toBeInTheDocument();
  });

  it("Given the group ＋, When a member agent is chosen, Then a project-scoped new-session tab opens", async () => {
    const user = setupUser();
    appMocks.ProjectGet.mockResolvedValue({
      project: { id: 1, name: "Agentre" },
      directMembers: [
        { agentID: 5, agentName: "Builder", inherited: false },
        { agentID: 6, agentName: "Reviewer", inherited: false },
      ],
      inheritedMembers: [],
    });
    renderIndex();

    await user.click(
      await screen.findByRole("button", {
        name: "New conversation in Agentre",
      }),
    );
    await user.click(await screen.findByTestId("project-member-option-5"));

    await waitFor(() => {
      const state = useChatTabsStore.getState();
      const active = state.tabs.find((t) => t.id === state.activeTabId);
      expect(active?.meta).toMatchObject({
        kind: "new",
        projectId: 1,
        agentId: 5,
        workMode: "",
      });
    });
  });

  it("Given the 随手对话 group ＋, When it is clicked, Then the command palette picks the agent instead of guessing one (decision 6)", async () => {
    const user = setupUser();
    renderIndex();

    await user.click(
      await screen.findByRole("button", { name: "New quick chat" }),
    );

    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: true,
      initialQuery: "> ",
    });
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
  });
});

// ── 建完项目把它亮出来 ──────────────────────────────────────────────────────

/**
 * 建完项目此前只重取一遍树：父项目收着的话新建的子项目根本看不见，在别的轴 / 带着
 * 筛选时连组头都没有。用户刚做完的事得落在他眼前 —— 父级展开、滚到位、亮一下。
 */
describe("SessionIndexPage reveals a project right after it is created", () => {
  let scrollIntoView: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    scrollIntoView = vi
      .spyOn(Element.prototype, "scrollIntoView")
      .mockImplementation(() => {});
  });
  afterEach(() => {
    scrollIntoView.mockRestore();
  });

  /** 建成的那一刻后端的树里就有它了：下一次 ProjectListTree 要带上新项目。 */
  function createLands(tree: app.ProjectTreeNode[], id: number) {
    appMocks.ProjectCreate.mockImplementation(async () => {
      seedTree(tree);
      return { id };
    });
  }

  function projectHeader(name: string): HTMLElement {
    const header = screen.getByText(name).closest("[data-project-id]");
    if (!(header instanceof HTMLElement)) {
      throw new Error(`no project header for ${name}`);
    }
    return header;
  }

  /** 组头的折叠按钮：可访问名里混着字形，按名字文本往上找最稳。 */
  function projectToggle(name: string): HTMLElement {
    const toggle = screen.getByText(name).closest("button");
    if (!toggle) throw new Error(`no toggle for ${name}`);
    return toggle;
  }

  async function submitNewProject(
    user: ReturnType<typeof userEvent.setup>,
    name: string,
  ) {
    await user.type(await screen.findByTestId("project-create-name"), name);
    await user.click(screen.getByTestId("project-create-submit"));
  }

  it("Given a collapsed project, When a subproject is created from its ⋮ menu, Then the dialog names the parent, the parent opens and the new project is scrolled to and highlighted", async () => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    localStorage.setItem("agentre.agentExpanded.project:1", "0");
    createLands(
      [
        projectNode({ id: 1, name: "Agentre" }, [
          projectNode({ id: 2, name: "backend", parentID: 1 }),
        ]),
      ],
      2,
    );
    const user = setupUser();
    renderIndex();
    await screen.findByText("Agentre");
    expect(projectToggle("Agentre")).toHaveAttribute("aria-expanded", "false");

    await user.click(
      screen.getByRole("button", { name: "More actions for Agentre" }),
    );
    await user.click(
      await screen.findByRole("menuitem", { name: "New subproject" }),
    );
    expect(
      await screen.findByRole("heading", { name: "New project under Agentre" }),
    ).toBeInTheDocument();
    await submitNewProject(user, "backend");

    await waitFor(() =>
      expect(appMocks.ProjectCreate).toHaveBeenCalledWith(
        expect.objectContaining({ parentID: 1, name: "backend" }),
      ),
    );
    await waitFor(() =>
      expect(projectHeader("backend")).toHaveAttribute("data-revealed", "true"),
    );
    expect(projectToggle("Agentre")).toHaveAttribute("aria-expanded", "true");
    await waitFor(() =>
      expect(scrollIntoView.mock.contexts).toContain(projectHeader("backend")),
    );
  });

  it("Given the highlight has been shown, When a moment passes, Then it goes away on its own", async () => {
    createLands([projectNode({ id: 1, name: "Agentre" })], 1);
    const user = setupUser();
    renderIndex();

    await user.click(await screen.findByRole("button", { name: "New" }));
    await user.click(await screen.findByTestId("project-create-trigger"));
    await submitNewProject(user, "Agentre");

    await waitFor(() =>
      expect(projectHeader("Agentre")).toHaveAttribute("data-revealed", "true"),
    );
    await waitFor(
      () =>
        expect(projectHeader("Agentre")).not.toHaveAttribute("data-revealed"),
      { timeout: 4000 },
    );
  });

  it("Given a `?reveal=<id>` deep link, When the tree is loaded, Then that project is shown the same way and the query is consumed", async () => {
    seedTree([
      projectNode({ id: 1, name: "Agentre" }, [
        projectNode({ id: 2, name: "backend", parentID: 1 }),
      ]),
    ]);
    localStorage.setItem("agentre.agentExpanded.project:1", "0");
    renderIndex("/chat?reveal=2");

    await waitFor(() =>
      expect(projectHeader("backend")).toHaveAttribute("data-revealed", "true"),
    );
    expect(projectToggle("Agentre")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("location-search")).toHaveTextContent(/^$/);
  });

  it("Given the Agent axis with a status filter on, When a project is created from the top ＋, Then the index comes back to the project axis unfiltered so the new project is actually there", async () => {
    seedAgents([{ id: 1, name: "Eng" }]);
    createLands([projectNode({ id: 1, name: "Agentre" })], 1);
    const user = setupUser();
    renderIndex();
    await user.click(screen.getByTestId("axis-picker"));
    await user.click(await screen.findByTestId("axis-option-agent"));
    await user.click(screen.getByTestId("filter-chip-running"));

    await user.click(await screen.findByRole("button", { name: "New" }));
    await user.click(await screen.findByTestId("project-create-trigger"));
    await submitNewProject(user, "Agentre");

    await waitFor(() =>
      expect(projectHeader("Agentre")).toHaveAttribute("data-revealed", "true"),
    );
    expect(useSidebarAxisStore.getState().axis).toBe("project");
    expect(screen.getByTestId("filter-chip-all")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });
});

// ── 头部 ＋ 菜单（决策 11） ─────────────────────────────────────────────────

describe("SessionIndexPage top + menu", () => {
  it("Given the top ＋, When New chat is picked, Then the command palette opens seeded for a new chat", async () => {
    const user = setupUser();
    renderIndex();

    await user.click(await screen.findByRole("button", { name: "New" }));
    const item = await screen.findByTestId("new-agent-chat-item");
    // 副标题说的是「在面板里按 Tab 换项目」——决策 6 的第二条路全靠它被人看见。
    expect(item).toHaveTextContent("Tab for project");
    await user.click(item);

    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: true,
      initialQuery: "> ",
    });
  });

  it("Given the top ＋, When New project is picked, Then the create-project dialog opens as the secondary path (decision 11)", async () => {
    const user = setupUser();
    renderIndex();

    await user.click(await screen.findByRole("button", { name: "New" }));
    await user.click(await screen.findByTestId("project-create-trigger"));

    expect(
      await screen.findByTestId("project-create-name"),
    ).toBeInTheDocument();
  });

  it("Given the top ＋, When New agent is picked, Then it navigates to the org chart and asks for the dialog", async () => {
    const user = setupUser();
    renderIndex();

    await user.click(await screen.findByRole("button", { name: "New" }));
    const item = await screen.findByTestId("new-agent-item");
    expect(item).toHaveTextContent("Create it in the org chart");
    await user.click(item);

    expect(screen.getByTestId("location")).toHaveTextContent("/org");
    expect(useNewAgentIntentStore.getState().consume()).toBe(true);
  });
});

// ── Agent 轴的组头接线 ─────────────────────────────────────────────────────

describe("SessionIndexPage agent groups", () => {
  beforeEach(() => {
    useSidebarAxisStore.getState().setAxis("agent");
  });

  it("Given an agent group, When its ＋ is clicked, Then a new-session tab opens for that agent", async () => {
    const user = setupUser();
    seedAgents([{ id: 7, name: "Eng" }]);
    renderIndex();

    await user.click(
      await screen.findByRole("button", { name: "New Eng session" }),
    );

    await waitFor(() => {
      const { tabs, activeTabId } = useChatTabsStore.getState();
      expect(tabs).toHaveLength(1);
      expect(tabs[0].id).toBe(activeTabId);
      expect(tabs[0].meta).toMatchObject({ kind: "new", agentId: 7 });
    });
  });

  it("Given a read error session that only the attention pool knows about, When the agent group is expanded, Then it stays out of the bubble and the conversation list (regression: read errors leaked into the regular list)", async () => {
    expandGroups("agent:7");
    seedAgents([
      {
        id: 7,
        name: "Eng",
        sessions: [
          {
            id: 11,
            title: "Recent one",
            lastMessageAt: 3000,
            lastReadAt: 3000,
          },
          {
            id: 12,
            title: "Recent two",
            lastMessageAt: 2000,
            lastReadAt: 2000,
          },
        ],
        // 只出现在 attention 池里、且已读的 error —— 类似 sess-1819：
        // 后端因为 agent_status='error' 把它塞进 attentionSessions，
        // 但已读让它不该在任何地方冒泡。
        attentionSessions: [
          {
            id: 1819,
            title: "Stale error",
            status: "error",
            lastMessageAt: 1000,
            lastReadAt: 1000,
          },
        ],
      },
    ]);
    renderIndex();

    // 前 5 条常规列表正常渲染。
    expect(await screen.findByText("Recent one")).toBeInTheDocument();

    // 已读 error：既不进气泡，也不进常规列表（它不是 unread / running / waiting）。
    expect(querySessionRow("Stale error")).toBeNull();
    expect(
      document.querySelector('[data-slot="agent-attention-bubble"]'),
    ).toBeNull();
  });

  it("Given a non-chattable agent, When its ＋ is clicked, Then the reason dialog explains it and no session tab is created", async () => {
    const user = setupUser();
    seedAgents([
      { id: 7, name: "CEO", chattable: false, blockReason: "no-backend" },
      { id: 8, name: "Eng" },
    ]);
    renderIndex();

    // 未配置徽标只挂在不可对话那一行。
    expect(await screen.findByText("No engine configured")).toBeInTheDocument();
    expect(screen.queryByText("Not configured", { exact: true })).toBeNull();

    await user.click(
      await screen.findByRole("button", { name: "New CEO session" }),
    );

    expect(
      await screen.findByRole("dialog", { name: "CEO cannot chat yet" }),
    ).toBeInTheDocument();
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
  });

  it("Given pinned and unpinned agents, When their pin toggles are clicked, Then each writes the opposite state and the list is refreshed", async () => {
    const user = setupUser();
    seedAgents([
      { id: 7, name: "Eng" },
      { id: 8, name: "Designer", pinned: true },
    ]);
    renderIndex();

    const before = appMocks.ListChatAgents.mock.calls.length;
    await user.click(await screen.findByRole("button", { name: "Pin Eng" }));
    expect(appMocks.SetAgentPinned).toHaveBeenCalledWith({
      id: 7,
      pinned: true,
    });
    // 「写库后又拉了一次 ListChatAgents」证明置顶后浮顶即时生效。
    await waitFor(() =>
      expect(appMocks.ListChatAgents.mock.calls.length).toBeGreaterThan(before),
    );

    await user.click(screen.getByRole("button", { name: "Unpin Designer" }));
    expect(appMocks.SetAgentPinned).toHaveBeenCalledWith({
      id: 8,
      pinned: false,
    });
  });
});

// ── 会话行：选中、打开、右键菜单 ───────────────────────────────────────────

describe("SessionIndexPage session rows", () => {
  const sessions: SeedSession[] = [
    {
      id: 1,
      title: "Debug session",
      agentId: 7,
      projectId: 1,
      lastMessageAt: 3000,
      lastReadAt: 3000,
    },
    {
      id: 2,
      title: "Other session",
      agentId: 7,
      projectId: 1,
      lastMessageAt: 2000,
      lastReadAt: 2000,
    },
  ];

  beforeEach(() => {
    expandGroups("project:1", "free");
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
  });

  it("Given a session row, When it is clicked, Then it opens in the active tab and becomes the highlighted row", async () => {
    const user = setupUser();
    renderIndex();

    await user.click(
      await screen.findByRole("button", { name: /Other session/ }),
    );

    await waitFor(() => {
      const state = useChatTabsStore.getState();
      const active = state.tabs.find((t) => t.id === state.activeTabId);
      expect(active?.meta).toMatchObject({ kind: "session", sessionId: 2 });
    });
    await waitFor(() => {
      expect(sessionRow("Other session")).toHaveAttribute(
        "aria-current",
        "true",
      );
    });
    expect(sessionRow("Debug session")).not.toHaveAttribute("aria-current");
  });

  it("Given the active tab is an unsaved new chat, When the index renders, Then no row claims to be the current one", async () => {
    useChatTabsStore.setState({
      tabs: [
        {
          id: "seed-new-tab",
          meta: { kind: "new", projectId: 1, agentId: 7, workMode: "" },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: 0,
        },
      ],
      activeTabId: "seed-new-tab",
    });
    renderIndex();

    await screen.findByRole("button", { name: /Debug session/ });
    expect(
      screen
        .getAllByRole("button")
        .filter((el) => el.getAttribute("aria-current") === "true"),
    ).toHaveLength(0);
  });

  it("Given a session row, When rename is confirmed from its context menu, Then the new title is persisted", async () => {
    const user = setupUser();
    renderIndex();

    fireEvent.contextMenu(
      await screen.findByRole("button", { name: /Debug session/ }),
    );
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));

    const dialog = await screen.findByRole("dialog", {
      name: "Rename Session",
    });
    const input = within(dialog).getByLabelText("Session name");
    await user.clear(input);
    await user.type(input, "Renamed session");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(appMocks.RenameChatSession).toHaveBeenCalledWith({
        sessionId: 1,
        title: "Renamed session",
      });
    });
  });

  it("Given a session row, When open-in-new-tab is picked, Then that session gets its own active tab", async () => {
    const user = setupUser();
    renderIndex();

    fireEvent.contextMenu(
      await screen.findByRole("button", { name: /Other session/ }),
    );
    await user.click(
      await screen.findByRole("menuitem", { name: "Open in new tab" }),
    );

    await waitFor(() => {
      const { tabs, activeTabId } = useChatTabsStore.getState();
      const opened = tabs.filter(
        (t) => t.meta.kind === "session" && t.meta.sessionId === 2,
      );
      expect(opened).toHaveLength(1);
      expect(opened[0].id).toBe(activeTabId);
    });
  });

  it("Given an open session, When delete is confirmed from its context menu, Then it is deleted and its tab is closed", async () => {
    const user = setupUser();
    selectSessionTab(1);
    renderIndex();

    fireEvent.contextMenu(
      await screen.findByRole("button", { name: /Debug session/ }),
    );
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));

    const dialog = await screen.findByRole("dialog", {
      name: "Delete Session",
    });
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(appMocks.DeleteChatSession).toHaveBeenCalledWith({ sessionId: 1 });
    });
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
  });

  // ── B4：确认键进行态、成功才关窗、失败留窗说事实 ─────────────────────────

  async function openDeleteDialog(user: ReturnType<typeof setupUser>) {
    fireEvent.contextMenu(
      await screen.findByRole("button", { name: /Debug session/ }),
    );
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
    return screen.findByRole("dialog", { name: "Delete Session" });
  }

  async function openRenameDialog(user: ReturnType<typeof setupUser>) {
    fireEvent.contextMenu(
      await screen.findByRole("button", { name: /Debug session/ }),
    );
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    return screen.findByRole("dialog", { name: "Rename Session" });
  }

  function deferred() {
    let resolve!: (v: unknown) => void;
    const promise = new Promise((r) => {
      resolve = r;
    });
    return { promise, resolve };
  }

  it("Given a session row, When delete is requested, Then the confirmation names that session's title", async () => {
    const user = setupUser();
    renderIndex();

    const dialog = await openDeleteDialog(user);

    expect(dialog).toHaveTextContent(/Delete “Debug session”\?/);
  });

  it("Given delete is confirmed, When the write is still in flight, Then the confirm button is busy and the dialog stays open until it succeeds", async () => {
    const user = setupUser();
    const pending = deferred();
    appMocks.DeleteChatSession.mockReturnValueOnce(pending.promise);
    renderIndex();

    const dialog = await openDeleteDialog(user);
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));

    expect(
      within(dialog).getByRole("button", { name: "Delete" }),
    ).toBeDisabled();
    expect(
      within(dialog).getByRole("button", { name: "Cancel" }),
    ).toBeDisabled();
    await user.keyboard("{Escape}");
    expect(
      screen.getByRole("dialog", { name: "Delete Session" }),
    ).toBeInTheDocument();

    await act(async () => {
      pending.resolve({});
    });
    await waitFor(() => {
      expect(
        screen.queryByRole("dialog", { name: "Delete Session" }),
      ).not.toBeInTheDocument();
    });
  });

  it("Given delete fails with a raw error, When confirmed, Then the dialog stays open saying it failed, the raw text sits in a collapsed Details, and the tab is kept", async () => {
    const user = setupUser();
    selectSessionTab(1);
    appMocks.DeleteChatSession.mockRejectedValueOnce(
      new Error("sql: database is locked"),
    );
    renderIndex();

    const dialog = await openDeleteDialog(user);
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));

    const alert = await within(dialog).findByRole("alert");
    expect(alert).toHaveTextContent("Couldn't delete this session");
    const raw = within(alert).getByText("sql: database is locked");
    expect(raw.closest("details")).not.toHaveAttribute("open");
    expect(
      within(dialog).getByRole("button", { name: "Delete" }),
    ).toBeEnabled();
    expect(useChatTabsStore.getState().tabs).toHaveLength(1);
  });

  it("Given rename is confirmed, When the write is still in flight, Then Save is busy and the dialog closes only after it succeeds", async () => {
    const user = setupUser();
    const pending = deferred();
    appMocks.RenameChatSession.mockReturnValueOnce(pending.promise);
    renderIndex();

    const dialog = await openRenameDialog(user);
    const input = within(dialog).getByLabelText("Session name");
    await user.clear(input);
    await user.type(input, "Renamed session");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(within(dialog).getByRole("button", { name: "Save" })).toBeDisabled();
    expect(
      screen.getByRole("dialog", { name: "Rename Session" }),
    ).toBeInTheDocument();

    await act(async () => {
      pending.resolve({});
    });
    await waitFor(() => {
      expect(
        screen.queryByRole("dialog", { name: "Rename Session" }),
      ).not.toBeInTheDocument();
    });
  });

  it("Given rename fails with a coded error, When confirmed, Then the dialog stays open with the draft kept and the backend sentence shown without the code prefix", async () => {
    const user = setupUser();
    appMocks.RenameChatSession.mockRejectedValueOnce(
      new Error("agentre-code:17000 Session not found"),
    );
    renderIndex();

    const dialog = await openRenameDialog(user);
    const input = within(dialog).getByLabelText("Session name");
    await user.clear(input);
    await user.type(input, "Renamed session");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    const alert = await within(dialog).findByRole("alert");
    expect(alert).toHaveTextContent("Couldn't rename this session");
    expect(alert).toHaveTextContent("Session not found");
    expect(alert).not.toHaveTextContent("agentre-code");
    expect(within(dialog).getByLabelText("Session name")).toHaveValue(
      "Renamed session",
    );
  });
});

// ── 命令面板的「新会话上下文」桥接 ─────────────────────────────────────────

describe("SessionIndexPage command palette bridge", () => {
  const sessions: SeedSession[] = [
    {
      id: 11,
      title: "In project",
      agentId: 7,
      projectId: 1,
      lastMessageAt: 3000,
      lastReadAt: 3000,
    },
    {
      id: 12,
      title: "Free chat",
      agentId: 7,
      projectId: 0,
      lastMessageAt: 2000,
      lastReadAt: 2000,
    },
  ];

  beforeEach(() => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
  });

  it("Given the open tab belongs to a project, When the index renders, Then the palette learns that project — and forgets it when a free session takes over", async () => {
    selectSessionTab(11);
    const { rerender } = renderIndex();

    await waitFor(() => {
      expect(useNewChatContextStore.getState().projectContext).toEqual({
        projectID: 1,
        projectName: "Agentre",
      });
    });

    selectSessionTab(12);
    rerender(
      <MemoryRouter initialEntries={["/chat"]}>
        <LocationProbe />
        <SessionIndexPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(useNewChatContextStore.getState().projectContext).toBeNull();
    });
  });

  it("Given the palette picks an agent inside the current project, When its handler fires, Then a project-scoped new tab opens", async () => {
    selectSessionTab(11);
    renderIndex();

    await waitFor(() => {
      expect(
        useNewChatContextStore.getState().newSelectionHandler,
      ).not.toBeNull();
    });

    act(() => {
      useNewChatContextStore.getState().newSelectionHandler!(1, {
        id: 9,
      } as never);
    });

    const state = useChatTabsStore.getState();
    const active = state.tabs.find((t) => t.id === state.activeTabId);
    expect(active?.meta).toMatchObject({
      kind: "new",
      projectId: 1,
      agentId: 9,
    });
  });
});

// ── `/chat?focus=<id>` 深链（决策 1：会话设置页的「项目」入口） ──────────────

describe("SessionIndexPage focus deep link", () => {
  beforeEach(() => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    appMocks.ProjectGet.mockResolvedValue({
      project: {
        color: "agent-1",
        description: "",
        icon: "folder",
        id: 1,
        name: "Agentre",
        parentID: 0,
        path: "/tmp/Agentre",
      },
      directMembers: [],
      inheritedMembers: [],
    });
  });

  it("Given /chat?focus=<existing> before the tree has loaded, When it arrives, Then that project's settings drawer still opens", async () => {
    // 回归：清 query 是无条件的，而项目要等 ProjectListTree 回来才认得出 ——
    // 谁先谁后决定了深链开不开抽屉，而树一定比首屏渲染晚。
    renderIndex("/chat?focus=1");

    expect(await screen.findByRole("dialog")).toBeInTheDocument();
  });

  it("Given /chat?focus=<missing>, When the index loads, Then nothing opens — the project may simply be gone", async () => {
    renderIndex("/chat?focus=999");

    await screen.findByText("Agentre");
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

// ── 数据通路与刷新纪律（规格问题 3/4，决策 10） ─────────────────────────────

describe("SessionIndexPage data path", () => {
  it("Given an unread session delivered by the index RPC, When the group renders, Then attention is on it — the project axis used to miss this entirely", async () => {
    expandGroups("project:1");
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions([
      {
        id: 11,
        title: "Unread project session",
        agentId: 7,
        projectId: 1,
        lastMessageAt: 3000,
        lastReadAt: 2000,
      },
    ]);
    renderIndex();

    const bubble = await waitFor(() => {
      const node = document.querySelector(
        '[data-slot="agent-attention-bubble"]',
      );
      expect(node).not.toBeNull();
      return node!;
    });
    expect(bubble).toHaveTextContent("Unread project session");
    expect(bubble).toHaveTextContent("Unread");
  });

  it("Given the index is mounted, When seconds pass without interaction, Then nothing is polled (decision 10 deleted the 1s full refresh)", async () => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedAgents([{ id: 7, name: "Eng" }]);
    vi.useFakeTimers();
    try {
      renderIndex();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10);
      });

      const before = [
        appMocks.ProjectListTree.mock.calls.length,
        appMocks.ListChatAgents.mock.calls.length,
        appMocks.ListChatIndexSessions.mock.calls.length,
      ];
      expect(before[0]).toBeGreaterThan(0);

      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_000);
      });

      expect([
        appMocks.ProjectListTree.mock.calls.length,
        appMocks.ListChatAgents.mock.calls.length,
        appMocks.ListChatIndexSessions.mock.calls.length,
      ]).toEqual(before);
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given the whole front end, When sources are scanned, Then attention is computed in exactly one place (problem 3)", () => {
    // 项目页那份内联 computeAttention 是「同一条会话两个页面两种答案」的根因
    // （规格问题 3）。收敛之后它必须只有一处**实现** —— 扫源码文本，因为第二处
    // import 在类型上完全合法，编译期与 ESLint 都不会红。
    //
    // 那一处现在在共享包里：agentre-server 问的是同一个问题，而它此前各画了一份
    // 缩水的（`toAgentStatus` 只是 `reasonToDisplayStatus` 的一半）。宿主这边只剩
    // 转出去的那一行，收敛没有变松 —— 断言因此分成两半：实现恰好一个文件，其余
    // 提到这个名字的地方必须是 re-export，不能是第二份 `function`。
    //
    // 只认**代码位置**：注释里提这个名字的地方（types.ts 的类型说明、
    // use-group-rows.ts 与 session-index-store.ts 解释「那条绕行没有了」的段落）
    // 是在讲这条约束本身，不该被自己的守卫判违规。
    const declarations: string[] = [];
    const mentions: string[] = [];

    for (const root of ["src", "packages/agentre-ui/src"]) {
      for (const file of walkSources(resolve(process.cwd(), root))) {
        const code = stripComments(readFileSync(file, "utf8"));
        if (!/\bcomputeAttention\b/.test(code)) continue;
        const where = relative(process.cwd(), file);
        mentions.push(where);
        if (/function\s+computeAttention\b/.test(code))
          declarations.push(where);
      }
    }

    expect(declarations).toEqual([
      "packages/agentre-ui/src/session-index/attention.ts",
    ]);
    expect([...mentions].sort()).toEqual([
      "packages/agentre-ui/src/index.ts",
      "packages/agentre-ui/src/session-index/attention.ts",
      "src/stores/attention-store.ts",
    ]);
  });
});

/** 生产源码（测试文件不算）里的 .ts/.tsx 全表。 */
function walkSources(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.name === "__tests__" || entry.name === "node_modules") continue;
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      walkSources(full, out);
      continue;
    }
    if (/\.tsx?$/.test(entry.name) && !/\.test\.tsx?$/.test(entry.name)) {
      out.push(full);
    }
  }
  return out;
}

function stripComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, "").replace(/\/\/.*$/gm, "");
}

// ── 刷新是「校准」不是「重载」 ──────────────────────────────────────────────
//
// 侧栏的统一刷新入口 reloadSidebarSources() 在每轮对话起手 / 落定各被调一次(自主续轮、
// 后台活动轮还会再加)。这条路必须做到: 数据没变就一个 DOM 节点都别动, 数据变了也只
// 原地改那几个字节。
//
// 之前不是这样 —— 项目树在发 RPC 前先把自己清空(`cache = {tree: [], loaded: false}`),
// 而同一个 tick 里 chat-agents-store / session-index-store 的 loading 写入必然触发一次
// 重渲染, 那一帧读到空树: 整个项目轴塌成只剩「随手对话」, RPC 回来再重建。会话行因此
// 每轮都被拆掉重挂载 —— 肉眼就是「列表刷新了一遍」。
describe("SessionIndexPage refresh churn", () => {
  const tree = [projectNode({ id: 1, name: "Agentre" })];
  const seed: SeedSession[] = [
    {
      id: 11,
      title: "Root work",
      agentId: 7,
      projectId: 1,
      lastMessageAt: 100,
      status: "idle",
    },
  ];

  async function bootIndex(sessions: SeedSession[] = seed) {
    seedTree(tree);
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
    expandGroups("project:1");
    renderIndex();
    return screen.findByRole("button", { name: /Root work/ });
  }

  async function refreshWith(sessions: SeedSession[]) {
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
    await act(async () => {
      reloadSidebarSources();
      await new Promise((resolve) => setTimeout(resolve, 10));
    });
  }

  it("Given a turn ends without changing anything the sidebar shows, When it refreshes, Then not a single DOM node is touched", async () => {
    await bootIndex();
    const records: MutationRecord[] = [];
    const observer = new MutationObserver((list) => records.push(...list));
    observer.observe(document.body, {
      attributes: true,
      characterData: true,
      childList: true,
      subtree: true,
    });

    await refreshWith(seed);

    observer.disconnect();
    expect(records).toEqual([]);
  });

  it("Given a session started running, When the sidebar refreshes, Then the row is updated in place instead of rebuilt", async () => {
    const row = await bootIndex();
    const search = screen.getByPlaceholderText(/Search sessions/i);
    search.focus();
    fireEvent.change(search, { target: { value: "Root" } });

    await refreshWith([{ ...seed[0], status: "running", lastMessageAt: 200 }]);

    // 同一个 DOM 节点 = 没被拆掉重建: CSS 过渡不重放、hover / 焦点不丢, 正在输入的
    // 搜索框也不会被打断。行内容该变的照变(状态点 / 相对时间), 那是数据真的变了。
    expect(screen.getByRole("button", { name: /Root work/ })).toBe(row);
    expect(screen.getByPlaceholderText(/Search sessions/i)).toBe(search);
    expect((search as HTMLInputElement).value).toBe("Root");
    expect(document.activeElement).toBe(search);
  });
});

// ── 在列表中定位 + 首屏外当前对话补行（规格「在列表中定位」） ──────────────────

describe("SessionIndexPage locate session & off-page current chat", () => {
  let scrollIntoView: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    scrollIntoView = vi
      .spyOn(Element.prototype, "scrollIntoView")
      .mockImplementation(() => {});
  });

  afterEach(() => {
    scrollIntoView.mockRestore();
  });

  function makeProjectSessions(
    count: number,
    projectId: number,
    agentId = 7,
    startId = 100,
    execDeviceId = 0,
  ): SeedSession[] {
    return Array.from({ length: count }, (_, idx) => ({
      id: startId + idx,
      title: `Chat ${startId + idx}`,
      agentId,
      projectId,
      execDeviceId,
      lastMessageAt: (count - idx) * 1000,
      lastReadAt: (count - idx) * 1000,
    }));
  }

  it("Given a collapsed sidebar, collapsed parent/child project and blocking search/status filter, When explicit locate fires, Then it expands sidebar and ancestors, clears blocking filters, scrolls and highlights without moving focus or changing axis", async () => {
    const tree = [
      projectNode({ id: 1, name: "Workspace" }, [
        projectNode({ id: 2, name: "Backend", parentID: 1 }),
      ]),
    ];
    const sessions: SeedSession[] = [
      {
        id: 21,
        title: "Target chat",
        agentId: 7,
        projectId: 2,
        lastMessageAt: 2000,
        lastReadAt: 2000,
      },
      {
        id: 22,
        title: "Running other",
        agentId: 7,
        projectId: 1,
        status: "running",
        lastMessageAt: 3000,
        lastReadAt: 3000,
      },
    ];
    seedTree(tree);
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
    localStorage.setItem("agentre.agentExpanded.project:1", "0");
    localStorage.setItem("agentre.agentExpanded.project:2", "0");
    useToolWindowLayout.setState({ sessionListCollapsed: true });
    useSessionIndexFilterStore.getState().setQuery("nomatch");
    useSessionIndexFilterStore.getState().setStatusFilter("running");
    selectSessionTab(21);

    renderIndex();
    const search = await screen.findByLabelText(
      "Search sessions, projects or agents",
    );
    search.focus();
    expect(document.activeElement).toBe(search);

    act(() => requestLocateSession(21, { clearFilters: true }));

    // 收起的左侧栏被展开、挡路的搜索词和状态筛选被清除、分组方式不变。
    await waitFor(() =>
      expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(false),
    );
    expect(useSidebarAxisStore.getState().axis).toBe("project");
    expect(useSessionIndexFilterStore.getState().query).toBe("");
    expect(useSessionIndexFilterStore.getState().statusFilter).toBeNull();

    const targetRow = await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-session-id="21"]');
      expect(el).not.toBeNull();
      expect(el).toHaveAttribute("data-revealed", "true");
      return el!;
    });
    expect(screen.getByText("Workspace").closest("button")).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    expect(screen.getByText("Backend").closest("button")).toHaveAttribute(
      "aria-expanded",
      "true",
    );

    await waitFor(() =>
      expect(scrollIntoView.mock.contexts).toContain(targetRow),
    );
    expect(scrollIntoView).toHaveBeenCalledWith({
      block: "nearest",
      behavior: "smooth",
    });
    // 高亮不移动焦点。
    expect(document.activeElement).toBe(search);
  });

  it("Given a parent project with subprojects whose own-sessions subgroup is collapsed, When locating a session owned by the parent, Then both the parent and its own-sessions subgroup expand", async () => {
    const tree = [
      projectNode({ id: 1, name: "Parent" }, [
        projectNode({ id: 2, name: "Child", parentID: 1 }),
      ]),
    ];
    const sessions: SeedSession[] = [
      {
        id: 11,
        title: "Parent own chat",
        agentId: 7,
        projectId: 1,
        lastMessageAt: 2000,
        lastReadAt: 2000,
      },
    ];
    seedTree(tree);
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
    localStorage.setItem("agentre.agentExpanded.project:1", "0");
    localStorage.setItem("agentre.agentExpanded.project:1:sessions", "0");
    selectSessionTab(11);

    renderIndex();
    await screen.findByText("Parent");

    act(() => requestLocateSession(11, { clearFilters: true }));

    await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-session-id="11"]');
      expect(el).toHaveAttribute("data-revealed", "true");
    });
    expect(
      localStorage.getItem("agentre.agentExpanded.project:1:sessions"),
    ).toBe("1");
  });

  it("Given prefers-reduced-motion is enabled, When locating a session, Then scrollIntoView uses auto behavior without smooth animation", async () => {
    const originalMatchMedia = window.matchMedia;
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn((query: string) => ({
        matches: query === "(prefers-reduced-motion: reduce)",
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
    try {
      seedTree([projectNode({ id: 1, name: "Agentre" })]);
      const sessions: SeedSession[] = [
        {
          id: 31,
          title: "Calm chat",
          agentId: 7,
          projectId: 1,
          lastMessageAt: 2000,
          lastReadAt: 2000,
        },
      ];
      seedIndexSessions(sessions);
      seedAgents([{ id: 7, name: "Eng", sessions }]);
      selectSessionTab(31);

      renderIndex();
      await screen.findByRole("button", { name: /Calm chat/ });

      act(() => requestLocateSession(31, { clearFilters: true }));

      await waitFor(() =>
        expect(scrollIntoView).toHaveBeenCalledWith({
          block: "nearest",
          behavior: "auto",
        }),
      );
    } finally {
      Object.defineProperty(window, "matchMedia", {
        configurable: true,
        value: originalMatchMedia,
      });
    }
  });

  it("Given a session on the Agent axis whose group was never expanded, When locating it, Then the agent group expands and the row highlights again on repeat locate", async () => {
    useSidebarAxisStore.getState().setAxis("agent");
    const sessions: SeedSession[] = [
      {
        id: 41,
        title: "Agent chat",
        agentId: 7,
        projectId: 0,
        lastMessageAt: 2000,
        lastReadAt: 2000,
      },
    ];
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
    selectSessionTab(41);

    renderIndex();
    await screen.findByText("Eng");

    act(() => requestLocateSession(41, { clearFilters: true }));

    await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-session-id="41"]');
      expect(el).toHaveAttribute("data-revealed", "true");
    });
    expect(localStorage.getItem("agentre.agentExpanded.agent:7")).toBe("1");

    // 等待第一次高亮自然退去，再对同一会话重复定位，应该再次高亮并滚动。
    await waitFor(
      () => {
        const el = document.querySelector<HTMLElement>(
          '[data-session-id="41"]',
        );
        expect(el).not.toHaveAttribute("data-revealed");
      },
      { timeout: 4000 },
    );

    scrollIntoView.mockClear();
    act(() => requestLocateSession(41, { clearFilters: true }));

    await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-session-id="41"]');
      expect(el).toHaveAttribute("data-revealed", "true");
    });
    await waitFor(() => expect(scrollIntoView).toHaveBeenCalledTimes(1));
  });

  it("Given a passive locate (clearFilters: false), When the list is collapsed or blocked by search/status filter, Then it does not open the sidebar, clear filters, expand groups, or scroll", async () => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    const sessions: SeedSession[] = [
      {
        id: 51,
        title: "Idle alpha",
        agentId: 7,
        projectId: 1,
        lastMessageAt: 2000,
        lastReadAt: 2000,
      },
    ];
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
    localStorage.setItem("agentre.agentExpanded.project:1", "0");
    selectSessionTab(51);

    // 1. 左侧栏收起时被动定位不得强开列表。
    useToolWindowLayout.setState({ sessionListCollapsed: true });
    renderIndex();
    await screen.findByText("Agentre");

    act(() => requestLocateSession(51, { clearFilters: false }));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 260));
    });
    expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(true);
    expect(scrollIntoView).not.toHaveBeenCalled();

    // 2. 展开左侧栏但状态筛选挡住它：不清除筛选、不展开组、不滚动。
    act(() => useToolWindowLayout.setState({ sessionListCollapsed: false }));
    act(() => useSessionIndexFilterStore.getState().setStatusFilter("running"));
    act(() => requestLocateSession(51, { clearFilters: false }));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 260));
    });
    expect(useSessionIndexFilterStore.getState().statusFilter).toBe("running");
    expect(localStorage.getItem("agentre.agentExpanded.project:1")).toBe("0");
    expect(scrollIntoView).not.toHaveBeenCalled();

    // 3. 搜索词挡住它：同样不清除搜索、不展开组、不滚动。
    act(() => {
      useSessionIndexFilterStore.getState().setStatusFilter(null);
      useSessionIndexFilterStore.getState().setQuery("something-else");
    });
    act(() => requestLocateSession(51, { clearFilters: false }));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 260));
    });
    expect(useSessionIndexFilterStore.getState().query).toBe("something-else");
    expect(localStorage.getItem("agentre.agentExpanded.project:1")).toBe("0");
    expect(scrollIntoView).not.toHaveBeenCalled();

    // 4. 筛选不挡住它时，被动定位会展开分组并滚入高亮，同时保留匹配中的搜索词。
    act(() => {
      useSessionIndexFilterStore.getState().setQuery("alpha");
    });
    act(() => requestLocateSession(51, { clearFilters: false }));
    await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-session-id="51"]');
      expect(el).toHaveAttribute("data-revealed", "true");
    });
    expect(useSessionIndexFilterStore.getState().query).toBe("alpha");
    expect(localStorage.getItem("agentre.agentExpanded.project:1")).toBe("1");
    await waitFor(() => expect(scrollIntoView).toHaveBeenCalledTimes(1));
  });

  it("Given explicit locate when search blocks the chat but status filter matches it, Then only the blocking search is cleared while the matching status filter stays", async () => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    const sessions: SeedSession[] = [
      {
        id: 61,
        title: "Running chat",
        agentId: 7,
        projectId: 1,
        status: "running",
        lastMessageAt: 2000,
        lastReadAt: 2000,
      },
    ];
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
    expandGroups("project:1");
    selectSessionTab(61);
    useSessionIndexFilterStore.getState().setQuery("unrelated");
    useSessionIndexFilterStore.getState().setStatusFilter("running");

    renderIndex();
    await screen.findByText("Agentre");

    act(() => requestLocateSession(61, { clearFilters: true }));

    await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-session-id="61"]');
      expect(el).toHaveAttribute("data-revealed", "true");
    });
    expect(useSessionIndexFilterStore.getState().query).toBe("");
    expect(useSessionIndexFilterStore.getState().statusFilter).toBe("running");
  });

  it("Given a project with 8 sessions (first page = 5) and an older current chat #107 whose meta is missing, Then #107 renders once after the 5 loaded rows and before View all 8 without changing total, and disappears when another chat is selected", async () => {
    const sessions = makeProjectSessions(8, 1, 7, 100);
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions: sessions.slice(0, 5) }]);
    expandGroups("project:1");
    selectSessionTab(107);

    renderIndex();

    // 缺失的 meta 通过 ListChatSessionsByIDs 补齐，#107 补在已加载 5 条之后、查看全部 8 之前。
    await screen.findByRole("button", { name: /Chat 107/ });
    expect(appMocks.ListChatSessionsByIDs).toHaveBeenCalledWith({ ids: [107] });

    const viewAll = screen.getByRole("button", { name: /View all 8/i });
    const rows = Array.from(
      document.querySelectorAll<HTMLElement>("[data-session-id]"),
    );
    expect(rows.map((el) => el.getAttribute("data-session-id"))).toEqual([
      "100",
      "101",
      "102",
      "103",
      "104",
      "107",
    ]);
    // #107 在「查看全部 8」之前。
    expect(
      rows[5].compareDocumentPosition(viewAll) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // 切到另一条对话后，#107 这条补入行立刻消失，且切换本身不触发滚动。
    act(() => selectSessionTab(100));
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /Chat 107/ })).toBeNull(),
    );
    expect(scrollIntoView).not.toHaveBeenCalled();
  });

  it("Given an off-page current chat when a search or status filter does not match it, Then the off-page row is not added", async () => {
    const sessions = makeProjectSessions(7, 1, 7, 200);
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions: sessions.slice(0, 5) }]);
    expandGroups("project:1");
    selectSessionTab(206);

    renderIndex();
    await screen.findByRole("button", { name: /Chat 206/ });

    // 状态筛选「运行中」不命中空闲的 #206 → 不补入。
    act(() => useSessionIndexFilterStore.getState().setStatusFilter("running"));
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /Chat 206/ })).toBeNull(),
    );

    // 搜索词不命中 #206 → 同样不补入。
    act(() => {
      useSessionIndexFilterStore.getState().setStatusFilter(null);
      useSessionIndexFilterStore.getState().setQuery("Chat 200");
    });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /Chat 206/ })).toBeNull(),
    );
  });

  it("Given an off-page current chat that is already in the attention bubble on Agent axis, Then it is not duplicated", async () => {
    useSidebarAxisStore.getState().setAxis("agent");
    const sessions = makeProjectSessions(7, 1, 7, 300);
    sessions[6] = { ...sessions[6], status: "running" };
    seedIndexSessions(sessions);
    seedAgents([
      {
        id: 7,
        name: "Eng",
        sessions: sessions.slice(0, 5),
        attentionSessions: [sessions[6]],
      },
    ]);
    expandGroups("agent:7");
    selectSessionTab(306);

    renderIndex();
    await screen.findByRole("button", { name: /Chat 306/ });
    expect(document.querySelectorAll('[data-session-id="306"]')).toHaveLength(
      1,
    );
  });

  it("Given the machine axis with a paired daemon and an off-page current chat on that daemon, Then execDeviceId places the extra row in that machine's group", async () => {
    useSidebarAxisStore.getState().setAxis("machine");
    appMocks.RemoteDeviceList.mockResolvedValue([
      { id: 9, name: "Build Box", online: true, daemonFingerprint: "fp-9" },
    ]);
    const localSessions = makeProjectSessions(2, 1, 7, 400, 0);
    const remoteSessions = makeProjectSessions(7, 1, 7, 500, 9);
    const all = [...localSessions, ...remoteSessions];
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(all);
    seedAgents([{ id: 7, name: "Eng", sessions: all.slice(0, 5) }]);
    expandGroups("machine:0", "machine:9");
    // 先把面板样式的不含 execDeviceId 的 meta 放进去，验证机器轴会经 ListChatSessionsByIDs 补齐 execDeviceId。
    useSessionMetaStore.getState().setMeta(506, {
      agentId: 7,
      agentName: "Eng",
      agentColor: "agent-1",
      projectId: 1,
      title: "Chat 506",
      lastMessageAt: 1000,
      lastReadAt: 1000,
    });
    selectSessionTab(506);

    renderIndex();

    const row = await screen.findByRole("button", { name: /Chat 506/ });
    const buildBoxHeader = screen.getByText("Build Box");
    const buildBoxGroup = buildBoxHeader.closest("article");
    expect(buildBoxGroup).not.toBeNull();
    expect(
      within(buildBoxGroup!).getByRole("button", { name: /Chat 506/ }),
    ).toBe(row);
    expect(document.querySelectorAll('[data-session-id="506"]')).toHaveLength(
      1,
    );
  });

  it("Given the time axis with 32 sessions (first page = 30), When older #631 is selected, Then it appears after the 30 loaded rows without duplicating", async () => {
    useSidebarAxisStore.getState().setAxis("time");
    const sessions = makeProjectSessions(32, 1, 7, 600);
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions: sessions.slice(0, 5) }]);
    selectSessionTab(631);

    renderIndex();
    await screen.findByRole("button", { name: /Chat 631/ });
    const rows = Array.from(
      document.querySelectorAll<HTMLElement>("[data-session-id]"),
    );
    expect(rows).toHaveLength(31);
    expect(rows[30].getAttribute("data-session-id")).toBe("631");
  });

  it("Given the user clicks a session row in the list, Then the list does not scroll", async () => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    const sessions: SeedSession[] = [
      {
        id: 701,
        title: "First chat",
        agentId: 7,
        projectId: 1,
        lastMessageAt: 2000,
        lastReadAt: 2000,
      },
      {
        id: 702,
        title: "Second chat",
        agentId: 7,
        projectId: 1,
        lastMessageAt: 1000,
        lastReadAt: 1000,
      },
    ];
    seedIndexSessions(sessions);
    seedAgents([{ id: 7, name: "Eng", sessions }]);
    expandGroups("project:1");
    const user = setupUser();
    renderIndex();

    await user.click(
      await screen.findByRole("button", { name: /Second chat/ }),
    );
    await act(async () => {
      await new Promise((r) => setTimeout(r, 260));
    });
    expect(scrollIntoView).not.toHaveBeenCalled();
  });

  it("Given search and status filter set on SessionIndexPage, When unmounting (leaving /chat), Then the filter store resets", async () => {
    seedTree([projectNode({ id: 1, name: "Agentre" })]);
    const { unmount } = renderIndex();
    await screen.findByText("Agentre");

    act(() => {
      useSessionIndexFilterStore.getState().setQuery("hello");
      useSessionIndexFilterStore.getState().setStatusFilter("unread");
    });

    unmount();
    await Promise.resolve();

    expect(useSessionIndexFilterStore.getState()).toMatchObject({
      query: "",
      statusFilter: null,
    });
  });
});
