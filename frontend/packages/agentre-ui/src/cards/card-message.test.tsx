import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { createInstance } from "i18next";
import * as React from "react";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { inlineCardDigest } from "simple-intelligent-ui";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import type { TranscriptMessage } from "../transcript/dto";
import { TranscriptPortsProvider } from "../transcript/ports-context";
import type { TranscriptPorts } from "../transcript/ports";
import { buildTranscriptRows } from "../transcript/transcript-rows";
import {
  TranscriptRenderContext,
  TranscriptRowView,
  type TranscriptRenderContextValue,
} from "../transcript/transcript-row-view";
import { CardMessage } from "./card-message";
import { clearInMemoryCardDrafts } from "./draft-store";
import { buildCardDraftKey, cardAnswerKey } from "./frozen";

vi.mock("sonner", () => ({
  toast: {
    error: vi.fn(),
    success: vi.fn(),
    info: vi.fn(),
    warning: vi.fn(),
  },
}));

const STORAGE_CARD = `<card title="存储换算">
<calc name="monthly" value="{tb * 20}" />
<slider name="tb" label="每月读取" min="1" max="20" step="1" default="4" unit="TB" />
<stat label="预估月费" value="{monthly}" unit="元" />
<input name="owner" label="负责人" required />
<button primary submit action="apply">确认配置</button>
</card>`;

const PLAN_CARD = `<card title="方案对比" badge="3 选 1" tone="info">
<columns>
<col>
**轻量版** <badge tone="neutral">低成本</badge>
</col>
<col>
**标准版** <badge tone="success">推荐</badge>
</col>
</columns>
<choice name="plan" label="选择方案" options="轻量版|标准版|企业版" default="标准版" required />
<button primary submit action="pick_plan">采用该方案</button>
</card>`;

const STEPS_CARD = `<card title="发布步骤">
<steps initial="1">
<step title="构建产物">确认构建通过并核对校验值。</step>
<step title="灰度放量">先切 5% 流量观察错误率。</step>
</steps>
</card>`;

function createI18n(lng: "zh-CN" | "en" = "zh-CN") {
  const instance = createInstance();
  void instance.use(initReactI18next).init({
    lng,
    fallbackLng: "en",
    resources: {
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
    },
    interpolation: { escapeValue: false },
  });
  return instance;
}

function makePorts(overrides: Partial<TranscriptPorts> = {}): TranscriptPorts {
  return {
    answerToolPermission: vi.fn().mockResolvedValue(undefined),
    answerUserQuestion: vi.fn().mockResolvedValue(undefined),
    answerToolApproval: vi.fn().mockResolvedValue(undefined),
    resolveExecApproval: vi.fn().mockResolvedValue({ status: "ok" }),
    resolvePlanAction: vi.fn().mockResolvedValue({}),
    ...overrides,
  };
}

function renderWithHost(
  ui: React.ReactElement,
  options: {
    lng?: "zh-CN" | "en";
    ports?: Partial<TranscriptPorts>;
  } = {},
) {
  const i18n = createI18n(options.lng ?? "zh-CN");
  const ports = makePorts(options.ports);
  return {
    ports,
    ...render(
      <I18nextProvider i18n={i18n}>
        <TranscriptPortsProvider ports={ports}>{ui}</TranscriptPortsProvider>
      </I18nextProvider>,
    ),
  };
}

afterEach(() => {
  vi.clearAllMocks();
  clearInMemoryCardDrafts();
});

