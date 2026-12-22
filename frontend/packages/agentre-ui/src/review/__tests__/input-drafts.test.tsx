import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useReviewInputDrafts } from "../input-drafts";
import { ReviewDetailPage, type ReviewFilesSlotProps } from "../review-detail";
import { ReviewFiles } from "../review-files";
import { ThreadCard, useThreadUi } from "../thread";
import type {
  Attachment,
  DeliverablesResult,
  ReviewDetail,
  ReviewFileChange,
  ReviewPorts,
} from "../types";
import {
  SAMPLE_REVIEWER_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";

vi.mock("../pierre-diff", () => ({
  default: function MockPierreDiff({
    file,
    editing,
    onStartComment,
    renderEditor,
  }: {
    file: { path: string };
    editing: { startLine: number; endLine: number } | null;
    onStartComment: (a: { startLine: number; endLine: number }) => void;
    renderEditor: () => React.ReactNode;
  }) {
    return (
      <div data-testid="review-pierre">
        <button
          type="button"
          data-testid={`add-line-${file.path}`}
          onClick={() => onStartComment({ startLine: 2, endLine: 2 })}
        >
          +
        </button>
        {editing ? (
          <div data-testid="editor-slot" data-line={editing.endLine}>
            {renderEditor()}
          </div>
        ) : null}
      </div>
    );
  },
}));

/** 宿主端存储的替身：跨页面实例共享，像 localStorage 一样只收得下可序列化的内容。 */
function hostStore() {
  const map = new Map<string, string>();
  return {
    map,
    ports: {
      loadInputDraft: (key: string) => {
        const raw = map.get(key);
        return raw ? (JSON.parse(raw) as Record<string, unknown>) : undefined;
      },
      saveInputDraft: (key: string, values: Record<string, unknown> | null) => {
        if (values === null) map.delete(key);
        else map.set(key, JSON.stringify(values));
      },
    } satisfies Partial<ReviewPorts>,
  };
}

const ATTACHMENT: Attachment = {
  id: "att-1",
  sha256: "abc",
  name: "shot.png",
  size: 12,
  mime: "image/png",
};

const FILES: ReviewFileChange[] = [
  {
    path: "src/alpha.ts",
    status: "modified",
    original: "a\nb\n",
    modified: "a\nb2\nc\n",
    added: 2,
    deleted: 1,
  },
];

const renderThreads = ({ review, threadUi, ports }: ReviewFilesSlotProps) => (
  <div>
    {review.threads.map((th) => (
      <ThreadCard
        key={th.id}
        thread={th}
        ui={threadUi}
        onReply={(input) => ports.reply(review.id, th.id, input)}
        onResolve={(res) => ports.resolveThread(review.id, th.id, res)}
      />
    ))}
  </div>
);

function openDetail(ports: ReviewPorts, id = "rev-sync-1") {
  return renderWithI18n(
    <ReviewDetailPage
      id={id}
      ports={ports}
      nav={createMockNav()}
      renderFiles={renderThreads}
      initialTab="files"
    />,
  );
}

async function openForm() {
  fireEvent.click(await screen.findByTestId("review-submit-open"));
  return screen.findByTestId("review-summary");
}

function FilesHarness({
  review,
  ports,
  deliverables,
}: {
  review: ReviewDetail;
  ports: ReviewPorts;
  deliverables?: DeliverablesResult;
}) {
  const drafts = useReviewInputDrafts(ports, review.id);
  const threadUi = useThreadUi(review.id, drafts);
  return (
    <ReviewFiles
      review={review}
      range={{ kind: "all" }}
      files={FILES}
      deliverables={deliverables}
      ports={ports}
      threadUi={threadUi}
      drafts={drafts}
    />
  );
}

describe("审阅里没发出去的内容", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("Given 整体意见写到一半 When 离开这条审阅再回来 Then 文字与选好的修改人还在", async () => {
    const detail = makeDetail({ origin: { kind: "me" } });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });
    const store = hostStore();
    Object.assign(ports, store.ports);

    const first = openDetail(ports);
    fireEvent.change(await openForm(), { target: { value: "写到一半" } });
    fireEvent.keyDown(screen.getByTestId("submit-fixer"), { key: "Enter" });
    const listbox = await screen.findByRole("listbox");
    const option = within(listbox)
      .getByText(SAMPLE_REVIEWER_AGENT.name)
      .closest<HTMLElement>("[role=option]")!;
    fireEvent.keyDown(option, { key: "Enter" });
    await waitFor(() =>
      expect(screen.getByTestId("review-request-changes")).toBeEnabled(),
    );
    first.unmount();

    openDetail(ports);
    expect(await openForm()).toHaveValue("写到一半");
    await waitFor(() =>
      expect(screen.getByTestId("submit-fixer")).toHaveTextContent(
        SAMPLE_REVIEWER_AGENT.name,
      ),
    );
    expect(screen.getByTestId("review-request-changes")).toBeEnabled();
  });

  it("Given 宿主没有提供存储 When 离开再回来 Then 本次运行内仍在", async () => {
    const ports = createMockPorts();
    const first = openDetail(ports);
    fireEvent.change(await openForm(), { target: { value: "只在内存" } });
    first.unmount();
    openDetail(ports);
    expect(await openForm()).toHaveValue("只在内存");
  });

  it("Given 两条审阅 When 只在其中一条写了意见 Then 另一条是空的，切回来仍在", async () => {
    const ports = createMockPorts({
      get: vi.fn((id: string) =>
        Promise.resolve(makeDetail({ id, title: id, origin: { kind: "me" } })),
      ),
      ...hostStore().ports,
    });
    const page = (id: string) => (
      <ReviewDetailPage
        id={id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={renderThreads}
        initialTab="files"
      />
    );
    const { rerender } = renderWithI18n(page("rev-1"));
    fireEvent.change(await openForm(), { target: { value: "给第一条" } });
    rerender(page("rev-2"));
    await screen.findByText("rev-2");
    expect(await openForm()).toHaveValue("");
    rerender(page("rev-1"));
    await screen.findByText("rev-1");
    expect(await openForm()).toHaveValue("给第一条");
  });

  it("Given 提交失败 When 离开再回来 Then 还在；When 再提交成功 Then 清掉", async () => {
    const store = hostStore();
    const submit = vi
      .fn()
      .mockRejectedValueOnce(new Error("submit failed"))
      .mockResolvedValueOnce(undefined);
    const ports = createMockPorts({ submit, ...store.ports });

    const first = openDetail(ports);
    fireEvent.change(await openForm(), { target: { value: "看起来不错" } });
    fireEvent.click(screen.getByTestId("review-approve"));
    await screen.findByText("submit failed");
    first.unmount();

    const second = openDetail(ports);
    expect(await openForm()).toHaveValue("看起来不错");
    fireEvent.click(screen.getByTestId("review-approve"));
    await waitFor(() =>
      expect(screen.queryByTestId("submit-form")).not.toBeInTheDocument(),
    );
    second.unmount();
    expect(store.map.size).toBe(0);
  });

  it("Given 评论还在路上就离开 When 发送成功 Then 回来时不会再看到已经发出的内容", async () => {
    const store = hostStore();
    let done: () => void = () => {};
    const comment = vi.fn(
      () => new Promise<void>((resolve) => (done = resolve)),
    );
    const ports = createMockPorts({ comment, ...store.ports });
    const first = openDetail(ports);
    fireEvent.change(await openForm(), { target: { value: "已经发出" } });
    fireEvent.click(screen.getByTestId("review-comment"));
    first.unmount();
    await act(async () => done());
    expect(store.map.size).toBe(0);
  });

  it("Given 存下的附件里混有没传完的 When 恢复 Then 只留传好的，不会卡住提交", async () => {
    const store = hostStore();
    function Probe({ ports }: { ports: ReviewPorts }) {
      const drafts = useReviewInputDrafts(ports, "rev-sync-1");
      return (
        <button
          type="button"
          data-testid="write"
          onClick={() =>
            drafts.write("submit", "form", {
              text: "带图",
              attachments: [
                ATTACHMENT,
                {
                  ...ATTACHMENT,
                  id: "tmp",
                  name: "half.png",
                  unavailable: { reason: "uploading", progress: 30 },
                },
              ],
            })
          }
        />
      );
    }
    const ports = createMockPorts(store.ports);
    const probe = renderWithI18n(<Probe ports={ports} />);
    fireEvent.click(screen.getByTestId("write"));
    probe.unmount();

    openDetail(ports);
    expect(await openForm()).toHaveValue("带图");
    expect(screen.getByText("shot.png")).toBeInTheDocument();
    expect(screen.queryByText("half.png")).not.toBeInTheDocument();
    expect(screen.getByTestId("review-comment")).toBeEnabled();
  });

  it("Given 回复写到一半 When 离开再回来 Then 回复框开着且文字还在；发出后清掉", async () => {
    const store = hostStore();
    const ports = createMockPorts(store.ports);
    const first = openDetail(ports);
    fireEvent.click(await screen.findByTestId("thread-reply-open"));
    fireEvent.change(screen.getByTestId("thread-reply-input"), {
      target: { value: "回到一半" },
    });
    first.unmount();

    openDetail(ports);
    expect(await screen.findByTestId("thread-reply-input")).toHaveValue(
      "回到一半",
    );
    fireEvent.click(screen.getByTestId("thread-reply-send"));
    await screen.findByTestId("thread-reply-open");
    expect(store.map.size).toBe(0);
  });

  describe("行评论", () => {
    const review = makeDetail({ threads: [] });

    it("Given 行评论写到一半 When 文件页卸载再打开 Then 编辑框在原来的行上开着；取消后不再出现", async () => {
      const store = hostStore();
      const ports = createMockPorts(store.ports);
      const first = renderWithI18n(
        <FilesHarness review={review} ports={ports} />,
      );
      fireEvent.click(await screen.findByTestId("add-line-src/alpha.ts"));
      fireEvent.change(await screen.findByTestId("comment-editor-input"), {
        target: { value: "这里漏了判空" },
      });
      first.unmount();

      const second = renderWithI18n(
        <FilesHarness review={review} ports={ports} />,
      );
      expect(await screen.findByTestId("comment-editor-input")).toHaveValue(
        "这里漏了判空",
      );
      expect(screen.getByTestId("editor-slot")).toHaveAttribute(
        "data-line",
        "2",
      );
      fireEvent.click(screen.getByText("取消"));
      second.unmount();
      expect(store.map.size).toBe(0);
    });

    it("Given 行评论加进草稿成功 When 再打开 Then 不留残余", async () => {
      const store = hostStore();
      const ports = createMockPorts(store.ports);
      renderWithI18n(<FilesHarness review={review} ports={ports} />);
      fireEvent.click(await screen.findByTestId("add-line-src/alpha.ts"));
      fireEvent.change(await screen.findByTestId("comment-editor-input"), {
        target: { value: "加进草稿" },
      });
      fireEvent.click(screen.getByTestId("comment-editor-submit"));
      await waitFor(() =>
        expect(
          screen.queryByTestId("comment-editor-input"),
        ).not.toBeInTheDocument(),
      );
      expect(store.map.size).toBe(0);
    });

    it("Given 写到一半时来了新一轮 When 打开 Then 不自动开在可能已经挪位的行上，点同一行时文字仍在", async () => {
      const ports = createMockPorts(hostStore().ports);
      const first = renderWithI18n(
        <FilesHarness review={review} ports={ports} />,
      );
      fireEvent.click(await screen.findByTestId("add-line-src/alpha.ts"));
      fireEvent.change(await screen.findByTestId("comment-editor-input"), {
        target: { value: "上一轮写的" },
      });
      first.unmount();

      renderWithI18n(
        <FilesHarness review={{ ...review, round: 2 }} ports={ports} />,
      );
      const add = await screen.findByTestId("add-line-src/alpha.ts");
      expect(
        screen.queryByTestId("comment-editor-input"),
      ).not.toBeInTheDocument();
      fireEvent.click(add);
      expect(await screen.findByTestId("comment-editor-input")).toHaveValue(
        "上一轮写的",
      );
    });

    it("Given 正在改的那条草稿评论已被删掉 When 打开 Then 不恢复一个保存不了的编辑框", async () => {
      const store = hostStore();
      const draft = makeThread({
        id: "th-draft",
        path: "src/alpha.ts",
        startLine: 2,
        endLine: 2,
        draft: true,
      });
      const ports = createMockPorts(store.ports);
      store.ports.saveInputDraft("review:rev-sync-1:lines", {
        "draft:th-draft": {
          text: "改到一半",
          attachments: [],
          open: {
            path: "src/alpha.ts",
            id: "th-draft",
            startLine: 2,
            endLine: 2,
            round: 1,
            range: "all",
            at: 1,
          },
        },
      });
      const withDraft = renderWithI18n(
        <FilesHarness review={{ ...review, threads: [draft] }} ports={ports} />,
      );
      expect(await screen.findByTestId("comment-editor-input")).toHaveValue(
        "改到一半",
      );
      withDraft.unmount();

      renderWithI18n(<FilesHarness review={review} ports={ports} />);
      await screen.findByTestId("add-line-src/alpha.ts");
      expect(
        screen.queryByTestId("comment-editor-input"),
      ).not.toBeInTheDocument();
    });
  });

  it("Given 对交付物的评论写到一半 When 离开再回来 Then 编辑框开着且文字还在", async () => {
    const store = hostStore();
    const ports = createMockPorts(store.ports);
    const review = makeDetail({ threads: [] });
    const deliverables = {
      ok: true,
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: "del-1",
          name: "report.zip",
          size: 100,
          mime: "application/zip",
          kind: "file",
          status: "added",
        },
      ],
    } as unknown as DeliverablesResult;
    const first = renderWithI18n(
      <FilesHarness
        review={review}
        ports={ports}
        deliverables={deliverables}
      />,
    );
    fireEvent.click(await screen.findByTestId("deliverable-file-comment-btn"));
    fireEvent.change(await screen.findByTestId("comment-editor-input"), {
      target: { value: "压缩包缺文件" },
    });
    first.unmount();

    renderWithI18n(
      <FilesHarness
        review={review}
        ports={ports}
        deliverables={deliverables}
      />,
    );
    expect(await screen.findByTestId("comment-editor-input")).toHaveValue(
      "压缩包缺文件",
    );
  });
});
