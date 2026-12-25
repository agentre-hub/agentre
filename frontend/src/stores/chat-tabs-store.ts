import { create } from "zustand";
import i18n from "@/i18n";
import { writePersistedTabs, readPersistedTabs } from "./chat-tabs-persistence";

/**
 * 新建会话标签带的「种子」：看板任务「开始会话」把任务的内容与指定值放进来。
 * 输入框预填 `text`（不自动发送）；`engineProfileId` / `execDevice` / `providerKey` /
 * `modelKey` 只有点名了才覆盖新建会话的默认（引擎配置作本会话换用的那份、设备作手动指定
 * 的那台，规则同新会话）；`issueId` 在首条消息发出、会话真正建立那一刻才建立关联。
 */
export type NewSessionSeed = {
  text: string;
  /** 仅用于从网页应用按钮填进新对话时显示来源提示，走 ChatComposer.insertText。 */
  source?: string;
  /** 仅用于「让 agent 修改」等没有归属项目、但有明确工作目录的新对话。 */
  cwd?: string;
  issueId?: number;
  engineProfileId?: number;
  execDevice?: string;
  providerKey?: string;
  modelKey?: string;
};

export type NewSessionSelection = { agentId?: number; projectId?: number };

export type TabKind =
  | { kind: "session"; sessionId: number }
  | {
      kind: "new";
      projectId: number;
      /** 0 = 还没定下来：名单到位后由标签宿主按初始选择规则补上。 */
      agentId: number;
      workMode: string;
      seed?: NewSessionSeed;
      /**
       * 初始选择还没定完时，已经点名的那几项（projectId: 0 = 点名「无项目」）；由标签宿主
       * 按初始选择规则补齐后去掉。
       */
      pendingEntry?: NewSessionSelection;
    }
  | {
      kind: "terminal";
      projectId: number;
      deviceId: string;
      terminalId: string;
      attach?: boolean;
      command?: string;
    }
  | {
      kind: "peer";
      fingerprint: string;
      // 对端会话按 conversation_id 寻址（uuid 字符串），不是本机的 chat_sessions.id。
      conversationId: string;
      deviceName: string;
    };

export type ChatTab = {
  id: string;
  meta: TabKind;
  isPreview: boolean;
  isPinned: boolean;
  pinAt: number;
  openedAt: number;
  title?: string;
};

export type ClosedTabMeta =
  | { kind: "session"; sessionId: number }
  | {
      kind: "peer";
      fingerprint: string;
      conversationId: string;
      deviceName: string;
    };

export type ClosedTabEntry = {
  meta: ClosedTabMeta;
  index: number;
  title?: string;
};

export const MAX_CLOSED_TABS = 20;

export function selectHasClosedTabs(state: {
  closedTabs: readonly ClosedTabEntry[];
}): boolean {
  return state.closedTabs.length > 0;
}

type State = {
  tabs: ChatTab[];
  activeTabId: string | null;
  /**
   * 空白页：一枚标签都没开时显示的新建对话页。形状与新建标签相同，但不在 `tabs` 里、
   * 不持久化；发出首条消息后它以同一个 id 变成标签，面板因此不必重新挂载。
   */
  blankTab: ChatTab;
  /** 最近关闭的可恢复对话标签栈（栈顶在数组末尾），上限 20，仅内存不持久化。 */
  closedTabs: ClosedTabEntry[];
  /**
   * 分叉成功新开的那条会话要把输入框接上焦点（spec 2026-12-04「分叉流程」3）。
   * 一次性请求：该会话的 ChatPanel 挂载时交给 Composer 的 autoFocusOnMount 并消费掉，
   * 此后从侧栏打开 / 切到这条会话都不再抢焦点（续聊已有会话不打断鼠标交互）。
   */
  pendingComposerFocusSessionId: number | null;
};

export type OpenSessionInNewTabOptions = {
  /** 打开后让这条会话的输入框拿焦点；不传就是普通打开，不抢焦点。 */
  focusComposer?: boolean;
};