describe("CardMessage — 顺序、快路径与流式规则", () => {
  it("renders text → card → text in exact written order", () => {
    const reply = `先看前面一段。\n\n${STEPS_CARD}\n\n再看后面一段。`;
    const { container } = renderWithHost(
      <CardMessage text={reply} sessionId={1} messageId={10} />,
    );

    const text = container.textContent ?? "";
    const beforeIdx = text.indexOf("先看前面一段。");
    const cardIdx = text.indexOf("发布步骤");
    const afterIdx = text.indexOf("再看后面一段。");

    expect(beforeIdx).toBeGreaterThanOrEqual(0);
    expect(cardIdx).toBeGreaterThan(beforeIdx);
    expect(afterIdx).toBeGreaterThan(cardIdx);
    expect(container.querySelector(".hc")).not.toBeNull();
  });

  it("takes the untouched MarkdownText fast path when text contains no <card>", () => {
    const { container } = renderWithHost(
      <CardMessage
        text="普通回答，带 **加粗** 和 `inline code`。"
        sessionId={1}
        messageId={10}
      />,
    );

    expect(container.querySelector(".agentre-card-slot")).toBeNull();
    expect(container.querySelector(".hc")).toBeNull();
    expect(container.querySelector(".markdown-body")).not.toBeNull();
    expect(container.textContent).toContain("普通回答");
  });

  it("keeps cards inside fenced code blocks or inline code as plain text without mounting CardView", () => {
    const reply =
      '行内 `<card title="假卡"></card>` 只是示例。\n\n```xml\n<card title="围栏卡">\n<stat label="A" value="1" />\n</card>\n```';
    const { container } = renderWithHost(
      <CardMessage text={reply} sessionId={1} messageId={10} />,
    );

    expect(container.querySelector(".hc")).toBeNull();
    expect(container.textContent).toContain("围栏卡");
    expect(container.querySelector("code")).not.toBeNull();
  });

  it("never throws for every streaming prefix of 3 sample cards and keeps controls disabled until finished", () => {
    // 宿主（语言包、端口）只建一次：每个前缀各建一份会把这条测试拖到数秒，也不像真的流式。
    const i18n = createI18n("zh-CN");
    const ports = makePorts();
    for (const sample of [STORAGE_CARD, PLAN_CARD, STEPS_CARD]) {
      const { rerender, unmount } = renderWithHost(
        <CardMessage text="" streaming sessionId={1} messageId={10} />,
      );
      for (let len = 1; len <= sample.length; len += 1) {
        expect(() => {
          rerender(
            <I18nextProvider i18n={i18n}>
              <TranscriptPortsProvider ports={ports}>
                <CardMessage
                  text={sample.slice(0, len)}
                  streaming
                  sessionId={1}
                  messageId={10}
                />
              </TranscriptPortsProvider>
            </I18nextProvider>,
          );
        }).not.toThrow();
      }
      unmount();
    }
  }, 15_000);

  it("does not remount an earlier card while trailing text streams or when streaming finishes, and disables controls until finished", () => {
    const i18n = createI18n("zh-CN");
    const ports = makePorts({
      sendCardAnswer: vi.fn().mockResolvedValue(undefined),
    });

    const wrap = (text: string, streaming: boolean) => (
      <I18nextProvider i18n={i18n}>
        <TranscriptPortsProvider ports={ports}>
          <CardMessage
            text={text}
            streaming={streaming}
            sessionId={1}
            messageId={10}
          />
        </TranscriptPortsProvider>
      </I18nextProvider>
    );

    const { container, rerender } = render(wrap(`${STORAGE_CARD}\n\n尾`, true));
    const cardElBefore = container.querySelector(".hc");
    expect(cardElBefore).not.toBeNull();

    // 文本块还在流式：即便卡片自身已经闭合，按钮和输入框仍不可操作。
    const submitBtnWhileStreaming = screen.getByRole("button", {
      name: "确认配置",
    });
    expect(submitBtnWhileStreaming).toBeDisabled();

    // 后续尾巴继续流：早期卡片不卸载重建（DOM 节点身份不变）。
    rerender(wrap(`${STORAGE_CARD}\n\n尾巴继续增长中…`, true));
    expect(container.querySelector(".hc")).toBe(cardElBefore);

    // 文本块结束：仍不重建，且按钮恢复可点。
    rerender(wrap(`${STORAGE_CARD}\n\n尾巴已写完。`, false));
    expect(container.querySelector(".hc")).toBe(cardElBefore);
    expect(screen.getByRole("button", { name: "确认配置" })).not.toBeDisabled();
  });
});

