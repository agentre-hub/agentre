import { act, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { TouchProvider } from "../../ui/touch";
import { renderWithI18n } from "../__testing__/test-helpers";
import { TOUCH_SCENES, type TouchScene } from "../__testing__/touch-scenes";

// 真渲染器把 diff 画在 shadow DOM 里，与尺寸守卫无关；这里只留评论卡与编辑框。
vi.mock("../pierre-diff", () => ({
  default: function MockPierreDiff({
    items,
    renderItem,
  }: {
    items: { key: string }[];
    renderItem: (key: string) => React.ReactNode;
  }) {
    return (
      <div data-testid="review-pierre">
        {items.map((it) => (
          <div key={it.key}>{renderItem(it.key)}</div>
        ))}
      </div>
    );
  },
  PierreSingleFile: function MockSingleFile() {
    return <div data-testid="review-pierre" />;
  },
}));

const CLICKABLE = [
  "button",
  "a[href]",
  "summary",
  "label",
  "input:not([type=file])",
  "textarea",
  "[role=button]",
  "[role=tab]",
  "[role=option]",
  "[role=checkbox]",
  "[role=combobox]",
].join(",");

/** 不走尺寸类的，逐条写明原因；原因不成立了就删掉这一条。 */
const EXEMPT: { match: string; why: string }[] = [
  {
    match: '[data-testid="review-tree-drawer"] > button',
    why: "抽屉旁边的整块遮罩，点哪里都是收起，比 44px 大得多",
  },
  {
    match:
      '[data-testid="task-pill-project"], [data-testid="task-pill-project-clear"]',
    why: "任务看板的项目胶囊，尺寸归 board/task-form-pills.tsx",
  },
  {
    match: "summary",
    why: "失败原文的「详情」折叠，归 transcript/failure-detail.tsx",
  },
  {
    match: '[data-slot="search-input"] input',
    why: "搜索框的高度在外框上，归 ui/search-input.tsx",
  },
];

const classesOf = (el: Element) =>
  (el.getAttribute("class") ?? "").split(/\s+/);

/** 自己就有 44px（11 × 4px）高，或视觉不变、透明区补到 44px。 */
function targetProblem(el: Element): string | null {
  const cls = classesOf(el);
  if (
    cls.some((c) => {
      const m = /^(?:min-h|h|size)-(?:(\d+)|\[(\d+)px\])$/.exec(c);
      return m !== null && (Number(m[1]) >= 11 || Number(m[2]) >= 44);
    })
  ) {
    return null;
  }
  if (!cls.includes("before:absolute") || !cls.includes("before:min-h-11")) {
    return "没有触屏尺寸";
  }
  if (cls.some((c) => /^(?:truncate|overflow-(?:hidden|x-auto|auto))$/.test(c)))
    return "自己裁掉了透明区，要真的加高";
  if (el.closest(".overflow-x-auto"))
    return "在横向滚动条里，透明区会被裁掉，要真的加高";
  return null;
}

const nameOf = (el: Element) =>
  el.getAttribute("data-testid") ??
  el.getAttribute("aria-label") ??
  `${el.tagName.toLowerCase()}「${el.textContent?.trim().slice(0, 20)}」`;

async function show(scene: TouchScene, touch: boolean) {
  const view = renderWithI18n(
    <TouchProvider touch={touch}>{scene.render()}</TouchProvider>,
  );
  await screen.findAllByTestId(scene.ready);
  // 交付物、清单等比第一块晚一拍到。
  await act(() => new Promise((r) => setTimeout(r, 30)));
  for (const id of scene.open ?? []) {
    const target = (await screen.findAllByTestId(id))[0];
    fireEvent.pointerDown(target, { button: 0, pointerType: "mouse" });
    fireEvent.click(target);
    await act(() => new Promise((r) => setTimeout(r, 0)));
  }
  return view;
}

/**
 * 审阅在手机上能点的都要够 44px 高、能打字的都要 16px。新加的按钮漏了，这里会点名。
 * happy-dom 不排版，只能守类名；彼此盖不盖住要在真浏览器里量。
 */
describe("审阅的触屏尺寸", () => {
  const original = window.matchMedia;
  beforeEach(() => {
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query.includes("max-width"),
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
  });
  afterEach(() => {
    window.matchMedia = original;
  });

  it.each(TOUCH_SCENES.map((s) => [s.name, s] as const))(
    "Given 触屏档 When 看 %s Then 能点的都有 44px 高，能打字的都是 16px",
    async (_name, scene) => {
      await show(scene, true);
      const all = [...document.body.querySelectorAll(CLICKABLE)].filter(
        (el) => el.getAttribute("aria-hidden") !== "true",
      );
      expect(all.length).toBeGreaterThan(0);
      const problems = all
        .filter((el) => !EXEMPT.some((x) => el.matches(x.match)))
        .flatMap((el) => {
          const why = targetProblem(el);
          return why ? [`${nameOf(el)}：${why}`] : [];
        });
      const smallText = all
        .filter((el) => el.matches("input:not([type=file]), textarea"))
        .filter((el) => !classesOf(el).includes("text-base"))
        .map((el) => `${nameOf(el)}：字小于 16px`);
      expect([...new Set([...problems, ...smallText])]).toEqual([]);
    },
  );

  it.each(TOUCH_SCENES.map((s) => [s.name, s] as const))(
    "Given 桌面 When 看 %s Then 没有触屏尺寸",
    async (_name, scene) => {
      await show(scene, false);
      const leaked = [...document.body.querySelectorAll(CLICKABLE)]
        // 弹窗的关闭键按视口宽度分档，不归触屏档管。
        .filter((el) => !el.closest('[data-slot="dialog-shell-header"]'))
        .filter((el) =>
          classesOf(el).some((c) => /^(?:before:)?(?:min-h|size)-11$/.test(c)),
        )
        .map(nameOf);
      expect(leaked).toEqual([]);
    },
  );
});
