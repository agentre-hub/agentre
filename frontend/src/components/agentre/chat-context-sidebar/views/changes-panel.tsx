import * as React from "react";
import { GitPullRequest } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import {
  Button,
  ChangesPanel as SharedChangesPanel,
  NewReviewDialog,
} from "@agentre-hub/agentre-ui";

import {
  ReviewSourceOfSession,
  ReviewsOfConversation,
} from "../../../../../wailsjs/go/app/App";
import { getDesktopReviewPorts } from "../../reviews/review-ports-desktop";
import { useChatSidebarStore } from "@/stores/chat-sidebar-store";
import { useSessionRootArg } from "@/stores/session-root-store";

import { useDesktopFileActions } from "./desktop-workspace-port";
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
  const view = useChatSidebarStore((s) => s.changesView);
  const setView = useChatSidebarStore((s) => s.setChangesView);
  const root = useSessionRootArg(sessionId);
  const fileActions = useDesktopFileActions(sessionId, cwd, remote);

  return (
    <SharedChangesPanel
      sourceKey={String(sessionId)}
      cwd={cwd}
      root={root}
      state={git}
      onRetry={onRetry}
      gitAvailable={gitAvailable}
      view={view}
      onViewChange={setView}
      fileActions={fileActions}
      titleBarExtra={
        <StartReviewButton
          sessionId={sessionId}
          projectId={projectId}
          gitAvailable={gitAvailable}
          branch={branch}
          onOpenReview={onOpenReview}
          onOpenSideReview={onOpenSideReview}
        />
      }
    />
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
        const openExisting = (existing ?? []).find(
          (r) =>
            OPEN_REVIEW_STATUSES.has(r.status) &&
            currentBranch !== "" &&
            r.sourceBranch === currentBranch,
        );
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