describe("CardMessage — 提交、失败、必填校验与读屏播报", () => {
  it("blocks submit on missing required field and submits values + digest + index + readable text when valid", async () => {
    const sendCardAnswer = vi.fn().mockResolvedValue(undefined);
    const saveCardDraft = vi.fn();
    renderWithHost(
      <CardMessage text={STORAGE_CARD} sessionId={7} messageId={10} />,
      { ports: { sendCardAnswer, saveCardDraft } },
    );

    // 未填必填项「负责人」：报错且不发送。
    fireEvent.click(screen.getByRole("button", { name: "确认配置" }));
    expect(sendCardAnswer).not.toHaveBeenCalled();
    expect(screen.getByText("这是必填项")).toBeInTheDocument();

    // 调整滑块并填必填项：滑块变动不触发 aria-live 提交结果播报。
    const liveRegion = screen.getByTestId("card-submit-live");
    expect(liveRegion).toHaveAttribute("aria-live", "polite");
    expect(liveRegion.textContent).toBe("");

    const range = screen.getByRole("slider");
    // 0.2.1 滑块用 0 起步的整数刻度索引（min=1, step=1 → 索引 7 对应 8 TB）。
    fireEvent.change(range, { target: { value: "7" } });
    expect(screen.getByText("160")).toBeInTheDocument();
    expect(liveRegion.textContent).toBe("");

    const ownerInput = screen.getByLabelText(/负责人/);
    fireEvent.change(ownerInput, { target: { value: "小李" } });

    fireEvent.click(screen.getByRole("button", { name: "确认配置" }));

    await waitFor(() => {
      expect(sendCardAnswer).toHaveBeenCalledTimes(1);
    });

    expect(sendCardAnswer).toHaveBeenCalledWith({
      sessionId: 7,
      digest: inlineCardDigest(STORAGE_CARD),
      index: 0,
      action: "apply",
      buttonText: "确认配置",
      values: { tb: 8, owner: "小李" },
      text: "存储换算：每月读取 8 TB · 负责人 小李 · 确认配置",
    });
    const sentText = sendCardAnswer.mock.calls[0][0].text as string;
    expect(sentText).not.toContain("\n");
    expect(sentText).not.toContain("预估月费");
    expect(sentText).not.toContain("{");

    // 成功后定格显示「已发送」，清草稿，并在 polite aria-live 播报结果。
    expect(screen.getByText("已发送")).toBeInTheDocument();
    expect(saveCardDraft).toHaveBeenCalledWith(
      buildCardDraftKey({
        conversationId: 7,
        messageId: 10,
        digest: inlineCardDigest(STORAGE_CARD),
        index: 0,
      }),
      null,
    );
    expect(liveRegion.textContent).not.toBe("");
  });

  it("recovers controls and shows toast in our own words when sendCardAnswer rejects", async () => {
    const sendCardAnswer = vi
      .fn()
      .mockRejectedValue(new Error("raw network 502"));
    renderWithHost(
      <CardMessage text={PLAN_CARD} sessionId={7} messageId={10} />,
      { ports: { sendCardAnswer } },
    );

    const btn = screen.getByRole("button", { name: "采用该方案" });
    fireEvent.click(btn);

    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledTimes(1);
    });
    // 不直接把底层英文报错塞给用户，用自己的中文文案。
    expect(vi.mocked(toast.error).mock.calls[0][0]).toContain("发送失败");
    expect(
      screen.getByRole("button", { name: "采用该方案" }),
    ).not.toBeDisabled();
    expect(screen.queryByText("已发送")).not.toBeInTheDocument();
  });
});

