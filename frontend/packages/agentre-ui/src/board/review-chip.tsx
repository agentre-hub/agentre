import { MessageSquare } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { StatusIcon } from "../review/bits";
import type { ReviewSummary } from "../review/types";

/**
 * 卡片上那颗「审阅」小签（规格 2026-12-10「看板」）。
 *
 * 文案、图标与状态色**一律从 `src/review` 借**（`StatusIcon` 就是列表 / 详情页头上
 * 那一枚）：同一句话、同一个颜色在两处各写一份，迟早说出两个样子。
 *
 * 小签是卡体按钮的**兄弟**而不是子节点 —— 按钮套按钮既不合法，读屏也会把
 * 「打开审阅」念成卡片名字的一部分。所以它绝对定位压在元信息行右端，点它既不
 * 打开卡片、也不开始拖动。
 */

/** 结束了的审阅：合并 / 关闭之后不会再变，卡片上就只剩一个历史记号。 */
function isFinished(review: ReviewSummary): boolean {
  return review.status === "merged" || review.status === "closed";
}

/**
 * 一个任务挂了几条审阅时，卡片只画一条：**没结束的里最新的那条**，都结束了就画
 * 最新的。一个任务只该有一条在跑的审阅，但同步 / 迁移之后出现两条时，画「已关闭」
 * 那条等于把手上正在改的那条藏起来。
 */
export function pickCardReview(
  reviews: ReviewSummary[] | undefined,
): ReviewSummary | undefined {
  if (!reviews || reviews.length === 0) return undefined;
  let open: ReviewSummary | undefined;
  let latest: ReviewSummary | undefined;
  for (const review of reviews) {
    if (!isFinished(review) && (!open || review.updatedAt > open.updatedAt)) {
      open = review;
    }
    if (!latest || review.updatedAt > latest.updatedAt) latest = review;
  }
  return open ?? latest;
}

export interface BoardCardReviewChipProps {
  review: ReviewSummary;
  onOpen: () => void;
  className?: string;
}

export function BoardCardReviewChip({
  review,
  onOpen,
  className,
}: BoardCardReviewChipProps) {
  const { t } = useUiTranslation();
  const showCount = review.unresolved > 0 && !isFinished(review);

  return (
    <button
      type="button"
      data-testid="board-card-review"
      data-review-id={review.id}
      data-status={review.status}
      title={t("board.reviewChip", { title: review.title })}
      // 卡片的拖动监听挂在卡体按钮上；小签虽是它的兄弟，仍然显式挡住指针事件，
      // 免得日后把监听上移一层时点小签就拖起卡片。
      onPointerDown={(event) => event.stopPropagation()}
      onClick={(event) => {
        event.stopPropagation();
        onOpen();
      }}
      className={cn(
        "absolute right-3 bottom-2.5 inline-flex max-w-[9.5rem] cursor-pointer items-center gap-1 rounded-sm px-1.5 py-px",
        "bg-field-fill text-2xs leading-4 font-medium transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
        className,
      )}
    >
      <StatusIcon status={review.status} className="size-3" />
      <span className="truncate">
        {t(`review.status.${review.status}`)} ·{" "}
        {t("review.round", { n: review.round })}
      </span>
      {showCount ? (
        <>
          <span aria-hidden="true">·</span>
          <span
            data-testid="board-card-review-count"
            aria-label={t("review.unresolved", { count: review.unresolved })}
            className="inline-flex shrink-0 items-center gap-0.5 text-muted-foreground"
          >
            <MessageSquare className="size-3" aria-hidden="true" />
            {review.unresolved}
          </span>
        </>
      ) : null}
    </button>
  );
}
