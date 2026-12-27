import {
  useWorkspaceGitChanges,
  type GitChangesState,
  type WorkspaceGitChanges,
} from "@agentre-hub/agentre-ui";

import { useSessionStatus } from "@/stores/session-status-store";

import { useDesktopWorkspacePort } from "./desktop-workspace-port";

export type { GitChangesState };
export type GitChanges = WorkspaceGitChanges;

type Params = {
  sessionId: number;
  cwd: string;
  root: string;
  enabled: boolean;
};

export function useGitChanges({
  sessionId,
  cwd,
  root,
  enabled,
}: Params): GitChanges {
  const port = useDesktopWorkspacePort(sessionId);
  const doneTick = useSessionStatus(sessionId)?.doneTick ?? 0;
  return useWorkspaceGitChanges({
    port,
    sourceKey: String(sessionId),
    cwd,
    root,
    enabled,
    refreshTick: doneTick,
  });
}
