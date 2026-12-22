import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  createMockNav,
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";
import { NewReviewDialog } from "../new-review-dialog";
import { ReviewDetailPage } from "../review-detail";
import type { ReviewDetail, ReviewPorts } from "../types";

function open(
  detail: ReviewDetail,
  over: Partial<ReviewPorts> = {},
  tab: "overview" | "files" = "overview",
) {
  const ports = createMockPorts({
    get: vi.fn().mockResolvedValue(detail),
    ...over,
  });
  renderWithI18n(
    <ReviewDetailPage
      id={detail.id}
      ports={ports}
      nav={createMockNav()}
      initialTab={tab}
    />,
    { lng: "zh-CN" },
  );
  return ports;
}

describe("「评论」把行评论草稿一起发出去", () => {
  const drafted = makeDetail({
    // 自己发起的审阅没有修改人：以前必须先选一位才能把行评论发出去。
    origin: { kind: "me" },
    threads: [makeThread({ id: "d1", draft: true })],
  });

  it("Given 只写了行评论、没选修改人，When 点评论，Then 草稿发出去，不提交结论", async () => {
    const ports = open(drafted, { commentPublishesDrafts: true });
    const btn = await screen.findByTestId("review-comment");
    expect(btn).toBeEnabled();
    expect(screen.getByTestId("review-request-changes")).toBeDisabled();
    fireEvent.click(btn);
    await waitFor(() =>
      expect(ports.comment).toHaveBeenCalledWith(drafted.id, {
        body: "",
        publishDrafts: true,
      }),
    );
    expect(ports.submit).not.toHaveBeenCalled();
  });

  it("Given 只标了要改的清单项，When 渲染，Then 评论也能点", async () => {
    open(
      makeDetail({
        threads: [],
        checklist: [
          { id: "c1", title: "补测试", state: "done", draftMark: "changes" },
        ],
      }),
      { commentPublishesDrafts: true },
    );
    expect(await screen.findByTestId("review-comment")).toBeEnabled();
  });

  it("Given 宿主没说支持，When 只有行评论草稿，Then 评论照旧不能点；写了字时也不带新字段", async () => {
    const ports = open(drafted);
    const btn = await screen.findByTestId("review-comment");
    expect(btn).toBeDisabled();
    fireEvent.change(screen.getByTestId("review-summary"), {
      target: { value: "整体还行" },
    });
    fireEvent.click(btn);
    await waitFor(() =>
      expect(ports.comment).toHaveBeenCalledWith(drafted.id, {
        body: "整体还行",
      }),
    );
  });
});

