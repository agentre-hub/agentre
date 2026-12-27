import * as React from "react";

import {
  workspaceFailureKind,
  workspaceFailureUserMessage,
  type WorkspaceFailureKind,
  type WorkspacePort,
  type WorkspaceSearchHit,
} from "./ports";

export type SearchHit = WorkspaceSearchHit;

export type DirectorySearchState =
  | { status: "idle" }
  | { status: "loading" }
  | { status: "loaded"; hits: SearchHit[]; truncated: boolean }
  | {
      status: "error";
      kind: WorkspaceFailureKind;
      userMessage?: string;
    };

export type DirectorySearch = {
  active: boolean;
  toggle: () => void;
  close: () => void;
  query: string;
  setQuery: (query: string) => void;
  state: DirectorySearchState;
  retry: () => void;
};

const DEBOUNCE_MS = 300;
const IDLE: DirectorySearchState = { status: "idle" };

export const INACTIVE_DIRECTORY_SEARCH: DirectorySearch = {
  active: false,
  toggle: () => {},
  close: () => {},
  query: "",
  setQuery: () => {},
  state: IDLE,
  retry: () => {},
};

export function useDirectorySearch(
  port: WorkspacePort,
  sourceKey: string,
  root: string,
  showIgnored: boolean,
): DirectorySearch {
  const [active, setActive] = React.useState(false);
  const [query, setQuery] = React.useState("");
  const [state, setState] = React.useState<DirectorySearchState>(IDLE);
  const [retryTick, setRetryTick] = React.useState(0);
  const genRef = React.useRef(0);

  React.useEffect(() => {
    setActive(false);
    setQuery("");
    setState(IDLE);
  }, [sourceKey, root]);

  React.useEffect(() => {
    if (!active) {
      setQuery("");
      setState(IDLE);
    }
  }, [active]);

  React.useEffect(() => {
    genRef.current += 1;
    const gen = genRef.current;
    if (!active) return;
    const trimmed = query.trim();
    if (trimmed === "") {
      setState(IDLE);
      return;
    }
    setState({ status: "loading" });
    const timer = window.setTimeout(() => {
      port.searchFiles({ root, query, showIgnored }).then(
        (res) => {
          if (genRef.current !== gen) return;
          setState({
            status: "loaded",
            hits: res.hits ?? [],
            truncated: res.truncated,
          });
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
    }, DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [port, active, query, sourceKey, root, showIgnored, retryTick]);

  return {
    active,
    toggle: React.useCallback(() => setActive((prev) => !prev), []),
    close: React.useCallback(() => setActive(false), []),
    query,
    setQuery,
    state,
    retry: React.useCallback(() => setRetryTick((tick) => tick + 1), []),
  };
}
