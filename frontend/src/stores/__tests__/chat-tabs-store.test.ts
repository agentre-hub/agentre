import { afterEach, describe, expect, it, beforeEach, vi } from "vitest";
import type { app } from "../../../wailsjs/go/models";

// 接线读项目树走模块级快照；这里换成可控的虚构树。
const projectTree = vi.hoisted(() => ({ current: [] as unknown[] }));
vi.mock("@/hooks/use-project-tree", () => ({
  getProjectTreeSnapshot: () => projectTree.current,
}));

import { CHAT_TABS_STORAGE_KEY } from "../chat-tabs-persistence";
import {
  MAX_CLOSED_TABS,
  selectHasClosedTabs,
  useChatTabsStore,
  __setNextIdFactoryForTesting,
  __setNowForTesting,
  setNewTabPlacement,
} from "../chat-tabs-store";
import { installNewTabPlacement } from "../new-tab-placement-wiring";
import { useSessionMetaStore } from "../session-meta-store";
import {
  DEFAULT_TAB_SETTINGS,
  useTabSettingsStore,
} from "../tab-settings-store";

beforeEach(() => {
  localStorage.clear();
});

describe("chat-tabs-store · openSession", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
    __setNowForTesting(() => 1000);
  });

  it("空 tab 列表时, openSession 新建一个 preview tab 并激活", () => {
    useChatTabsStore.getState().openSession(42);
    const { tabs, activeTabId } = useChatTabsStore.getState();
    expect(tabs).toEqual([
      {
        id: "t1",
        meta: { kind: "session", sessionId: 42 },
        isPreview: true,
        isPinned: false,
        pinAt: 0,
        openedAt: 1000,
      },
    ]);
    expect(activeTabId).toBe("t1");
  });

  it("session 已经在某 tab 时, 直接激活那个 tab, 不新建", () => {
    useChatTabsStore.getState().openSession(42);
    useChatTabsStore.getState().openSession(43);
    useChatTabsStore.getState().openSession(42);
    const { tabs, activeTabId } = useChatTabsStore.getState();
    // 原 preview 被 43 替换, 然后第三次 openSession(42) 又把它替换回 42
    expect(tabs).toHaveLength(1);
    expect(tabs[0].meta).toEqual({ kind: "session", sessionId: 42 });
    expect(activeTabId).toBe(tabs[0].id);
  });

  it("第二次 openSession 替换 preview tab, 不增加 tab 数", () => {
    useChatTabsStore.getState().openSession(42);
    useChatTabsStore.getState().openSession(43);
    const { tabs } = useChatTabsStore.getState();
    expect(tabs).toHaveLength(1);
    expect(tabs[0].meta).toEqual({ kind: "session", sessionId: 43 });
    expect(tabs[0].isPreview).toBe(true);
  });

  it("当前没有 preview 但已有非预览 tab 时, 新开为 preview", () => {
    useChatTabsStore.getState().openSession(42);
    useChatTabsStore.getState().promoteCurrent();
    useChatTabsStore.getState().openSession(43);
    const { tabs } = useChatTabsStore.getState();
    expect(tabs).toHaveLength(2);
    expect(tabs[0].isPreview).toBe(false);
    expect(tabs[1].isPreview).toBe(true);
    expect(tabs[1].meta).toEqual({ kind: "session", sessionId: 43 });
  });
});

describe("chat-tabs-store · openSessionInNewTab", () => {
  beforeEach(() => {
    useChatTabsStore.setState({
      tabs: [],
      activeTabId: null,
      pendingComposerFocusSessionId: null,
    });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
    __setNowForTesting(() => 1000);
  });

  it("强制新建非预览 tab, 不替换预览", () => {
    useChatTabsStore.getState().openSession(42);
    useChatTabsStore.getState().openSessionInNewTab(43);
    const { tabs, activeTabId } = useChatTabsStore.getState();
    expect(tabs).toHaveLength(2);
    expect(tabs[0].meta).toEqual({ kind: "session", sessionId: 42 });
    expect(tabs[0].isPreview).toBe(true);
    expect(tabs[1].meta).toEqual({ kind: "session", sessionId: 43 });
    expect(tabs[1].isPreview).toBe(false);
    expect(activeTabId).toBe(tabs[1].id);
  });

  it("session 已在某 tab 时, openSessionInNewTab 仍激活那条, 不新建", () => {
    useChatTabsStore.getState().openSession(42);
    useChatTabsStore.getState().openSessionInNewTab(42);
    expect(useChatTabsStore.getState().tabs).toHaveLength(1);
  });

  // spec 2026-12-04「分叉流程」3：分叉出来的新 tab 一打开就把焦点交给输入框。
  // 请求按会话记一条、只能被那一个会话消费一次，别的打开路径不受影响。
  it("focusComposer 选项留下一条一次性聚焦请求，只有该会话能消费它", () => {
    useChatTabsStore
      .getState()
      .openSessionInNewTab(43, { focusComposer: true });
    expect(useChatTabsStore.getState().pendingComposerFocusSessionId).toBe(43);

    useChatTabsStore.getState().consumeComposerFocus(42);
    expect(useChatTabsStore.getState().pendingComposerFocusSessionId).toBe(43);

    useChatTabsStore.getState().consumeComposerFocus(43);
    expect(
      useChatTabsStore.getState().pendingComposerFocusSessionId,
    ).toBeNull();
  });

  it("不传 focusComposer 时不留聚焦请求", () => {
    useChatTabsStore.getState().openSessionInNewTab(43);
    expect(
      useChatTabsStore.getState().pendingComposerFocusSessionId,
    ).toBeNull();
  });
});

