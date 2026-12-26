import * as React from "react";
import { useNavigate } from "react-router-dom";

import {
  RelationsPanel,
  type RelationTaskCandidate,
  type RelationsActions,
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
 * 「关联」工具窗桌面端适配器：提供基于 Wails 绑定、路由与标签页 store 的 RelationsActions（四组内容由外层 useSessionRelations 读），
 * 渲染共享组件 RelationsPanel。
 */
export function RelationsToolWindow({ sessionId, relations }: Props) {
  const navigate = useNavigate();
  const port = React.useMemo<RelationsActions>(
    () => ({
      supportsFileOverlap: true,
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
