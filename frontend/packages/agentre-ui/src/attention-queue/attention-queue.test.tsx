import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import {
  attentionCount,
  AttentionQueue,
  type AttentionItem,
  type AttentionQueueProps,
} from "./index";

const NOW = 1_700_000_000_000;

function createZhI18n() {
  const instance = createInstance();
  void instance.use(initReactI18next).init({
    lng: "zh-CN",
    fallbackLng: "en",
    defaultNS: AGENTRE_UI_NAMESPACE,
    interpolation: { escapeValue: false },
    resources: {
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
    },
    react: { useSuspense: false },
  });
  return instance;
}

function renderQueue(
  props: Partial<AttentionQueueProps> & { items: AttentionItem[] },
) {
  const i18n = createZhI18n();
  const { items, ...overrides } = props;
  const allProps: AttentionQueueProps = {
    items,
    onOpen: vi.fn(),
    onAnswerPermission: vi.fn().mockResolvedValue("done"),
    onAnswerQuestion: vi.fn().mockResolvedValue("done"),
    now: NOW,
    ...overrides,
  };
  const view = render(
    <I18nextProvider i18n={i18n}>
      <AttentionQueue {...allProps} />
    </I18nextProvider>,
  );
  return { ...view, props: allProps };
}

function permissionItem(
  id: string,
  requestId: string,
  overrides: Partial<AttentionItem> = {},
): AttentionItem {
  return {
    id,
    title: `Task ${id}`,
    agent: { name: "Claude", color: "agent-1" },
    projectName: "shop-web",
    deviceName: "本机",
    since: NOW - 3 * 60_000,
    detail: {
      kind: "permission",
      requestId,
      toolName: "Bash",
      toolInput: { command: "pnpm test" },
    },
    ...overrides,
  };
}

type QuestionList = Extract<
  AttentionItem["detail"],
  { kind: "question" }
>["questions"];

function questionItem(
  id: string,
  requestId: string,
  questions: QuestionList = [
    {
      question: "用哪种方式？",
      header: "方式",
      options: [{ label: "A" }, { label: "B" }],
    },
  ],
  overrides: Partial<AttentionItem> = {},
): AttentionItem {
  return {
    id,
    title: `Task ${id}`,
    agent: { name: "Claude", color: "agent-1" },
    projectName: "shop-web",
    deviceName: "本机",
    since: NOW - 60_000,
    detail: { kind: "question", requestId, questions },
    ...overrides,
  };
}

function reviewItem(
  id: string,
  overrides: Partial<AttentionItem> = {},
): AttentionItem {
  return {
    id,
    title: `Review ${id}`,
    agent: { name: "Reviewer", color: "agent-2" },
    projectName: "shop-web",
    deviceName: "构建机",
    since: NOW - 60_000,
    detail: { kind: "review", round: 2, unresolved: 3 },
    ...overrides,
  };
}

const lines = (prefix: string) =>
  Array.from({ length: 80 }, (_, i) => `${prefix}-${i}`).join("\n");

function offlineItem(id: string): AttentionItem {
  return {
    id,
    title: `Offline ${id}`,
    agent: { name: "Claude", color: "agent-1" },
    projectName: "shop-web",
    deviceName: "家里的台式机",
    since: NOW - 60_000,
    detail: { kind: "offline" },
  };
}

describe("attentionCount", () => {
  it("counts everything except offline items", () => {
    const items: AttentionItem[] = [
      permissionItem("a", "r1"),
      questionItem("b", "r2"),
      reviewItem("c"),
      offlineItem("d"),
      {
        ...permissionItem("e", "r5"),
        detail: { kind: "failed" },
      },
      { ...offlineItem("f"), detail: { kind: "inConversation" } },
    ];
    expect(attentionCount(items)).toBe(5);
  });

  it("counts zero when everything is offline", () => {
    expect(attentionCount([offlineItem("a")])).toBe(0);
  });
});