describe("chat-tabs-store · openNewSession", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
    __setNowForTesting(() => 1000);
  });

  it("新建 kind:'new' tab, 非预览, 携带 projectId/agentId/workMode", () => {
    useChatTabsStore.getState().openNewSession(7, 3, "worktree");
    const { tabs, activeTabId } = useChatTabsStore.getState();
    expect(tabs).toHaveLength(1);
    expect(tabs[0].meta).toEqual({
      kind: "new",
      projectId: 7,
      agentId: 3,
      workMode: "worktree",
    });
    expect(tabs[0].isPreview).toBe(false);
    expect(activeTabId).toBe(tabs[0].id);
  });
});

describe("chat-tabs-store · openNewSession · 插入位置端口", () => {
  beforeEach(() => {
    let nid = 1;
    __setNextIdFactoryForTesting(() => `n${nid++}`);
    __setNowForTesting(() => 1000);
    useChatTabsStore.setState({
      tabs: [
        {
          id: "a",
          meta: { kind: "session", sessionId: 1 },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: 0,
        },
        {
          id: "b",
          meta: { kind: "session", sessionId: 2 },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: 0,
        },
      ],
      activeTabId: "a",
    });
  });
  afterEach(() => setNewTabPlacement(null));

  it("Given 未装端口 When 新建 Then 追加到最右（今天的行为）", () => {
    useChatTabsStore.getState().openNewSession(7, 3, "");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      "a",
      "b",
      "n1",
    ]);
  });

  it("Given 端口给出位置 When 新建 Then 插到该位置并激活，其余标签页相对顺序不变", () => {
    const seen: Array<[string[], number]> = [];
    setNewTabPlacement((tabs, projectId) => {
      seen.push([tabs.map((t) => t.id), projectId]);
      return 1;
    });
    useChatTabsStore.getState().openNewSession(7, 3, "");
    const s = useChatTabsStore.getState();
    expect(seen).toEqual([[["a", "b"], 7]]);
    expect(s.tabs.map((t) => t.id)).toEqual(["a", "n1", "b"]);
    expect(s.activeTabId).toBe("n1");
    expect(s.tabs[1]).toMatchObject({ isPreview: false, isPinned: false });
  });

  it("Given 端口给出越界位置 When 新建 Then 夹到合法范围", () => {
    setNewTabPlacement(() => 99);
    useChatTabsStore.getState().openNewSession(7, 3, "");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      "a",
      "b",
      "n1",
    ]);
    setNewTabPlacement(() => -5);
    useChatTabsStore.getState().openNewSession(7, 3, "");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      "n2",
      "a",
      "b",
      "n1",
    ]);
  });
});

