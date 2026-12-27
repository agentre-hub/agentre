import * as React from "react";

import { collapseDirChain, type ChainEntry } from "./dir-chain";
import {
  workspaceFailureKind,
  workspaceFailureUserMessage,
  type WorkspaceEntry,
  type WorkspaceFailureKind,
  type WorkspacePort,
} from "./ports";

export type Level =
  | { status: "loading" }
  | { status: "loaded"; entries: WorkspaceEntry[]; truncated: boolean }
  | {
      status: "error";
      kind: WorkspaceFailureKind;
      userMessage?: string;
    };

export const ROOT = "";

export function useDirectoryLevels({
  port,
  sourceKey,
  cwd,
  root,
  showIgnored,
  refreshTick = 0,
  levels,
  setLevels,
  expanded,
  setExpanded,
}: {
  port: WorkspacePort;
  sourceKey: string;
  cwd?: string;
  root: string;
  showIgnored: boolean;
  refreshTick?: number;
  levels: Record<string, Level>;
  setLevels: React.Dispatch<React.SetStateAction<Record<string, Level>>>;
  expanded: ReadonlySet<string>;
  setExpanded: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>;
}) {
  const genRef = React.useRef(0);
  const sourceRef = React.useRef(sourceKey);
  const rootRef = React.useRef(root);

  const expandedRef = React.useRef(expanded);
  React.useEffect(() => {
    expandedRef.current = expanded;
  }, [expanded]);

  const load = React.useCallback(
    (relPath: string) => {
      const gen = genRef.current;
      setLevels((prev) => ({ ...prev, [relPath]: { status: "loading" } }));
      port.listDir({ root, relPath, showIgnored }).then(
        (res) => {
          if (genRef.current !== gen) return;
          setLevels((prev) => ({
            ...prev,
            [relPath]: {
              status: "loaded",
              entries: res.entries ?? [],
              truncated: res.truncated,
            },
          }));
        },
        (err: unknown) => {
          if (genRef.current !== gen) return;
          setLevels((prev) => ({
            ...prev,
            [relPath]: {
              status: "error",
              kind: workspaceFailureKind(err),
              userMessage: workspaceFailureUserMessage(err),
            },
          }));
        },
      );
    },
    [port, root, showIgnored, setLevels],
  );

  React.useEffect(() => {
    genRef.current += 1;
    if (cwd === "") return;
    const sameTree =
      sourceRef.current === sourceKey && rootRef.current === root;
    sourceRef.current = sourceKey;
    rootRef.current = root;
    const keep = sameTree ? expandedRef.current : new Set<string>();
    if (!sameTree) setExpanded(keep);
    setLevels({});
    for (const relPath of [ROOT, ...keep]) load(relPath);
  }, [
    sourceKey,
    showIgnored,
    cwd,
    root,
    load,
    refreshTick,
    setExpanded,
    setLevels,
  ]);

  const chainChildrenOf = React.useCallback(
    (relPath: string): Array<ChainEntry<string>> | null => {
      const level = levels[relPath];
      if (level === undefined || level.status !== "loaded") return null;
      return level.entries.map((entry) => ({
        name: entry.name,
        isDir: entry.isDir,
        cursor: relPath ? `${relPath}/${entry.name}` : entry.name,
      }));
    },
    [levels],
  );

  React.useEffect(() => {
    for (const start of expanded) {
      const chain = collapseDirChain(start, start, chainChildrenOf);
      if (chain.children === null && levels[chain.cursor] === undefined) {
        load(chain.cursor);
      }
    }
  }, [expanded, levels, chainChildrenOf, load]);

  return { load, chainChildrenOf };
}
