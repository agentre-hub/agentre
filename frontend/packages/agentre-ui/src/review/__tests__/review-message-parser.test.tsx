import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ChatReviewMessage } from "../chat-review-messages";
import { parseReviewMessage } from "../review-message-parser";
import {
  TranscriptRenderContext,
  TranscriptRowView,
  type TranscriptRenderContextValue,
  type TranscriptRowViewProps,
} from "../../transcript/transcript-row-view";
import { renderWithI18n } from "../__testing__/test-helpers";

// 与 pkg/syncwire/review/message_test.go 生成结果完全一致的真实模板样例。
const FIXTURES = {
  changes: [
    "审阅 9REV0001（交付审阅 v2，第 2 轮）需要修改。",
    "",
    "整体意见：",
    "````",
    "请处理以下意见",
    "```",
    "不要逃出围栏",
    "```",
    "````",
    "",
    "处理方式：",
    "- 查看审阅详情：agrctl get review 9REV0001 [--unresolved]",
  ].join("\n"),
  changesNoRound: "审阅 9REV0001（交付审阅）需要修改。\n\n处理方式：",
  commentReply: [
    "审阅 9REV0001（Feature）对话串 [00000099] 有新回复：",
    "位置：mock.png 图上 (12%, 34.5%)",
    "我：",
    "````",
    "看这个点",
    "````",
    "",
    "查看详情：agrctl get review 9REV0001",
  ].join("\n"),
  commentPlain: [
    "审阅 9REV0001（Feature）有新评论：",
    "我：",
    "```",
    "整体方向没问题",
    "```",
    "",
    "查看详情：agrctl get review 9REV0001",
  ].join("\n"),
  merged: [
    "审阅 9REV0001（Feature）已合并。",
    "分支：feat/x → main",
    "合并方式：squash，提交：12345678",
  ].join("\n"),
  approved: [
    "审阅 9REV0001（调研报告，第 2 轮）已通过。",
    "",
    "审阅意见：",
    "```",
    "写得很清楚",
    "```",
  ].join("\n"),
  approvedNoRound: "审阅 9REV0001（调研报告）已通过。",
  reviewerPrompt: [
    "请审阅 9REV0001（Feature，第 1 轮）。",
    "分支：feat/x → main",
    "",
    "查看内容：",
    "- git diff base1...head1",
  ].join("\n"),
  nextRoundPrompt: [
    "审阅 9REV0001（Feature）已交付第 3 轮，请继续审阅。",
    "",
    "本轮交付说明：",
    "```",
    "已按意见修改",
    "```",
  ].join("\n"),
  mentionWithThread: [
    "我 在审阅 9REV0001（Feature，第 2 轮）中提到了你，请你参与审阅：",
    "对话串 [00000077] auth.go:20-25",
    "我：",
    "````",
    "请帮忙看安全边界",
    "````",
  ].join("\n"),
  mentionPlain: [
    "Coder 在审阅 9REV0001（Feature）中提到了你，请你参与审阅：",
    "Coder：",
    "```",
    "帮忙看一下整体设计",
    "```",
  ].join("\n"),
  resumeReview: [
    "请继续完成审阅 9REV0001（Feature，第 2 轮）。",
    "- 查看审阅：agrctl get review 9REV0001 [--unresolved]",
  ].join("\n"),
  resumeFix: [
    "请继续处理审阅 9REV0001（Feature，第 2 轮）的修改意见。",
    "- 查看未解决意见：agrctl get review 9REV0001 --unresolved",
  ].join("\n"),
  arrange: [
    "请把当前工作整理并提交为一份审阅：",
    "1. 如有代码改动，请先在当前分支完成 git 提交。",
    "2. 使用以下命令发起审阅：",
  ].join("\n"),
};

