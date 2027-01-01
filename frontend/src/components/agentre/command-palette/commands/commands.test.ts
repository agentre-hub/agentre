import { describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import type { ChatTab } from "@/stores/chat-tabs-store";
import type { ActiveChatActionsEntry } from "@/stores/active-chat-actions-store";

import { buildAppearanceGroup } from "./appearance-commands";
import { buildChatListGroup } from "./chat-list-commands";
import { buildCurrentChatGroup } from "./current-chat-commands";
import { buildJumpGroup } from "./jump-commands";
import { buildNewGroup } from "./new-commands";
import { rankCommandGroups } from "./rank-commands";
import type { CommandGroup } from "./types";

const tEn = i18n.getFixedT("en");
const tZh = i18n.getFixedT("zh-CN");

function mkTab(
  meta: ChatTab["meta"],
  overrides: Partial<ChatTab> = {},
): ChatTab {
  return {
    id: "tab-1",
    meta,
    isPreview: false,
    isPinned: false,
    pinAt: 0,
    openedAt: 1,
    ...overrides,
  };
}

function mkActions(
  overrides: Partial<ActiveChatActionsEntry> = {},
): ActiveChatActionsEntry {
  return {
    canGenerateTitle: true,
    titleRegenerating: false,
    canCopyLaunchCommand: true,
    rename: vi.fn(),
    regenerateTitle: vi.fn(),
    copyLaunchCommand: vi.fn(),
    ...overrides,
  };
}

describe("⌘K command group builders", () => {
  it("Given no active tab, When building current-chat group, Then it returns null (no heading)", () => {
    expect(
      buildCurrentChatGroup({
        t: tEn,
        activeTab: undefined,
        activeTitle: "",
        chatActions: undefined,
      }),
    ).toBeNull();
  });

  it("Given a local saved session with full capabilities, When building current-chat group, Then all 5 commands appear and delete is never included", () => {
    const group = buildCurrentChatGroup({
      t: tZh,
      activeTab: mkTab({ kind: "session", sessionId: 42 }),
      activeTitle: "结算页拆分",
      chatActions: mkActions(),
    });

    expect(group?.heading).toBe("当前对话 · 结算页拆分");
    expect(group?.items.map((i) => i.label)).toEqual([
      "在列表中定位",
      "重命名",
      "重新生成标题",
      "复制启动命令",
      "置顶标签",
    ]);
    expect(group?.items.some((i) => i.label.includes("删除"))).toBe(false);
  });

  it("Given a local session without generate_title or launch command support, When building current-chat group, Then those conditional rows are omitted", () => {
    const group = buildCurrentChatGroup({
      t: tEn,
      activeTab: mkTab({ kind: "session", sessionId: 42 }, { isPinned: true }),
      activeTitle: "Sprint plan",
      chatActions: mkActions({
        canGenerateTitle: false,
        canCopyLaunchCommand: false,
      }),
    });

    expect(group?.heading).toBe("Current chat · Sprint plan");
    expect(group?.items.map((i) => i.label)).toEqual([
      "Locate in list",
      "Rename",
      "Unpin tab",
    ]);
  });

  it("Given regenerate title is busy, When building current-chat group, Then regenerate title row is marked disabled", () => {
    const group = buildCurrentChatGroup({
      t: tEn,
      activeTab: mkTab({ kind: "session", sessionId: 42 }),
      activeTitle: "Sprint plan",
      chatActions: mkActions({ titleRegenerating: true }),
    });

    const regen = group?.items.find((i) => i.key === "cmd-regenerate-title");
    expect(regen?.disabled).toBe(true);
  });

  it.each<[string, ChatTab["meta"]]>([
    [
      "new unsent chat",
      { kind: "new", projectId: 0, agentId: 1, workMode: "" },
    ],
    [
      "terminal",
      { kind: "terminal", projectId: 0, deviceId: "", terminalId: "term-1" },
    ],
    [
      "remote peer",
      {
        kind: "peer",
        fingerprint: "fp-1",
        conversationId: "conv-1",
        deviceName: "Mac Studio",
      },
    ],
  ])(
    "Given a %s active tab, When building current-chat group, Then only pin/unpin tab appears",
    (_kind, meta) => {
      const group = buildCurrentChatGroup({
        t: tEn,
        activeTab: mkTab(meta),
        activeTitle: "Tab title",
        chatActions: undefined,
      });

      expect(group?.items.map((i) => i.key)).toEqual(["cmd-pin-tab"]);
    },
  );

  it("Given jump group, When hasClosedTabs toggles, Then reopen closed tab appears only when true", () => {
    const withoutClosed = buildJumpGroup({ t: tEn, hasClosedTabs: false });
    expect(
      withoutClosed.items.find((i) => i.key === "cmd-reopen-closed-tab"),
    ).toBeUndefined();
    expect(
      withoutClosed.items.find((i) => i.key === "cmd-next-pending")?.shortcutId,
    ).toBe("session.next-pending");
    expect(
      withoutClosed.items.find((i) => i.key === "nav-settings")?.shortcutId,
    ).toBe("nav.settings");
    expect(
      withoutClosed.items.find((i) => i.key === "nav-plugins")?.shortcutId,
    ).toBeUndefined();

    const withClosed = buildJumpGroup({ t: tEn, hasClosedTabs: true });
    expect(
      withClosed.items.find((i) => i.key === "cmd-reopen-closed-tab")
        ?.shortcutId,
    ).toBe("tab.reopen");
  });

  it("Given chat-list group, When status filter and axis vary, Then the already-active filter and axis are omitted", () => {
    const defaultList = buildChatListGroup({
      t: tZh,
      statusFilter: null,
      axis: "project",
    });
    expect(defaultList.items.map((i) => i.label)).toEqual([
      "只看未读",
      "只看运行中",
      "按 Agent 分组",
      "按时间分组",
      "按机器分组",
    ]);

    const unreadAgentList = buildChatListGroup({
      t: tZh,
      statusFilter: "unread",
      axis: "agent",
    });
    expect(unreadAgentList.items.map((i) => i.label)).toEqual([
      "只看运行中",
      "显示全部",
      "按项目分组",
      "按时间分组",
      "按机器分组",
    ]);
    expect(
      unreadAgentList.items.find((i) => i.key === "cmd-axis-project")
        ?.shortcutId,
    ).toBe("nav.projects");
  });

  it("Given new and appearance groups, Then they carry the expected commands and shortcuts", () => {
    const newGroup = buildNewGroup({ t: tZh });
    expect(newGroup.items.map((i) => i.label)).toEqual([
      "新建对话",
      "新建项目",
      "新建 Agent",
    ]);
    expect(
      newGroup.items.find((i) => i.key === "cmd-new-chat")?.shortcutId,
    ).toBe("cmd.new-chat");

    const appearanceGroup = buildAppearanceGroup({
      t: tZh,
      effectiveTheme: "light",
      setThemePreference: vi.fn(),
    });
    expect(appearanceGroup.items.map((i) => i.label)).toEqual([
      "切换浅色 / 深色",
    ]);
  });
});

describe("rankCommandGroups", () => {
  function allZhGroups(titleRegenerating = false): CommandGroup[] {
    return [
      buildCurrentChatGroup({
        t: tZh,
        activeTab: mkTab({ kind: "session", sessionId: 42 }),
        activeTitle: "结算页",
        chatActions: mkActions({ titleRegenerating }),
      })!,
      buildJumpGroup({ t: tZh, hasClosedTabs: true }),
      buildChatListGroup({ t: tZh, statusFilter: null, axis: "agent" }),
      buildNewGroup({ t: tZh }),
      buildAppearanceGroup({
        t: tZh,
        effectiveTheme: "light",
        setThemePreference: vi.fn(),
      }),
    ];
  }

  it("Given empty query, Then groups stay in fixed order and preferredKey is the first enabled item", () => {
    const result = rankCommandGroups(allZhGroups(), "");
    expect(result.groups.map((g) => g.id)).toEqual([
      "current-chat",
      "jump",
      "chat-list",
      "new",
      "appearance",
    ]);
    expect(result.preferredKey).toBe("cmd-locate-in-list");
  });

  it("Given pinyin initials 'zdbq' / full pinyin 'dingwei', Then it matches the Chinese command and makes it preferredKey", () => {
    const byInitials = rankCommandGroups(allZhGroups(), "zdbq");
    expect(
      byInitials.groups.flatMap((g) => g.items.map((i) => i.label)),
    ).toContain("置顶标签");
    expect(byInitials.preferredKey).toBe("cmd-pin-tab");

    const byFullPinyin = rankCommandGroups(allZhGroups(), "dingwei");
    expect(
      byFullPinyin.groups.flatMap((g) => g.items.map((i) => i.label)),
    ).toContain("在列表中定位");
    expect(byFullPinyin.preferredKey).toBe("cmd-locate-in-list");
  });

  it("Given a query with a stronger match in a later group ('新': 重新生成标题=60 vs 新建对话=80), Then groups keep fixed order while preferredKey picks the better match", () => {
    const result = rankCommandGroups(allZhGroups(), "新");
    expect(result.groups.map((g) => g.id)).toEqual([
      "current-chat",
      "jump",
      "new",
    ]);
    expect(result.preferredKey).toBe("cmd-new-chat");
  });

  it("Given the highest-scoring item is disabled, Then preferredKey skips it and picks the next enabled match", () => {
    const result = rankCommandGroups(allZhGroups(true), "重新生成标题");
    expect(result.groups[0]?.items[0]?.key).toBe("cmd-regenerate-title");
    expect(result.selectableKeys).toEqual([]);
    expect(result.preferredKey).toBeUndefined();
  });

  it("Given unmatched text, Then ranked groups and preferredKey are empty", () => {
    const result = rankCommandGroups(allZhGroups(), "zzqqxx");
    expect(result.groups).toEqual([]);
    expect(result.selectableKeys).toEqual([]);
    expect(result.preferredKey).toBeUndefined();
  });
});