describe("新对话靠拢同项目 · 接线（设置 + 会话项目 + 项目树）", () => {
  const node = (id: number, children: app.ProjectTreeNode[] = []) =>
    ({ project: { id }, children }) as unknown as app.ProjectTreeNode;

  beforeEach(() => {
    let nid = 1;
    __setNextIdFactoryForTesting(() => `n${nid++}`);
    __setNowForTesting(() => 1000);
    // 1 ─ 11（子项目）；2 独立
    projectTree.current = [node(1, [node(11)]), node(2)];
    useSessionMetaStore.getState().__reset();
    useSessionMetaStore.getState().bulkUpsert([
      [
        101,
        {
          agentId: 1,
          agentName: "C",
          agentColor: "",
          title: "s1",
          projectId: 1,
        },
      ],
      [
        102,
        {
          agentId: 1,
          agentName: "C",
          agentColor: "",
          title: "s2",
          projectId: 2,
        },
      ],
      [
        103,
        {
          agentId: 1,
          agentName: "C",
          agentColor: "",
          title: "s3",
          projectId: 11,
        },
      ],
    ] as never);
    useChatTabsStore.setState({
      tabs: [
        {
          id: "a",
          meta: { kind: "session", sessionId: 101 },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: 0,
        },
        {
          id: "b",
          meta: { kind: "session", sessionId: 102 },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: 0,
        },
        {
          id: "c",
          meta: { kind: "session", sessionId: 103 },
          isPreview: true,
          isPinned: false,
          pinAt: 0,
          openedAt: 0,
        },
        {
          id: "d",
          meta: {
            kind: "terminal",
            projectId: 2,
            deviceId: "",
            terminalId: "x",
          },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: 0,
        },
        {
          id: "e",
          meta: { kind: "session", sessionId: 999 },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: 0,
        },
      ],
      activeTabId: "a",
    });
    installNewTabPlacement();
  });
  afterEach(() => {
    setNewTabPlacement(null);
    useTabSettingsStore.setState({ settings: { ...DEFAULT_TAB_SETTINGS } });
  });

  it("Given 设置关闭 When 在项目 1 新建 Then 追加到最右", () => {
    useTabSettingsStore.setState({ settings: { groupNewByProject: false } });
    useChatTabsStore.getState().openNewSession(1, 3, "");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      "a",
      "b",
      "c",
      "d",
      "e",
      "n1",
    ]);
  });

  it("Given 设置开启 When 在项目 1 新建 Then 插到子项目 11 的预览标签页之后", () => {
    useTabSettingsStore.setState({ settings: { groupNewByProject: true } });
    useChatTabsStore.getState().openNewSession(1, 3, "");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      "a",
      "b",
      "c",
      "n1",
      "d",
      "e",
    ]);
  });

  it("Given 设置开启 When 在项目 2 新建 Then 终端标签页算同组，插到它之后", () => {
    useTabSettingsStore.setState({ settings: { groupNewByProject: true } });
    useChatTabsStore.getState().openNewSession(2, 3, "");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      "a",
      "b",
      "c",
      "d",
      "n1",
      "e",
    ]);
  });

  it("Given 设置开启 When 不在项目下新建(0) Then 追加到最右", () => {
    useTabSettingsStore.setState({ settings: { groupNewByProject: true } });
    useChatTabsStore.getState().openNewSession(0, 3, "");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      "a",
      "b",
      "c",
      "d",
      "e",
      "n1",
    ]);
  });

  it("Given 设置开启 When 连续在同项目新建两次 Then 第二个排在第一个右边", () => {
    useTabSettingsStore.setState({ settings: { groupNewByProject: true } });
    useChatTabsStore.getState().openNewSession(2, 3, "");
    useChatTabsStore.getState().openNewSession(2, 3, "");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      "a",
      "b",
      "c",
      "d",
      "n1",
      "n2",
      "e",
    ]);
  });
});

describe("chat-tabs-store · promoteCurrent", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
  });

  it("把当前 active preview tab 翻成非预览", () => {
    useChatTabsStore.getState().openSession(42);
    useChatTabsStore.getState().promoteCurrent();
    expect(useChatTabsStore.getState().tabs[0].isPreview).toBe(false);
  });

  it("没有 active tab 时 promoteCurrent 是 noop", () => {
    useChatTabsStore.getState().promoteCurrent();
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
  });

  it("active 已经是非预览时 promoteCurrent 不变", () => {
    useChatTabsStore.getState().openSession(42);
    useChatTabsStore.getState().promoteCurrent();
    const before = useChatTabsStore.getState().tabs[0];
    useChatTabsStore.getState().promoteCurrent();
    expect(useChatTabsStore.getState().tabs[0]).toEqual(before);
  });
});

describe("chat-tabs-store · togglePin", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
    let t = 1000;
    __setNowForTesting(() => t++);
  });

  it("Pin: 把 isPinned 翻 true 并写 pinAt=now", () => {
    useChatTabsStore.getState().openSession(42);
    const id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().togglePin(id);
    const t = useChatTabsStore.getState().tabs[0];
    expect(t.isPinned).toBe(true);
    expect(t.pinAt).toBeGreaterThan(0);
  });

  it("Unpin: 二次 toggle 翻回 false 并清空 pinAt", () => {
    useChatTabsStore.getState().openSession(42);
    const id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().togglePin(id);
    useChatTabsStore.getState().togglePin(id);
    expect(useChatTabsStore.getState().tabs[0].isPinned).toBe(false);
    expect(useChatTabsStore.getState().tabs[0].pinAt).toBe(0);
  });

  it("Pin 自动 promote (pinned 不可能是预览)", () => {
    useChatTabsStore.getState().openSession(42);
    const id = useChatTabsStore.getState().tabs[0].id;
    expect(useChatTabsStore.getState().tabs[0].isPreview).toBe(true);
    useChatTabsStore.getState().togglePin(id);
    expect(useChatTabsStore.getState().tabs[0].isPreview).toBe(false);
  });

  it("pin 一个中间位置的 tab, 自动搬到 pinned 前缀末端", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const t1Id = useChatTabsStore.getState().tabs[0].id;
    const t3Id = useChatTabsStore.getState().tabs[2].id;
    useChatTabsStore.getState().togglePin(t1Id);
    // tabs = [P1, X2, X3]. Pin t3 → 应到 index 1, tabs = [P1, P3, X2]
    useChatTabsStore.getState().togglePin(t3Id);
    const tabs = useChatTabsStore.getState().tabs;
    expect(
      tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([1, 3, 2]);
    expect(tabs.map((t) => t.isPinned)).toEqual([true, true, false]);
  });

  it("unpin 时位置不动", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const t1Id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().togglePin(t1Id);
    useChatTabsStore.getState().togglePin(t1Id); // unpin
    const tabs = useChatTabsStore.getState().tabs;
    // 原位置 index 0, unpin 后还是 index 0
    expect((tabs[0].meta as { sessionId: number }).sessionId).toBe(1);
    expect(tabs[0].isPinned).toBe(false);
  });
});

