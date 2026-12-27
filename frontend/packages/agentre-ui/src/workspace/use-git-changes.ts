import * as React from "react";

import {
  workspaceFailureKind,
  workspaceFailureUserMessage,
  type WorkspaceChange,
  type WorkspaceFailureKind,
  type WorkspaceGitChangesResult,
  type WorkspacePort,
} from "./ports";

export type GitChangesState =
  | { status: "loading" }
  | { status: "loaded"; view: WorkspaceGitChangesResult }
  | {
      status: "error";
      kind: WorkspaceFailureKind;
      userMessage?: string;
    };

export type UseWorkspaceGitChangesParams = {
  port: WorkspacePort | null;
  sourceKey: string;
  /** `""` = explicitly no working directory (skip fetch); `undefined` = workspace exists (path hidden). */
  cwd?: string;
  root?: string;
  enabled?: boolean;
  /** Incrementing signal (e.g. turn finished) that triggers a refetch. */
  refreshTick?: number;
};

export type WorkspaceGitChanges = {
  state: GitChangesState;
  count: number | null;
  notARepo: boolean;
  reload: () => void;
  overlayChanges: WorkspaceChange[] | null;
};

export function useWorkspaceGitChanges({
  port,
  sourceKey,
  cwd,
  root = "",
  enabled = true,
  refreshTick = 0,
}: UseWorkspaceGitChangesParams): WorkspaceGitChanges {
  const [state, setState] = React.useState<GitChangesState>({
    status: "loading",
  });
  const [reloadTick, setReloadTick] = React.useState(0);
  const genRef = React.useRef(0);

  React.useEffect(() => {
    setState({ status: "loading" });
  }, [sourceKey, cwd, root]);

  React.useEffect(() => {
    genRef.current += 1;
    const gen = genRef.current;
    if (!enabled || !port || cwd === "") return;
    setState({ status: "loading" });
    port.gitChanges({ root }).then(
      (view) => {
        if (genRef.current !== gen) return;
        setState({ status: "loaded", view });
      },
      (err: unknown) => {
        if (genRef.current !== gen) return;
        setState({
          status: "error",
          kind: workspaceFailureKind(err),
          userMessage: workspaceFailureUserMessage(err),
        });
      },
    );
  }, [enabled, port, cwd, root, sourceKey, refreshTick, reloadTick]);

  const reload = React.useCallback(() => setReloadTick((tick) => tick + 1), []);

  return React.useMemo(() => {
    const loaded = state.status === "loaded" ? state.view : null;
    const notARepo = loaded?.notARepo === true;
    return {
      state,
      count: loaded && !notARepo ? (loaded.changes?.length ?? 0) : null,
      notARepo,
      reload,
      overlayChanges: loaded && !notARepo ? (loaded.changes ?? []) : null,
    };
  }, [state, reload]);
}