describe("expansion and ordering", () => {
  beforeEach(() => vi.clearAllMocks());

  it("Given mixed items When rendered Then offline is last, first actionable expanded and category text is present", () => {
    const { container } = renderQueue({
      items: [
        permissionItem("p1", "rp1"),
        offlineItem("o1"),
        questionItem("q1", "rq"),
        reviewItem("r1"),
      ],
    });

    const rows = screen
      .getAllByRole("button")
      .filter(
        (button) =>
          (button.hasAttribute("aria-expanded") ||
            button.getAttribute("aria-label")?.startsWith("看对话：")) &&
          !button.hasAttribute("data-radix-popper-trigger") &&
          button.getAttribute("aria-haspopup") !== "dialog",
      );
    // expanded header first, then collapsed q1, r1, offline
    expect(rows).toHaveLength(4);
    expect(rows[0]).toHaveAccessibleName(/^看对话：/);
    expect(rows[0]).toHaveAccessibleName("看对话：Task p1");
    expect(rows[1]).toHaveAttribute("aria-expanded", "false");
    expect(rows[1]).toHaveAccessibleName(/Task q1/);
    expect(rows[2]).toHaveAttribute("aria-expanded", "false");
    expect(rows[2]).toHaveAccessibleName(/Review r1/);
    expect(rows[3]).toHaveAttribute("aria-expanded", "false");
    expect(rows[3]).toHaveAccessibleName(/Offline o1/);

    expect(screen.getByText("Task p1")).toBeInTheDocument();
    expect(screen.getByText(/Claude · shop-web · 本机/)).toBeInTheDocument();
    expect(screen.getByText("3 分钟前")).toBeInTheDocument();

    const collapsedText = container.textContent ?? "";
    expect(collapsedText).toContain("有提问");
    expect(collapsedText).toContain("待审阅");
    expect(collapsedText).toContain("设备离线");
  });

  it("Given a collapsed row When clicked Then it becomes the only expanded one", () => {
    renderQueue({
      items: [permissionItem("p1", "rp1"), questionItem("q1", "rq")],
    });
    const collapsed = screen.getByRole("button", { name: /Task q1/ });
    fireEvent.click(collapsed);
    expect(
      screen.getByRole("button", { name: "看对话：Task q1" }),
    ).toHaveAccessibleName(/^看对话：/);
    expect(screen.getByText("用哪种方式？")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "允许" }),
    ).not.toBeInTheDocument();
  });

  it("Given a new item arrives while one is expanded Then it does not steal the expansion", () => {
    const { rerender, props } = renderQueue({
      items: [questionItem("q1", "rq1"), permissionItem("p1", "rp1")],
    });
    expect(
      screen.getByRole("button", { name: /Task q1/ }),
    ).toHaveAccessibleName(/^看对话：/);

    const nextItems = [reviewItem("r-new"), ...props.items];
    // rerender with the same provider and new props
    rerender(
      <I18nextProvider i18n={createZhI18n()}>
        <AttentionQueue {...props} items={nextItems} />
      </I18nextProvider>,
    );
    // q1 still expanded, not r-new
    expect(
      screen.getByRole("button", { name: /Task q1/ }),
    ).toHaveAccessibleName(/^看对话：/);
    expect(
      screen.getByRole("button", { name: /Review r-new/ }),
    ).toHaveAttribute("aria-expanded", "false");
  });

  it("Given only offline items When rendered Then the first one is expanded like any other", () => {
    renderQueue({ items: [offlineItem("o1"), offlineItem("o2")] });
    expect(
      screen.getByRole("button", { name: "看对话：Offline o1" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Offline o2/ })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(screen.getByText("家里的台式机上线后才能回答")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "看对话" })).toBeInTheDocument();
  });

  it("Given wide When collapsed rows render Then they show agent · project · device and time", () => {
    renderQueue({
      wide: true,
      items: [permissionItem("p1", "rp1"), questionItem("q1", "rq")],
    });
    const collapsed = screen.getByRole("button", { name: /Task q1/ });
    expect(collapsed.textContent).toContain("Claude · shop-web · 本机");
    expect(collapsed.textContent).toContain("1 分钟前");
  });

  it("Given empty items When rendered Then it renders nothing", () => {
    const { container } = renderQueue({ items: [] });
    expect(container.firstChild).toBeNull();
  });
});

