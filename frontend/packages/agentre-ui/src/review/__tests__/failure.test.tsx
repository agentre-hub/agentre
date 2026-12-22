import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  SAMPLE_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeSummary,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";
import { ReviewDetailPage } from "../review-detail";
import { ReviewListPage } from "../review-list";
import { ReviewSidePanel } from "../review-side-panel";
import type { ReviewPorts } from "../types";

const RAW = "rpc error: dial tcp 10.0.0.2:8443: connect: refused";

/** 正文只说事实；机器原文只在默认收起的「详情」里。 */
function expectFactWithDetail(el: HTMLElement, fact: string) {
  const box = within(el);
  expect(box.getByText(fact)).toBeVisible();
  const raw = box.getByText(RAW);
  expect(raw).not.toBeVisible();
  fireEvent.click(box.getByText("详情"));
  expect(raw.closest("details")).not.toBeNull();
}

const zh = { lng: "zh-CN" } as const;

afterEach(() => {
  vi.restoreAllMocks();
});

describe("审阅失败呈现", () => {
  it("Given 列表读取失败 When 渲染 Then 说清列表没加载出来，原文收在详情里", async () => {
    renderWithI18n(
      <ReviewListPage
        ports={createMockPorts({
          list: vi.fn().mockRejectedValue(new Error(RAW)),
        })}
        nav={createMockNav()}
      />,
      zh,
    );
    expectFactWithDetail(
      await screen.findByTestId("review-list-error"),
      "审阅列表没加载出来",
    );
  });

  it("Given 宿主能翻译错误 When 列表读取失败 Then 用宿主那句话，并把「什么失败了」交给它", async () => {
    const cause = new Error(RAW);
    const describeFailure = vi.fn<NonNullable<ReviewPorts["describeFailure"]>>(
      (_err, what) => ({ message: `${what}：网络连不上`, detail: "诊断" }),
    );
    renderWithI18n(
      <ReviewListPage
        ports={createMockPorts({
          list: vi.fn().mockRejectedValue(cause),
          describeFailure,
        })}
        nav={createMockNav()}
      />,
      zh,
    );
    expect(await screen.findByTestId("review-list-error")).toHaveTextContent(
      "审阅列表没加载出来：网络连不上",
    );
    expect(describeFailure).toHaveBeenCalledWith(cause, "审阅列表没加载出来");
  });

  it("Given 宿主说不上来 When 失败 Then 回到包自己的说法", async () => {
    renderWithI18n(
      <ReviewListPage
        ports={createMockPorts({
          list: vi.fn().mockRejectedValue(new Error(RAW)),
          describeFailure: () => undefined,
        })}
        nav={createMockNav()}
      />,
      zh,
    );
    expectFactWithDetail(
      await screen.findByTestId("review-list-error"),
      "审阅列表没加载出来",
    );
  });

  it("Given 回复与标记已解决都失败 When 操作 Then 卡片里各说各的事实", async () => {
    const thread = makeThread({ id: "th-1", resolved: false, draft: false });
    const detail = makeDetail({ threads: [thread], timeline: [] });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      reply: vi.fn().mockRejectedValue(new Error(RAW)),
      resolveThread: vi.fn().mockRejectedValue(new Error(RAW)),
    });
    renderWithI18n(
      <ReviewDetailPage id={detail.id} ports={ports} nav={createMockNav()} />,
      zh,
    );
    fireEvent.click(await screen.findByTestId("thread-resolve"));
    expectFactWithDetail(await screen.findByRole("alert"), "没能标记已解决");

    fireEvent.click(screen.getByTestId("thread-reply-open"));
    fireEvent.change(screen.getByTestId("thread-reply-input"), {
      target: { value: "好的" },
    });
    fireEvent.click(screen.getByTestId("thread-reply-send"));
    await screen.findByText("回复没发出去");
    expectFactWithDetail(screen.getByRole("alert"), "回复没发出去");
  });

  it("Given 停止 agent 失败 When 点停止 Then 状态框说没能停止", async () => {
    const detail = makeDetail({
      work: [
        { agent: SAMPLE_AGENT, role: "fix", state: "running", since: 1000 },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      stopWork: vi.fn().mockRejectedValue(new Error(RAW)),
    });
    renderWithI18n(
      <ReviewDetailPage id={detail.id} ports={ports} nav={createMockNav()} />,
      zh,
    );
    fireEvent.click(await screen.findByTestId("agent-work-stop"));
    expectFactWithDetail(
      await screen.findByTestId("review-action-error"),
      "没能停止",
    );
  });

  it("Given 侧栏里撤回排队的评论失败 When 点撤回 Then 看得到失败，而不是没反应", async () => {
    const detail = makeDetail({
      timeline: [
        {
          id: "cm-1",
          at: 1000,
          actor: { kind: "me" },
          kind: "commented",
          body: "先别改",
          queued: true,
        },
      ],
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([
        makeSummary({
          id: detail.id,
          origin: {
            kind: "session",
            sessionId: "s1",
            title: "会话",
            agent: SAMPLE_AGENT,
          },
        }),
      ]),
      get: vi.fn().mockResolvedValue(detail),
      withdraw: vi.fn().mockRejectedValue(new Error(RAW)),
    });
    renderWithI18n(
      <ReviewSidePanel
        conversation="s1"
        ports={ports}
        nav={createMockNav()}
        theme="light"
        onOpenCodeFile={vi.fn()}
      />,
      zh,
    );
    fireEvent.click(await screen.findByTestId("queued-withdraw"));
    expectFactWithDetail(
      await screen.findByTestId("review-action-error"),
      "没能撤回",
    );
  });

  it("Given 删草稿这类没有落脚处的操作失败 When 提示 Then toast 标题是事实，原文进详情", async () => {
    const toastError = vi.spyOn(toast, "error").mockReturnValue("");
    const thread = makeThread({ id: "th-d", draft: true });
    const detail = makeDetail({ threads: [thread] });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deleteDraft: vi.fn().mockRejectedValue(new Error(RAW)),
    });
    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
      zh,
    );
    fireEvent.click(await screen.findByRole("button", { name: "删除" }));
    await waitFor(() => expect(toastError).toHaveBeenCalled());
    const [title, options] = toastError.mock.calls[0];
    expect(title).toBe("评论没删掉");
    const { container } = renderWithI18n(<>{options?.description}</>, zh);
    expect(container.querySelector("details")).toHaveTextContent(RAW);
  });
});
