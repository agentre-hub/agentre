import * as React from "react";

import { OutlineView } from "../views/outline-view";
import { useChatContextData } from "./context";

/** 「大纲」工具窗：按轮列出用户消息，点击跳到那一轮，高亮跟随转录。 */
export function OutlineToolWindow() {
  const { outline, activeOutlineId, onJumpToMessage } = useChatContextData();
  const scrollRef = React.useRef<HTMLDivElement>(null);

  // 高亮行变化时把它推到滚动区域底部，让大纲的进度跟随转录。
  React.useEffect(() => {
    if (activeOutlineId == null) return;
    const row = scrollRef.current?.querySelector<HTMLElement>(
      `[data-outline-message-id="${activeOutlineId}"]`,
    );
    if (row) row.scrollIntoView({ block: "end", inline: "nearest" });
  }, [activeOutlineId]);

  return (
    <div ref={scrollRef} className="min-h-0 flex-1 overflow-auto">
      <OutlineView
        items={outline}
        activeMessageId={activeOutlineId}
        onSelect={onJumpToMessage}
      />
    </div>
  );
}
