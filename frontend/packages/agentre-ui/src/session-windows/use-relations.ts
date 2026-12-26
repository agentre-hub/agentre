import * as React from "react";

import type {
  RelationDispatchedByItem,
  RelationDispatchedItem,
  RelationGroupKey,
  RelationLinkedTask,
  RelationSharingItem,
  RelationsSource,
  RelationsState,
} from "./relations";

export interface UseRelationsParams {
  port: RelationsSource;
  /** 切换会话时重置各组并丢弃旧会话的在途响应。 */
  scopeKey: string;
  enabled?: boolean;
  /** 宿主单调递增信号：变化时重新加载四组。 */
  refreshSignal?: number;
}

interface GroupData<T> {
  items: T[];
  loading: boolean;
  loaded: boolean;
  error: boolean;
}

interface AllGroupsData {
  tasks: GroupData<RelationLinkedTask>;
  dispatchedBy: GroupData<RelationDispatchedByItem>;
  dispatched: GroupData<RelationDispatchedItem>;
  sharing: GroupData<RelationSharingItem>;
}

function emptyGroup<T>(): GroupData<T> {
  return { items: [], loading: false, loaded: false, error: false };
}

function emptyAll(): AllGroupsData {
  return {
    tasks: emptyGroup<RelationLinkedTask>(),
    dispatchedBy: emptyGroup<RelationDispatchedByItem>(),
    dispatched: emptyGroup<RelationDispatchedItem>(),
    sharing: emptyGroup<RelationSharingItem>(),
  };
}

export function useRelations({
  port,
  scopeKey,
  enabled = true,
  refreshSignal = 0,
}: UseRelationsParams): RelationsState {
  const [state, setState] = React.useState<{
    scopeKey: string;
    groups: AllGroupsData;
  }>(() => ({ scopeKey, groups: emptyAll() }));

  const portRef = React.useRef(port);
  const active = enabled && scopeKey !== "";
  const activeRef = React.useRef(active);
  const scopeRef = React.useRef(scopeKey);

  React.useEffect(() => {
    portRef.current = port;
    activeRef.current = active;
    scopeRef.current = scopeKey;
  }, [port, active, scopeKey]);

  const genRef = React.useRef<Record<RelationGroupKey, number>>({
    tasks: 0,
    dispatchedBy: 0,
    dispatched: 0,
    sharing: 0,
  });

  const loadGroup = React.useCallback((group: RelationGroupKey) => {
    if (!activeRef.current) return;
    const reqScope = scopeRef.current;
    genRef.current[group] += 1;
    const gen = genRef.current[group];

    setState((prev) => {
      const base = prev.scopeKey === reqScope ? prev.groups : emptyAll();
      return {
        scopeKey: reqScope,
        groups: {
          ...base,
          [group]: {
            ...base[group],
            loading: true,
            error: false,
          },
        },
      };
    });

    const p = portRef.current;
    const promise: Promise<unknown[]> = Promise.resolve().then(
      async (): Promise<unknown[]> => {
        switch (group) {
          case "tasks":
            return await p.listTasks();
          case "dispatchedBy":
            return await p.listDispatchedBy();
          case "dispatched":
            return await p.listDispatched();
          case "sharing":
            return await p.listSharing();
        }
      },
    );

    promise.then(
      (rows) => {
        if (genRef.current[group] !== gen || scopeRef.current !== reqScope) {
          return;
        }
        setState((prev) => {
          const base = prev.scopeKey === reqScope ? prev.groups : emptyAll();
          return {
            scopeKey: reqScope,
            groups: {
              ...base,
              [group]: {
                items: rows ?? [],
                loading: false,
                loaded: true,
                error: false,
              },
            },
          };
        });
      },
      () => {
        if (genRef.current[group] !== gen || scopeRef.current !== reqScope) {
          return;
        }
        setState((prev) => {
          const base = prev.scopeKey === reqScope ? prev.groups : emptyAll();
          return {
            scopeKey: reqScope,
            groups: {
              ...base,
              [group]: {
                ...base[group],
                loading: false,
                error: true,
              },
            },
          };
        });
      },
    );
  }, []);

  const reload = React.useCallback(() => {
    loadGroup("tasks");
    loadGroup("dispatchedBy");
    loadGroup("dispatched");
    loadGroup("sharing");
  }, [loadGroup]);

  React.useEffect(() => {
    if (!active) {
      // 作废在途响应
      genRef.current.tasks += 1;
      genRef.current.dispatchedBy += 1;
      genRef.current.dispatched += 1;
      genRef.current.sharing += 1;
      return;
    }
    reload();
  }, [active, scopeKey, refreshSignal, reload]);

  const groups = state.scopeKey === scopeKey ? state.groups : emptyAll();
  const retryTasks = React.useCallback(() => loadGroup("tasks"), [loadGroup]);
  const retryDispatchedBy = React.useCallback(
    () => loadGroup("dispatchedBy"),
    [loadGroup],
  );
  const retryDispatched = React.useCallback(
    () => loadGroup("dispatched"),
    [loadGroup],
  );
  const retrySharing = React.useCallback(
    () => loadGroup("sharing"),
    [loadGroup],
  );

  const supportsFileOverlap = Boolean(port.supportsFileOverlap);

  return React.useMemo<RelationsState>(
    () => ({
      tasks: { ...groups.tasks, retry: retryTasks },
      dispatchedBy: { ...groups.dispatchedBy, retry: retryDispatchedBy },
      dispatched: { ...groups.dispatched, retry: retryDispatched },
      sharing: { ...groups.sharing, retry: retrySharing },
      count:
        groups.tasks.items.length +
        groups.dispatchedBy.items.length +
        groups.dispatched.items.length +
        groups.sharing.items.length,
      overlapAlert:
        supportsFileOverlap &&
        groups.sharing.items.some((s) => (s.overlapCount ?? 0) > 0),
      reload,
      reloadGroup: loadGroup,
    }),
    [
      groups,
      retryTasks,
      retryDispatchedBy,
      retryDispatched,
      retrySharing,
      supportsFileOverlap,
      reload,
      loadGroup,
    ],
  );
}