describe("permission details and actions", () => {
  beforeEach(() => vi.clearAllMocks());

  it("Given a permission item When expanded Then shows tool name, input, header and action buttons", () => {
    renderQueue({ items: [permissionItem("p1", "req-1")] });
    expect(screen.getByText("Bash")).toBeInTheDocument();
    expect(screen.getByText("pnpm test")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "允许" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "拒绝" })).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "更多选项" }),
    ).toBeInTheDocument();
  });

  it("Given a long Bash command When collapsed Then 展开 reveals it and 收起 collapses again", () => {
    const longCommand = Array.from(
      { length: 12 },
      (_, i) => `echo line-${i}`,
    ).join("\n");
    renderQueue({
      items: [
        permissionItem("p1", "req-1", {
          detail: {
            kind: "permission",
            requestId: "req-1",
            toolName: "Bash",
            toolInput: { command: longCommand },
          },
        }),
      ],
    });
    const toggle = screen.getByRole("button", { name: "展开" });
    const commandPre = () =>
      screen.getByText(
        (_content, element) =>
          element?.tagName === "PRE" && element.textContent === longCommand,
      );
    expect(commandPre().closest("[data-collapsed]")).toHaveAttribute(
      "data-collapsed",
      "true",
    );
    fireEvent.click(toggle);
    expect(screen.getByRole("button", { name: "收起" })).toBeInTheDocument();
    expect(commandPre().closest("[data-collapsed]")).toHaveAttribute(
      "data-collapsed",
      "false",
    );
  });

  it("Given a short Bash command Then no 展开 control is shown", () => {
    renderQueue({ items: [permissionItem("p1", "req-1")] });
    expect(
      screen.queryByRole("button", { name: "展开" }),
    ).not.toBeInTheDocument();
  });

  it("Given Allow clicked When promise resolves done Then sends once allow and marks result", async () => {
    const onAnswerPermission = vi.fn().mockResolvedValue("done" as const);
    renderQueue({
      items: [permissionItem("p1", "req-1"), questionItem("q1", "rq1")],
      onAnswerPermission,
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    expect(onAnswerPermission).toHaveBeenCalledWith(
      expect.objectContaining({ id: "p1" }),
      { requestId: "req-1", allow: true, alwaysAllowSession: false },
    );
    expect(screen.getByRole("status")).toHaveTextContent("已允许");
    // 下一件自动展开
    expect(
      screen.getByRole("button", { name: /Task q1/ }),
    ).toHaveAccessibleName(/^看对话：/);
  });

  it("Given Reject clicked Then sends allow=false and shows 已拒绝", async () => {
    const onAnswerPermission = vi.fn().mockResolvedValue("done");
    renderQueue({
      items: [permissionItem("p1", "req-1")],
      onAnswerPermission,
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "拒绝" }));
      await Promise.resolve();
    });
    expect(onAnswerPermission).toHaveBeenCalledWith(
      expect.objectContaining({ id: "p1" }),
      { requestId: "req-1", allow: false, alwaysAllowSession: false },
    );
    expect(screen.getByRole("status")).toHaveTextContent("已拒绝");
  });

  it("Given more options opened When session-allow clicked Then alwaysAllowSession is true", async () => {
    const onAnswerPermission = vi.fn().mockResolvedValue("done");
    renderQueue({
      items: [permissionItem("p1", "req-1")],
      onAnswerPermission,
    });
    fireEvent.click(screen.getByRole("button", { name: "更多选项" }));
    const session = await screen.findByRole("button", {
      name: "本会话始终允许",
    });
    await act(async () => {
      fireEvent.click(session);
      await Promise.resolve();
    });
    expect(onAnswerPermission).toHaveBeenCalledWith(
      expect.objectContaining({ id: "p1" }),
      { requestId: "req-1", allow: true, alwaysAllowSession: true },
    );
  });

  it("Given a permission header When clicked Then onOpen is called", () => {
    const onOpen = vi.fn();
    renderQueue({ items: [permissionItem("p1", "req-1")], onOpen });
    fireEvent.click(screen.getByRole("button", { name: "看对话：Task p1" }));
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: "p1" }));
  });
});

describe("question actions", () => {
  beforeEach(() => vi.clearAllMocks());

  it("Given a single-choice question When an option is clicked Then submits label answer", async () => {
    const onAnswerQuestion = vi.fn().mockResolvedValue("done");
    renderQueue({
      items: [questionItem("q1", "rq1")],
      onAnswerQuestion,
    });
    expect(screen.getByText("用哪种方式？")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "A" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "写回复" })).toBeInTheDocument();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "A" }));
      await Promise.resolve();
    });
    expect(onAnswerQuestion).toHaveBeenCalledWith(
      expect.objectContaining({ id: "q1" }),
      {
        requestId: "rq1",
        answers: [{ questionIndex: 0, labels: ["A"], otherText: "" }],
      },
    );
    expect(screen.getByRole("status")).toHaveTextContent("已回答");
  });

  it("Given write reply Then draft survives switching items and submits __other__ label", async () => {
    const onAnswerQuestion = vi.fn().mockResolvedValue("done");
    renderQueue({
      items: [questionItem("q1", "rq1"), permissionItem("p1", "rp1")],
      onAnswerQuestion,
    });
    fireEvent.click(screen.getByRole("button", { name: "写回复" }));
    const textarea = screen.getByRole("textbox");
    fireEvent.change(textarea, { target: { value: "改成 TypeScript" } });

    // 换到另一件再换回来
    fireEvent.click(screen.getByRole("button", { name: /Task p1/ }));
    fireEvent.click(screen.getByRole("button", { name: /Task q1/ }));
    const restored = screen.getByRole("textbox");
    expect(restored).toHaveValue("改成 TypeScript");

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "发送回复" }));
      await Promise.resolve();
    });
    expect(onAnswerQuestion).toHaveBeenCalledWith(
      expect.objectContaining({ id: "q1" }),
      {
        requestId: "rq1",
        answers: [
          {
            questionIndex: 0,
            labels: ["__other__"],
            otherText: "改成 TypeScript",
          },
        ],
      },
    );
  });

  it("Given disallowOther Then 写回复 is absent", () => {
    renderQueue({
      items: [
        questionItem("q1", "rq1", [
          {
            question: "用哪种方式？",
            header: "方式",
            disallowOther: true,
            options: [{ label: "A" }],
          },
        ]),
      ],
    });
    expect(
      screen.queryByRole("button", { name: "写回复" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "A" })).toBeInTheDocument();
  });

  it.each([
    [
      "multiple questions",
      [
        {
          question: "第一题",
          header: "一",
          options: [{ label: "A" }],
        },
        {
          question: "第二题",
          header: "二",
          options: [{ label: "B" }],
        },
      ],
    ],
    [
      "multiSelect",
      [
        {
          question: "多选题",
          header: "多",
          multiSelect: true,
          options: [{ label: "A" }],
        },
      ],
    ],
    [
      "secret",
      [
        {
          question: "密码",
          header: "密",
          isSecret: true,
          options: [{ label: "A" }],
        },
      ],
    ],
    [
      "more than 4 options",
      [
        {
          question: "选一个",
          header: "选",
          options: [
            { label: "A" },
            { label: "B" },
            { label: "C" },
            { label: "D" },
            { label: "E" },
          ],
        },
      ],
    ],
  ])(
    "Given %s Then shows first question and 去对话回答",
    (_name, questions) => {
      const onOpen = vi.fn();
      renderQueue({
        items: [questionItem("q1", "rq1", questions as QuestionList)],
        onOpen,
      });
      expect(screen.getByText(questions[0].question)).toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "A" }),
      ).not.toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "去对话回答" }));
      expect(onOpen).toHaveBeenCalledWith(
        expect.objectContaining({ id: "q1" }),
      );
    },
  );
});

