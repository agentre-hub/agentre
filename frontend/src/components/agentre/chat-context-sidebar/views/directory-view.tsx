import { FolderOpen } from "lucide-react";
import * as React from "react";
import { useTranslation } from "react-i18next";

import { ProjectSetLocalPath, SelectDirectory } from "@/../wailsjs/go/app/App";
import {
  Button,
  DirectoryView as SharedDirectoryView,
  Spinner,
  type DirectorySearch,
} from "@agentre-hub/agentre-ui";

import { classifyAppError, type AppError } from "@/lib/app-error";
import { useSessionStatus } from "@/stores/session-status-store";

import { FailureBody } from "../../failure-body";
import type { Change } from "../git-rows";

import {
  useDesktopFileActions,
  useDesktopWorkspacePort,
} from "./desktop-workspace-port";

export function LocalPathMissingSlot({
  projectId,
  onCwdSpecified,
}: {
  projectId?: number;
  onCwdSpecified?: () => void;
}) {
  const { t } = useTranslation();
  const [specifying, setSpecifying] = React.useState(false);
  const [specifyErr, setSpecifyErr] = React.useState<AppError | null>(null);

  const handleSpecifyPath = async () => {
    if (!projectId) return;
    setSpecifyErr(null);
    setSpecifying(true);
    try {
      const picked = await SelectDirectory(t("projectNew.selectDirectory"));
      if (!picked) return;
      await ProjectSetLocalPath({ id: projectId, path: picked });
      onCwdSpecified?.();
    } catch (e) {
      setSpecifyErr(classifyAppError(e));
    } finally {
      setSpecifying(false);
    }
  };

  return (
    <div
      data-testid="directory-local-path-missing"
      className="flex flex-col items-center gap-2 px-5 py-10 text-center"
    >
      <FolderOpen className="size-6 text-muted-foreground" aria-hidden="true" />
      <p className="text-sm font-semibold">
        {t("chatContext.directory.localPathMissingTitle")}
      </p>
      <p className="max-w-[22rem] text-xs leading-relaxed text-muted-foreground">
        {t("chatContext.directory.localPathMissingHint")}
      </p>
      <Button
        type="button"
        size="sm"
        className="mt-1 h-7 px-2 text-2xs"
        disabled={specifying || !projectId}
        onClick={() => void handleSpecifyPath()}
      >
        {specifying ? (
          <Spinner className="size-3" aria-label={t("common.loading")} />
        ) : null}
        {t("chatContext.directory.localPathMissingAction")}
      </Button>
      {specifyErr ? (
        <div
          role="alert"
          className="flex max-w-[22rem] flex-col gap-1 text-2xs text-destructive-text"
        >
          <p>{t("chatContext.directory.specifyFailed")}</p>
          <FailureBody
            message={specifyErr.message}
            detail={specifyErr.detail}
          />
        </div>
      ) : null}
    </div>
  );
}

type Props = {
  sessionId: number;
  cwd: string;
  root: string;
  remote: boolean;
  showIgnored: boolean;
  cwdUnavailableReason?: string;
  projectId?: number;
  onCwdSpecified?: () => void;
  gitChanges?: Change[] | null;
  search?: DirectorySearch;
};

export function DirectoryView({
  sessionId,
  cwd,
  root,
  remote,
  showIgnored,
  cwdUnavailableReason,
  projectId,
  onCwdSpecified,
  gitChanges = null,
  search,
}: Props) {
  const port = useDesktopWorkspacePort(sessionId);
  const doneTick = useSessionStatus(sessionId)?.doneTick ?? 0;
  const fileActions = useDesktopFileActions(sessionId, cwd, remote);

  return (
    <SharedDirectoryView
      port={port}
      sourceKey={String(sessionId)}
      cwd={cwd}
      root={root}
      showIgnored={showIgnored}
      refreshTick={doneTick}
      gitChanges={gitChanges}
      search={search}
      fileActions={fileActions}
      emptyCwdSlot={
        cwdUnavailableReason === "local-path-missing" ? (
          <LocalPathMissingSlot
            projectId={projectId}
            onCwdSpecified={onCwdSpecified}
          />
        ) : undefined
      }
    />
  );
}
