import * as React from "react";

import { OutlinePanel, type OutlineSource } from "@agentre-hub/agentre-ui";

import { useChatContextData } from "./context";

/** 「大纲」工具窗：按轮列出用户消息，点击跳到那一轮，高亮跟随转录。 */
export function OutlineToolWindow() {
  const { outline, activeOutlineId, onJumpToMessage } = useChatContextData();

  const source = React.useMemo<OutlineSource>(
    () => ({
      items: outline.map((it) => ({
        ...it,
        messageId: String(it.messageId),
      })),
      activeMessageId: activeOutlineId != null ? String(activeOutlineId) : null,
      onSelect: (id) => onJumpToMessage(Number(id)),
    }),
    [outline, activeOutlineId, onJumpToMessage],
  );

  return <OutlinePanel source={source} />;
}
