import { useTranslation } from "react-i18next";

import { splitErrorDetail } from "@/lib/error-detail";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { ChatPanelNoticeAlert } from "./notice-alert";

/** 别处发起、没能开跑、什么都没保存的一轮：那条消息与原因。只在内存里（见 UnsavedTurn），
 *  所以哪个视图打开都看得到，页面重新加载或新的一轮开始之后就没有了。 */
function UnsavedTurnNotice({ sessionId }: { sessionId: number }) {
  const { t } = useTranslation();
  const turn = useSessionStatusStore(
    (s) => s.statuses.get(sessionId)?.unsavedTurn ?? null,
  );
  const clear = useSessionStatusStore((s) => s.clearUnsavedTurn);
  if (!turn) return null;
  const { msg, detail } = splitErrorDetail(turn.error);
  const images =
    turn.imageCount > 0
      ? t("chatPanel.unsavedTurn.images", { count: turn.imageCount })
      : "";
  return (
    <ChatPanelNoticeAlert
      notice={{
        kind: "error",
        text: t("chatPanel.unsavedTurn.text", { msg }),
        detail,
        quote: [turn.text, images].filter(Boolean).join("\n"),
      }}
      onDismiss={() => clear(sessionId)}
    />
  );
}

export { UnsavedTurnNotice };