describe("合并前的就地确认", () => {
  const approved = (over: Partial<ReviewDetail> = {}) =>
    makeDetail({ status: "approved", threads: [], ...over });

  it.each(["overview", "files"] as const)(
    "Given 没有未解决讨论也不推上游，When 在 %s 点合并，Then 直接合并",
    async (tab) => {
      const ports = open(approved(), {}, tab);
      fireEvent.click(await screen.findByTestId("review-merge"));
      await waitFor(() => expect(ports.merge).toHaveBeenCalledTimes(1));
      expect(screen.queryByTestId("merge-confirm")).not.toBeInTheDocument();
    },
  );

  it("Given 会推送到上游，When 点合并，Then 先问一句并写明合到哪、推到哪；取消不合并，确认才合并", async () => {
    const ports = open(
      approved({ mergePushTarget: "https://github.com/org/repo.git" }),
    );
    fireEvent.click(await screen.findByTestId("review-merge"));
    let confirm = await screen.findByTestId("merge-confirm");
    expect(confirm).toHaveTextContent("合并到 main");
    expect(confirm).toHaveTextContent(
      "会推送到 https://github.com/org/repo.git",
    );
    expect(confirm).not.toHaveTextContent("未解决");
    expect(ports.merge).not.toHaveBeenCalled();

    fireEvent.click(within(confirm).getByTestId("merge-confirm-cancel"));
    await waitFor(() =>
      expect(screen.queryByTestId("merge-confirm")).not.toBeInTheDocument(),
    );
    expect(ports.merge).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("review-merge"));
    confirm = await screen.findByTestId("merge-confirm");
    fireEvent.click(within(confirm).getByTestId("merge-confirm-ok"));
    await waitFor(() => expect(ports.merge).toHaveBeenCalledTimes(1));
  });

  it("Given 只带了上游地址的宿主，When 点合并，Then 同样先问", async () => {
    open(approved({ upstream: { url: "https://github.com/org/repo.git" } }));
    fireEvent.click(await screen.findByTestId("review-merge"));
    expect(await screen.findByTestId("merge-confirm")).toHaveTextContent(
      "会推送到 https://github.com/org/repo.git",
    );
  });

  it("Given 还有 2 条未解决且确知不推送，When 点合并，Then 写明条数与不会推送", async () => {
    open(
      approved({
        mergePushTarget: "",
        threads: [
          makeThread({ id: "a" }),
          makeThread({ id: "b" }),
          makeThread({ id: "c", resolved: true }),
          makeThread({ id: "d", draft: true }),
        ],
      }),
    );
    fireEvent.click(await screen.findByTestId("review-merge"));
    const confirm = await screen.findByTestId("merge-confirm");
    expect(confirm).toHaveTextContent("2 条讨论未解决");
    expect(confirm).toHaveTextContent("不会推送到远端");
  });

  it("Given 不知道会不会推送，When 因未解决而确认，Then 不替它下结论", async () => {
    open(approved({ threads: [makeThread({ id: "a" })] }));
    fireEvent.click(await screen.findByTestId("review-merge"));
    const confirm = await screen.findByTestId("merge-confirm");
    expect(confirm).not.toHaveTextContent("推送");
  });
});

describe("页签、计数与状态框", () => {
  it("Given 有未解决评论，When 看页签，Then 数字带着评论图标；文件数只数附件与代码文件", async () => {
    open(
      makeDetail({ threads: [makeThread({ id: "a" })] }),
      {
        deliverables: vi.fn().mockResolvedValue({
          note: "说明",
          noteAttachments: [],
          checklist: [{ id: "c1", title: "补测试", state: "done" }],
          items: [
            {
              id: "att",
              name: "report.pdf",
              kind: "file",
              mime: "application/pdf",
              size: 10,
              status: "added",
            },
          ],
        }),
      },
      "files",
    );
    const badge = await screen.findByTestId("review-tab-files-unresolved");
    expect(badge).toHaveTextContent("1");
    expect(badge.querySelector("svg")).not.toBeNull();
    expect(await screen.findByText("2 个文件")).toBeInTheDocument();
  });

  it("Given 只有交付说明，When 打开文件页，Then 不写「0 个文件」", async () => {
    open(
      makeDetail({ code: undefined, threads: [] }),
      {
        deliverables: vi.fn().mockResolvedValue({
          note: "说明",
          noteAttachments: [],
          checklist: [],
          items: [],
        }),
      },
      "files",
    );
    await screen.findByTestId("review-files");
    expect(screen.queryByText(/个文件$/)).not.toBeInTheDocument();
  });

  it("Given 一条讨论都没有，When 看状态框，Then 不说「讨论都已解决」；有过且都解决了才说", async () => {
    open(makeDetail({ threads: [makeThread({ id: "d", draft: true })] }));
    expect(
      await screen.findByTestId("review-status-box"),
    ).not.toHaveTextContent("讨论都已解决");
  });

  it("Given 讨论都解决了，When 看状态框，Then 说「讨论都已解决」", async () => {
    open(makeDetail({ threads: [makeThread({ id: "a", resolved: true })] }));
    expect(await screen.findByTestId("review-status-box")).toHaveTextContent(
      "讨论都已解决",
    );
  });
});

it("Given 新建审阅刚打开，When 看焦点，Then 在标题输入框里", async () => {
  renderWithI18n(
    <NewReviewDialog
      open
      onOpenChange={vi.fn()}
      ports={createMockPorts()}
      onCreated={vi.fn()}
    />,
  );
  await waitFor(() =>
    expect(screen.getByTestId("new-review-title")).toHaveFocus(),
  );
});