describe("other detail kinds", () => {
  beforeEach(() => vi.clearAllMocks());

  it("Given review item Then shows round, unresolved and 去审阅 opens it", () => {
    const onOpen = vi.fn();
    renderQueue({ items: [reviewItem("r1")], onOpen });
    expect(screen.getByText(/第 2 轮/)).toBeInTheDocument();
    expect(screen.getByText(/3 条未解决/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "去审阅" }));
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: "r1" }));
  });

  it("Given failed item Then 重试 calls onRetry and 看对话 opens it", () => {
    const onOpen = vi.fn();
    const onRetry = vi.fn();
    renderQueue({
      items: [
        {
          ...permissionItem("f1", "rf1"),
          detail: { kind: "failed" },
        },
      ],
      onOpen,
      onRetry,
    });
    expect(screen.getByText("没取到要处理的内容")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    expect(onRetry).toHaveBeenCalledWith(expect.objectContaining({ id: "f1" }));
    fireEvent.click(screen.getByRole("button", { name: "看对话" }));
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: "f1" }));
  });

  it("Given inConversation item Then shows body and 看对话", () => {
    const onOpen = vi.fn();
    renderQueue({
      items: [
        {
          ...permissionItem("i1", "ri1"),
          detail: { kind: "inConversation" },
        },
      ],
      onOpen,
    });
    expect(screen.getByText("需要在对话里处理")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "看对话" }));
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: "i1" }));
  });

  it("Given loading item Then shows loading text", () => {
    renderQueue({
      items: [
        {
          ...permissionItem("l1", "rl1"),
          detail: { kind: "loading" },
        },
      ],
    });
    expect(screen.getByText("读取中...")).toBeInTheDocument();
  });
});

