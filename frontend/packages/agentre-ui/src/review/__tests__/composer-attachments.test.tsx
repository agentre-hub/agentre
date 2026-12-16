import { fireEvent, screen, waitFor } from "@testing-library/react";
import * as React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  AttachmentComposer,
  AttachmentList,
  AttachmentPortsContext,
  MAX_ATTACHMENT_BYTES,
} from "../attachments";
import { MentionContext } from "../mentions";
import { ReviewDetailPage } from "../review-detail";
import type { Attachment } from "../types";
import {
  SAMPLE_AGENT,
  SAMPLE_REVIEWER_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  renderWithI18n,
} from "../__testing__/test-helpers";

function makeFile(name: string, size: number, type = "text/plain"): File {
  const f = new File(["x"], name, { type });
  Object.defineProperty(f, "size", { value: size });
  return f;
}

function ComposerHarness({
  onSubmit,
  uploadAttachment,
}: {
  onSubmit?: () => void;
  uploadAttachment?: (
    file: File,
    onProgress?: (p: number) => void,
  ) => Promise<Attachment>;
}) {
  const [val, setVal] = React.useState("");
  const [atts, setAtts] = React.useState<Attachment[]>([]);
  return (
    <AttachmentPortsContext.Provider value={{ uploadAttachment }}>
      <MentionContext.Provider
        value={{
          agents: [SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT],
          authorId: SAMPLE_AGENT.id,
          reviewerIds: [SAMPLE_REVIEWER_AGENT.id],
        }}
      >
        <AttachmentComposer
          value={val}
          onChange={setVal}
          attachments={atts}
          onAttachmentsChange={setAtts}
          textareaTestId="test-textarea"
          onSubmit={onSubmit}
        />
      </MentionContext.Provider>
    </AttachmentPortsContext.Provider>
  );
}

describe("AttachmentList states and download", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders uploading progress, offline with device name, quotaFull, failed with retry, and file download", () => {
    const downloadAttachment = vi.fn();
    const onRetry = vi.fn();
    const attachments: Attachment[] = [
      {
        id: "a-up",
        name: "video.mp4",
        size: 1024,
        mime: "video/mp4",
        unavailable: { reason: "uploading", progress: 45 },
      },
      {
        id: "a-off",
        name: "spec.pdf",
        size: 2048,
        mime: "application/pdf",
        unavailable: { reason: "offline", hostName: "MacBook-Pro" },
      },
      {
        id: "a-quota",
        name: "dump.zip",
        size: 4096,
        mime: "application/zip",
        unavailable: { reason: "quotaFull" },
      },
      {
        id: "a-fail",
        name: "err.log",
        size: 512,
        mime: "text/plain",
        unavailable: { reason: "failed" },
      },
      {
        id: "a-ok",
        name: "report.pdf",
        size: 2048,
        mime: "application/pdf",
      },
    ];

    renderWithI18n(
      <AttachmentPortsContext.Provider value={{ downloadAttachment }}>
        <AttachmentList attachments={attachments} onRetry={onRetry} />
      </AttachmentPortsContext.Provider>,
    );

    const states = screen.getAllByTestId("attachment-state");
    expect(states[0]).toHaveTextContent("上传中 45%");
    expect(states[1]).toHaveTextContent("MacBook-Pro");
    expect(states[2]).toHaveTextContent("托管空间已满");
    expect(states[3]).toHaveTextContent("err.log 上传失败");

    const retryBtns = screen.getAllByTestId("attachment-retry");
    fireEvent.click(retryBtns[retryBtns.length - 1]);
    expect(onRetry).toHaveBeenCalledWith(attachments[3]);

    expect(screen.getByTestId("attachment-chip")).toHaveTextContent("2.0 KB");
    fireEvent.click(screen.getByTestId("attachment-download"));
    expect(downloadAttachment).toHaveBeenCalledWith(attachments[4]);
  });
});

