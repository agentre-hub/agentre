import * as React from "react";
import { useNavigate } from "react-router-dom";

import {
  RelationsPanel,
  type RelationTaskCandidate,
  type RelationsPort,
} from "@agentre-hub/agentre-ui";
import {
  IssueCreateLinked,
  IssueLinkSession,
  IssueSearchForSession,
  IssueUnlinkSession,
} from "@/../wailsjs/go/app/App";
import { useChatTabsStore } from "@/stores/chat-tabs-store";

import type { app } from "../../../../wailsjs/go/models";

import type { SessionRelations } from "./use-session-relations";

type Props = {
  sessionId: number;
  relations: SessionRelations;
};

/**
 * 「关联」工具窗桌面端适配器：提供基于 Wails 绑定、路由与标签页 store 的 RelationsPort，
 * 渲染共享组件 RelationsPanel。
 */
export function RelationsToolWindow({ sessionId, relations }: Props) {
  const navigate = useNavigate();
  const relationsRef = React.useRef(relations);
  React.useEffect(() => {
    relationsRef.current = relations;
  }, [relations]);

  const port = React.useMemo<RelationsPort>(
    () => ({
      supportsFileOverlap: true,
      // 四组读数据由外层 useSessionRelations 管理；这里只给面板操作端口。
      listTasks: async () => relationsRef.current.tasks.items,
      listDispatchedBy: async () => relationsRef.current.dispatchedBy.items,
      listDispatched: async () => relationsRef.current.dispatched.items,
      listSharing: async () => relationsRef.current.sharing.items,
      openTask(taskId: string) {
        navigate(`/issues?issue=${taskId}`);
      },
      openSession(targetSessionId: string) {
        const id = Number(targetSessionId);
        if (Number.isInteger(id) && id > 0) {
          useChatTabsStore.getState().openSessionInNewTab(id);
        }
      },
      async searchTasks(keyword: string): Promise<RelationTaskCandidate[]> {
        const rows = (await IssueSearchForSession(sessionId, keyword)) ?? [];
        return rows.map((c) => ({
          id: String(c.id),
          displayNumber: String(c.id),
          title: c.title,
          stage: c.stage,
          linked: c.linked,
        }));
      },
      async linkTask(taskId: string) {
        await IssueLinkSession(sessionId, Number(taskId));
      },
      async createLinkedTask(title: string) {
        await IssueCreateLinked({
          sessionID: sessionId,
          title,
        } as app.IssueCreateLinkedRequest);
      },
      async unlinkTask(taskId: string) {
        await IssueUnlinkSession(sessionId, Number(taskId));
      },
    }),
    [navigate, sessionId],
  );

  return <RelationsPanel port={port} relations={relations} />;
}