describe("handling lifecycle", () => {
  beforeEach(() => vi.clearAllMocks());

  it("Given host drops handled item Then the handled line stays until unmount", async () => {
    const onAnswerPermission = vi.fn().mockResolvedValue("done");
    const { rerender, props } = renderQueue({
      items: [permissionItem("p1", "req-1"), questionItem("q1", "rq1")],
      onAnswerPermission,
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    rerender(
      <I18nextProvider i18n={createZhI18n()}>
        <AttentionQueue {...props} items={[questionItem("q1", "rq1")]} />
      </I18nextProvider>,
    );
    expect(screen.getByText("Task p1")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("已允许");
    expect(
      screen.getByRole("button", { name: /Task q1/ }),
    ).toHaveAccessibleName(/^看对话：/);
  });

  it("Given the last item is handled Then the next actionable item wraps around", async () => {
    const onAnswerPermission = vi.fn().mockResolvedValue("done");
    renderQueue({
      items: [permissionItem("p1", "req-1"), permissionItem("p2", "req-2")],
      onAnswerPermission,
    });
    fireEvent.click(screen.getByRole("button", { name: /Task p2/ }));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    expect(
      screen.getByRole("button", { name: "看对话：Task p1" }),
    ).toHaveAccessibleName(/^看对话：/);
    expect(screen.getByRole("status")).toHaveTextContent("已允许");
  });

  it("Given gone outcome Then line says 已在别处处理", async () => {
    const onAnswerPermission = vi.fn().mockResolvedValue("gone");
    renderQueue({
      items: [permissionItem("p1", "req-1"), reviewItem("r1")],
      onAnswerPermission,
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    expect(screen.getByRole("status")).toHaveTextContent("已在别处处理");
    expect(
      screen.getByRole("button", { name: /Review r1/ }),
    ).toHaveAccessibleName(/^看对话：/);
  });

  it("Given same id returns with a different requestId Then it is pending again", async () => {
    vi.useFakeTimers();
    try {
      const onAnswerPermission = vi.fn().mockResolvedValue("done");
      const { rerender, props } = renderQueue({
        items: [permissionItem("p1", "req-1")],
        onAnswerPermission,
      });
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "允许" }));
        await Promise.resolve();
      });
      expect(screen.getByRole("status")).toHaveTextContent("已允许");
      act(() => {
        vi.advanceTimersByTime(450);
      });

      const next = permissionItem("p1", "req-2");
      rerender(
        <I18nextProvider i18n={createZhI18n()}>
          <AttentionQueue {...props} items={[next]} />
        </I18nextProvider>,
      );
      expect(screen.queryByRole("status")).not.toBeInTheDocument();
      const nextAllow = screen.getByRole("button", { name: "允许" });
      expect(nextAllow).not.toBeDisabled();
      await act(async () => {
        fireEvent.click(nextAllow);
        await Promise.resolve();
      });
      expect(onAnswerPermission).toHaveBeenCalledTimes(2);
      expect(onAnswerPermission).toHaveBeenLastCalledWith(
        expect.objectContaining({ id: "p1", detail: next.detail }),
        { requestId: "req-2", allow: true, alwaysAllowSession: false },
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given requestId changes in flight Then the old result does not mark the new request handled", async () => {
    let resolveFirst!: (value: "done") => void;
    const onAnswerPermission = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise<"done">((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockResolvedValue("done");
    const { rerender, props } = renderQueue({
      items: [permissionItem("p1", "req-1")],
      onAnswerPermission,
    });
    fireEvent.click(screen.getByRole("button", { name: "允许" }));
    expect(
      within(screen.getByRole("article")).getByRole("status"),
    ).toBeInTheDocument();

    const next = permissionItem("p1", "req-2");
    rerender(
      <I18nextProvider i18n={createZhI18n()}>
        <AttentionQueue {...props} items={[next]} />
      </I18nextProvider>,
    );
    // 新请求可用；换上来的那一下先锁住，等过去再点。
    expect(screen.getByRole("button", { name: "允许" })).not.toBeDisabled();
    await act(async () => {
      resolveFirst("done");
      await new Promise((resolve) => setTimeout(resolve, 500));
    });
    expect(screen.queryByText("已允许")).not.toBeInTheDocument();

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    expect(onAnswerPermission).toHaveBeenLastCalledWith(
      expect.objectContaining({ id: "p1" }),
      { requestId: "req-2", allow: true, alwaysAllowSession: false },
    );
  });

  it("Given a pending submission Then the pressed button shows progress and the card is inert", async () => {
    let resolveSubmit!: (value: "done") => void;
    const onAnswerPermission = vi.fn().mockImplementation(
      () =>
        new Promise<"done">((resolve) => {
          resolveSubmit = resolve;
        }),
    );
    const { props } = renderQueue({
      items: [permissionItem("p1", "req-1")],
      onAnswerPermission,
    });
    fireEvent.click(screen.getByRole("button", { name: "允许" }));
    const allow = screen.getByRole("button", { name: /允许/ });
    expect(allow).toBeDisabled();
    expect(allow.querySelector("svg")).not.toBeNull();
    expect(screen.getByRole("button", { name: "拒绝" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "更多选项" })).toBeDisabled();
    // 整张卡都不能再点；标题只标成不可用，不让焦点掉出卡片。
    const title = screen.getByRole("button", { name: "看对话：Task p1" });
    expect(title).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(title);
    expect(props.onOpen).not.toHaveBeenCalled();

    await act(async () => {
      resolveSubmit("done");
      await Promise.resolve();
    });
    expect(screen.getByRole("status")).toHaveTextContent("已允许");
  });

  it("Given a pending question option Then the pressed option shows progress and all options are disabled", async () => {
    let resolveSubmit!: (value: "done") => void;
    const onAnswerQuestion = vi.fn().mockImplementation(
      () =>
        new Promise<"done">((resolve) => {
          resolveSubmit = resolve;
        }),
    );
    renderQueue({
      items: [questionItem("q1", "rq1")],
      onAnswerQuestion,
    });
    fireEvent.click(screen.getByRole("button", { name: "A" }));
    const optionA = screen.getByRole("button", { name: /A/ });
    expect(optionA).toBeDisabled();
    expect(optionA.querySelector("svg")).not.toBeNull();
    expect(screen.getByRole("button", { name: "B" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "写回复" })).toBeDisabled();
    await act(async () => {
      resolveSubmit("done");
      await Promise.resolve();
    });
    expect(screen.getByRole("status")).toHaveTextContent("已回答");
  });

  it("Given rejected promise Then card stays, the reason is readable without hovering, and retry replays", async () => {
    const onAnswerPermission = vi
      .fn()
      .mockRejectedValueOnce(new Error("boom-detail"))
      .mockResolvedValueOnce("done");
    renderQueue({
      items: [permissionItem("p1", "req-1")],
      onAnswerPermission,
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    expect(screen.getByText("没成功")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("boom-detail");
    expect(screen.getByRole("button", { name: "允许" })).not.toBeDisabled();

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "重试" }));
      await Promise.resolve();
    });
    expect(onAnswerPermission).toHaveBeenCalledTimes(2);
    expect(onAnswerPermission).toHaveBeenLastCalledWith(
      expect.objectContaining({ id: "p1" }),
      { requestId: "req-1", allow: true, alwaysAllowSession: false },
    );
    expect(screen.getByRole("status")).toHaveTextContent("已允许");
  });

  it("Given timeout failure Then shows timeout copy and asks host to re-read", async () => {
    const timeout = new Error("request timed out");
    timeout.name = "TimeoutError";
    const onAnswerPermission = vi.fn().mockRejectedValue(timeout);
    const onRetry = vi.fn();
    const item = permissionItem("p1", "req-1");
    renderQueue({
      items: [item],
      onAnswerPermission,
      onRetry,
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    expect(screen.getByText("没收到确认，可能已经生效")).toBeInTheDocument();
    expect(onRetry).toHaveBeenCalledWith(expect.objectContaining({ id: "p1" }));
    expect(screen.getByRole("button", { name: "允许" })).not.toBeDisabled();
  });
});

describe("450ms double-tap lock and focus", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("Given a handled item Then next expands, header gets focus and clicks are swallowed for 450ms", async () => {
    const onAnswerPermission = vi
      .fn()
      .mockResolvedValueOnce("done")
      .mockResolvedValueOnce("done");
    renderQueue({
      items: [permissionItem("p1", "req-1"), permissionItem("p2", "req-2")],
      onAnswerPermission,
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    expect(
      screen.getByRole("button", { name: "看对话：Task p2" }),
    ).toHaveAccessibleName(/^看对话：/);
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "看对话：Task p2" }),
    );

    // 450ms 内点击下一件的允许按钮应被吞掉
    const nextAllow = screen.getByRole("button", { name: "允许" });
    const mouseDown = new MouseEvent("mousedown", {
      bubbles: true,
      cancelable: true,
    });
    nextAllow.dispatchEvent(mouseDown);
    expect(mouseDown.defaultPrevented).toBe(true);
    fireEvent.click(nextAllow);
    expect(onAnswerPermission).toHaveBeenCalledTimes(1);

    // 450ms 后恢复
    act(() => {
      vi.advanceTimersByTime(450);
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      await Promise.resolve();
    });
    expect(onAnswerPermission).toHaveBeenCalledTimes(2);
  });
});

describe("readOnly and touch", () => {
  beforeEach(() => vi.clearAllMocks());

  it("Given readOnly permission Then action buttons are disabled", () => {
    renderQueue({
      items: [permissionItem("p1", "req-1")],
      readOnly: true,
    });
    expect(screen.getByRole("button", { name: "允许" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "拒绝" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "更多选项" })).toBeDisabled();
  });

  it("Given readOnly question Then option and 写回复 are disabled", () => {
    renderQueue({
      items: [questionItem("q1", "rq1")],
      readOnly: true,
    });
    expect(screen.getByRole("button", { name: "A" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "写回复" })).toBeDisabled();
  });

  it("Given touch Then action buttons meet the 44px target", () => {
    renderQueue({
      items: [permissionItem("p1", "req-1")],
      touch: true,
    });
    for (const name of ["允许", "拒绝"]) {
      const button = screen.getByRole("button", { name });
      expect(button.className).toContain("min-h-11");
    }
    const more = screen.getByRole("button", { name: "更多选项" });
    expect(more.className).toContain("size-11");
  });

  it("Given touch question Then option/pencil targets are 44px", () => {
    renderQueue({
      items: [questionItem("q1", "rq1")],
      touch: true,
    });
    expect(screen.getByRole("button", { name: "A" }).className).toContain(
      "min-h-11",
    );
    expect(screen.getByRole("button", { name: "写回复" }).className).toContain(
      "size-11",
    );
  });
});

describe("keyboard accessibility", () => {
  beforeEach(() => vi.clearAllMocks());

  it("Given a collapsed row focused When Enter is pressed Then it expands", async () => {
    const user = userEvent.setup();
    renderQueue({
      items: [permissionItem("p1", "req-1"), questionItem("q1", "rq1")],
    });
    const row = screen.getByRole("button", { name: /Task q1/ });
    row.focus();
    await user.keyboard("{Enter}");
    expect(screen.getByText("用哪种方式？")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "看对话：Task q1" }),
    ).toHaveAccessibleName(/^看对话：/);
  });
});

