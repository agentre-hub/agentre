// sync-applied-host.tsx —— 把「多端同步刚落地了东西」「本机刚写完了这五类资源」、
// 「别的设备在这台机器上新建了一条对话」与「自动化运行在本机新开了会话」接到左栏的刷新上。
//
// 项目树没有任何推送通道：全仓库的 EventsOn 里没有一条是项目变更，此前靠已删除的
// 项目页那条 1 秒轮询兜着。轮询随单一会话索引一起删掉之后，另一台设备同步过来的
// 项目会一直不出现，直到用户碰巧做了点别的事（sync-client 的 e2e 冒烟因此变红）。
//
// 后端在一轮下行**真的落地了东西**时才发 sync:applied（空转的轮次不发），所以这里
// 可以直接刷 —— 30 秒一次的轮询不会变成 30 秒一次的白拉。config:changed 是本机
// Wails / orgtool / ctl 三条写入路径写完这五类资源后发的另一条事件，与登录态无关
// （docs/specs/2026-09-22-agrctl-resource-management.md「Real-time refresh」）。
//
// automation:changed 每次运行会连续触发多次（记录创建、关联会话、写 state、相位切换、
// 收尾），因此对同一自动化的突发事件做短窗口合并，并按会话 id 去重：只有确实在本机
// 出现了一个侧栏尚未收录的新会话时，才调用一次 reloadSidebarSources()。
import * as React from "react";

import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { reloadSidebarSources } from "@/stores/sidebar-reload";

import { ListAutomationRuns } from "../../../wailsjs/go/app/App";
import { EventsOn } from "../../../wailsjs/runtime/runtime";

/** 与 `sync_svc.AppliedEvent` 同名；那边是常量，这边只有这一处引用。 */
const SYNC_APPLIED_EVENT = "sync:applied";
/** 与 `sync_svc.ConfigChangedEvent` 同名；那边是常量，这边只有这一处引用。 */
const CONFIG_CHANGED_EVENT = "config:changed";
/**
 * 与 `chat_svc.SessionsChangedEvent` 同名：别的设备把新对话派到这台桌面端上跑了。
 * 会话行是本机新建的，但本机界面没参与，上面两条事件都不会发生。
 */
const SESSIONS_CHANGED_EVENT = "chat:sessions-changed";
/** 与 `automation_svc.ChangedEvent` 同名。 */
const AUTOMATION_CHANGED_EVENT = "automation:changed";

const AUTOMATION_COALESCE_MS = 80;

type AutomationChangedPayload = {
  automationId?: number;
  sessionId?: number;
};

function isSessionKnownInSidebar(sessionId: number): boolean {
  const { agents } = useChatAgentsStore.getState();
  return agents.some((agent) => agent.sessionIds.includes(sessionId));
}

export function SyncAppliedHost() {
  React.useEffect(() => {
    let alive = true;
    const seenAutomationSessions = new Set<number>();
    const pendingAutomationIds = new Set<number>();
    let coalesceTimer: number | null = null;

    const recordAndCheckNewSession = (sessionId: number): boolean => {
      if (!(sessionId > 0)) return false;
      if (seenAutomationSessions.has(sessionId)) return false;
      seenAutomationSessions.add(sessionId);
      if (isSessionKnownInSidebar(sessionId)) return false;
      return true;
    };

    const flushAutomationChecks = async () => {
      coalesceTimer = null;
      const ids = Array.from(pendingAutomationIds);
      pendingAutomationIds.clear();
      if (ids.length === 0) return;

      let shouldReload = false;
      await Promise.all(
        ids.map(async (automationId) => {
          try {
            const runs = await ListAutomationRuns(automationId, 1);
            const sessionId = runs?.[0]?.session?.id ?? 0;
            if (recordAndCheckNewSession(sessionId)) {
              shouldReload = true;
            }
          } catch {
            // 自动化可能刚被删除或暂不可读；后台侧栏同步静默忽略。
          }
        }),
      );
      if (alive && shouldReload) {
        reloadSidebarSources();
      }
    };

    const scheduleAutomationCheck = (payload?: AutomationChangedPayload) => {
      if (payload?.sessionId && payload.sessionId > 0) {
        if (recordAndCheckNewSession(payload.sessionId)) {
          reloadSidebarSources();
        }
        return;
      }
      const automationId = payload?.automationId ?? 0;
      if (!(automationId > 0)) return;
      pendingAutomationIds.add(automationId);
      if (coalesceTimer !== null) return;
      coalesceTimer = window.setTimeout(() => {
        void flushAutomationChecks();
      }, AUTOMATION_COALESCE_MS);
    };

    // 载荷是变更涉及的对象类型（["project", "agent", …]）。今天左栏的三个来源是
    // 一起刷的，所以不按类型分流；真要分流也该先有「哪一类对应哪一份数据」的映射，
    // 而不是在这里 if 一串字符串。
    // 退订只退自己这一条：EventsOff(name) 会把同名事件下别的组件（组织页、设置面板）
    // 的订阅一起清掉。
    const offs = [
      SYNC_APPLIED_EVENT,
      CONFIG_CHANGED_EVENT,
      SESSIONS_CHANGED_EVENT,
    ].map((name) =>
      EventsOn(name, () => {
        reloadSidebarSources();
      }),
    );
    const offAutomation = EventsOn(
      AUTOMATION_CHANGED_EVENT,
      (payload?: AutomationChangedPayload) => {
        scheduleAutomationCheck(payload);
      },
    );
    return () => {
      alive = false;
      if (coalesceTimer !== null) {
        window.clearTimeout(coalesceTimer);
        coalesceTimer = null;
      }
      pendingAutomationIds.clear();
      for (const off of offs) off();
      offAutomation();
    };
  }, []);

  return null;
}
