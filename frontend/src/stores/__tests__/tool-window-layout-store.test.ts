import { beforeEach, describe, expect, it } from "vitest";

import { useChatSidebarStore } from "../chat-sidebar-store";
import {
  DEFAULT_DIVIDER_RATIOS,
  DEFAULT_RIGHT_WIDTH,
  DEFAULT_TOOL_WINDOW_MODES,
  DEFAULT_TOOL_WINDOW_SLOTS,
  DIVIDER_LIMITS,
  MIN_FLOAT_SIZE,
  RIGHT_WIDTH_LIMITS,
  TOOL_WINDOW_IDS,
  TOOL_WINDOW_LAYOUT_KEY,
  fitRightWidth,
  resolvePresentation,
  selectRegionState,
  useToolWindowLayout,
  type ToolWindowId,
} from "../tool-window-layout-store";

function persistLayout(state: unknown) {
  localStorage.setItem(
    TOOL_WINDOW_LAYOUT_KEY,
    JSON.stringify({ state, version: 0 }),
  );
}

function shownWindows(): ToolWindowId[] {
  const { shown } = useToolWindowLayout.getState();
  return Object.values(shown).filter((id): id is ToolWindowId => id !== null);
}

async function rehydrate() {
  useToolWindowLayout.rehydrate();
}

function resetToDefaults() {
  useToolWindowLayout.setState({
    ...useToolWindowLayout.getInitialState(),
    slotOf: { ...DEFAULT_TOOL_WINDOW_SLOTS },
    shown: {
      rightTop: "outline",
      rightBottom: null,
      bottomLeft: null,
      bottomRight: null,
    },
    focusRequest: null,
    mode: { ...DEFAULT_TOOL_WINDOW_MODES },
    floatRect: {},
    ratios: { ...DEFAULT_DIVIDER_RATIOS },
    rightWidth: DEFAULT_RIGHT_WIDTH,
    sessionListCollapsed: false,
    focusSnapshot: null,
    regionMemory: {
      rightTop: null,
      rightBottom: null,
      bottomLeft: null,
      bottomRight: null,
    },
    maximized: null,
  });
}

function regionState(region: "right" | "bottom") {
  return selectRegionState(region)(useToolWindowLayout.getState());
}

