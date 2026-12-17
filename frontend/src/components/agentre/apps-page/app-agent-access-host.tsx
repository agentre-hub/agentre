import * as React from "react";
import { useTranslation } from "react-i18next";

import {
  AgentAccessDialog,
  encodeProgramAppId,
  type AppAgentOption,
} from "@agentre-hub/agentre-ui";

import { toAppPortError } from "@/lib/app-page-errors";
import { isWindowFocused } from "@/lib/window-focus";
import {
  AnswerAppAgentAccess,
  ListAppAgents,
  PendingAppAgentAccessRequests,
  ShowNotification,
} from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

// 与 internal/service/app_svc 中的 Wails 事件名保持一致。
const APPS_CHANGED_EVENT = "apps:changed";
const APP_AGENT_ACCESS_REQUEST_EVENT = "apps:agent-access-request";

interface AppAgentAccessPrompt {
  appId: string;
  appName: string;
  deviceFingerprint?: string;
}

function promptKey(
  prompt: Pick<AppAgentAccessPrompt, "appId" | "deviceFingerprint">,
): string {
  const fp = prompt.deviceFingerprint?.trim();
  return fp ? encodeProgramAppId(fp, prompt.appId) : prompt.appId;
}

function mergePrompt(
  queue: AppAgentAccessPrompt[],
  incoming: AppAgentAccessPrompt,
): AppAgentAccessPrompt[] {
  if (!incoming?.appId) return queue;
  const key = promptKey(incoming);
  const idx = queue.findIndex((item) => promptKey(item) === key);
  if (idx >= 0) {
    const next = [...queue];
    next[idx] = incoming;
    return next;
  }
  return [...queue, incoming];
}

/**
 * 全局应用使用 agent 授权弹窗宿主：
 * 挂在应用根，不论用户身处哪个页面，收到 `apps:agent-access-request` 或挂载时补拉到
 * 等待队列，都弹出共享的 `AgentAccessDialog`；多个应用同时请求时按队列逐条处理。
 *
 * 用户未作答直接关闭弹窗时记住该条（不阻塞应用详情页继续作答），直到后端不再报告它
 * 处于等待中或收到同一应用的新请求事件，才重新弹出，避免任意 `apps:changed` 反复骚扰。
 */
export function AppAgentAccessHost(): React.ReactElement | null {
  const { t } = useTranslation();
  const [queue, setQueue] = React.useState<AppAgentAccessPrompt[]>([]);
  const [agents, setAgents] = React.useState<AppAgentOption[]>([]);
  const answeredKeyRef = React.useRef<string | null>(null);
  const dismissedKeysRef = React.useRef<Set<string>>(new Set());

  const loadAgents = React.useCallback(() => {
    void ListAppAgents()
      .then((list) => {
        setAgents((list ?? []) as unknown as AppAgentOption[]);
      })
      .catch(() => {});
  }, []);

  React.useEffect(() => {
    let cancelled = false;
    let pushed = false;

    const syncPending = (replace: boolean) => {
      void PendingAppAgentAccessRequests()
        .then((pending) => {
          if (cancelled) return;
          if (!replace && pushed) return;
          const items = (pending ?? []) as unknown as AppAgentAccessPrompt[];
          const pendingKeys = new Set(items.map(promptKey));
          // 后端不再报告为 pending 时清理本地已关闭记录，后续再次发起请求可重新弹出。
          for (const key of dismissedKeysRef.current) {
            if (!pendingKeys.has(key)) {
              dismissedKeysRef.current.delete(key);
            }
          }
          const visible = items.filter(
            (item) => !dismissedKeysRef.current.has(promptKey(item)),
          );
          if (visible.length > 0) loadAgents();
          setQueue(visible);
        })
        .catch(() => {});
    };

    const offRequest = EventsOn(
      APP_AGENT_ACCESS_REQUEST_EVENT,
      (prompt?: AppAgentAccessPrompt) => {
        if (!prompt?.appId) return;
        pushed = true;
        dismissedKeysRef.current.delete(promptKey(prompt));
        loadAgents();
        if (!isWindowFocused()) {
          ShowNotification({
            title: t("appsPage.accessRequest.notificationTitle"),
            body: t("appsPage.accessRequest.notificationBody", {
              name: prompt.appName || prompt.appId,
            }),
            sessionId: 0,
          }).catch(() => {});
        }
        setQueue((prev) => mergePrompt(prev, prompt));
      },
    );

    // 其他入口（例如应用详情页里的授权弹窗或设置开关）处理掉请求后同步收敛队列。
    const offChanged = EventsOn(APPS_CHANGED_EVENT, () => {
      syncPending(true);
    });

    syncPending(false);

    return () => {
      cancelled = true;
      if (typeof offRequest === "function") offRequest();
      if (typeof offChanged === "function") offChanged();
    };
  }, [loadAgents, t]);

  const current = queue[0];
  if (!current) return null;

  const currentKey = promptKey(current);

  const removeFromQueue = (key: string) => {
    setQueue((prev) => prev.filter((item) => promptKey(item) !== key));
  };

  return (
    <AgentAccessDialog
      open
      onOpenChange={(open) => {
        if (open) return;
        if (answeredKeyRef.current === currentKey) {
          answeredKeyRef.current = null;
          return;
        }
        dismissedKeysRef.current.add(currentKey);
        removeFromQueue(currentKey);
      }}
      appId={currentKey}
      appName={current.appName || current.appId}
      agents={agents}
      onAnswer={async ({ allow, agentSyncIds }) => {
        try {
          await AnswerAppAgentAccess(
            current.appId,
            current.deviceFingerprint ?? "",
            allow,
            agentSyncIds,
          );
        } catch (err) {
          throw toAppPortError(err);
        }
        answeredKeyRef.current = currentKey;
        dismissedKeysRef.current.delete(currentKey);
        removeFromQueue(currentKey);
      }}
    />
  );
}