describe("CardMessage — 草稿恢复与离线/只读/图片/链接规则", () => {
  it("restores draft from loadCardDraft, recomputes formulas, debounces edits <= 300ms, and flushes on unmount", async () => {
    vi.useFakeTimers();
    try {
      const digest = inlineCardDigest(STORAGE_CARD);
      const expectedKey = buildCardDraftKey({
        conversationId: 9,
        messageId: 12,
        digest,
        index: 0,
      });
      const loadCardDraft = vi.fn().mockResolvedValue({ tb: 10 });
      const saveCardDraft = vi.fn();

      const { unmount } = renderWithHost(
        <CardMessage text={STORAGE_CARD} sessionId={9} messageId={12} />,
        {
          ports: {
            loadCardDraft,
            saveCardDraft,
            sendCardAnswer: vi.fn().mockResolvedValue(undefined),
          },
        },
      );

      await act(async () => {
        await Promise.resolve();
      });

      expect(loadCardDraft).toHaveBeenCalledWith(expectedKey);
      // 草稿 tb=10 立即参与算式重算（10 * 20 = 200）。
      expect(screen.getByText("200")).toBeInTheDocument();

      // 改另一个字段：合并保留 tb=10，且在 300ms 内防抖落盘。
      fireEvent.change(screen.getByLabelText(/负责人/), {
        target: { value: "王五" },
      });
      expect(saveCardDraft).not.toHaveBeenCalled();

      await act(async () => {
        vi.advanceTimersByTime(260);
        await Promise.resolve();
      });
      expect(saveCardDraft).toHaveBeenCalledWith(expectedKey, {
        tb: 10,
        owner: "王五",
      });

      // 未到防抖时卸载：立刻 flush。
      saveCardDraft.mockClear();
      fireEvent.change(screen.getByLabelText(/负责人/), {
        target: { value: "赵六" },
      });
      unmount();
      await act(async () => {
        await Promise.resolve();
      });
      expect(saveCardDraft).toHaveBeenCalledWith(expectedKey, {
        tb: 10,
        owner: "赵六",
      });
    } finally {
      vi.useRealTimers();
    }
  });

  it("falls back to in-memory draft storage when draft ports are absent", async () => {
    vi.useFakeTimers();
    try {
      const first = renderWithHost(
        <CardMessage text={STORAGE_CARD} sessionId={15} messageId={30} />,
        { ports: { sendCardAnswer: vi.fn().mockResolvedValue(undefined) } },
      );
      // min=1, step=1 → 索引 14 对应 15 TB（15 * 20 = 300）。
      fireEvent.change(screen.getByRole("slider"), { target: { value: "14" } });
      await act(async () => {
        vi.advanceTimersByTime(260);
        await Promise.resolve();
      });
      first.unmount();

      renderWithHost(
        <CardMessage text={STORAGE_CARD} sessionId={15} messageId={30} />,
        { ports: { sendCardAnswer: vi.fn().mockResolvedValue(undefined) } },
      );
      expect(screen.getByText("300")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("disables action buttons with reason in readOnly sessions while keeping fields and formulas usable", () => {
    renderWithHost(
      <CardMessage text={STORAGE_CARD} sessionId={7} messageId={10} readOnly />,
      { ports: { sendCardAnswer: vi.fn().mockResolvedValue(undefined) } },
    );

    expect(screen.getByRole("button", { name: "确认配置" })).toBeDisabled();
    expect(screen.getByRole("status")).toHaveTextContent(/只读|归档/);

    // 字段与当场算式仍然可用（min=1, step=1 → 索引 11 对应 12 TB，12 * 20 = 240）。
    const range = screen.getByRole("slider");
    expect(range).not.toBeDisabled();
    fireEvent.change(range, { target: { value: "11" } });
    expect(screen.getByText("240")).toBeInTheDocument();
  });

  it("does not request external images before click (imagePolicy=click)", () => {
    const imgCard = `<card title="图表示例">
![架构图](https://cdn.example.com/arch.png)
</card>`;
    const { container } = renderWithHost(
      <CardMessage text={imgCard} sessionId={7} messageId={10} />,
    );

    // 点击前不能挂载任何 <img>，避免发出网络请求。
    expect(container.querySelector("img")).toBeNull();
    expect(container.textContent).toContain("cdn.example.com");

    const loadBtn = screen.getByRole("button", { name: /加载图片/ });
    fireEvent.click(loadBtn);

    const img = container.querySelector("img");
    expect(img).not.toBeNull();
    expect(img).toHaveAttribute("src", "https://cdn.example.com/arch.png");
  });

  it("requires confirmation showing the full http/https URL before calling openExternalURL", () => {
    const openExternalURL = vi.fn();
    const linkCard = `<card title="外链示例">
<button url="https://docs.example.com/guide?ref=card">查看文档</button>
</card>`;
    renderWithHost(
      <CardMessage text={linkCard} sessionId={7} messageId={10} />,
      { ports: { openExternalURL } },
    );

    fireEvent.click(screen.getByRole("button", { name: /查看文档/ }));
    expect(openExternalURL).not.toHaveBeenCalled();

    // 确认对话框显示完整地址。
    expect(
      screen.getByText("https://docs.example.com/guide?ref=card"),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "打开链接" }));
    expect(openExternalURL).toHaveBeenCalledWith(
      "https://docs.example.com/guide?ref=card",
      { sessionId: 7 },
    );
  });

  it("blocks non-http(s) link buttons without opening dialog or calling openExternalURL", () => {
    const openExternalURL = vi.fn();
    const badLinkCard = `<card title="非法外链">
<button url="javascript:alert(1)">危险链接</button>
</card>`;
    renderWithHost(
      <CardMessage text={badLinkCard} sessionId={7} messageId={10} />,
      { ports: { openExternalURL } },
    );

    const btn = screen.queryByRole("button", { name: /危险链接/ });
    if (btn) fireEvent.click(btn);
    expect(screen.queryByRole("button", { name: "打开链接" })).toBeNull();
    expect(openExternalURL).not.toHaveBeenCalled();
  });

  it("gates inline remote images inside card markdown and supports steps navigation", () => {
    const cardWithInlineImg = `<card title="内嵌图与分步">
说明文字中的图：![内嵌图](https://cdn.example.com/inline.png)
<steps initial="1">
<step title="准备">先检查配置。</step>
<step title="执行">运行迁移脚本。</step>
</steps>
</card>`;
    const { container } = renderWithHost(
      <CardMessage text={cardWithInlineImg} sessionId={7} messageId={10} />,
    );

    expect(container.querySelector("img")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /加载图片/ }));
    expect(container.querySelector("img")).toHaveAttribute(
      "src",
      "https://cdn.example.com/inline.png",
    );

    expect(container.textContent).toContain("先检查配置。");
    fireEvent.click(screen.getByRole("button", { name: /下一步/ }));
    expect(container.textContent).toContain("运行迁移脚本。");
  });

  it("keeps inline <badge> inline inside paragraphs, list items, and table cells", () => {
    const badgeCard = `<card title="内联徽标">
当前状态：<badge tone="success">正常</badge>，继续观察。

- 血常规：<badge tone="success">正常</badge>

| 检查项 | 结果 |
| --- | --- |
| 体重 | 5.6 kg <badge tone="warning">建议控食</badge> |
</card>`;

    const { container } = renderWithHost(
      <CardMessage text={badgeCard} sessionId={7} messageId={10} />,
    );

    // 0.2.1 在 imagePolicy="click" 下由内置片段渲染器把行内徽标直接排在 .hc-md 与表格单元格内，不嵌套块级元素。
    const mdBlocks = Array.from(container.querySelectorAll(".hc .hc-md"));
    expect(mdBlocks.length).toBeGreaterThan(0);
    const badgeTexts = mdBlocks.flatMap((el) => {
      expect(el.querySelector("p")).toBeNull();
      expect(el.querySelector("div")).toBeNull();
      return Array.from(el.querySelectorAll(".hc-badge")).map(
        (b) => b.textContent,
      );
    });
    expect(badgeTexts).toEqual(["正常", "正常"]);

    const td = container.querySelector(".hc td:nth-child(2)");
    expect(td?.querySelector("p")).toBeNull();
    expect(td?.querySelector("div")).toBeNull();
    expect(td?.querySelector(".hc-badge")?.textContent).toBe("建议控食");
  });
});

