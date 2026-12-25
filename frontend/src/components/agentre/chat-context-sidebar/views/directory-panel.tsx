import { DirectoryPanel as SharedDirectoryPanel } from "@agentre-hub/agentre-ui";

import { useChatSidebarStore } from "@/stores/chat-sidebar-store";
import { useSessionStatus } from "@/stores/session-status-store";

import type { Change } from "../git-rows";

import {
  useDesktopFileActions,
  useDesktopWorkspacePort,
} from "./desktop-workspace-port";
import { LocalPathMissingSlot } from "./directory-view";
import type { GitState } from "./use-git-state";

type Props = {
  sessionId: number;
  cwd: string;
  root: string;
  remote: boolean;
  gitState?: GitState | null;
  gitChanges?: Change[] | null;
  cwdUnavailableReason?: string;
  projectId?: number;
  onCwdSpecified?: () => void;
};

export function DirectoryPanel({
  sessionId,
  cwd,
  root,
  remote,
  gitState = null,
  gitChanges = null,
  cwdUnavailableReason,
  projectId,
  onCwdSpecified,
}: Props) {
  const showIgnored = useChatSidebarStore((s) => s.showIgnored);
  const setShowIgnored = useChatSidebarStore((s) => s.setShowIgnored);
  const doneTick = useSessionStatus(sessionId)?.doneTick ?? 0;
  const port = useDesktopWorkspacePort(sessionId);
  const fileActions = useDesktopFileActions(sessionId, cwd, remote);

  return (
    <SharedDirectoryPanel
      port={port}
      sourceKey={String(sessionId)}
      cwd={cwd}
      root={root}
      gitState={gitState}
      gitChanges={gitChanges}
      showIgnored={showIgnored}
      onShowIgnoredChange={setShowIgnored}
      refreshTick={doneTick}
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
