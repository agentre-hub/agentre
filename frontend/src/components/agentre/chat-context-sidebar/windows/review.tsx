import { ReviewSideToolWindow } from "../review-tool-window";
import { useChatContextData } from "./context";

/** 「审阅」工具窗：本会话关联审阅的窄栏概览、清单、附件与提交意见。 */
export function ReviewToolWindowEntry() {
  const d = useChatContextData();
  return (
    <ReviewSideToolWindow
      sessionId={d.sessionId}
      conversation={d.conversation}
      agentName={d.agentName}
      gitAvailable={d.gitAvailable}
      hasReview={d.hasConversationReview}
      ports={d.reviewPorts}
      focusTarget={d.reviewFocusTarget}
      onOpenReviewModule={d.onOpenReview}
    />
  );
}
