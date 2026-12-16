import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ReviewDetailPage } from "../review-detail";
import {
  SAMPLE_AGENT,
  SAMPLE_REVIEWER_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";

describe("Review prose soft line breaks and origin title clamping", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("Given review thread message and reply bodies with single newlines When rendered Then each newline becomes a line break", async () => {
    const detail = makeDetail({
      id: "rev-breaks-thread",
      threads: [
        makeThread({
          id: "th-breaks",
          messages: [
            {
              id: "m-1",
              author: SAMPLE_AGENT,
              at: 1000,
              body: "line1\nline2",
            },
            {
              id: "m-2",
              author: { kind: "me" },
              at: 2000,
              body: "reply1\nreply2",
            },
          ],
        }),
      ],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });
    renderWithI18n(
      <ReviewDetailPage
        id="rev-breaks-thread"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const messages = await screen.findAllByTestId("thread-message");
    expect(messages[0].querySelector("br")).not.toBeNull();
    expect(messages[0].innerHTML).toContain("line1<br>line2");
    expect(messages[1].querySelector("br")).not.toBeNull();
    expect(messages[1].innerHTML).toContain("reply1<br>reply2");
  });

  it("Given overall opinion, ordinary comment, and delivery note bodies with single newlines When rendered Then each renders line breaks", async () => {
    const detail = makeDetail({
      id: "rev-breaks-all",
      description: "note1\nnote2",
      threads: [],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-2",
          at: 2000,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "approve",
          count: 0,
          summary: "opinion1\nopinion2",
          threadIds: [],
        },
        {
          id: "e-3",
          at: 3000,
          actor: { kind: "me" },
          kind: "commented",
          body: "comment1\ncomment2",
        },
      ],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });
    renderWithI18n(
      <ReviewDetailPage
        id="rev-breaks-all"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const delivery = await screen.findByTestId("conversation-delivery");
    expect(delivery.querySelector("br")).not.toBeNull();
    expect(delivery.innerHTML).toContain("note1<br>note2");

    const opinion = screen.getByTestId("opinion-body");
    expect(opinion.querySelector("br")).not.toBeNull();
    expect(opinion.innerHTML).toContain("opinion1<br>opinion2");

    const comment = screen.getByTestId("conversation-comment");
    expect(comment.querySelector("br")).not.toBeNull();
    expect(comment.innerHTML).toContain("comment1<br>comment2");
  });

  it("Given a markdown body with paragraph, list, table, and fenced code blocks When rendered Then only the paragraph soft break becomes a <br> and block structure stays valid", async () => {
    const body = [
      "para line one",
      "para line two",
      "",
      "- item one",
      "- item two",
      "",
      "| col a | col b |",
      "| --- | --- |",
      "| cell one | cell two |",
      "",
      "```js",
      "const x = 1;",
      "const y = 2;",
      "```",
    ].join("\n");
    const consoleError = vi
      .spyOn(console, "error")
      .mockImplementation(() => {});
    const detail = makeDetail({
      id: "rev-blocks",
      threads: [
        makeThread({
          id: "th-blocks",
          messages: [{ id: "m-1", author: SAMPLE_AGENT, at: 1000, body }],
        }),
      ],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });
    renderWithI18n(
      <ReviewDetailPage id="rev-blocks" ports={ports} nav={createMockNav()} />,
    );

    const msg = await screen.findByTestId("thread-message");
    const markdown = msg.querySelector(".markdown-body");
    expect(markdown).not.toBeNull();
    const brs = Array.from(markdown!.querySelectorAll("br"));
    expect(brs).toHaveLength(1);
    expect(brs[0].parentElement?.tagName).toBe("P");
    expect(brs[0].parentElement?.textContent).toContain("para line one");
    expect(brs[0].parentElement?.textContent).toContain("para line two");

    for (const selector of [
      ":scope > br",
      "ul > br",
      "ol > br",
      "table > br",
      "thead > br",
      "tbody > br",
      "tr > br",
    ]) {
      expect(markdown!.querySelector(selector), selector).toBeNull();
    }

    expect(markdown!.querySelector("pre")?.textContent).toContain(
      "const x = 1;\nconst y = 2;",
    );
    expect(markdown!.querySelector("pre br")).toBeNull();
    expect(markdown!.querySelectorAll("ul li")).toHaveLength(2);
    expect(markdown!.querySelectorAll("table tbody tr")).toHaveLength(1);

    const nestingWarnings = consoleError.mock.calls
      .map((args) => args.map(String).join(" "))
      .filter((line) =>
        /validateDOMNesting|cannot be a child of|In HTML/.test(line),
      );
    expect(nestingWarnings).toEqual([]);
  });

  it("Given DeliverableNoteCard note with single newline When rendered in Files tab Then it renders a line break while keeping markdown blocks", async () => {
    const detail = makeDetail({
      id: "rev-breaks-note",
      code: undefined,
      host: undefined,
      threads: [],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue({
        note: "# 交付说明\n\n- 条目一\n\ndelivery1\ndelivery2",
        noteAttachments: [],
        checklist: [],
        items: [],
      }),
      files: vi.fn().mockResolvedValue({ ok: true, files: [] }),
    });
    renderWithI18n(
      <ReviewDetailPage
        id="rev-breaks-note"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await waitFor(() => {
      expect(
        document.querySelector('[data-review-deliverable="__note__"]'),
      ).not.toBeNull();
    });
    const note = document.querySelector(
      '[data-review-deliverable="__note__"]',
    )!;
    expect(note.querySelector("h1")).toHaveTextContent("交付说明");
    expect(note.querySelector("ul li")).toHaveTextContent("条目一");
    const noteBrs = note.querySelectorAll("br");
    expect(noteBrs).toHaveLength(1);
    expect(noteBrs[0].parentElement?.tagName).toBe("P");
    expect(note.innerHTML).toContain("delivery1<br>delivery2");
  });

  it("Given prose without newlines When rendered Then it adds no extra line breaks", async () => {
    const detail = makeDetail({
      id: "rev-no-breaks",
      description: "single line note",
      threads: [],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });
    renderWithI18n(
      <ReviewDetailPage
        id="rev-no-breaks"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const delivery = await screen.findByTestId("conversation-delivery");
    expect(delivery.querySelector("br")).toBeNull();
    expect(delivery).toHaveTextContent("single line note");
  });

  it("Given a review body mixing an agent mention and a single newline When rendered Then the mention stays a chip and the newline becomes a break", async () => {
    const detail = makeDetail({
      id: "rev-mention-break",
      threads: [
        makeThread({
          id: "th-mention",
          messages: [
            {
              id: "m-1",
              author: SAMPLE_AGENT,
              at: 1000,
              body: "@Coder please check\nnext line",
            },
          ],
        }),
      ],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      agents: vi.fn().mockResolvedValue([SAMPLE_AGENT]),
    });
    renderWithI18n(
      <ReviewDetailPage
        id="rev-mention-break"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const msg = await screen.findByTestId("thread-message");
    expect(msg.querySelector('[data-testid="mention"]')).toHaveTextContent(
      "@Coder",
    );
    expect(msg.querySelector("br")).not.toBeNull();
  });

  it("Given two agent mentions on separate lines When rendered Then the newline between them stays a break", async () => {
    const detail = makeDetail({
      id: "rev-mention-two-lines",
      threads: [
        makeThread({
          id: "th-mention-two-lines",
          messages: [
            {
              id: "m-1",
              author: SAMPLE_AGENT,
              at: 1000,
              body: "@Coder\n@Reviewer",
            },
          ],
        }),
      ],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      agents: vi.fn().mockResolvedValue([SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT]),
    });
    renderWithI18n(
      <ReviewDetailPage
        id="rev-mention-two-lines"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const msg = await screen.findByTestId("thread-message");
    expect(msg.querySelectorAll('[data-testid="mention"]')).toHaveLength(2);
    const br = msg.querySelector("p br");
    expect(br).not.toBeNull();
    expect(br?.previousElementSibling).toHaveTextContent("@Coder");
    expect(br?.nextElementSibling).toHaveTextContent("@Reviewer");
  });

  it("Given lines that start and end with inline markup When rendered Then the newline between them still becomes a break", async () => {
    // 两行都是反引号路径时，换行单独成一个只含 "\n" 的文本节点（夹在两个 <code> 之间），
    // 不能因为它是纯空白就当成块级元素之间的换行放过。
    const detail = makeDetail({
      id: "rev-inline-lines",
      threads: [
        makeThread({
          id: "th-inline-lines",
          messages: [
            {
              id: "m-1",
              author: SAMPLE_AGENT,
              at: 1000,
              body: "`src/a.ts`\n`src/b.ts`",
            },
            {
              id: "m-2",
              author: SAMPLE_AGENT,
              at: 2000,
              body: "**Fix**\n**Then**",
            },
          ],
        }),
      ],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });
    renderWithI18n(
      <ReviewDetailPage
        id="rev-inline-lines"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const messages = await screen.findAllByTestId("thread-message");
    const codeBr = messages[0].querySelector("p br");
    expect(codeBr).not.toBeNull();
    expect(codeBr?.previousElementSibling).toHaveTextContent("src/a.ts");
    expect(codeBr?.nextElementSibling).toHaveTextContent("src/b.ts");
    const strongBr = messages[1].querySelector("p br");
    expect(strongBr).not.toBeNull();
    expect(strongBr?.previousElementSibling).toHaveTextContent("Fix");
    expect(strongBr?.nextElementSibling).toHaveTextContent("Then");
  });

  it("Given a very long multi-line origin session title When rendered in info sidebar Then it is clamped, hover keeps full title, and link stays clickable", async () => {
    const nav = createMockNav();
    const longTitle = `${"第一段很长很长的会话标题".repeat(8)}\n\n${"第二段也很长".repeat(8)}`;
    const origin = {
      kind: "session" as const,
      sessionId: "sess-long",
      title: longTitle,
      agent: SAMPLE_AGENT,
    };
    const detail = makeDetail({ id: "rev-long-origin", origin });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
    });
    renderWithI18n(
      <ReviewDetailPage id="rev-long-origin" ports={ports} nav={nav} />,
    );

    const link = await screen.findByTestId("review-origin-session");
    expect(link).toHaveAttribute("title", longTitle);
    const clamped = link.querySelector(".line-clamp-2");
    expect(clamped).not.toBeNull();
    expect(clamped).toHaveClass("break-words");
    expect(clamped?.textContent).toBe(longTitle);
    expect(link).not.toBeDisabled();

    fireEvent.click(link);
    expect(nav.openSession).toHaveBeenCalledWith("sess-long", origin);
  });
});
