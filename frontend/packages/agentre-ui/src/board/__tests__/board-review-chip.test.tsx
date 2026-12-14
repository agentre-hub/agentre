import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  SAMPLE_AGENT,
  SAMPLE_REVIEWER_AGENT,
  makeSummary,
  renderWithI18n,
} from "../../review/__testing__/test-helpers";
import { BoardCard } from "../board-card";
import type { BoardCardDragBinding, BoardCardView, BoardPorts } from "../types";

/**
 * 看板卡片上的审阅胶囊（规格 2026-12-10「看板」）：一个任务关联了审阅时，卡片右下角
 * 多一枚「状态 · 第 N 轮」的小签，有未解决对话串时再加数量；点它打开审阅，而不是
 * 打开卡片。
 *
 * 状态文案、图标与颜色都从 `src/review` 借，这里钉住的是**卡片这一侧**的行为：挑哪一条
 * 审阅、数量什么时候不画、点下去谁收到事件。
 */

const NOW = Date.UTC(2026, 11, 10, 12, 0, 0);

function card(over: Partial<BoardCardView> = {}): BoardCardView {
  return { id: 7, stage: "todo", title: "把审阅接进看板", ...over };
}

function ports(over: Partial<BoardPorts> = {}): BoardPorts {
  return {
    onMove: vi.fn(),
    onEdit: vi.fn(),
    onDelete: vi.fn(),
    onOpenReview: vi.fn(),
    ...over,
  };
}

function renderCard(
  view: BoardCardView,
  p: BoardPorts = ports(),
  drag?: BoardCardDragBinding,
) {
  return renderWithI18n(
    <BoardCard card={view} ports={p} nowMs={NOW} drag={drag} />,
  );
}

describe("看板卡片上的审阅胶囊", () => {
  it("Given a task with one open review, When the card renders, Then the chip reads 状态 · 第 N 轮 and carries the unresolved count", () => {
    renderCard(
      card({
        reviews: [makeSummary({ status: "pending", round: 2, unresolved: 3 })],
      }),
    );

    const chip = screen.getByTestId("board-card-review");
    expect(chip.dataset.status).toBe("pending");
    expect(chip.textContent).toContain("待审 · 第 2 轮");
    expect(screen.getByTestId("board-card-review-count").textContent).toBe("3");
  });

  it.each(["merged", "closed"] as const)(
    "Given a %s review, When the chip renders, Then the round still shows but the unresolved count does not",
    (status) => {
      renderCard(
        card({
          reviews: [makeSummary({ status, round: 3, unresolved: 4 })],
        }),
      );

      const chip = screen.getByTestId("board-card-review");
      expect(chip.textContent).toContain("第 3 轮");
      expect(screen.queryByTestId("board-card-review-count")).toBeNull();
      expect(chip.textContent).not.toContain("4");
    },
  );

  it("Given no unresolved threads, When the chip renders, Then no count is drawn", () => {
    renderCard(
      card({ reviews: [makeSummary({ status: "approved", unresolved: 0 })] }),
    );

    expect(screen.queryByTestId("board-card-review-count")).toBeNull();
  });

  it("Given several reviews on one task, When the chip renders, Then it shows the open one even if a finished review is newer", () => {
    const open = makeSummary({
      id: "rev-open",
      status: "changes",
      round: 2,
      updatedAt: NOW - 60_000,
    });
    const closed = makeSummary({
      id: "rev-closed",
      status: "closed",
      round: 5,
      updatedAt: NOW - 1_000,
    });

    renderCard(card({ reviews: [closed, open] }));

    const chip = screen.getByTestId("board-card-review");
    expect(chip.dataset.reviewId).toBe("rev-open");
    expect(chip.textContent).toContain("需修改 · 第 2 轮");
  });

  it("Given only finished reviews, When the chip renders, Then it shows the latest of them", () => {
    const older = makeSummary({
      id: "rev-older",
      status: "merged",
      updatedAt: NOW - 120_000,
    });
    const newer = makeSummary({
      id: "rev-newer",
      status: "closed",
      updatedAt: NOW - 1_000,
    });

    renderCard(card({ reviews: [older, newer] }));

    expect(screen.getByTestId("board-card-review").dataset.reviewId).toBe(
      "rev-newer",
    );
  });

  it("Given a chip, When it is clicked, Then the review opens and the card neither opens nor starts dragging", () => {
    const onPointerDown = vi.fn();
    const p = ports();
    renderCard(card({ reviews: [makeSummary({ id: "rev-9" })] }), p, {
      listeners: { onPointerDown },
    });

    const chip = screen.getByTestId("board-card-review");
    fireEvent.pointerDown(chip);
    fireEvent.click(chip);

    expect(p.onOpenReview).toHaveBeenCalledExactlyOnceWith("rev-9");
    expect(p.onEdit).not.toHaveBeenCalled();
    expect(onPointerDown).not.toHaveBeenCalled();
  });

  it("Given a task without reviews, When the card renders, Then there is no chip", () => {
    renderCard(card());

    expect(screen.queryByTestId("board-card-review")).toBeNull();
  });

  it("Given a host that cannot open reviews, When the card has one, Then no chip is drawn", () => {
    renderCard(
      card({ reviews: [makeSummary()] }),
      ports({ onOpenReview: undefined }),
    );

    expect(screen.queryByTestId("board-card-review")).toBeNull();
  });

  it("Given a review without code and with multiple reviewers, When the card renders, Then chip shows status, round and unresolved count normally", () => {
    const noCodeMultiReviewer = makeSummary({
      id: "rev-nocode",
      title: "Architecture doc",
      code: undefined,
      host: undefined,
      status: "changes",
      round: 2,
      unresolved: 1,
      reviewers: [{ kind: "me" }, SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT],
    });
    const p = ports();
    renderCard(card({ reviews: [noCodeMultiReviewer] }), p);

    const chip = screen.getByTestId("board-card-review");
    expect(chip.dataset.reviewId).toBe("rev-nocode");
    expect(chip).toHaveTextContent("需修改 · 第 2 轮");
    expect(screen.getByTestId("board-card-review-count").textContent).toBe("1");
    fireEvent.click(chip);
    expect(p.onOpenReview).toHaveBeenCalledExactlyOnceWith("rev-nocode");
  });
});