describe("误点与并发", () => {
  beforeEach(() => vi.clearAllMocks());

  function deferred() {
    let resolve!: (value: "done" | "gone") => void;
    let reject!: (reason: unknown) => void;
    const promise = new Promise<"done" | "gone">((res, rej) => {
      resolve = res;
      reject = rej;
    });
    return { promise, resolve, reject };
  }
  const flush = async (run: () => void) =>
    act(async () => {
      run();
      await Promise.resolve();
      await Promise.resolve();
    });
  function mount(
    items: AttentionItem[],
    overrides: Partial<AttentionQueueProps> = {},
  ) {
    const i18n = createZhI18n();
    const props: AttentionQueueProps = {
      items,
      onOpen: vi.fn(),
      onAnswerPermission: vi.fn().mockResolvedValue("done"),
      onAnswerQuestion: vi.fn().mockResolvedValue("done"),
      now: NOW,
      ...overrides,
    };
    const ui = (list: AttentionItem[]) => (
      <I18nextProvider i18n={i18n}>
        <AttentionQueue {...props} items={list} />
      </I18nextProvider>
    );
    const view = render(ui(items));
    return {
      props,
      setItems: (list: AttentionItem[]) => view.rerender(ui(list)),
    };
  }
  const header = (id: string) =>
    screen.queryByRole("button", { name: `看对话：Task ${id}` });

  it("Given the host drops the item before the submit settles, Then it stays put and ends as 已允许", async () => {
    const wait = deferred();
    const { setItems } = mount(
      [permissionItem("p1", "r1"), permissionItem("p2", "r2")],
      { onAnswerPermission: vi.fn().mockReturnValue(wait.promise) },
    );
    fireEvent.click(screen.getByRole("button", { name: "允许" }));
    setItems([permissionItem("p2", "r2")]);
    expect(header("p1")).toBeInTheDocument();
    expect(header("p2")).not.toBeInTheDocument();
    await flush(() => wait.resolve("done"));
    expect(screen.getByText("已允许")).toBeInTheDocument();
    expect(screen.getByText("Task p1")).toBeInTheDocument();
    expect(header("p2")).toBeInTheDocument();
  });

  it("Given the user moved on while one submits, When it settles, Then their open item and focus stay", async () => {
    const wait = deferred();
    mount(
      [
        permissionItem("p1", "r1"),
        permissionItem("p2", "r2"),
        permissionItem("p3", "r3"),
      ],
      { onAnswerPermission: vi.fn().mockReturnValue(wait.promise) },
    );
    fireEvent.click(screen.getByRole("button", { name: "允许" }));
    fireEvent.click(screen.getByRole("button", { name: /Task p3/ }));
    await flush(() => wait.resolve("done"));
    expect(header("p3")).toBeInTheDocument();
    expect(header("p2")).not.toBeInTheDocument();
    expect(header("p3")).not.toHaveFocus();
  });

  it("Given two items submit at once, When the user returns to the first, Then it still cannot be sent twice", async () => {
    const first = deferred();
    const second = deferred();
    const onAnswerPermission = vi
      .fn()
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise);
    mount([permissionItem("p1", "r1"), permissionItem("p2", "r2")], {
      onAnswerPermission,
    });
    fireEvent.click(screen.getByRole("button", { name: "允许" }));
    fireEvent.click(screen.getByRole("button", { name: /Task p2/ }));
    fireEvent.click(screen.getByRole("button", { name: "允许" }));
    fireEvent.click(screen.getByRole("button", { name: /Task p1/ }));
    expect(screen.getByRole("button", { name: /允许$/ })).toBeDisabled();
    expect(onAnswerPermission).toHaveBeenCalledTimes(2);
    await flush(() => {
      first.resolve("done");
      second.resolve("done");
    });
    expect(screen.getAllByText("已允许")).toHaveLength(2);
  });

  it("Given an item was handled, When the host re-reads it as loading / failed / offline, Then it stays handled", async () => {
    const { setItems } = mount([
      permissionItem("p1", "r1"),
      permissionItem("p2", "r2"),
    ]);
    await flush(() =>
      fireEvent.click(screen.getByRole("button", { name: "允许" })),
    );
    for (const kind of ["loading", "failed", "offline"] as const) {
      setItems([
        permissionItem("p1", "r1", { detail: { kind } }),
        permissionItem("p2", "r2"),
      ]);
      expect(screen.getByText("已允许")).toBeInTheDocument();
    }
  });

  it("Given the open item is settled elsewhere and vanishes, Then the next one is not clickable for a moment", async () => {
    vi.useFakeTimers();
    try {
      const { props, setItems } = mount([
        permissionItem("p1", "r1"),
        permissionItem("p2", "r2"),
      ]);
      setItems([permissionItem("p2", "r2")]);
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      expect(props.onAnswerPermission).not.toHaveBeenCalled();
      act(() => vi.advanceTimersByTime(450));
      await flush(() =>
        fireEvent.click(screen.getByRole("button", { name: "允许" })),
      );
      expect(props.onAnswerPermission).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given the open card's request is replaced in place, Then the new request cannot be answered by a click meant for the old one", async () => {
    vi.useFakeTimers();
    try {
      const { props, setItems } = mount([permissionItem("p1", "r1")]);
      setItems([permissionItem("p1", "r2")]);
      fireEvent.click(screen.getByRole("button", { name: "允许" }));
      expect(props.onAnswerPermission).not.toHaveBeenCalled();
      act(() => vi.advanceTimersByTime(450));
      await flush(() =>
        fireEvent.click(screen.getByRole("button", { name: "允许" })),
      );
      expect(props.onAnswerPermission).toHaveBeenCalledTimes(1);
      expect(props.onAnswerPermission).toHaveBeenCalledWith(
        expect.objectContaining({ id: "p1" }),
        expect.objectContaining({ requestId: "r2" }),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given 'always allow' is open for one request, When another request takes its place, Then that menu does not carry over", () => {
    const { setItems } = mount([permissionItem("p1", "r1")]);
    fireEvent.click(screen.getByRole("button", { name: "更多选项" }));
    expect(screen.getByText("本会话始终允许")).toBeInTheDocument();
    setItems([permissionItem("p1", "r2")]);
    expect(screen.queryByText("本会话始终允许")).toBeNull();
  });

  it("Given the last item is handled, Then focus stays inside the queue", async () => {
    mount([permissionItem("p1", "r1")]);
    await flush(() =>
      fireEvent.click(screen.getByRole("button", { name: "允许" })),
    );
    expect(screen.getByTestId("attention-queue")).toHaveFocus();
  });

  it("Given only an offline item is left, When the last actionable one is handled, Then the offline one expands and takes the focus", async () => {
    mount([permissionItem("p1", "r1"), offlineItem("o1")]);
    await flush(() =>
      fireEvent.click(screen.getByRole("button", { name: "允许" })),
    );
    expect(screen.getByText("家里的台式机上线后才能回答")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "看对话：Offline o1" }),
    ).toHaveFocus();
  });

  it("Given readOnly, Then opening and expanding still work", () => {
    const { props, setItems } = mount(
      [
        permissionItem("p1", "r1", {
          detail: {
            kind: "permission",
            requestId: "r1",
            toolName: "Bash",
            toolInput: { command: "x".repeat(400) },
          },
        }),
      ],
      { readOnly: true },
    );
    expect(screen.getByRole("button", { name: "展开" })).toBeEnabled();
    setItems([reviewItem("v1")]);
    // 换了一件：等防误点那一下过去再点。
    expect(screen.getByRole("button", { name: "去审阅" })).toBeEnabled();
    expect(props.onAnswerPermission).not.toHaveBeenCalled();
  });

  it.each([
    ["Write", { file_path: "a.ts", content: lines("w") }, "w-79"],
    [
      "Edit",
      { file_path: "a.ts", old_string: lines("o"), new_string: lines("n") },
      "n-79",
    ],
  ])(
    "Given %s carries long input, Then it is collapsed and expanding shows all of it",
    (toolName, toolInput, last) => {
      mount([
        permissionItem("p1", "r1", {
          detail: { kind: "permission", requestId: "r1", toolName, toolInput },
        }),
      ]);
      fireEvent.click(screen.getByRole("button", { name: "展开" }));
      expect(
        document.querySelector('[data-collapsed="false"]'),
      ).toHaveTextContent(last);
    },
  );

  it("Given a reply on desktop, When Enter is pressed, Then it sends; composing or Shift does not", async () => {
    const { props } = mount([questionItem("q1", "rq1")]);
    fireEvent.click(screen.getByRole("button", { name: "写回复" }));
    const box = screen.getByRole("textbox", { name: "写回复" });
    fireEvent.change(box, { target: { value: "放服务端" } });
    fireEvent.keyDown(box, { key: "Enter", isComposing: true });
    // WebKit 在选词结束后才发这一下回车：isComposing 已是 false，只剩 keyCode 229。
    fireEvent.keyDown(box, { key: "Enter", keyCode: 229 });
    fireEvent.keyDown(box, { key: "Enter", shiftKey: true });
    expect(props.onAnswerQuestion).not.toHaveBeenCalled();
    await flush(() => fireEvent.keyDown(box, { key: "Enter" }));
    expect(props.onAnswerQuestion).toHaveBeenCalledTimes(1);
  });
});