describe("chat-tabs-store · setActive", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
  });

  it("切换到指定 tab id", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const firstId = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().setActive(firstId);
    expect(useChatTabsStore.getState().activeTabId).toBe(firstId);
  });

  it("不存在的 id 是 noop", () => {
    useChatTabsStore.getState().openSession(1);
    const before = useChatTabsStore.getState().activeTabId;
    useChatTabsStore.getState().setActive("nonexistent");
    expect(useChatTabsStore.getState().activeTabId).toBe(before);
  });
});

describe("chat-tabs-store · closeTab", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
  });

  it("关闭非 active tab: tabs 减 1, activeTabId 不变", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const second = useChatTabsStore.getState().tabs[1];
    const beforeActive = useChatTabsStore.getState().activeTabId;
    useChatTabsStore.getState().closeTab(second.id);
    expect(useChatTabsStore.getState().tabs).toHaveLength(2);
    expect(useChatTabsStore.getState().activeTabId).toBe(beforeActive);
  });

  it("关闭 active tab: 激活右邻居", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const second = useChatTabsStore.getState().tabs[1];
    useChatTabsStore.getState().setActive(second.id);
    useChatTabsStore.getState().closeTab(second.id);
    const tabs = useChatTabsStore.getState().tabs;
    // 第二个被关, 右邻居 (原本 index=2 → 现在 index=1) 应当激活
    expect(useChatTabsStore.getState().activeTabId).toBe(tabs[1].id);
  });

  it("关闭 active 末尾 tab: 激活左邻居", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const last = useChatTabsStore.getState().tabs[1];
    useChatTabsStore.getState().closeTab(last.id);
    expect(useChatTabsStore.getState().activeTabId).toBe(
      useChatTabsStore.getState().tabs[0].id,
    );
  });

  it("关闭最后一个 tab: activeTabId 变 null", () => {
    useChatTabsStore.getState().openSession(1);
    const onlyId = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().closeTab(onlyId);
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
    expect(useChatTabsStore.getState().activeTabId).toBe(null);
  });
});

describe("chat-tabs-store · closeOthers", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
  });

  it("保留目标 tab 与所有 pinned tab, 关闭其余", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    useChatTabsStore.getState().openSessionInNewTab(4);
    const tabs = useChatTabsStore.getState().tabs;
    // pin 第一个
    useChatTabsStore.getState().togglePin(tabs[0].id);
    // closeOthers 第三个: 留下 pinned(t1) + 目标(t3)
    useChatTabsStore.getState().closeOthers(tabs[2].id);
    const sessionIds = useChatTabsStore
      .getState()
      .tabs.map((t) => (t.meta as { sessionId: number }).sessionId);
    expect(sessionIds).toEqual([1, 3]);
  });

  it("active 在被关闭 tab 中时, 切到目标 tab", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const tabs = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().setActive(tabs[0].id);
    useChatTabsStore.getState().closeOthers(tabs[2].id);
    expect(useChatTabsStore.getState().activeTabId).toBe(tabs[2].id);
  });

  it("active 是目标 tab 时不变", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const tabs = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().setActive(tabs[1].id);
    useChatTabsStore.getState().closeOthers(tabs[1].id);
    expect(useChatTabsStore.getState().activeTabId).toBe(tabs[1].id);
  });
});

describe("chat-tabs-store · closeTabsToRight", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
  });

  it("关闭目标右侧的非 pinned tab, 保留 pinned", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    useChatTabsStore.getState().openSessionInNewTab(4);
    let tabs = useChatTabsStore.getState().tabs;
    // pin 第四个 (右侧)
    useChatTabsStore.getState().togglePin(tabs[3].id);
    // 在 togglePin 之后重新获取 tabs，因为 pin 会搬位置
    // 现在 tabs = [P4, X1, X2, X3], 要对 X2 (sessionId=2) closeTabsToRight
    tabs = useChatTabsStore.getState().tabs;
    const tab2 = tabs.find(
      (t) => (t.meta as { sessionId: number }).sessionId === 2,
    );
    useChatTabsStore.getState().closeTabsToRight(tab2!.id);
    const sessionIds = useChatTabsStore
      .getState()
      .tabs.map((t) => (t.meta as { sessionId: number }).sessionId);
    expect(sessionIds).toEqual([4, 1, 2]);
  });

  it("active 在右侧被关闭 tab 中时, 切到目标 tab", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const tabs = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().setActive(tabs[2].id);
    useChatTabsStore.getState().closeTabsToRight(tabs[0].id);
    expect(useChatTabsStore.getState().activeTabId).toBe(tabs[0].id);
  });

  it("目标已是最右 tab 时是 noop", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const tabs = useChatTabsStore.getState().tabs;
    const beforeActive = useChatTabsStore.getState().activeTabId;
    useChatTabsStore.getState().closeTabsToRight(tabs[1].id);
    expect(useChatTabsStore.getState().tabs).toHaveLength(2);
    expect(useChatTabsStore.getState().activeTabId).toBe(beforeActive);
  });
});

