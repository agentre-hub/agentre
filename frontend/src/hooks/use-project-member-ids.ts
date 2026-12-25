import * as React from "react";

import { ProjectGet } from "../../wailsjs/go/app/App";

const NO_MEMBERS: readonly string[] = [];

/**
 * 一个项目的成员 Agent id：直接成员在前、继承的在后。`null` = 还没取到；没有项目或取
 * 失败时是空的（它只影响排序与默认 Agent，不值得挡住页面）。
 */
export function useProjectMemberIds(
  projectId: number,
): readonly string[] | null {
  const [loaded, setLoaded] = React.useState<{
    projectId: number;
    ids: readonly string[];
  } | null>(null);
  React.useEffect(() => {
    if (projectId <= 0) return;
    let cancelled = false;
    const settle = (ids: readonly string[]) => {
      if (!cancelled) setLoaded({ projectId, ids });
    };
    ProjectGet(projectId).then(
      (detail) =>
        settle(
          [
            ...(detail?.directMembers ?? []),
            ...(detail?.inheritedMembers ?? []),
          ].map((member) => String(member.agentID)),
        ),
      (e: unknown) => {
        console.error("[chat] load project members failed", e);
        settle(NO_MEMBERS);
      },
    );
    return () => {
      cancelled = true;
    };
  }, [projectId]);
  if (projectId <= 0) return NO_MEMBERS;
  return loaded?.projectId === projectId ? loaded.ids : null;
}
