import { FolderTree, List } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  SegmentedControl,
  SegmentedControlItem,
} from "@agentre-hub/agentre-ui";

import {
  useChatSidebarStore,
  type ChangesView,
} from "@/stores/chat-sidebar-store";

import { ToolWindowTitleBarSlot } from "../../tool-windows/tool-window-frame";

import { GitView } from "./git-view";
import { PanelNotice } from "./panel-feedback";
import type { GitChangesState } from "./use-git-changes";

type Props = {
  sessionId: number;
  cwd: string;
  remote: boolean;
  /** 会话有一个 git 工作目录；为 false（不是 git 仓库或没有工作目录）时只给一句说明。 */
  gitAvailable: boolean;
  git: GitChangesState;
  onRetry: () => void;
};

/**
 * ChangesPanel 是「变更」工具窗的内容：工作区相对 HEAD 还没提交的文件，按目录树
 * （默认）或扁平列表显示，在标题栏切换。
 *
 * 它只读 git，不从消息里按工具名派生——AI 常用 Bash / python 写文件，按工具名认出
 * 来的清单是残缺的，与 git 并列只会给出两个对不上的数字。没有 git 工作区时也就
 * 无从列出，给一句说明而不是空白。
 */
export function ChangesPanel({
  sessionId,
  cwd,
  remote,
  gitAvailable,
  git,
  onRetry,
}: Props) {
  const { t } = useTranslation();
  const view = useChatSidebarStore((s) => s.changesView);
  return (
    <>
      {gitAvailable ? (
        <ToolWindowTitleBarSlot>
          <ViewSwitch view={view} />
        </ToolWindowTitleBarSlot>
      ) : null}
      <div className="min-h-0 flex-1 overflow-auto">
        {gitAvailable ? (
          <GitView
            // 收起状态属于这个会话的这个工作根，换了就从全部展开重新开始。
            key={`${sessionId}:${cwd}`}
            sessionId={sessionId}
            cwd={cwd}
            remote={remote}
            view={view}
            state={git}
            onRetry={onRetry}
          />
        ) : (
          <PanelNotice text={t("chatContext.changes.notARepo")} />
        )}
      </div>
    </>
  );
}

function ViewSwitch({ view }: { view: ChangesView }) {
  const { t } = useTranslation();
  const setView = useChatSidebarStore((s) => s.setChangesView);
  const items = [
    {
      value: "tree",
      icon: FolderTree,
      label: t("chatContext.changes.viewTree"),
    },
    { value: "list", icon: List, label: t("chatContext.changes.viewList") },
  ] as const;
  return (
    <SegmentedControl
      value={view}
      onValueChange={(next) => setView(next as ChangesView)}
      aria-label={t("chatContext.changes.viewLabel")}
      className="ml-auto shrink-0"
    >
      {items.map(({ value, icon: Icon, label }) => (
        <SegmentedControlItem
          key={value}
          value={value}
          aria-label={label}
          title={label}
          className="size-6 cursor-pointer p-0"
        >
          <Icon className="size-3.5" aria-hidden="true" />
        </SegmentedControlItem>
      ))}
    </SegmentedControl>
  );
}