describe("chat-tabs-store · resolveNewTab", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
  });

  it("把 kind:'new' tab 翻成 kind:'session', tabId 不变", () => {
    useChatTabsStore.getState().openNewSession(7, 3, "shared");
    const tabId = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().resolveNewTab(tabId, 99);
    const t = useChatTabsStore.getState().tabs[0];
    expect(t.id).toBe(tabId);
    expect(t.meta).toEqual({ kind: "session", sessionId: 99 });
    expect(t.isPreview).toBe(false);
  });

  it("非 kind:'new' tab 是 noop", () => {
    useChatTabsStore.getState().openSession(1);
    const tabId = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().resolveNewTab(tabId, 99);
    expect(useChatTabsStore.getState().tabs[0].meta).toEqual({
      kind: "session",
      sessionId: 1,
    });
  });
});

describe("chat-tabs-store · reconcileMissingSessions", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
  });

  it("DB 不存在的 session tab 被剔除", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    useChatTabsStore.getState().reconcileMissingSessions(new Set([1, 3]));
    const tabs = useChatTabsStore.getState().tabs;
    expect(
      tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([1, 3]);
  });

  it("剔除的 tab 是 active 时, 回退到 sortedTabs[0] 或 null", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const secondId = useChatTabsStore.getState().tabs[1].id;
    useChatTabsStore.getState().setActive(secondId);
    useChatTabsStore.getState().reconcileMissingSessions(new Set([1]));
    expect(useChatTabsStore.getState().activeTabId).toBe(
      useChatTabsStore.getState().tabs[0].id,
    );
  });

  it("kind:'new' tab 不受 reconcile 影响", () => {
    useChatTabsStore.getState().openNewSession(7, 3, "");
    useChatTabsStore.getState().reconcileMissingSessions(new Set());
    expect(useChatTabsStore.getState().tabs).toHaveLength(1);
  });

  it("保留 terminal tab(不因 session 缺失被移除)", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openTerminal(5, "", undefined);
    useChatTabsStore.getState().openSessionInNewTab(2);
    // session 2 gone; session 1 kept; terminal must also survive
    useChatTabsStore.getState().reconcileMissingSessions(new Set([1]));
    const s = useChatTabsStore.getState();
    expect(s.tabs.map((t) => t.meta.kind)).toEqual(["session", "terminal"]);
  });
});

describe("chat-tabs-store · moveTab", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
    __setNowForTesting(() => 1000);
  });

  it("把 index 0 的 tab 移到 index 2, 数组顺序更新, isPinned 不变", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    useChatTabsStore.getState().moveTab(0, 2);
    expect(
      useChatTabsStore
        .getState()
        .tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([2, 3, 1]);
  });

  it("from === to 时无副作用, 不改 state 引用", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const before = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().moveTab(1, 1);
    expect(useChatTabsStore.getState().tabs).toBe(before);
  });

  it("越界 from/to 不抛, state 不变", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    const before = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().moveTab(5, 0);
    useChatTabsStore.getState().moveTab(0, 5);
    expect(useChatTabsStore.getState().tabs).toBe(before);
  });

  it("拖动 pinned tab 到 pinned 前缀之外, isPinned 自动变 false 且 pinAt 清零", () => {
    // tabs = [P1, P2, X, Y, Z],把 P2 拖到 index 4
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    useChatTabsStore.getState().openSessionInNewTab(4);
    useChatTabsStore.getState().openSessionInNewTab(5);
    const t1Id = useChatTabsStore.getState().tabs[0].id;
    const t2Id = useChatTabsStore.getState().tabs[1].id;
    useChatTabsStore.getState().togglePin(t1Id);
    useChatTabsStore.getState().togglePin(t2Id);

    // 此时 tabs = [P1, P2, X, Y, Z], pinned 前缀末端 = 1。
    // 拖 P2 (index 1) 到 index 4。
    useChatTabsStore.getState().moveTab(1, 4);
    const tabs = useChatTabsStore.getState().tabs;
    const moved = tabs[4];
    expect((moved.meta as { sessionId: number }).sessionId).toBe(2);
    expect(moved.isPinned).toBe(false);
    expect(moved.pinAt).toBe(0);
    // P1 仍然在 index 0, 仍 pinned
    expect(tabs[0].isPinned).toBe(true);
  });

  it("拖动 pinned tab 在 pinned 前缀内换位, 保持 pinned", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const t1Id = useChatTabsStore.getState().tabs[0].id;
    const t2Id = useChatTabsStore.getState().tabs[1].id;
    const t3Id = useChatTabsStore.getState().tabs[2].id;
    useChatTabsStore.getState().togglePin(t1Id);
    useChatTabsStore.getState().togglePin(t2Id);
    useChatTabsStore.getState().togglePin(t3Id);
    // tabs = [P1, P2, P3], 全 pinned。拖 P1 → index 2。
    useChatTabsStore.getState().moveTab(0, 2);
    const tabs = useChatTabsStore.getState().tabs;
    expect(tabs.map((t) => t.isPinned)).toEqual([true, true, true]);
    expect((tabs[2].meta as { sessionId: number }).sessionId).toBe(1);
  });

  it("拖动非 pinned tab 进入 pinned 前缀, 不自动 pin", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const t1Id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().togglePin(t1Id);
    // tabs = [P1, X2, X3]。拖 X3 (index 2) 到 index 0。
    useChatTabsStore.getState().moveTab(2, 0);
    const tabs = useChatTabsStore.getState().tabs;
    expect(tabs[0].isPinned).toBe(false);
    expect((tabs[0].meta as { sessionId: number }).sessionId).toBe(3);
  });
});

