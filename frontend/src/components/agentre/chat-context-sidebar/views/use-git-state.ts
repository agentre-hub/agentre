import {
  useWorkspaceGitState,
  type WorkspaceGitState,
} from "@agentre-hub/agentre-ui";

import { useSessionStatus } from "@/stores/session-status-store";

import { useDesktopWorkspacePort } from "./desktop-workspace-port";

export type GitState = WorkspaceGitState;

type Params = {
  sessionId: number;
  cwd: string;
  root: string;
  enabled: boolean;
};

export function useGitState({
  sessionId,
  cwd,
  root,
  enabled,
}: Params): GitState | null {
  const port = useDesktopWorkspacePort(sessionId);
  const doneTick = useSessionStatus(sessionId)?.doneTick ?? 0;
  return useWorkspaceGitState({
    port,
    sourceKey: String(sessionId),
    cwd,
    root,
    enabled,
    refreshTick: doneTick,
  });
}
