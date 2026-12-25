import { GitView as SharedGitView } from "@agentre-hub/agentre-ui";

import type { ChangesView } from "@/stores/chat-sidebar-store";
import { useSessionRootArg } from "@/stores/session-root-store";

import { useDesktopFileActions } from "./desktop-workspace-port";
import type { GitChangesState } from "./use-git-changes";

type Props = {
  sessionId: number;
  cwd: string;
  remote: boolean;
  view: ChangesView;
  state: GitChangesState;
  onRetry: () => void;
};

export function GitView({
  sessionId,
  cwd,
  remote,
  view,
  state,
  onRetry,
}: Props) {
  const root = useSessionRootArg(sessionId);
  const fileActions = useDesktopFileActions(sessionId, cwd, remote);
  return (
    <SharedGitView
      cwd={cwd}
      root={root}
      view={view}
      state={state}
      onRetry={onRetry}
      fileActions={fileActions}
    />
  );
}