describe("chat-tabs-store · openTerminal", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    __setNowForTesting(() => 1000);
  });

  it("openTerminal 新增 terminal tab 并激活", () => {
    let n = 0;
    __setNextIdFactoryForTesting(() => `id-${++n}`);
    useChatTabsStore.getState().openTerminal(7, "", undefined);
    const s = useChatTabsStore.getState();
    expect(s.tabs).toHaveLength(1);
    expect(s.tabs[0].meta).toMatchObject({
      kind: "terminal",
      projectId: 7,
      deviceId: "",
    });
    expect((s.tabs[0].meta as { terminalId: string }).terminalId).toBeTruthy();
    expect(s.tabs[0].title).toBe("Terminal");
    expect(s.tabs[0].isPreview).toBe(false);
    expect(s.activeTabId).toBe(s.tabs[0].id);
  });

  it("openTerminal 远端带设备名进标题", () => {
    let n = 0;
    __setNextIdFactoryForTesting(() => `id-${++n}`);
    useChatTabsStore.getState().openTerminal(7, "42", "MacMini");
    const tab = useChatTabsStore.getState().tabs.at(-1)!;
    expect(tab.meta).toMatchObject({ kind: "terminal", deviceId: "42" });
    expect(tab.title).toBe("Terminal · MacMini");
  });
});

