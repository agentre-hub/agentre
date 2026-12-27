import * as React from "react";

import type {
  ReviewPorts,
  ReviewSideFocusTarget,
} from "@agentre-hub/agentre-ui";

import type { SessionInfoData } from "../../tool-windows/session-info-tool-window";
import type { SessionRelations } from "../../tool-windows/use-session-relations";
import type { OutlineItem } from "../derive";
import type { GitChanges } from "../views/use-git-changes";
import type { GitState } from "../views/use-git-state";

/**
 * 各工具窗共享的会话级事实，由 ChatContextToolWindows 算一次。
 * 值是 memo 过的：流式输出期间文字 delta 不改变其中任何一项，工具窗不跟着重渲染。
 */
export type ChatContextData = {
  sessionId: number;
  /** 会话工作目录（不是当前工作根）。 */
  cwd: string;
  remote: boolean;
  cwdUnavailableReason?: string;
  projectId?: number;
  onCwdSpecified?: () => void;
  outline: OutlineItem[];
  /** 转录当前所在那一轮的用户消息 id；大纲据此高亮并跟随滚动。 */
  activeOutlineId: number | null;
  onJumpToMessage: (messageId: number) => void;
  /** 会话当前工作根的绝对路径（没有工作目录时为空串）。 */
  workRoot: string;
  /** 当前工作根的绑定实参（主根 = 空串，见 useSessionRoot）。 */
  root: string;
  /** 会话有一个 git 工作目录（「变更」才列得出东西）。 */
  gitAvailable: boolean;
  git: GitChanges;
  gitState: GitState | null;
  /** 「关联」工具窗的四组数据：图标条上的提醒圆点、标题栏数量与窗口读同一份。 */
  relations: SessionRelations;
  /** 「会话信息」工具窗的各行数据（输入框旁控件的同一份状态 + 由消息派生的轮数与累计用量）。 */
  sessionInfo: SessionInfoData;
  /** 立刻重取会话的进程与端口（网页预览的端口标签来源）；宿主没给时不重取。 */
  refreshProcesses?: () => void;
  /** 从「变更」工具窗发起或打开已有审阅时的导航回调。 */
  onOpenReview?: (id: string) => void;
  /** 打开对话侧边「审阅」工具窗并定位到指定审阅。 */
  onOpenSideReview?: (reviewId: string) => void;
  /** 当前会话跨端 UUID（用于匹配本会话审阅）。 */
  conversation: string;
  /** 当前会话 Agent 名称（用于「整理中」提示）。 */
  agentName?: string;
  /** 桌面端审阅 ports（侧边工具窗与角标共享同一份实例）。 */
  reviewPorts: ReviewPorts;
  /** 本会话是否已存在关联审阅（用于退出「整理中」态）。 */
  hasConversationReview: boolean;
  /** 外部请求侧边审阅定位的目标。 */
  reviewFocusTarget?: ReviewSideFocusTarget | null;
};

export const ChatContextDataContext =
  React.createContext<ChatContextData | null>(null);

export function useChatContextData(): ChatContextData {
  const data = React.useContext(ChatContextDataContext);
  if (data === null) {
    throw new Error(
      "chat-context tool windows must render inside ChatContextToolWindows",
    );
  }
  return data;
}