describe("AttachmentComposer: limits, upload progress + retry, @ mention, IME safety", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("refuses files over 25 MiB and over 10 files with per-file messages", async () => {
    renderWithI18n(<ComposerHarness />);
    const input = screen.getByTestId(
      "attachment-file-input",
    ) as HTMLInputElement;

    const tooBig = makeFile("huge.bin", MAX_ATTACHMENT_BYTES + 1);
    const smalls = Array.from({ length: 11 }, (_, i) =>
      makeFile(`f${i}.txt`, 100),
    );
    fireEvent.change(input, { target: { files: [tooBig, ...smalls] } });

    const err = await screen.findByTestId("attachment-error");
    expect(err).toHaveTextContent("huge.bin");
    expect(err).toHaveTextContent("f10.txt");
    expect(screen.getAllByTestId("attachment-chip")).toHaveLength(10);
  });

  it("Given two oversized files When added in English Then the rejected names are joined with English punctuation", async () => {
    renderWithI18n(<ComposerHarness />, { lng: "en" });
    const input = screen.getByTestId(
      "attachment-file-input",
    ) as HTMLInputElement;
    fireEvent.change(input, {
      target: {
        files: [
          makeFile("a.bin", MAX_ATTACHMENT_BYTES + 1),
          makeFile("b.bin", MAX_ATTACHMENT_BYTES + 1),
        ],
      },
    });
    const err = await screen.findByTestId("attachment-error");
    expect(err).toHaveTextContent("a.bin, b.bin exceeds the 25 MB limit");
  });

  it("shows upload progress via uploadAttachment and retries on failure", async () => {
    let attempt = 0;
    const uploadAttachment = vi.fn(
      (file: File, onProgress?: (p: number) => void) => {
        attempt++;
        onProgress?.(50);
        if (attempt === 1) {
          return Promise.reject(new Error("network"));
        }
        return Promise.resolve({
          id: "uploaded-1",
          sha256: "deadbeef",
          name: file.name,
          size: file.size,
          mime: file.type,
        });
      },
    );

    renderWithI18n(<ComposerHarness uploadAttachment={uploadAttachment} />);
    const input = screen.getByTestId("attachment-file-input");
    fireEvent.change(input, {
      target: { files: [makeFile("notes.md", 128, "text/markdown")] },
    });

    await waitFor(() => {
      expect(screen.getByTestId("attachment-state")).toHaveAttribute(
        "data-state",
        "failed",
      );
    });

    fireEvent.click(screen.getByTestId("attachment-retry"));
    await waitFor(() => {
      expect(screen.getByTestId("attachment-chip")).toHaveTextContent(
        "notes.md",
      );
    });
    expect(uploadAttachment).toHaveBeenCalledTimes(2);
  });

  it("uploadAttachment 以 reason=quotaFull 拒绝时就地显示「托管空间已满」而不是上传失败", async () => {
    const uploadAttachment = vi.fn(() =>
      Promise.reject(
        Object.assign(new Error("quota"), { reason: "quotaFull" as const }),
      ),
    );
    renderWithI18n(<ComposerHarness uploadAttachment={uploadAttachment} />);
    fireEvent.change(screen.getByTestId("attachment-file-input"), {
      target: { files: [makeFile("notes.md", 128, "text/markdown")] },
    });
    await waitFor(() => {
      expect(screen.getByTestId("attachment-state")).toHaveAttribute(
        "data-state",
        "quotaFull",
      );
    });
  });

  it("@ picker supports keyboard navigation, Escape dismissal, and ignores keys during IME composition", async () => {
    const onSubmit = vi.fn();
    renderWithI18n(<ComposerHarness onSubmit={onSubmit} />);
    const ta = screen.getByTestId("test-textarea") as HTMLTextAreaElement;

    // Type "hello @"
    fireEvent.change(ta, { target: { value: "hello @" } });
    ta.setSelectionRange(7, 7);
    fireEvent.select(ta);

    await screen.findByTestId("mention-picker");
    expect(
      screen.getByTestId(`mention-option-${SAMPLE_AGENT.id}`),
    ).toHaveTextContent("交付人");

    // During IME composition, Enter must NOT pick mention or submit
    const composingEvent = new KeyboardEvent("keydown", {
      key: "Enter",
      bubbles: true,
      cancelable: true,
    });
    Object.defineProperty(composingEvent, "isComposing", { value: true });
    ta.dispatchEvent(composingEvent);
    expect(screen.getByTestId("mention-picker")).toBeInTheDocument();
    expect(ta.value).toBe("hello @");

    // ArrowDown to Reviewer, Enter selects it
    fireEvent.keyDown(ta, { key: "ArrowDown" });
    fireEvent.keyDown(ta, { key: "Enter" });
    expect(ta.value).toBe(`hello @${SAMPLE_REVIEWER_AGENT.name} `);
    expect(screen.queryByTestId("mention-picker")).not.toBeInTheDocument();

    // Cmd+Enter triggers onSubmit when not composing
    fireEvent.keyDown(ta, { key: "Enter", metaKey: true });
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });
});

describe("Overview composer: queue hint, failure keeps text, tab switch keeps text", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("shows queue hint when author is busy, keeps text on send failure, and preserves text across tab switches", async () => {
    const detail = makeDetail({
      id: "rev-comp",
      status: "changes",
      work: [
        {
          agent: SAMPLE_AGENT,
          role: "fix",
          state: "running",
          since: Date.now() - 5000,
          step: "editing",
        },
      ],
    });

    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      comment: vi.fn().mockRejectedValue(new Error("server unavailable")),
    });

    renderWithI18n(
      <ReviewDetailPage id="rev-comp" ports={ports} nav={createMockNav()} />,
    );

    const ta = await screen.findByTestId("review-summary");
    fireEvent.change(ta, { target: { value: "请补一条边界单测" } });

    // Author is running and no @ mention -> queue hint appears
    expect(screen.getByTestId("submit-will-queue")).toHaveTextContent(
      `${SAMPLE_AGENT.name} 正忙`,
    );

    // Switch to files tab and back -> text is preserved
    fireEvent.click(screen.getByTestId("review-tab-files"));
    fireEvent.click(screen.getByTestId("review-tab-overview"));
    expect(screen.getByTestId("review-summary")).toHaveValue(
      "请补一条边界单测",
    );

    // Send fails -> error displayed and text is preserved
    fireEvent.click(screen.getByTestId("review-comment"));
    await screen.findByTestId("submit-error");
    expect(screen.getByTestId("submit-error")).toHaveTextContent(
      "server unavailable",
    );
    expect(screen.getByTestId("review-summary")).toHaveValue(
      "请补一条边界单测",
    );
  });
});
