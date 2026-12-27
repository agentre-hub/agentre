import * as React from "react";

import type { WorkspaceGitState, WorkspacePort } from "./ports";

export type UseWorkspaceGitStateParams = {
  port: WorkspacePort | null;
  sourceKey: string;
  cwd?: string;
  root?: string;
  enabled?: boolean;
  refreshTick?: number;
};

export function useWorkspaceGitState({
  port,
  sourceKey,
  cwd,
  root = "",
  enabled = true,
  refreshTick = 0,
}: UseWorkspaceGitStateParams): WorkspaceGitState | null {
  const [state, setState] = React.useState<WorkspaceGitState | null>(null);
  const genRef = React.useRef(0);

  React.useEffect(() => {
    genRef.current += 1;
    const gen = genRef.current;
    setState(null);
    if (!enabled || !port || cwd === "") return;
    port.gitState({ root }).then(
      (view) => {
        if (genRef.current !== gen) return;
        setState(view);
      },
      () => {
        if (genRef.current !== gen) return;
        setState(null);
      },
    );
  }, [port, sourceKey, cwd, root, enabled, refreshTick]);

  return state;
}
