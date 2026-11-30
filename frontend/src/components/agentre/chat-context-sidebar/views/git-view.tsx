import * as React from "react";
import { useTranslation } from "react-i18next";

import { Button } from "@agentre-hub/agentre-ui";

import type { ChangesView } from "@/stores/chat-sidebar-store";

import { deriveGitRows, deriveGitTree } from "../git-rows";

import { ChangeRowView } from "./change-row";
import { ChangeTreeRows } from "./change-tree-rows";
import { PanelNotice, PanelSkeleton } from "./panel-feedback";
import { SidebarList } from "./sidebar-list";
import type { GitChangesState } from "./use-git-changes";

type Props = {
  /** 会话 id：预览选中按会话存储。 */
  sessionId: number;
  /** 会话工作目录，行的路径解析与本机操作按它算。 */
  cwd: string;
  remote: boolean;
  view: ChangesView;
  state: GitChangesState;
  onRetry: () => void;
};

/**
 * GitView 是「变更」的内容区：工作区相对 HEAD 的变动（含未跟踪文件），按 view
 * 显示成目录树或扁平列表。两种视图是同一份行、同一套加载 / 失败 / 干净 / 截断反馈。
 *
 * 取数在 useGitChanges 里，这里只负责把状态渲染成行与各种反馈态。「没有工作
 * 目录」与「不是 git 仓库」两种情形由 ChangesPanel 在更外层收掉，所以这里没有
 * 它们的空态。
 */
export function GitView({
  sessionId,
  cwd,
  remote,
  view,
  state,
  onRetry,
}: Props) {
  const { t } = useTranslation();

  const changes = state.status === "loaded" ? state.view.changes : null;
  const rows = React.useMemo(() => deriveGitRows(changes), [changes]);
  const tree = React.useMemo(() => deriveGitTree(rows), [rows]);

  // 默认全部展开，所以只记被收起的：重取数后新出现的目录自然是展开的。放在这里
  // 而不是树里，轮次结束重取数的加载态、切到列表再切回来都不会丢；换会话或换工作
  // 根时由 ChangesPanel 的 key 清空。
  const [collapsed, setCollapsed] = React.useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const toggleDir = (key: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (!next.delete(key)) next.add(key);
      return next;
    });

  if (state.status === "loading") {
    return <PanelSkeleton label={t("chatContext.git.loading")} />;
  }

  if (state.status === "error") {
    return (
      <div className="px-3 py-6 text-center text-xs leading-relaxed text-muted-foreground">
        <p>{state.message || t("chatContext.git.readFailed")}</p>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="mt-2.5 h-7 text-2xs"
          onClick={onRetry}
        >
          {t("chatContext.git.retry")}
        </Button>
      </div>
    );
  }

  if (rows.length === 0) {
    return <PanelNotice text={t("chatContext.git.cleanUncommitted")} />;
  }

  return (
    <SidebarList
      variant={view}
      label={t("chatContext.git.listAria")}
      className="flex flex-col gap-0.5 px-2 py-2.5"
    >
      {view === "tree" ? (
        <ChangeTreeRows
          sessionId={sessionId}
          cwd={cwd}
          remote={remote}
          level={tree}
          collapsed={collapsed}
          onToggle={toggleDir}
        />
      ) : (
        rows.map((row) => (
          <ChangeRowView
            key={row.path}
            sessionId={sessionId}
            cwd={cwd}
            remote={remote}
            row={row}
          />
        ))
      )}
      {state.view.truncated ? (
        <div className="py-1.5 pr-2.5 pl-2 text-2xs text-muted-foreground">
          {t("chatContext.git.truncated", { limit: rows.length })}
        </div>
      ) : null}
    </SidebarList>
  );
}