describe("parseReviewMessage", () => {
  it("Given all pkg/syncwire/review templates When parsed Then extracts kind, shortId, title, round, and threadShortId", () => {
    expect(parseReviewMessage(FIXTURES.changes)).toMatchObject({
      kind: "changes",
      reviewShortId: "9REV0001",
      title: "交付审阅 v2",
      round: 2,
    });
    expect(parseReviewMessage(FIXTURES.changesNoRound)).toMatchObject({
      kind: "changes",
      reviewShortId: "9REV0001",
      title: "交付审阅",
      round: undefined,
    });
    expect(parseReviewMessage(FIXTURES.commentReply)).toMatchObject({
      kind: "commentReply",
      reviewShortId: "9REV0001",
      title: "Feature",
      threadShortId: "00000099",
    });
    const commentPlain = parseReviewMessage(FIXTURES.commentPlain);
    expect(commentPlain).toMatchObject({
      kind: "comment",
      reviewShortId: "9REV0001",
      title: "Feature",
    });
    expect(commentPlain?.threadShortId).toBeUndefined();
    expect(parseReviewMessage(FIXTURES.merged)).toMatchObject({
      kind: "merged",
      reviewShortId: "9REV0001",
      title: "Feature",
    });
    expect(parseReviewMessage(FIXTURES.approved)).toMatchObject({
      kind: "approved",
      reviewShortId: "9REV0001",
      title: "调研报告",
      round: 2,
    });
    expect(parseReviewMessage(FIXTURES.approvedNoRound)).toMatchObject({
      kind: "approved",
      reviewShortId: "9REV0001",
      title: "调研报告",
      round: undefined,
    });
    expect(parseReviewMessage(FIXTURES.reviewerPrompt)).toMatchObject({
      kind: "reviewerPrompt",
      reviewShortId: "9REV0001",
      title: "Feature",
      round: 1,
    });
    expect(parseReviewMessage(FIXTURES.nextRoundPrompt)).toMatchObject({
      kind: "nextRound",
      reviewShortId: "9REV0001",
      title: "Feature",
      round: 3,
    });
    expect(parseReviewMessage(FIXTURES.mentionWithThread)).toMatchObject({
      kind: "mention",
      reviewShortId: "9REV0001",
      title: "Feature",
      round: 2,
      threadShortId: "00000077",
      actor: "我",
    });
    expect(parseReviewMessage(FIXTURES.mentionPlain)).toMatchObject({
      kind: "mention",
      reviewShortId: "9REV0001",
      title: "Feature",
      round: undefined,
      threadShortId: undefined,
      actor: "Coder",
    });
    expect(parseReviewMessage(FIXTURES.resumeReview)).toMatchObject({
      kind: "resumeReview",
      reviewShortId: "9REV0001",
      title: "Feature",
      round: 2,
    });
    expect(parseReviewMessage(FIXTURES.resumeFix)).toMatchObject({
      kind: "resumeFix",
      reviewShortId: "9REV0001",
      title: "Feature",
      round: 2,
    });
  });

  it("Given title containing parentheses When parsed Then preserves full title", () => {
    const msg = "审阅 9REV0001（修复 auth（OAuth2）重试，第 4 轮）需要修改。";
    expect(parseReviewMessage(msg)).toMatchObject({
      kind: "changes",
      reviewShortId: "9REV0001",
      title: "修复 auth（OAuth2）重试",
      round: 4,
    });
  });

  it("Given non-review text or arrange prompt without shortId When parsed Then returns null", () => {
    expect(parseReviewMessage("")).toBeNull();
    expect(parseReviewMessage("你好，帮我看下这个问题")).toBeNull();
    expect(parseReviewMessage(FIXTURES.arrange)).toBeNull();
  });
});

describe("ChatReviewMessage", () => {
  it("Given a review message text When rendered Then shows compact card, invokes onOpenReview on click, and toggles raw text", () => {
    const onOpenReview = vi.fn();
    renderWithI18n(
      <ChatReviewMessage
        text={FIXTURES.commentReply}
        onOpenReview={onOpenReview}
      />,
    );

    const refBtn = screen.getByTestId("chat-review-ref");
    expect(refBtn).toHaveTextContent("9REV0001");
    expect(screen.queryByTestId("chat-review-raw")).toBeNull();

    fireEvent.click(refBtn);
    expect(onOpenReview).toHaveBeenCalledWith(
      expect.objectContaining({
        kind: "commentReply",
        reviewShortId: "9REV0001",
        threadShortId: "00000099",
      }),
    );

    // 展开原文
    fireEvent.click(screen.getByTestId("chat-review-toggle-raw"));
    expect(screen.getByTestId("chat-review-raw")).toHaveTextContent(
      "查看详情：agrctl get review 9REV0001",
    );

    // 收起原文
    fireEvent.click(screen.getByTestId("chat-review-toggle-raw"));
    expect(screen.queryByTestId("chat-review-raw")).toBeNull();
  });

  it("Given a user transcript row containing a review message When rendered via TranscriptRowView Then renders ChatReviewMessage and forwards click to ctx.onOpenReviewMessage", () => {
    const onOpenReviewMessage = vi.fn();
    const ctx: TranscriptRenderContextValue = {
      agentName: "Dev",
      agentAvatar: <span />,
      sessionId: 1,
      onOpenReviewMessage,
    };
    const row: TranscriptRowViewProps["row"] = {
      key: "msg-1:0",
      messageId: 1,
      isFirstOfMessage: true,
      isLastOfMessage: true,
      autonomous: false,
      message: {
        id: 1,
        sessionId: 1,
        role: "user",
        blocks: [{ type: "text", text: FIXTURES.commentReply }],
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
        createtime: 1700000000000,
      },
      item: {
        type: "text",
        text: FIXTURES.commentReply,
        streaming: false,
        uiStateKey: "msg-1:0",
      },
    };
    renderWithI18n(
      <TranscriptRenderContext.Provider value={ctx}>
        <TranscriptRowView
          row={row}
          liveTail=""
          liveBlocks={undefined}
          liveRetry={null}
          showIndicator={false}
          compacting={false}
          reconnecting={false}
          fallbackModel=""
        />
      </TranscriptRenderContext.Provider>,
    );

    const refBtn = screen.getByTestId("chat-review-ref");
    fireEvent.click(refBtn);
    expect(onOpenReviewMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        kind: "commentReply",
        reviewShortId: "9REV0001",
        threadShortId: "00000099",
      }),
    );
  });
});