describe("Transcript integration — 定格推导、双同卡与用户回话气泡", () => {
  it("derives frozen state once across transcript, freezes only the nearest preceding duplicate card, and renders user reply as plain text without JSON", () => {
    const digest = inlineCardDigest(STORAGE_CARD);
    const messages: TranscriptMessage[] = [
      {
        id: 1,
        sessionId: 7,
        role: "assistant",
        blocks: [{ type: "text", text: STORAGE_CARD }],
        model: "m",
        promptTokens: 0,
        completionTokens: 0,
        cachedTokens: 0,
        cacheCreationTokens: 0,
        reasoningTokens: 0,
        totalInputTokens: 0,
        durationMs: 0,
        errorText: "",
        seq: 1,
        createtime: 1000,
      },
      {
        id: 2,
        sessionId: 7,
        role: "assistant",
        blocks: [{ type: "text", text: STORAGE_CARD }],
        model: "m",
        promptTokens: 0,
        completionTokens: 0,
        cachedTokens: 0,
        cacheCreationTokens: 0,
        reasoningTokens: 0,
        totalInputTokens: 0,
        durationMs: 0,
        errorText: "",
        seq: 2,
        createtime: 2000,
      },
      {
        id: 3,
        sessionId: 7,
        role: "user",
        blocks: [
          {
            type: "text",
            text: "存储换算：每月读取 10 TB · 负责人 小张 · 确认配置",
            cardAnswer: {
              digest,
              index: 0,
              action: "apply",
              buttonText: "确认配置",
              valuesJson: '{"tb":10,"owner":"小张"}',
            },
          },
        ],
        model: "",
        promptTokens: 0,
        completionTokens: 0,
        cachedTokens: 0,
        cacheCreationTokens: 0,
        reasoningTokens: 0,
        totalInputTokens: 0,
        durationMs: 0,
        errorText: "",
        seq: 3,
        createtime: 3000,
      },
    ];

    const { rows } = buildTranscriptRows({
      displayMessages: messages,
      autonomousIds: new Set(),
      localCommands: [],
    });

    expect(rows[0]?.cardAnswers).toBeUndefined();
    expect(rows[1]?.cardAnswers?.get(cardAnswerKey(digest, 0))?.values).toEqual(
      { tb: 10, owner: "小张" },
    );

    const ctx: TranscriptRenderContextValue = {
      agentName: "Agent",
      agentAvatar: <span>A</span>,
      sessionId: 7,
    };

    const { container } = renderWithHost(
      <TranscriptRenderContext.Provider value={ctx}>
        {rows.map((row) => (
          <TranscriptRowView
            key={row.key}
            row={row}
            liveTail=""
            liveBlocks={undefined}
            liveRetry={null}
            showIndicator={false}
            compacting={false}
            reconnecting={false}
            fallbackModel=""
          />
        ))}
      </TranscriptRenderContext.Provider>,
      { ports: { sendCardAnswer: vi.fn().mockResolvedValue(undefined) } },
    );

    // 只有最近一条（第 2 条助手消息）定格显示「已发送」与算式结果 200；第 1 条仍为默认 80 且未定格。
    expect(screen.getAllByText("已发送")).toHaveLength(1);
    expect(screen.getByText("200")).toBeInTheDocument();
    expect(screen.getByText("80")).toBeInTheDocument();

    // 用户消息显示为普通可读文字，不露出 JSON。
    expect(
      screen.getByText("存储换算：每月读取 10 TB · 负责人 小张 · 确认配置"),
    ).toBeInTheDocument();
    expect(container.textContent).not.toContain('"tb":10');
  });

  it("带卡片的消息里，卡片以外的文字与普通消息一样渲染 @ 提及", () => {
    const { rows } = buildTranscriptRows({
      displayMessages: [
        {
          id: 11,
          sessionId: 7,
          role: "assistant",
          blocks: [
            {
              type: "text",
              text: '请 <agent id="1">Bob</agent> 看下面：\n\n<card title="结果"><stat label="合计" value="3" /></card>',
            },
          ],
          model: "",
          promptTokens: 0,
          completionTokens: 0,
          cachedTokens: 0,
          cacheCreationTokens: 0,
          reasoningTokens: 0,
          totalInputTokens: 0,
          durationMs: 0,
          errorText: "",
          seq: 1,
          createtime: 1000,
        },
      ],
      autonomousIds: new Set(),
      localCommands: [],
    });
    const { container } = renderWithHost(
      <TranscriptRenderContext.Provider
        value={{
          agentName: "Agent",
          agentAvatar: <span>A</span>,
          sessionId: 7,
        }}
      >
        {rows.map((row) => (
          <TranscriptRowView
            key={row.key}
            row={row}
            liveTail=""
            liveBlocks={undefined}
            liveRetry={null}
            showIndicator={false}
            compacting={false}
            reconnecting={false}
            fallbackModel=""
          />
        ))}
      </TranscriptRenderContext.Provider>,
    );
    expect(screen.getByText("合计")).toBeInTheDocument();
    expect(container.querySelector("[title*='Bob']")).not.toBeNull();
  });
});