type Actions = {
  openSession: (sessionId: number) => void;
  openSessionInNewTab: (
    sessionId: number,
    options?: OpenSessionInNewTabOptions,
  ) => void;
  /** 消费 `pendingComposerFocusSessionId`：只有点名的那条会话消费得掉。 */
  consumeComposerFocus: (sessionId: number) => void;
  openNewSession: (
    projectId: number,
    agentId: number,
    workMode: string,
    seed?: NewSessionSeed,
    pendingEntry?: NewSessionSelection,
  ) => void;
  /** 新建对话页里改选 Agent / 项目：同一个标签原地换，种子与草稿不动。 */
  setNewSessionSelection: (
    tabId: string,
    selection: NewSessionSelection,
  ) => void;
  /** 空白页重新来过：下次显示时按初始选择规则再选一次。 */
  resetBlankTab: () => void;
  promoteCurrent: () => void;
  togglePin: (id: string) => void;
  closeTab: (id: string) => void;
  closeOthers: (id: string) => void;
  closeTabsToRight: (id: string) => void;
  popClosedTab: () => ClosedTabEntry | null;
  restoreClosedTab: (entry: ClosedTabEntry) => ChatTab;
  setActive: (id: string) => void;
  moveTab: (fromIndex: number, toIndex: number) => void;
  resolveNewTab: (tabId: string, sessionId: number) => void;
  reconcileMissingSessions: (existingSessionIds: Set<number>) => void;
  openTerminal: (
    projectId: number,
    deviceId: string,
    deviceName?: string,
  ) => void;
  attachTerminal: (args: { terminalId: string; command?: string }) => void;
  /** 打开一枚远端桌面会话 Peer Tab（R19）。指纹 + 远端会话 id 唯一标识一枚 Tab，
   *  已打开时只切到它（不重复开）。关闭只 detach，不删除对端会话。 */
  openPeerTab: (args: {
    fingerprint: string;
    conversationId: string;
    title?: string;
    deviceName: string;
  }) => void;
};

// nextId: 测试用例可以 stub。生产环境用 crypto.randomUUID。
// Used by actions implemented in Tasks 2–11; declared here for testability.
let nextId = (): string => crypto.randomUUID();
export const __setNextIdFactoryForTesting = (fn: () => string) => {
  nextId = fn;
};

// 新建对话标签页的插入位置端口（spec 2026-11-17-group-new-tabs-by-project）。
// 本 store 不认识设置、会话 meta 与项目树；由 new-tab-placement-wiring 在启动时装上。
// 未装时（或卸下后）追加到最右，即今天的行为。返回值会被夹到 [0, tabs.length]。
export type NewTabPlacement = (tabs: ChatTab[], projectId: number) => number;
let newTabPlacement: NewTabPlacement | null = null;
export const setNewTabPlacement = (fn: NewTabPlacement | null) => {
  newTabPlacement = fn;
};

// now: 同上,测试可控的时间源。
let now = (): number => Date.now();
export const __setNowForTesting = (fn: () => number) => {
  now = fn;
};

function toClosedEntry(tab: ChatTab, index: number): ClosedTabEntry | null {
  if (tab.meta.kind === "session" || tab.meta.kind === "peer") {
    return {
      meta: tab.meta,
      index,
      ...(tab.title !== undefined ? { title: tab.title } : {}),
    };
  }
  return null;
}

// added 按标签条从左到右给出，压栈时反过来：找回从最左边开始，每一枚的原始索引
// 才对得上（它左边的都已经在位）。
function appendClosedTabs(
  prev: readonly ClosedTabEntry[],
  added: readonly ClosedTabEntry[],
): ClosedTabEntry[] {
  if (added.length === 0) return prev as ClosedTabEntry[];
  const next = [...prev, ...[...added].reverse()];
  return next.length > MAX_CLOSED_TABS ? next.slice(-MAX_CLOSED_TABS) : next;
}

