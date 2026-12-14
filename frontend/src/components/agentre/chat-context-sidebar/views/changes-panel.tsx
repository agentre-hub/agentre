import * as React from "react";
import { FolderTree, GitPullRequest, List } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import {
  Button,
  NewReviewDialog,
  SegmentedControl,
  SegmentedControlItem,
} from "@agentre-hub/agentre-ui";

import {
  ReviewSourceOfSession,
  ReviewsOfConversation,
} from "../../../../../wailsjs/go/app/App";
import { getDesktopReviewPorts } from "../../reviews/review-ports-desktop";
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
  projectId?: number;
  branch?: string;
  onOpenReview?: (id: string) => void;
  /** 本会话已有未结束审阅时优先在对话侧边「审阅」工具窗打开。 */
  onOpenSideReview?: (id: string) => void;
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
  projectId,
  branch,
  onOpenReview,
  onOpenSideReview,
  gitAvailable,
  git,
  onRetry,
}: Props) {
  const { t } = useTranslation();
  const view = useChatSidebarStore((s) => s.changesView);
  return (
    <>
      <ToolWindowTitleBarSlot>
        <div className="ml-auto flex shrink-0 items-center gap-1">
          <StartReviewButton
            sessionId={sessionId}
            projectId={projectId}
            gitAvailable={gitAvailable}
            branch={branch}
            onOpenReview={onOpenReview}
            onOpenSideReview={onOpenSideReview}
          />
          {gitAvailable ? <ViewSwitch view={view} /> : null}
        </div>
      </ToolWindowTitleBarSlot>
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

const OPEN_REVIEW_STATUSES = new Set(["pending", "changes", "approved"]);

export type StartReviewButtonProps = {
  sessionId: number;
  projectId?: number;
  gitAvailable: boolean;
  branch?: string;
  onOpenReview?: (id: string) => void;
  onOpenSideReview?: (id: string) => void;
};

/** 「变更」工具窗标题栏的「发起审阅」按钮：没挂项目或不是 git 仓库时禁用并提示原因；
 * 本会话已有未结束审阅时直接打开侧边「审阅」工具窗，否则弹出预填好的新建审阅对话框。 */
export function StartReviewButton({
  sessionId,
  projectId,
  gitAvailable,
  branch,
  onOpenReview,
  onOpenSideReview,
}: StartReviewButtonProps) {
  const { t } = useTranslation();
  const [dialogOpen, setDialogOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [prefill, setPrefill] = React.useState<{
    projectId?: string;
    source?: string;
    taskId?: string;
    originSessionId?: string;
  }>({});
  const ports = React.useMemo(() => getDesktopReviewPorts(), []);

  const hasProject = typeof projectId === "number" && projectId > 0;
  const disabledReason = !hasProject
    ? t("chatContext.changes.reviewDisabledNoProject")
    : !gitAvailable
      ? t("chatContext.changes.reviewDisabledNotRepo")
      : undefined;

  const handleClick = React.useCallback(async () => {
    if (disabledReason || busy) return;
    setBusy(true);
    try {
      const src = await ReviewSourceOfSession(sessionId);
      const currentBranch = (branch ?? "").trim();
      if (src?.conversation) {
        const existing = await ReviewsOfConversation(src.conversation).catch(
          () => [],
        );
        const openSameBranch = (existing ?? []).find(
          (r) =>
            OPEN_REVIEW_STATUSES.has(r.status) &&
            currentBranch !== "" &&
            r.sourceBranch === currentBranch,
        );
        const openExisting =
          openSameBranch ??
          (existing ?? []).find((r) => OPEN_REVIEW_STATUSES.has(r.status));
        if (openExisting) {
          const targetId = openExisting.syncId || String(openExisting.id);
          if (onOpenSideReview) {
            onOpenSideReview(targetId);
          } else {
            onOpenReview?.(targetId);
          }
          return;
        }
      }
      setPrefill({
        projectId:
          src && src.projectId > 0
            ? String(src.projectId)
            : projectId
              ? String(projectId)
              : undefined,
        source: currentBranch || undefined,
        taskId: src && src.issueId > 0 ? String(src.issueId) : undefined,
        originSessionId: String(sessionId),
      });
      setDialogOpen(true);
    } catch (err) {
      toast.error(t("chatContext.changes.startReviewFailed"), {
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusy(false);
    }
  }, [
    branch,
    busy,
    disabledReason,
    onOpenReview,
    onOpenSideReview,
    projectId,
    sessionId,
    t,
  ]);

  const tooltip = disabledReason ?? t("chatContext.changes.startReview");

  return (
    <>
      {/* 共享 Button 在 disabled 态带 pointer-events-none，提示挂在包裹层才能悬停显示。 */}
      <span title={tooltip} className="inline-flex">
        <Button
          type="button"
          variant="ghost"
          size="sm"
          data-testid="changes-start-review"
          disabled={Boolean(disabledReason) || busy}
          className="h-6 cursor-pointer gap-1 px-1.5 text-2xs"
          onClick={() => void handleClick()}
        >
          <GitPullRequest className="size-3.5 shrink-0" aria-hidden="true" />
          <span>{t("chatContext.changes.startReview")}</span>
        </Button>
      </span>
      {dialogOpen ? (
        <NewReviewDialog
          open={dialogOpen}
          onOpenChange={setDialogOpen}
          ports={ports}
          defaultProjectId={prefill.projectId}
          defaultSource={prefill.source}
          defaultTaskId={prefill.taskId}
          originSessionId={prefill.originSessionId}
          onCreated={(id) => {
            setDialogOpen(false);
            onOpenReview?.(id);
          }}
        />
      ) : null}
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