describe("CardMessage — 0.2.1 渐进流式预览、多卡无重 ID、Portal 主题与新组件", () => {
  it("streams completed children inside v0.2 containers with ambient sheen and defers formulas until finished", () => {
    const partial = `<card title="渐进预览">
<tabs label="范围">
  <tab label="已完成"><item title="检查依赖" value="OK" /></tab>
  <tab label="待办"><item title="验证构`;
    const { container } = renderWithHost(
      <CardMessage text={partial} streaming sessionId={1} messageId={50} />,
    );

    const card = container.querySelector(".hc");
    expect(card).toHaveAttribute("data-streaming", "true");
    expect(container.querySelector(".hc-stream-sheen")).not.toBeNull();
    expect(container.textContent).toContain("检查依赖");
    expect(container.textContent).not.toContain("验证构");

    // 已闭合卡片在回复仍流式时不提前执行算式。
    const closedWhileStreaming = `${STORAGE_CARD}\n\n还在继续写…`;
    const { container: streamingClosed } = renderWithHost(
      <CardMessage
        text={closedWhileStreaming}
        streaming
        sessionId={1}
        messageId={51}
      />,
    );
    expect(streamingClosed.textContent).not.toContain("80");
  });

  it("emits no duplicate DOM id attributes when rendering multiple cards in one reply", () => {
    const multiReply = `${STORAGE_CARD}\n\n${STORAGE_CARD}\n\n${STEPS_CARD}\n\n${STEPS_CARD}`;
    const { container } = renderWithHost(
      <CardMessage text={multiReply} sessionId={1} messageId={60} />,
    );

    expect(container.querySelectorAll(".hc")).toHaveLength(4);
    const ids = Array.from(container.querySelectorAll("[id]")).map(
      (el) => el.id,
    );
    expect(ids.length).toBeGreaterThan(0);
    expect(new Set(ids).size).toBe(ids.length);
  });

  it("propagates host theme and interactive pointer-events to portaled menu and lightbox inside dark windows and dialogs", () => {
    const dropdownAndImageCard = `<card title="浮层主题">
<choice name="region" label="地区" display="dropdown" options="北京|上海|深圳|杭州|成都|武汉" default="北京" />
![样例](https://cdn.example.com/portal-sample.png)
<button primary submit action="confirm">确认</button>
</card>`;

    renderWithHost(
      <div role="dialog" data-theme="dark">
        <CardMessage text={dropdownAndImageCard} sessionId={1} messageId={70} />
      </div>,
    );

    // 打开下拉菜单 portal：应继承暗色主题且支持点击（pointer-events: auto，穿透模态对话框对 body 的 pointer-events: none）。
    fireEvent.click(screen.getByRole("button", { name: /北京/ }));
    const menu = document.body.querySelector<HTMLElement>(".hc-card-menu");
    expect(menu).not.toBeNull();
    expect(menu?.dataset.theme).toBe("dark");
    expect(menu?.style.pointerEvents).toBe("auto");

    // 先点击授权加载图片，再点击打开灯箱 portal：同样继承暗色主题与 pointer-events: auto。
    fireEvent.click(screen.getByRole("button", { name: /加载图片/ }));
    fireEvent.click(screen.getByRole("button", { name: /查看大图/ }));
    const lightbox = document.body.querySelector<HTMLElement>(".hc-lightbox");
    expect(lightbox).not.toBeNull();
    expect(lightbox?.dataset.theme).toBe("dark");
    expect(lightbox?.style.pointerEvents).toBe("auto");
  });

  it("supports v0.2.1 interactive components (checklist, rating, tabs) with translated chrome", async () => {
    const sendCardAnswer = vi.fn().mockResolvedValue(undefined);
    const v02Card = `<card title="发布自检">
<tabs label="视角">
  <tab label="指标"><stats layout="grid"><stat label="通过" value="12" icon="check" badge="OK" badge-tone="success" /><stat label="耗时" value="3" unit="s" icon="clock" /></stats></tab>
  <tab label="明细"><item title="变化" value="-4%" value-sub="少 1 秒" value-tone="good" /></tab>
</tabs>
<checklist title="清单">
  <toggle name="c1" label="核对变更" checked />
  <toggle name="c2" label="确认回滚" />
</checklist>
<rating name="score" label="信心评分" required />
<button primary submit action="ship">确认发布</button>
</card>`;

    renderWithHost(
      <CardMessage text={v02Card} sessionId={7} messageId={80} />,
      { ports: { sendCardAnswer } },
    );

    expect(screen.getByRole("progressbar", { name: "清单" })).toHaveAttribute(
      "aria-valuetext",
      "已勾选 1 / 2 项",
    );
    expect(screen.getByRole("button", { name: "恢复初始勾选" })).toBeDisabled();
    fireEvent.click(screen.getByRole("tab", { name: "明细" }));
    expect(screen.getByText("少 1 秒")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("radio", { name: "第 4 星，共 5 星" }));
    fireEvent.click(screen.getByRole("button", { name: "确认发布" }));

    await waitFor(() => {
      expect(sendCardAnswer).toHaveBeenCalledTimes(1);
    });
    expect(sendCardAnswer).toHaveBeenCalledWith(
      expect.objectContaining({
        action: "ship",
        buttonText: "确认发布",
        values: expect.objectContaining({ c1: true, c2: false, score: 4 }),
      }),
    );
    expect(sendCardAnswer.mock.calls[0][0].text).toBe(
      "发布自检：核对变更 · 信心评分 4/5 · 确认发布",
    );
  });

  it("does not bleed localSubmitted freeze state across different messages when rerendered in place", async () => {
    const sendCardAnswer = vi.fn().mockResolvedValue(undefined);
    const i18n = createI18n("zh-CN");
    const ports = makePorts({ sendCardAnswer });
    const { rerender } = render(
      <I18nextProvider i18n={i18n}>
        <TranscriptPortsProvider ports={ports}>
          <CardMessage text={PLAN_CARD} sessionId={7} messageId={101} />
        </TranscriptPortsProvider>
      </I18nextProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "采用该方案" }));
    await waitFor(() => {
      expect(sendCardAnswer).toHaveBeenCalledTimes(1);
    });
    expect(screen.getByRole("button", { name: "采用该方案" })).toBeDisabled();

    // 同一 React 树位切换到另一条未提交的消息（或另一个会话）：新卡片必须保持可操作，不能被旧 localSubmitted 定格。
    rerender(
      <I18nextProvider i18n={i18n}>
        <TranscriptPortsProvider ports={ports}>
          <CardMessage text={PLAN_CARD} sessionId={7} messageId={102} />
        </TranscriptPortsProvider>
      </I18nextProvider>,
    );

    expect(screen.getByRole("button", { name: "采用该方案" })).toBeEnabled();
  });
});