function pinnedPrefixLength(tabs: readonly ChatTab[]): number {
  let len = 0;
  for (let i = 0; i < tabs.length; i++) {
    if (tabs[i].isPinned) len = i + 1;
    else break;
  }
  return len;
}

function findMatchingTab(
  tabs: readonly ChatTab[],
  meta: ClosedTabMeta,
): ChatTab | undefined {
  if (meta.kind === "session") {
    return tabs.find(
      (t) => t.meta.kind === "session" && t.meta.sessionId === meta.sessionId,
    );
  }
  return tabs.find(
    (t) =>
      t.meta.kind === "peer" &&
      t.meta.fingerprint === meta.fingerprint &&
      t.meta.conversationId === meta.conversationId,
  );
}

function newBlankTab(): ChatTab {
  return {
    id: nextId(),
    meta: { kind: "new", projectId: 0, agentId: 0, workMode: "" },
    isPreview: false,
    isPinned: false,
    pinAt: 0,
    openedAt: now(),
  };
}

/** 新标签按「靠拢同项目」的接线落位；没装接线就排在最后。 */
function insertNewTab(
  tabs: readonly ChatTab[],
  tab: ChatTab,
  projectId: number,
): ChatTab[] {
  const at = newTabPlacement
    ? Math.min(Math.max(newTabPlacement([...tabs], projectId), 0), tabs.length)
    : tabs.length;
  return [...tabs.slice(0, at), tab, ...tabs.slice(at)];
}