describe("chat-tabs-store · 最近关闭标签栈（closedTabs）", () => {
  beforeEach(() => {
    useChatTabsStore.setState({
      tabs: [],
      activeTabId: null,
      closedTabs: [],
    });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
    __setNowForTesting(() => 2000);
  });

  it("Given 关闭 session 与 peer 标签 When closeTab Then 按顺序入栈并保留原始索引与 peer 标题", () => {
    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(false);

    useChatTabsStore.getState().openSessionInNewTab(10);
    useChatTabsStore.getState().openPeerTab({
      fingerprint: "fp-1",
      conversationId: "conv-1",
      deviceName: "Mini",
      title: "远端讨论",
    });
    useChatTabsStore.getState().openSession(11); // preview session

    const [t0, t1, t2] = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().closeTab(t1.id); // idx 1 (peer)
    useChatTabsStore.getState().closeTab(t2.id); // idx 1 (preview session)
    useChatTabsStore.getState().closeTab(t0.id); // idx 0 (session)

    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(true);
    expect(useChatTabsStore.getState().closedTabs).toEqual([
      {
        meta: {
          kind: "peer",
          fingerprint: "fp-1",
          conversationId: "conv-1",
          deviceName: "Mini",
        },
        index: 1,
        title: "远端讨论",
      },
      { meta: { kind: "session", sessionId: 11 }, index: 1 },
      { meta: { kind: "session", sessionId: 10 }, index: 0 },
    ]);
  });

  it("Given 关闭未发送的 new 与 terminal 标签 When closeTab Then 不入栈；resolveNewTab 转成 session 后关闭才入栈", () => {
    useChatTabsStore.getState().openNewSession(1, 2, "");
    useChatTabsStore.getState().openTerminal(1, "", undefined);
    useChatTabsStore
      .getState()
      .attachTerminal({ terminalId: "pty-1", command: "ls" });
    useChatTabsStore.getState().openNewSession(1, 2, "");

    const [newTab, termTab, attachTab, resolvedTab] =
      useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().resolveNewTab(resolvedTab.id, 88);

    useChatTabsStore.getState().closeTab(newTab.id);
    useChatTabsStore.getState().closeTab(termTab.id);
    useChatTabsStore.getState().closeTab(attachTab.id);
    expect(useChatTabsStore.getState().closedTabs).toEqual([]);

    useChatTabsStore.getState().closeTab(resolvedTab.id);
    expect(useChatTabsStore.getState().closedTabs).toEqual([
      { meta: { kind: "session", sessionId: 88 }, index: 0 },
    ]);
  });

  it("Given 预览标签被 openSession 替换或被 reconcileMissingSessions 剔除 Then 均不入栈", () => {
    useChatTabsStore.getState().openSession(1);
    useChatTabsStore.getState().openSession(2); // 替换 preview 1
    useChatTabsStore.getState().openSessionInNewTab(3);
    useChatTabsStore.getState().reconcileMissingSessions(new Set([2])); // 剔除 3

    expect(useChatTabsStore.getState().closedTabs).toEqual([]);
    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(false);
  });

  it("Given 连续关闭超过 20 个标签 When 入栈 Then 只保留最近 20 个，丢弃最旧记录", () => {
    for (let sid = 1; sid <= 25; sid++) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
      const id = useChatTabsStore.getState().tabs[0].id;
      useChatTabsStore.getState().closeTab(id);
    }

    const stack = useChatTabsStore.getState().closedTabs;
    expect(MAX_CLOSED_TABS).toBe(20);
    expect(stack).toHaveLength(20);
    expect(
      stack.map((e) => (e.meta as { sessionId: number }).sessionId),
    ).toEqual(Array.from({ length: 20 }, (_, i) => i + 6));
  });

  // 批量关闭要从左往右找回：每一枚放回原始索引时，它左边的都已经在位。
  it("Given closeOthers 关闭目标两侧的标签 When 依次找回 Then 还原成关闭前的顺序，不记录 new / terminal", () => {
    const store = useChatTabsStore.getState();
    store.openSessionInNewTab(1);
    store.openSessionInNewTab(2);
    store.openSessionInNewTab(3);
    store.openPeerTab({
      fingerprint: "fp-2",
      conversationId: "conv-2",
      deviceName: "Box",
      title: "远端",
    });
    const before = useChatTabsStore.getState().tabs.map((t) => t.meta);
    store.openNewSession(1, 1, "");
    store.openTerminal(1, "", undefined);
    store.closeOthers(useChatTabsStore.getState().tabs[1].id);

    for (let i = 0; i < 3; i++) {
      const entry = useChatTabsStore.getState().popClosedTab();
      expect(entry).not.toBeNull();
      useChatTabsStore.getState().restoreClosedTab(entry!);
    }

    expect(useChatTabsStore.getState().tabs.map((t) => t.meta)).toEqual(before);
    expect(useChatTabsStore.getState().popClosedTab()).toBeNull();
  });

  it("Given closeTabsToRight 关闭右侧多个标签 When 依次找回 Then 还原成关闭前的顺序", () => {
    const store = useChatTabsStore.getState();
    for (const id of [1, 2, 3, 4]) store.openSessionInNewTab(id);
    const before = useChatTabsStore.getState().tabs.map((t) => t.meta);
    store.closeTabsToRight(useChatTabsStore.getState().tabs[0].id);

    for (let i = 0; i < 3; i++) {
      const entry = useChatTabsStore.getState().popClosedTab();
      expect(entry).not.toBeNull();
      useChatTabsStore.getState().restoreClosedTab(entry!);
    }

    expect(useChatTabsStore.getState().tabs.map((t) => t.meta)).toEqual(before);
    expect(useChatTabsStore.getState().popClosedTab()).toBeNull();
  });

  it("Given restoreClosedTab When 恢复到原始位置 Then 插为普通非预览非置顶标签并激活，且夹在 pinned 前缀之后与长度之内", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const [t1, t2] = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().togglePin(t1.id);
    useChatTabsStore.getState().togglePin(t2.id);
    // tabs = [P1, P2, X3]

    // 尝试恢复一个原在 index=0 的（曾置顶）标签：不得插入 pinned 前缀内，也不恢复置顶
    const restoredPinned = useChatTabsStore.getState().restoreClosedTab({
      meta: { kind: "session", sessionId: 9 },
      index: 0,
    });
    expect(restoredPinned.isPinned).toBe(false);
    expect(restoredPinned.isPreview).toBe(false);
    expect(restoredPinned.pinAt).toBe(0);
    expect(useChatTabsStore.getState().activeTabId).toBe(restoredPinned.id);
    expect(
      useChatTabsStore
        .getState()
        .tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([1, 2, 9, 3]);

    // 越界 index 夹到末尾
    const restoredEnd = useChatTabsStore.getState().restoreClosedTab({
      meta: { kind: "session", sessionId: 10 },
      index: 99,
    });
    expect(useChatTabsStore.getState().activeTabId).toBe(restoredEnd.id);
    expect(
      useChatTabsStore
        .getState()
        .tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([1, 2, 9, 3, 10]);
  });

  it("Given 目标会话或 peer 已打开 When restoreClosedTab Then 只激活已有标签不重复插入", () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openPeerTab({
      fingerprint: "fp-1",
      conversationId: "conv-1",
      deviceName: "Mini",
      title: "远端",
    });
    const [s1, p1] = useChatTabsStore.getState().tabs;
    expect(useChatTabsStore.getState().activeTabId).toBe(p1.id);

    const resSession = useChatTabsStore.getState().restoreClosedTab({
      meta: { kind: "session", sessionId: 1 },
      index: 5,
    });
    expect(resSession.id).toBe(s1.id);
    expect(useChatTabsStore.getState().tabs).toHaveLength(2);
    expect(useChatTabsStore.getState().activeTabId).toBe(s1.id);

    const resPeer = useChatTabsStore.getState().restoreClosedTab({
      meta: {
        kind: "peer",
        fingerprint: "fp-1",
        conversationId: "conv-1",
        deviceName: "Mini",
      },
      index: 0,
      title: "远端",
    });
    expect(resPeer.id).toBe(p1.id);
    expect(useChatTabsStore.getState().tabs).toHaveLength(2);
    expect(useChatTabsStore.getState().activeTabId).toBe(p1.id);
  });

  it("Given closedTabs 有记录 When 触发持久化防抖 Then localStorage 不写入 closedTabs", () => {
    vi.useFakeTimers();
    try {
      useChatTabsStore.getState().openSessionInNewTab(1);
      useChatTabsStore.getState().openSessionInNewTab(2);
      const secondId = useChatTabsStore.getState().tabs[1].id;
      useChatTabsStore.getState().closeTab(secondId);

      vi.advanceTimersByTime(300);

      const raw = localStorage.getItem(CHAT_TABS_STORAGE_KEY);
      expect(raw).toBeTruthy();
      const parsed = JSON.parse(raw!) as Record<string, unknown>;
      expect(parsed).not.toHaveProperty("closedTabs");
      expect(raw).not.toContain("closedTabs");
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("chat-tabs-store · setNewSessionSelection", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
  });

  it("Given a new-session tab with a seed, When agent or project changes, Then the same tab carries the new pair and the same seed object", () => {
    const seed = { text: "task", issueId: 9 };
    useChatTabsStore.getState().openNewSession(1, 5, "", seed);
    const id = useChatTabsStore.getState().tabs[0].id;

    useChatTabsStore.getState().setNewSessionSelection(id, { agentId: 6 });
    useChatTabsStore.getState().setNewSessionSelection(id, { projectId: 2 });

    const { tabs, activeTabId } = useChatTabsStore.getState();
    expect(tabs).toHaveLength(1);
    expect(tabs[0].id).toBe(id);
    expect(activeTabId).toBe(id);
    expect(tabs[0].meta).toMatchObject({
      kind: "new",
      agentId: 6,
      projectId: 2,
    });
    expect((tabs[0].meta as { seed?: unknown }).seed).toBe(seed);
  });

  it("Given a session tab or an unchanged pair, When the selection is set, Then nothing changes", () => {
    useChatTabsStore.getState().openSessionInNewTab(42);
    useChatTabsStore.getState().openNewSession(1, 5, "");
    const before = useChatTabsStore.getState().tabs;
    const [session, fresh] = before;
    useChatTabsStore
      .getState()
      .setNewSessionSelection(session.id, { agentId: 6 });
    useChatTabsStore
      .getState()
      .setNewSessionSelection(fresh.id, { agentId: 5, projectId: 1 });
    expect(useChatTabsStore.getState().tabs).toBe(before);
  });
});

// 空白页：没有标签页时显示的新建对话页，不在 tabs 里（规格 2026-12-23-home-redesign）。
describe("chat-tabs-store · blankTab", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    useChatTabsStore.getState().resetBlankTab();
    setNewTabPlacement(null);
  });

  it("Given the blank page, When agent and project are picked, Then the pair is kept on it and no tab appears", () => {
    const { blankTab, setNewSessionSelection } = useChatTabsStore.getState();
    setNewSessionSelection(blankTab.id, { agentId: 6, projectId: 2 });
    const state = useChatTabsStore.getState();
    expect(state.blankTab.id).toBe(blankTab.id);
    expect(state.blankTab.meta).toMatchObject({ agentId: 6, projectId: 2 });
    expect(state.tabs).toEqual([]);
  });

  it("Given no tab is open, When the first message creates a session, Then a tab with the same id opens on it and a fresh blank page is ready", () => {
    const { blankTab, setNewSessionSelection, resolveNewTab } =
      useChatTabsStore.getState();
    setNewSessionSelection(blankTab.id, { agentId: 6 });
    resolveNewTab(blankTab.id, 77);
    const state = useChatTabsStore.getState();
    expect(state.tabs).toEqual([
      expect.objectContaining({
        id: blankTab.id,
        meta: { kind: "session", sessionId: 77 },
        isPreview: false,
      }),
    ]);
    expect(state.activeTabId).toBe(blankTab.id);
    expect(state.blankTab.id).not.toBe(blankTab.id);
    expect(state.blankTab.meta).toMatchObject({ agentId: 0, projectId: 0 });
  });

  it("Given another conversation was opened while the message was on its way, When the session is created, Then its tab is added without taking over", () => {
    const { blankTab, openSession, resolveNewTab } =
      useChatTabsStore.getState();
    openSession(5);
    const active = useChatTabsStore.getState().activeTabId;
    resolveNewTab(blankTab.id, 77);
    const state = useChatTabsStore.getState();
    expect(state.tabs.map((t) => t.meta)).toEqual([
      { kind: "session", sessionId: 5 },
      { kind: "session", sessionId: 77 },
    ]);
    expect(state.activeTabId).toBe(active);
  });

  it("Given the message went to another desktop, When the page is closed, Then the blank page starts over and no tab is recorded as closed", () => {
    const { blankTab, closeTab } = useChatTabsStore.getState();
    const closed = useChatTabsStore.getState().closedTabs;
    closeTab(blankTab.id);
    const state = useChatTabsStore.getState();
    expect(state.blankTab.id).not.toBe(blankTab.id);
    expect(state.closedTabs).toBe(closed);
  });
});