describe("tool-window-layout-store", () => {
  beforeEach(() => {
    resetToDefaults();
    // setState 会经 persist 落盘；清在它之后，每条用例从「本机什么都没存」开始。
    localStorage.clear();
  });

  describe("槽位与默认", () => {
    it("Given 八个工具窗, Then 默认槽位是 右上 大纲/变更/审阅/网页预览、右下 目录/关联/会话信息、底部左 终端、底部右为空", () => {
      expect(TOOL_WINDOW_IDS).toHaveLength(8);
      expect(DEFAULT_TOOL_WINDOW_SLOTS).toEqual({
        outline: "rightTop",
        changes: "rightTop",
        review: "rightTop",
        webPreview: "rightTop",
        directory: "rightBottom",
        relations: "rightBottom",
        sessionInfo: "rightBottom",
        terminal: "bottomLeft",
      });
      const inBottomRight = TOOL_WINDOW_IDS.filter(
        (id) => DEFAULT_TOOL_WINDOW_SLOTS[id] === "bottomRight",
      );
      expect(inBottomRight).toEqual([]);
    });

    it("Given 全新安装（本机没有存过布局）, When 读回, Then 布局是默认值、右上显示变更、右下显示目录", async () => {
      useToolWindowLayout.setState({
        shown: {
          rightTop: null,
          rightBottom: "directory",
          bottomLeft: null,
          bottomRight: null,
        },
      });
      localStorage.clear();
      await rehydrate();
      expect(useToolWindowLayout.getState().slotOf).toEqual(
        DEFAULT_TOOL_WINDOW_SLOTS,
      );
      expect(useToolWindowLayout.getState().shown).toEqual({
        rightTop: "changes",
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: null,
      });
    });
  });

  describe("显示 / 隐藏", () => {
    it("Given 大纲在右上显示, When 点变更, Then 变更替换右上的大纲并请求焦点", () => {
      useToolWindowLayout.getState().toggle("changes");
      const s = useToolWindowLayout.getState();
      expect(s.shown.rightTop).toBe("changes");
      expect(s.focusRequest).toBe("changes");
    });

    it("Given 大纲在右上显示, When 点目录, Then 目录显示在右下、大纲仍在右上", () => {
      useToolWindowLayout.getState().toggle("directory");
      const s = useToolWindowLayout.getState();
      expect(s.shown.rightTop).toBe("outline");
      expect(s.shown.rightBottom).toBe("directory");
    });

    it("Given 大纲已显示, When 再点大纲, Then 它被隐藏、不请求焦点", () => {
      useToolWindowLayout.getState().toggle("outline");
      const s = useToolWindowLayout.getState();
      expect(s.shown.rightTop).toBeNull();
      expect(s.focusRequest).toBeNull();
    });

    it("Given 变更未显示, When hide(变更), Then 右上的大纲不受影响", () => {
      useToolWindowLayout.getState().hide("changes");
      expect(useToolWindowLayout.getState().shown.rightTop).toBe("outline");
    });

    it("Given 显示状态改变, Then 写进本机布局键（全局一份）", () => {
      useToolWindowLayout.getState().toggle("directory");
      const raw = localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY) ?? "";
      expect(raw).toContain('"rightBottom":"directory"');
      // 焦点请求是瞬时的，不进持久化。
      expect(raw).not.toContain("focusRequest");
    });

    it("Given 焦点请求已被工具窗消费, When clearFocusRequest, Then 请求清空", () => {
      useToolWindowLayout.getState().toggle("changes");
      useToolWindowLayout.getState().clearFocusRequest();
      expect(useToolWindowLayout.getState().focusRequest).toBeNull();
    });
  });

  describe("持久化读回：非法或缺失时逐项回落", () => {
    it("Given 已存的合法布局, When 读回, Then 原样恢复", async () => {
      persistLayout({
        slotOf: { ...DEFAULT_TOOL_WINDOW_SLOTS, changes: "bottomRight" },
        shown: {
          rightTop: null,
          rightBottom: "directory",
          bottomLeft: null,
          bottomRight: "changes",
        },
      });
      await rehydrate();
      const s = useToolWindowLayout.getState();
      expect(s.slotOf.changes).toBe("bottomRight");
      expect(s.shown).toEqual({
        rightTop: null,
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: "changes",
      });
    });

    it("Given 某个工具窗的槽位非法、另一个缺失, When 读回, Then 只有这两项回落到默认槽位，其余保持", async () => {
      persistLayout({
        slotOf: {
          outline: "nowhere",
          changes: "bottomRight",
          directory: "rightTop",
        },
        shown: {
          rightTop: "directory",
          rightBottom: null,
          bottomLeft: null,
          bottomRight: null,
        },
      });
      await rehydrate();
      const { slotOf, shown } = useToolWindowLayout.getState();
      expect(slotOf.outline).toBe("rightTop");
      expect(slotOf.changes).toBe("bottomRight");
      expect(slotOf.directory).toBe("rightTop");
      expect(slotOf.terminal).toBe("bottomLeft");
      expect(shown.rightTop).toBe("directory");
    });

    it("Given 某槽位显示的是未知工具窗, When 读回, Then 该槽位回落到默认，其它槽位保持", async () => {
      persistLayout({
        slotOf: DEFAULT_TOOL_WINDOW_SLOTS,
        shown: {
          rightTop: "bogus",
          rightBottom: "directory",
          bottomLeft: null,
          bottomRight: null,
        },
      });
      await rehydrate();
      expect(useToolWindowLayout.getState().shown).toEqual({
        rightTop: "changes",
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: null,
      });
    });

    it("Given 某槽位显示的工具窗并不住在这个槽位, When 读回, Then 该槽位不显示任何工具窗", async () => {
      persistLayout({
        slotOf: DEFAULT_TOOL_WINDOW_SLOTS,
        shown: {
          rightTop: "outline",
          rightBottom: "changes",
          bottomLeft: null,
          bottomRight: null,
        },
      });
      await rehydrate();
      const { shown } = useToolWindowLayout.getState();
      expect(shown.rightTop).toBe("outline");
      expect(shown.rightBottom).toBeNull();
    });

    it("Given 已存布局缺了 shown 整项, When 读回, Then 显示状态回落到默认、槽位照用已存的", async () => {
      persistLayout({
        slotOf: { ...DEFAULT_TOOL_WINDOW_SLOTS, changes: "rightBottom" },
      });
      await rehydrate();
      const { slotOf, shown } = useToolWindowLayout.getState();
      expect(slotOf.changes).toBe("rightBottom");
      // 默认显示的变更已被挪走，右上的默认值与它住的槽位对不上 → 不显示；
      // 右下默认的目录仍住在右下 → 显示。
      expect(shown.rightTop).toBeNull();
      expect(shown.rightBottom).toBe("directory");
    });

    it("Given 已存值不是对象（被手改坏了）, When 读回, Then 整体回落到默认", async () => {
      persistLayout("garbage");
      await rehydrate();
      const s = useToolWindowLayout.getState();
      expect(s.slotOf).toEqual(DEFAULT_TOOL_WINDOW_SLOTS);
      expect(shownWindows()).toEqual(["changes", "directory"]);
    });
  });

  it("Given 已存值不是合法 JSON, When 读回, Then 不报错、保持现有布局，也不覆盖已存的内容", async () => {
    localStorage.setItem(TOOL_WINDOW_LAYOUT_KEY, "{broken");
    await expect(rehydrate()).resolves.toBeUndefined();
    expect(shownWindows()).toEqual(["outline"]);
    expect(localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY)).toBe("{broken");
  });

  describe("此刻不认识的窗口（例如应用已删除）", () => {
    const saved = {
      slotOf: { ...DEFAULT_TOOL_WINDOW_SLOTS, "app:vnc": "bottomRight" },
      shown: {
        rightTop: "changes",
        rightBottom: null,
        bottomLeft: null,
        bottomRight: "app:vnc",
      },
      mode: { ...DEFAULT_TOOL_WINDOW_MODES, "app:vnc": "float" },
      floatRect: { "app:vnc": { x: 5, y: 6, width: 300, height: 300 } },
    };

    it("Given 已存布局里有它的槽位、显示、模式与浮动位置, When 读回、改动别的窗口再重启, Then 它的记录原样保留", async () => {
      persistLayout(saved);
      await rehydrate();
      useToolWindowLayout.getState().toggle("directory");
      await rehydrate();

      const s = useToolWindowLayout.getState();
      expect(s.shown.rightBottom).toBe("directory");
      expect(s.slotOf).toEqual(saved.slotOf);
      expect(s.shown.bottomRight).toBe("app:vnc");
      expect(s.mode).toEqual(saved.mode);
      expect(s.floatRect).toEqual(saved.floatRect);
    });
  });

  describe("与 chat-sidebar-store 互不影响", () => {
    // 布局只认自己的键。chat-sidebar-state 归 chat-sidebar-store，用户只要改过一次
    // 「显示忽略项」它就存在，那时布局键往往还没写过。
    it.each<[string, Record<string, unknown>]>([
      ["只有「显示忽略项」", { showIgnored: true }],
      [
        "还带着不认识的字段",
        { open: false, activeTab: "outline", showIgnored: true },
      ],
    ])(
      "Given 没存过布局、chat-sidebar-state 里%s, When 读回, Then 布局是默认值、不因读回落盘，偏好原样保留",
      async (_name, state) => {
        const sidebar = JSON.stringify({ state, version: 0 });
        localStorage.setItem("chat-sidebar-state", sidebar);

        await rehydrate();

        expect(shownWindows()).toEqual(["changes", "directory"]);
        expect(useToolWindowLayout.getState().slotOf).toEqual(
          DEFAULT_TOOL_WINDOW_SLOTS,
        );
        expect(localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY)).toBeNull();
        expect(localStorage.getItem("chat-sidebar-state")).toBe(sidebar);
        await useChatSidebarStore.persist.rehydrate();
        expect(useChatSidebarStore.getState().showIgnored).toBe(true);
      },
    );

    it("Given 全新安装、没动过布局只切过「变更」的显示方式, When 重启读回, Then 仍是默认布局", async () => {
      // 这项偏好归 chat-sidebar-store；这时布局键还没写过。
      useChatSidebarStore.getState().setChangesView("list");
      expect(localStorage.getItem("chat-sidebar-state")).not.toBeNull();
      expect(localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY)).toBeNull();

      await rehydrate();
      expect(shownWindows()).toEqual(["changes", "directory"]);
    });

    it("Given 用户存过布局, When 读回并改动, Then 只写布局键", async () => {
      const sidebar = JSON.stringify({
        state: { showIgnored: true },
        version: 0,
      });
      localStorage.setItem("chat-sidebar-state", sidebar);
      persistLayout({
        slotOf: DEFAULT_TOOL_WINDOW_SLOTS,
        shown: {
          rightTop: null,
          rightBottom: "directory",
          bottomLeft: null,
          bottomRight: null,
        },
      });

      await rehydrate();
      expect(shownWindows()).toEqual(["directory"]);

      useToolWindowLayout.getState().toggle("outline");
      await rehydrate();
      expect(shownWindows()).toEqual(["outline", "directory"]);
      expect(localStorage.getItem("chat-sidebar-state")).toBe(sidebar);
    });
  });

  describe("视图模式", () => {
    it("Given 全新布局, Then 每个工具窗都是「停靠·固定」", () => {
      const { mode } = useToolWindowLayout.getState();
      for (const id of TOOL_WINDOW_IDS) expect(mode[id]).toBe("pinned");
    });

    it("Given 变更是固定模式, When 设为浮动, Then 只有变更变了，并写进本机布局", () => {
      useToolWindowLayout.getState().setMode("changes", "float");
      const { mode } = useToolWindowLayout.getState();
      expect(mode.changes).toBe("float");
      expect(mode.outline).toBe("pinned");
      const raw = localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY) ?? "";
      expect(raw).toContain('"changes":"float"');
    });
  });

  describe("呈现（不看窗口宽度）", () => {
    it("Given 三种模式, Then 停靠·固定 不浮动不收起、停靠·失焦自动收起 只收起、浮动 只浮动", () => {
      expect(resolvePresentation("pinned")).toEqual({
        floating: false,
        autoHide: false,
      });
      expect(resolvePresentation("autoHide")).toEqual({
        floating: false,
        autoHide: true,
      });
      expect(resolvePresentation("float")).toEqual({
        floating: true,
        autoHide: false,
      });
    });
  });

  describe("移到槽位", () => {
    it("Given 大纲在右上显示, When 移到底部右, Then 它住进底部右并显示、右上空出、请求焦点", () => {
      useToolWindowLayout.getState().moveTo("outline", "bottomRight");
      const s = useToolWindowLayout.getState();
      expect(s.slotOf.outline).toBe("bottomRight");
      expect(s.shown.bottomRight).toBe("outline");
      expect(s.shown.rightTop).toBeNull();
      expect(s.focusRequest).toBe("outline");
    });

    it("Given 目录在右下显示, When 把未显示的变更移到右下, Then 变更替换目录", () => {
      useToolWindowLayout.getState().show("directory");
      useToolWindowLayout.getState().moveTo("changes", "rightBottom");
      const s = useToolWindowLayout.getState();
      expect(s.shown.rightBottom).toBe("changes");
      expect(s.shown.rightTop).toBe("outline");
    });

    it("Given 大纲住在右上, When 移到右上（原组）, Then 什么都不变", () => {
      const before = useToolWindowLayout.getState();
      useToolWindowLayout.getState().moveTo("outline", "rightTop");
      const after = useToolWindowLayout.getState();
      expect(after.slotOf).toBe(before.slotOf);
      expect(after.shown).toBe(before.shown);
      expect(after.focusRequest).toBeNull();
    });
  });

  describe("浮动位置与大小", () => {
    it("Given 浮动窗, When 记下位置与大小, Then 读得回来并写进本机布局", () => {
      useToolWindowLayout
        .getState()
        .setFloatRect("directory", { x: 40, y: 30, width: 320, height: 400 });
      expect(useToolWindowLayout.getState().floatRect.directory).toEqual({
        x: 40,
        y: 30,
        width: 320,
        height: 400,
      });
      const raw = localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY) ?? "";
      expect(raw).toContain(
        '"directory":{"x":40,"y":30,"width":320,"height":400}',
      );
    });

    it("Given 拖得比最小尺寸还小或拖出左上角, Then 尺寸收在最小值、位置不为负", () => {
      useToolWindowLayout
        .getState()
        .setFloatRect("directory", { x: -20, y: -5, width: 10, height: 10 });
      expect(useToolWindowLayout.getState().floatRect.directory).toEqual({
        x: 0,
        y: 0,
        width: MIN_FLOAT_SIZE.width,
        height: MIN_FLOAT_SIZE.height,
      });
    });
  });

  describe("分隔比例", () => {
    it("Given 全新布局, Then 三条按比例的分隔条都是默认比例", () => {
      expect(useToolWindowLayout.getState().ratios).toEqual(
        DEFAULT_DIVIDER_RATIOS,
      );
    });

    it("Given 拖动底部分隔条, When 设比例, Then 只改这一条并写进本机布局", () => {
      useToolWindowLayout.getState().setRatio("bottom", 0.4);
      const { ratios } = useToolWindowLayout.getState();
      expect(ratios.bottom).toBe(0.4);
      expect(ratios.rightSplit).toBe(DEFAULT_DIVIDER_RATIOS.rightSplit);
      const raw = localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY) ?? "";
      expect(raw).toContain('"bottom":0.4');
    });

    it("Given 拖过了头, Then 比例收在这条分隔条的上下限内", () => {
      useToolWindowLayout.getState().setRatio("rightSplit", 2);
      useToolWindowLayout.getState().setRatio("bottom", -1);
      const { ratios } = useToolWindowLayout.getState();
      expect(ratios.rightSplit).toBe(DIVIDER_LIMITS.rightSplit.max);
      expect(ratios.bottom).toBe(DIVIDER_LIMITS.bottom.min);
    });
  });

  describe("右侧列宽（像素）", () => {
    it("Given 全新布局, Then 右侧列宽 300px；改成 420 后写进本机布局", () => {
      expect(DEFAULT_RIGHT_WIDTH).toBe(300);
      expect(useToolWindowLayout.getState().rightWidth).toBe(300);
      useToolWindowLayout.getState().setRightWidth(420);
      expect(useToolWindowLayout.getState().rightWidth).toBe(420);
      const raw = localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY) ?? "";
      expect(raw).toContain('"rightWidth":420');
    });

    it("Given 设得过小或过大, Then 收在上下限内", () => {
      useToolWindowLayout.getState().setRightWidth(10);
      expect(useToolWindowLayout.getState().rightWidth).toBe(
        RIGHT_WIDTH_LIMITS.min,
      );
      useToolWindowLayout.getState().setRightWidth(99999);
      expect(useToolWindowLayout.getState().rightWidth).toBe(
        RIGHT_WIDTH_LIMITS.max,
      );
    });

    it.each([
      ["放得下", 300, 1026, 300],
      ["默认窗口带会话列表：先让右侧列变窄，对话保住 360px", 300, 610, 250],
      ["再窄：右侧列停在下限 220px", 300, 446, 220],
      ["还没布局（宽 0）：按保存的宽度", 300, 0, 300],
    ])("Given %s, Then 实际列宽正确", (_name, saved, area, expected) => {
      expect(fitRightWidth(saved, area)).toBe(expected);
    });

    it.each([["wide"], [5], [99999], [null]])(
      "Given 读回的列宽是 %s, Then 回落到默认",
      async (rightWidth) => {
        persistLayout({ rightWidth });
        await rehydrate();
        expect(useToolWindowLayout.getState().rightWidth).toBe(
          DEFAULT_RIGHT_WIDTH,
        );
      },
    );

    it("Given 已存列宽 420、比例里多了一条不认识的分隔条, When 读回, Then 用 420、多出的那条丢弃", async () => {
      persistLayout({ rightWidth: 420, ratios: { right: 0.4 } });
      await rehydrate();
      const s = useToolWindowLayout.getState();
      expect(s.rightWidth).toBe(420);
      expect(s.ratios).toEqual(DEFAULT_DIVIDER_RATIOS);
    });
  });

  describe("专注", () => {
    it("Given 右上大纲、右下目录显示, When 进入专注, Then 全部隐藏；再按一次恢复之前的显示", () => {
      useToolWindowLayout.getState().show("directory");
      useToolWindowLayout.getState().toggleFocusMode();
      expect(shownWindows()).toEqual([]);

      useToolWindowLayout.getState().toggleFocusMode();
      expect(useToolWindowLayout.getState().shown).toEqual({
        rightTop: "outline",
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: null,
      });
    });

    it("Given 处于专注, When 打开任一工具窗, Then 退出专注：再按专注是把它隐藏，而不是恢复旧的", () => {
      useToolWindowLayout.getState().toggleFocusMode();
      useToolWindowLayout.getState().toggle("changes");
      expect(shownWindows()).toEqual(["changes"]);
      expect(useToolWindowLayout.getState().focusSnapshot).toBeNull();

      useToolWindowLayout.getState().toggleFocusMode();
      expect(shownWindows()).toEqual([]);
      useToolWindowLayout.getState().toggleFocusMode();
      expect(shownWindows()).toEqual(["changes"]);
    });

    it("Given 在专注里重启, When 读回后再按专注, Then 恢复进入专注之前的显示", async () => {
      useToolWindowLayout.getState().show("directory");
      useToolWindowLayout.getState().toggleFocusMode();
      // 重启：内存里的状态没了，只剩本机存下的布局。
      const saved = localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY);
      resetToDefaults();
      localStorage.setItem(TOOL_WINDOW_LAYOUT_KEY, saved ?? "");
      await rehydrate();
      expect(shownWindows()).toEqual([]);

      useToolWindowLayout.getState().toggleFocusMode();
      expect(useToolWindowLayout.getState().shown).toEqual({
        rightTop: "outline",
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: null,
      });
    });

    it("Given 读回的专注快照非法, Then 逐项回落：坏槽位不显示，整份不可读时不在专注", async () => {
      persistLayout({
        shown: {
          rightTop: null,
          rightBottom: null,
          bottomLeft: null,
          bottomRight: null,
        },
        focusSnapshot: {
          rightTop: "outline",
          rightBottom: "nope",
          bottomLeft: "outline",
          bottomRight: null,
        },
      });
      await rehydrate();
      expect(useToolWindowLayout.getState().focusSnapshot).toEqual({
        rightTop: "outline",
        rightBottom: null,
        bottomLeft: null,
        bottomRight: null,
      });

      persistLayout({ focusSnapshot: "garbage" });
      await rehydrate();
      expect(useToolWindowLayout.getState().focusSnapshot).toBeNull();
    });
  });

  describe("最大化", () => {
    it("Given 大纲显示, When 最大化, Then 记为最大化；再来一次还原；隐藏它也会还原", () => {
      useToolWindowLayout.getState().toggleMaximize("outline");
      expect(useToolWindowLayout.getState().maximized).toBe("outline");
      useToolWindowLayout.getState().toggleMaximize("outline");
      expect(useToolWindowLayout.getState().maximized).toBeNull();

      useToolWindowLayout.getState().toggleMaximize("outline");
      useToolWindowLayout.getState().hide("outline");
      expect(useToolWindowLayout.getState().maximized).toBeNull();
    });

    it("Given 目录没显示, When 最大化目录, Then 什么都不变", () => {
      useToolWindowLayout.getState().toggleMaximize("directory");
      expect(useToolWindowLayout.getState().maximized).toBeNull();
    });
  });

  describe("恢复默认布局", () => {
    it("Given 改过槽位、模式、比例、浮动位置, When 恢复默认, Then 都回到默认，会话列表收起状态不动", () => {
      const s = useToolWindowLayout.getState();
      s.moveTo("outline", "bottomLeft");
      s.setMode("changes", "float");
      s.setRatio("bottom", 0.5);
      s.setRightWidth(500);
      s.setFloatRect("changes", { x: 1, y: 2, width: 300, height: 300 });
      s.toggleSessionList();

      useToolWindowLayout.getState().restoreDefaults();
      const after = useToolWindowLayout.getState();
      expect(after.slotOf).toEqual(DEFAULT_TOOL_WINDOW_SLOTS);
      expect(after.mode).toEqual(DEFAULT_TOOL_WINDOW_MODES);
      expect(after.ratios).toEqual(DEFAULT_DIVIDER_RATIOS);
      expect(after.rightWidth).toBe(DEFAULT_RIGHT_WIDTH);
      expect(after.floatRect).toEqual({});
      expect(after.shown).toEqual({
        rightTop: "changes",
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: null,
      });
      expect(after.sessionListCollapsed).toBe(true);
    });
  });

  describe("会话列表收起", () => {
    it("Given 默认展开, When 切换两次, Then 先收起再展开，并写进本机布局", () => {
      expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(false);
      useToolWindowLayout.getState().toggleSessionList();
      expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(true);
      expect(localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY) ?? "").toContain(
        '"sessionListCollapsed":true',
      );
      useToolWindowLayout.getState().toggleSessionList();
      expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(false);
    });
  });

  describe("区域开关（底部 / 右侧）", () => {
    it("Given 右上大纲、右下目录显示, When 隐藏右侧区域, Then 两个都隐藏、右侧读为未显示；再显示时两个都恢复", () => {
      useToolWindowLayout.getState().show("directory");
      expect(regionState("right")).toEqual({ shown: true, available: true });

      useToolWindowLayout.getState().toggleRegion("right");
      expect(shownWindows()).toEqual([]);
      expect(regionState("right")).toEqual({ shown: false, available: true });

      useToolWindowLayout.getState().toggleRegion("right");
      expect(useToolWindowLayout.getState().shown).toEqual({
        rightTop: "outline",
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: null,
      });
      expect(regionState("right").shown).toBe(true);
    });

    it("Given 右侧与底部都显示着, When 隐藏底部区域, Then 只有底部的窗口隐藏、右侧不动", () => {
      useToolWindowLayout.getState().show("terminal");
      useToolWindowLayout.getState().toggleRegion("bottom");
      expect(shownWindows()).toEqual(["outline"]);
      expect(regionState("bottom").shown).toBe(false);
      expect(regionState("right").shown).toBe(true);
    });

    it("Given 底部最大化着终端, When 隐藏底部区域, Then 最大化一并还原", () => {
      useToolWindowLayout.getState().show("terminal");
      useToolWindowLayout.getState().toggleMaximize("terminal");
      useToolWindowLayout.getState().toggleRegion("bottom");
      expect(useToolWindowLayout.getState().maximized).toBeNull();
    });

    it("Given 出厂布局且从没隐藏过底部, When 显示底部区域, Then 显示底部按图标条顺序的第一个（终端）并请求焦点", () => {
      expect(regionState("bottom")).toEqual({ shown: false, available: true });
      useToolWindowLayout.getState().toggleRegion("bottom");
      expect(useToolWindowLayout.getState().shown.bottomLeft).toBe("terminal");
      expect(useToolWindowLayout.getState().focusRequest).toBe("terminal");
    });

    it("Given 右侧什么都没显示过, When 显示右侧区域, Then 显示右侧按图标条顺序的第一个（大纲）", () => {
      useToolWindowLayout.getState().hide("outline");
      useToolWindowLayout.getState().toggleRegion("right");
      expect(shownWindows()).toEqual(["outline"]);
    });

    it("Given 大纲被移到右下、右侧都没显示, When 无记录地显示右侧, Then 取图标条第一组（右上）的第一个：变更", () => {
      useToolWindowLayout.setState({
        slotOf: {
          ...DEFAULT_TOOL_WINDOW_SLOTS,
          outline: "rightBottom",
        },
        shown: {
          rightTop: null,
          rightBottom: null,
          bottomLeft: null,
          bottomRight: null,
        },
      });
      useToolWindowLayout.getState().toggleRegion("right");
      expect(shownWindows()).toEqual(["changes"]);
    });

    it("Given 记住的窗口后来被移出了这个区域, When 显示区域, Then 不把它拉回来，按无记录处理", () => {
      useToolWindowLayout.getState().show("terminal");
      useToolWindowLayout.getState().toggleRegion("bottom");
      useToolWindowLayout.getState().moveTo("terminal", "rightBottom");
      useToolWindowLayout.getState().hide("terminal");
      useToolWindowLayout.getState().moveTo("relations", "bottomRight");
      useToolWindowLayout.getState().hide("relations");

      useToolWindowLayout.getState().toggleRegion("bottom");
      expect(useToolWindowLayout.getState().slotOf.terminal).toBe(
        "rightBottom",
      );
      expect(useToolWindowLayout.getState().shown.bottomRight).toBe(
        "relations",
      );
      expect(useToolWindowLayout.getState().shown.rightBottom).toBeNull();
    });

    it("Given 底部两个槽位都没有分配工具窗, Then 底部开关不可用，点它什么都不变", () => {
      useToolWindowLayout.getState().moveTo("terminal", "rightBottom");
      expect(regionState("bottom")).toEqual({ shown: false, available: false });

      const before = useToolWindowLayout.getState().shown;
      useToolWindowLayout.getState().toggleRegion("bottom");
      expect(useToolWindowLayout.getState().shown).toBe(before);
    });

    it("Given 读数不变, Then 选择器返回同一个对象（直接给 useStore 用不会反复渲染）", () => {
      const a = regionState("right");
      useToolWindowLayout.getState().setRightWidth(420);
      expect(regionState("right")).toBe(a);
    });

    it("Given 隐藏过右侧区域, When 重启后再显示, Then 恢复隐藏前的窗口", async () => {
      useToolWindowLayout.getState().toggle("changes");
      useToolWindowLayout.getState().show("directory");
      useToolWindowLayout.getState().toggleRegion("right");
      const saved = localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY);
      resetToDefaults();
      localStorage.setItem(TOOL_WINDOW_LAYOUT_KEY, saved ?? "");
      await rehydrate();
      expect(shownWindows()).toEqual([]);

      useToolWindowLayout.getState().toggleRegion("right");
      expect(useToolWindowLayout.getState().shown).toEqual({
        rightTop: "changes",
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: null,
      });
    });

    it("Given 读回的区域记录有未知工具窗、有不住在该槽位的、有合法的, Then 只留下合法的", async () => {
      persistLayout({
        regionMemory: {
          rightTop: "nope",
          rightBottom: "directory",
          bottomLeft: "outline",
          bottomRight: null,
        },
      });
      await rehydrate();
      expect(useToolWindowLayout.getState().regionMemory).toEqual({
        rightTop: null,
        rightBottom: "directory",
        bottomLeft: null,
        bottomRight: null,
      });

      persistLayout({ regionMemory: "garbage" });
      await rehydrate();
      expect(useToolWindowLayout.getState().regionMemory).toEqual({
        rightTop: null,
        rightBottom: null,
        bottomLeft: null,
        bottomRight: null,
      });
    });

    it("Given 隐藏过右侧区域, When 恢复默认布局, Then 记录清空", () => {
      useToolWindowLayout.getState().toggle("changes");
      useToolWindowLayout.getState().toggleRegion("right");
      useToolWindowLayout.getState().restoreDefaults();
      expect(useToolWindowLayout.getState().regionMemory).toEqual({
        rightTop: null,
        rightBottom: null,
        bottomLeft: null,
        bottomRight: null,
      });

      useToolWindowLayout.getState().toggleRegion("right");
      useToolWindowLayout.getState().toggleRegion("right");
      expect(shownWindows()).toEqual(["changes", "directory"]);
    });

    it("Given 处于专注, Then 底部、右侧都读为未显示；When 点右侧, Then 与在图标条上打开工具窗相同：显示并退出专注", () => {
      useToolWindowLayout.getState().show("terminal");
      useToolWindowLayout.getState().toggleFocusMode();
      expect(regionState("right").shown).toBe(false);
      expect(regionState("bottom").shown).toBe(false);

      useToolWindowLayout.getState().toggleRegion("right");
      const s = useToolWindowLayout.getState();
      expect(shownWindows()).toEqual(["outline"]);
      expect(s.focusSnapshot).toBeNull();
      expect(s.focusRequest).toBe("outline");

      // 退出专注后再按专注，是把它隐藏，而不是恢复旧的（与点图标同一口径）。
      useToolWindowLayout.getState().toggleFocusMode();
      useToolWindowLayout.getState().toggleFocusMode();
      expect(shownWindows()).toEqual(["outline"]);
    });
  });

  describe("没有项目的对话", () => {
    const layout = () => useToolWindowLayout.getState();
    const saved = () =>
      JSON.parse(localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY)!).state;

    beforeEach(() => {
      // 有项目的对话：右侧大纲 + 目录，底部终端。
      layout().show("directory");
      layout().show("terminal");
    });

    it("Given 从没在这类对话里开过右侧, When 切过去, Then 右侧收起、底部不变；切回有项目的对话原样恢复", () => {
      layout().setScope("free");
      expect(shownWindows()).toEqual(["terminal"]);

      layout().setScope("project");
      expect(shownWindows()).toEqual(["outline", "directory", "terminal"]);
    });

    it("Given 用户在没有项目的对话里打开了会话信息, When 来回切换, Then 两边各按自己的来", () => {
      layout().setScope("free");
      layout().toggle("sessionInfo");
      layout().setScope("project");
      expect(shownWindows()).toEqual(["outline", "directory", "terminal"]);
      layout().toggle("directory");
      layout().setScope("free");
      expect(shownWindows()).toEqual(["sessionInfo", "terminal"]);
    });

    it("Given 停在没有项目的对话里, When 重启, Then 已存的 shown 仍是有项目那份（旧版本读得懂），两边都恢复", async () => {
      layout().setScope("free");
      layout().toggle("sessionInfo");
      expect(saved().shown).toMatchObject({
        rightTop: "outline",
        rightBottom: "directory",
        bottomLeft: "terminal",
      });

      const raw = localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY)!;
      useToolWindowLayout.setState(useToolWindowLayout.getInitialState());
      localStorage.setItem(TOOL_WINDOW_LAYOUT_KEY, raw);
      await rehydrate();
      expect(shownWindows()).toEqual(["outline", "directory", "terminal"]);
      layout().setScope("free");
      expect(shownWindows()).toEqual(["sessionInfo", "terminal"]);
    });

    it("Given 旧版本存的布局没有这一份、或它坏了, When 读回, Then 没有项目的对话右侧收起，其余照旧", async () => {
      for (const freeRight of [undefined, 3, { shown: { rightTop: "x" } }]) {
        persistLayout({
          shown: {
            rightTop: "changes",
            rightBottom: "directory",
            bottomLeft: null,
            bottomRight: null,
          },
          freeRight,
        });
        await rehydrate();
        expect(shownWindows()).toEqual(["changes", "directory"]);
        layout().setScope("free");
        expect(shownWindows()).toEqual([]);
        layout().setScope("project");
      }
    });

    it("Given 右侧收着, When 用标题栏开关显示右侧, Then 开大纲而不是有项目那边记住的窗口；再收起、回到有项目的对话都不受影响", () => {
      layout().toggleRegion("right");
      layout().setScope("free");
      layout().toggleRegion("right");
      expect(shownWindows()).toEqual(["outline", "terminal"]);
      layout().toggleRegion("right");
      layout().setScope("project");
      layout().toggleRegion("right");
      expect(shownWindows()).toEqual(["outline", "directory", "terminal"]);
    });

    it("Given 正在专注, When 换到没有项目的对话再退出专注, Then 仍是专注，退出后只恢复它自己的窗口", () => {
      layout().toggleFocusMode();
      layout().setScope("free");
      expect(shownWindows()).toEqual([]);
      layout().toggleFocusMode();
      expect(shownWindows()).toEqual(["terminal"]);
      layout().setScope("project");
      expect(shownWindows()).toEqual(["outline", "directory", "terminal"]);
    });

    it("Given 在没有项目的对话里把目录移到右上, Then 有项目的对话里正显示着的目录跟着移过去，而不是消失", () => {
      layout().setScope("free");
      layout().moveTo("directory", "rightTop");
      expect(shownWindows()).toEqual(["directory", "terminal"]);
      layout().setScope("project");
      expect(layout().shown).toMatchObject({
        rightTop: "directory",
        rightBottom: null,
      });
    });

    it("Given 大纲最大化着, When 换到右侧收起的对话, Then 不留着一个看不见的最大化", () => {
      layout().toggleMaximize("outline");
      layout().setScope("free");
      expect(layout().maximized).toBeNull();
    });

    it("When 在没有项目的对话里恢复默认布局, Then 右侧收起，有项目的对话回到出厂的变更 + 目录", () => {
      layout().setScope("free");
      layout().toggle("sessionInfo");
      layout().restoreDefaults();
      expect(shownWindows()).toEqual([]);
      layout().setScope("project");
      expect(shownWindows()).toEqual(["changes", "directory"]);
    });
  });

  describe("其余字段读回：非法或缺失时逐项回落", () => {
    it("Given 已存的模式、比例、浮动位置、会话列表收起, When 读回, Then 原样恢复", async () => {
      persistLayout({
        slotOf: DEFAULT_TOOL_WINDOW_SLOTS,
        shown: {
          rightTop: "outline",
          rightBottom: null,
          bottomLeft: null,
          bottomRight: null,
        },
        mode: { ...DEFAULT_TOOL_WINDOW_MODES, directory: "autoHide" },
        ratios: { bottom: 0.4, rightSplit: 0.6, bottomSplit: 0.3 },
        floatRect: { changes: { x: 10, y: 20, width: 300, height: 360 } },
        sessionListCollapsed: true,
      });
      await rehydrate();
      const s = useToolWindowLayout.getState();
      expect(s.mode.directory).toBe("autoHide");
      expect(s.ratios).toEqual({
        bottom: 0.4,
        rightSplit: 0.6,
        bottomSplit: 0.3,
      });
      expect(s.floatRect.changes).toEqual({
        x: 10,
        y: 20,
        width: 300,
        height: 360,
      });
      expect(s.sessionListCollapsed).toBe(true);
    });

    it("Given 一个工具窗的模式非法、另一个缺失, When 读回, Then 只有它们回落到固定", async () => {
      persistLayout({
        mode: { outline: "sideways", changes: "float" },
      });
      await rehydrate();
      const { mode } = useToolWindowLayout.getState();
      expect(mode.outline).toBe("pinned");
      expect(mode.changes).toBe("float");
      expect(mode.directory).toBe("pinned");
    });

    it("Given 一条比例越界、一条不是数字, When 读回, Then 只有这两条回落到默认", async () => {
      persistLayout({
        ratios: { rightSplit: 5, bottom: "wide", bottomSplit: 0.3 },
      });
      await rehydrate();
      expect(useToolWindowLayout.getState().ratios).toEqual({
        bottom: DEFAULT_DIVIDER_RATIOS.bottom,
        rightSplit: DEFAULT_DIVIDER_RATIOS.rightSplit,
        bottomSplit: 0.3,
      });
    });

    it("Given 一个浮动位置坏了、另一个好的、还有一个未知工具窗, When 读回, Then 只留下好的那个", async () => {
      persistLayout({
        floatRect: {
          changes: { x: "a", y: 0, width: 300, height: 300 },
          directory: { x: 5, y: 6, width: 300, height: 300 },
          bogus: { x: 1, y: 1, width: 300, height: 300 },
        },
      });
      await rehydrate();
      expect(useToolWindowLayout.getState().floatRect).toEqual({
        directory: { x: 5, y: 6, width: 300, height: 300 },
      });
    });

    it("Given 会话列表收起不是布尔值, When 读回, Then 回落到展开", async () => {
      persistLayout({ sessionListCollapsed: "yes" });
      await rehydrate();
      expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(false);
    });

    it("Given 旧版本存下来的 7 窗布局没有 review 字段, When 读回, Then 其余 7 个窗口保留原位且审阅落到默认槽位与模式", async () => {
      persistLayout({
        slotOf: {
          outline: "rightBottom",
          changes: "bottomRight",
          webPreview: "rightTop",
          directory: "rightTop",
          relations: "bottomLeft",
          sessionInfo: "rightBottom",
          terminal: "bottomRight",
        },
        shown: {
          rightTop: "directory",
          rightBottom: "outline",
          bottomLeft: "relations",
          bottomRight: "changes",
        },
        mode: {
          outline: "autoHide",
          changes: "float",
          webPreview: "pinned",
          directory: "pinned",
          relations: "autoHide",
          sessionInfo: "pinned",
          terminal: "pinned",
        },
      });
      await rehydrate();
      const s = useToolWindowLayout.getState();
      expect(s.slotOf).toEqual({
        outline: "rightBottom",
        changes: "bottomRight",
        review: "rightTop",
        webPreview: "rightTop",
        directory: "rightTop",
        relations: "bottomLeft",
        sessionInfo: "rightBottom",
        terminal: "bottomRight",
      });
      expect(s.mode).toEqual({
        outline: "autoHide",
        changes: "float",
        review: "pinned",
        webPreview: "pinned",
        directory: "pinned",
        relations: "autoHide",
        sessionInfo: "pinned",
        terminal: "pinned",
      });
      expect(s.shown).toEqual({
        rightTop: "directory",
        rightBottom: "outline",
        bottomLeft: "relations",
        bottomRight: "changes",
      });
    });

    it("Given 已存的布局只有槽位与显示, When 读回, Then 其余字段全部取默认", async () => {
      persistLayout({
        slotOf: DEFAULT_TOOL_WINDOW_SLOTS,
        shown: {
          rightTop: "changes",
          rightBottom: null,
          bottomLeft: null,
          bottomRight: null,
        },
      });
      await rehydrate();
      const s = useToolWindowLayout.getState();
      expect(s.mode).toEqual(DEFAULT_TOOL_WINDOW_MODES);
      expect(s.ratios).toEqual(DEFAULT_DIVIDER_RATIOS);
      expect(s.floatRect).toEqual({});
      expect(s.sessionListCollapsed).toBe(false);
      expect(s.shown.rightTop).toBe("changes");
    });
  });
});