export const useChatTabsStore = create<State & Actions>((set, get) => ({
  tabs: [],
  activeTabId: null,
  blankTab: newBlankTab(),
  closedTabs: [],
  pendingComposerFocusSessionId: null,

  openSession: (sessionId) =>
    set((state) => {
      const existing = state.tabs.find(
        (t) => t.meta.kind === "session" && t.meta.sessionId === sessionId,
      );
      if (existing) {
        return { activeTabId: existing.id };
      }
      const previewIdx = state.tabs.findIndex((t) => t.isPreview);
      const newTab: ChatTab = {
        id: nextId(),
        meta: { kind: "session", sessionId },
        isPreview: true,
        isPinned: false,
        pinAt: 0,
        openedAt: now(),
      };
      if (previewIdx >= 0) {
        const tabs = [...state.tabs];
        tabs[previewIdx] = newTab;
        return { tabs, activeTabId: newTab.id };
      }
      return { tabs: [...state.tabs, newTab], activeTabId: newTab.id };
    }),
  openSessionInNewTab: (sessionId, options) =>
    set((state) => {
      const focusComposer = options?.focusComposer
        ? { pendingComposerFocusSessionId: sessionId }
        : {};
      const existing = state.tabs.find(
        (t) => t.meta.kind === "session" && t.meta.sessionId === sessionId,
      );
      if (existing) {
        return { activeTabId: existing.id, ...focusComposer };
      }
      const newTab: ChatTab = {
        id: nextId(),
        meta: { kind: "session", sessionId },
        isPreview: false,
        isPinned: false,
        pinAt: 0,
        openedAt: now(),
      };
      return {
        tabs: [...state.tabs, newTab],
        activeTabId: newTab.id,
        ...focusComposer,
      };
    }),
  consumeComposerFocus: (sessionId) =>
    set((state) =>
      state.pendingComposerFocusSessionId === sessionId
        ? { pendingComposerFocusSessionId: null }
        : state,
    ),
  openNewSession: (projectId, agentId, workMode, seed, pendingEntry) =>
    set((state) => {
      const newTab: ChatTab = {
        id: nextId(),
        meta: {
          kind: "new",
          projectId,
          agentId,
          workMode,
          ...(seed ? { seed } : {}),
          ...(pendingEntry ? { pendingEntry } : {}),
        },
        isPreview: false,
        isPinned: false,
        pinAt: 0,
        openedAt: now(),
      };
      return {
        tabs: insertNewTab(state.tabs, newTab, projectId),
        activeTabId: newTab.id,
      };
    }),
  setNewSessionSelection: (tabId, selection) =>
    set((state) => {
      const idx = state.tabs.findIndex((t) => t.id === tabId);
      const blank = state.blankTab.id === tabId;
      const meta = blank ? state.blankTab.meta : state.tabs[idx]?.meta;
      if (meta?.kind !== "new") return state;
      const { pendingEntry, ...known } = meta;
      const next: typeof meta = { ...known, ...selection };
      // Agent 还没定：把这一项也记成点名的，补齐时不会被「上次用的」盖掉。
      if (!next.agentId) next.pendingEntry = { ...pendingEntry, ...selection };
      else if (
        !pendingEntry &&
        next.agentId === meta.agentId &&
        next.projectId === meta.projectId
      ) {
        return state;
      }
      if (blank) return { blankTab: { ...state.blankTab, meta: next } };
      const tabs = [...state.tabs];
      tabs[idx] = { ...tabs[idx], meta: next };
      return { tabs };
    }),
  resetBlankTab: () => set({ blankTab: newBlankTab() }),
  promoteCurrent: () =>
    set((state) => {
      if (!state.activeTabId) return state;
      const idx = state.tabs.findIndex((t) => t.id === state.activeTabId);
      if (idx < 0 || !state.tabs[idx].isPreview) return state;
      const tabs = [...state.tabs];
      tabs[idx] = { ...tabs[idx], isPreview: false };
      return { tabs };
    }),
  togglePin: (id) =>
    set((state) => {
      const idx = state.tabs.findIndex((t) => t.id === id);
      if (idx < 0) return state;
      const cur = state.tabs[idx];
      if (cur.isPinned) {
        // unpin: 位置不动
        const tabs = [...state.tabs];
        tabs[idx] = { ...cur, isPinned: false, pinAt: 0 };
        return { tabs };
      }
      // pin: 搬到 pinned 前缀末端
      let lastPinnedPrefixIndex = -1;
      for (let i = 0; i < state.tabs.length; i++) {
        if (state.tabs[i].isPinned) lastPinnedPrefixIndex = i;
        else break;
      }
      const pinned: ChatTab = {
        ...cur,
        isPinned: true,
        pinAt: now(),
        isPreview: false,
      };
      const target = lastPinnedPrefixIndex + 1;
      const tabs = [...state.tabs];
      tabs.splice(idx, 1);
      const insertAt = idx < target ? target - 1 : target;
      tabs.splice(insertAt, 0, pinned);
      return { tabs };
    }),
  closeTab: (id) =>
    set((state) => {
      if (state.blankTab.id === id) return { blankTab: newBlankTab() };
      const idx = state.tabs.findIndex((t) => t.id === id);
      if (idx < 0) return state;
      const entry = toClosedEntry(state.tabs[idx], idx);
      const tabs = [...state.tabs.slice(0, idx), ...state.tabs.slice(idx + 1)];
      let activeTabId = state.activeTabId;
      if (state.activeTabId === id) {
        if (tabs.length === 0) {
          activeTabId = null;
        } else if (idx < tabs.length) {
          activeTabId = tabs[idx].id; // 右邻居
        } else {
          activeTabId = tabs[tabs.length - 1].id; // 左邻居
        }
      }
      const closedTabs = entry
        ? appendClosedTabs(state.closedTabs, [entry])
        : state.closedTabs;
      return { tabs, activeTabId, closedTabs };
    }),
  closeOthers: (id) =>
    set((state) => {
      const target = state.tabs.find((t) => t.id === id);
      if (!target) return state;
      const tabs: ChatTab[] = [];
      const closed: ClosedTabEntry[] = [];
      for (let i = 0; i < state.tabs.length; i++) {
        const t = state.tabs[i];
        if (t.id === id || t.isPinned) {
          tabs.push(t);
        } else {
          const entry = toClosedEntry(t, i);
          if (entry) closed.push(entry);
        }
      }
      if (tabs.length === state.tabs.length) return state;
      const activeTabId =
        state.activeTabId && tabs.some((t) => t.id === state.activeTabId)
          ? state.activeTabId
          : id;
      const closedTabs = appendClosedTabs(state.closedTabs, closed);
      return { tabs, activeTabId, closedTabs };
    }),
  closeTabsToRight: (id) =>
    set((state) => {
      const idx = state.tabs.findIndex((t) => t.id === id);
      if (idx < 0) return state;
      const tabs: ChatTab[] = [];
      const closed: ClosedTabEntry[] = [];
      for (let i = 0; i < state.tabs.length; i++) {
        const t = state.tabs[i];
        if (i <= idx || t.isPinned) {
          tabs.push(t);
        } else {
          const entry = toClosedEntry(t, i);
          if (entry) closed.push(entry);
        }
      }
      if (tabs.length === state.tabs.length) return state;
      const activeTabId =
        state.activeTabId && tabs.some((t) => t.id === state.activeTabId)
          ? state.activeTabId
          : id;
      const closedTabs = appendClosedTabs(state.closedTabs, closed);
      return { tabs, activeTabId, closedTabs };
    }),
  popClosedTab: () => {
    const stack = get().closedTabs;
    if (stack.length === 0) return null;
    const entry = stack[stack.length - 1];
    set({ closedTabs: stack.slice(0, -1) });
    return entry;
  },
  restoreClosedTab: (entry) => {
    let result!: ChatTab;
    set((state) => {
      const existing = findMatchingTab(state.tabs, entry.meta);
      if (existing) {
        result = existing;
        return { activeTabId: existing.id };
      }
      const newTab: ChatTab = {
        id: nextId(),
        meta: entry.meta,
        isPreview: false,
        isPinned: false,
        pinAt: 0,
        openedAt: now(),
        ...(entry.title !== undefined ? { title: entry.title } : {}),
      };
      const minIdx = pinnedPrefixLength(state.tabs);
      const insertAt = Math.min(
        Math.max(entry.index, minIdx),
        state.tabs.length,
      );
      const tabs = [...state.tabs];
      tabs.splice(insertAt, 0, newTab);
      result = newTab;
      return { tabs, activeTabId: newTab.id };
    });
    return result;
  },
  setActive: (id) =>
    set((state) => {
      if (!state.tabs.some((t) => t.id === id)) return state;
      return { activeTabId: id };
    }),
  moveTab: (fromIndex, toIndex) =>
    set((state) => {
      const len = state.tabs.length;
      if (
        fromIndex < 0 ||
        fromIndex >= len ||
        toIndex < 0 ||
        toIndex >= len ||
        fromIndex === toIndex
      ) {
        return state;
      }
      const tabs = [...state.tabs];
      const [moved] = tabs.splice(fromIndex, 1);
      tabs.splice(toIndex, 0, moved);

      // normalize: if moved tab was pinned but ended up outside pinned prefix, unpin it
      let lastPinnedPrefixIndex = -1;
      for (let i = 0; i < tabs.length; i++) {
        if (tabs[i].isPinned) lastPinnedPrefixIndex = i;
        else break;
      }
      const finalIdx = tabs.indexOf(moved);
      if (moved.isPinned && finalIdx > lastPinnedPrefixIndex) {
        tabs[finalIdx] = { ...moved, isPinned: false, pinAt: 0 };
      }
      return { tabs };
    }),
  resolveNewTab: (tabId, sessionId) =>
    set((state) => {
      if (state.blankTab.id === tabId) {
        const { blankTab } = state;
        const projectId =
          blankTab.meta.kind === "new" ? blankTab.meta.projectId : 0;
        const opened: ChatTab = {
          ...blankTab,
          meta: { kind: "session", sessionId },
          openedAt: now(),
        };
        return {
          tabs: insertNewTab(state.tabs, opened, projectId),
          // 等发送落定时已经去看别的对话了：不抢过来。
          activeTabId: state.activeTabId ?? opened.id,
          blankTab: newBlankTab(),
        };
      }
      const idx = state.tabs.findIndex((t) => t.id === tabId);
      if (idx < 0 || state.tabs[idx].meta.kind !== "new") return state;
      const tabs = [...state.tabs];
      tabs[idx] = {
        ...tabs[idx],
        meta: { kind: "session", sessionId },
      };
      return { tabs };
    }),
  reconcileMissingSessions: (existingSessionIds) =>
    set((state) => {
      const tabs = state.tabs.filter((t) => {
        if (t.meta.kind !== "session") return true;
        return existingSessionIds.has(t.meta.sessionId);
      });
      if (tabs.length === state.tabs.length) return state;
      let activeTabId = state.activeTabId;
      if (activeTabId && !tabs.some((t) => t.id === activeTabId)) {
        activeTabId = tabs[0]?.id ?? null;
      }
      return { tabs, activeTabId };
    }),
  openTerminal: (projectId, deviceId, deviceName) =>
    set((state) => {
      const newTab: ChatTab = {
        id: nextId(),
        meta: { kind: "terminal", projectId, deviceId, terminalId: nextId() },
        isPreview: false,
        isPinned: false,
        pinAt: 0,
        openedAt: now(),
        title: deviceName
          ? i18n.t("chatTabs.terminal.titleWithDevice", { deviceName })
          : i18n.t("chatTabs.terminal.title"),
      };
      return { tabs: [...state.tabs, newTab], activeTabId: newTab.id };
    }),
  attachTerminal: ({ terminalId, command }) =>
    set((state) => {
      // attach 复用同一 terminalId(绑定到卡片已在跑的 PTY),不 nextId() 新建 PTY。
      const newTab: ChatTab = {
        id: nextId(),
        meta: {
          kind: "terminal",
          projectId: 0,
          deviceId: "",
          terminalId,
          attach: true,
          command,
        },
        isPreview: false,
        isPinned: false,
        pinAt: 0,
        openedAt: now(),
        title: command
          ? i18n.t("chatTabs.terminal.titleWithCommand", { command })
          : i18n.t("chatTabs.terminal.title"),
      };
      return { tabs: [...state.tabs, newTab], activeTabId: newTab.id };
    }),
  openPeerTab: ({ fingerprint, conversationId, title, deviceName }) =>
    set((state) => {
      const existing = state.tabs.find(
        (t) =>
          t.meta.kind === "peer" &&
          t.meta.fingerprint === fingerprint &&
          t.meta.conversationId === conversationId,
      );
      if (existing) {
        return { activeTabId: existing.id };
      }
      const newTab: ChatTab = {
        id: nextId(),
        meta: {
          kind: "peer",
          fingerprint,
          conversationId,
          deviceName,
        },
        isPreview: false,
        isPinned: false,
        pinAt: 0,
        openedAt: now(),
        title:
          title ||
          i18n.t("chatTabs.peer.titleWithDevice", { deviceName }) ||
          i18n.t("chatTabs.peer.title"),
      };
      return { tabs: [...state.tabs, newTab], activeTabId: newTab.id };
    }),
}));

let writeTimer: ReturnType<typeof setTimeout> | undefined;

useChatTabsStore.subscribe((state) => {
  if (writeTimer !== undefined) clearTimeout(writeTimer);
  writeTimer = setTimeout(() => {
    writeTimer = undefined;
    writePersistedTabs(state.tabs, state.activeTabId);
  }, 150);
});

// hydrate: 同步从 localStorage 读, 模块 import 时跑一次。
const restored = readPersistedTabs();
if (restored && restored.tabs.length > 0) {
  useChatTabsStore.setState({
    tabs: restored.tabs,
    activeTabId: restored.activeTabId,
  });
}
