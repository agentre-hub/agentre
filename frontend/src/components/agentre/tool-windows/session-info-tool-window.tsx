import * as React from "react";
import { useTranslation } from "react-i18next";

import {
  SessionInfoPanel,
  type SessionInfoView,
} from "@agentre-hub/agentre-ui";
import { ListEngineProfiles } from "@/../wailsjs/go/app/App";
import { useSessionRoot } from "@/stores/session-root-store";

import type { chat_svc } from "../../../../wailsjs/go/models";

import type { SessionUsageTotals } from "./session-usage";

/**
 * 会话信息工具窗吃的数据。其中模型 / 思考力度 / 权限 / 上下文用量取自输入框旁
 * 那几颗控件**同一份**状态（由 ChatPanel 传入），所以两处标签与数值逐字一致；
 * 某项传 undefined 即「不可得」，对应的行不画。
 */
export type SessionInfoData = {
  session: chat_svc.ChatSessionDetail | null;
  /** 输入框旁权限药丸当前的档位；输入框不显示该控件时为 undefined。 */
  permissionMode?: string;
  /** 输入框模型药丸脸上的模型名。 */
  modelLabel?: string;
  /** 有效思考力度（会话值优先，否则后端配置）；空串 / undefined = 没有可说的档位。 */
  reasoningEffort?: string;
  /** 输入框底栏上下文计量器用的 {已用, 窗口}。 */
  contextUsage?: { used: number; max: number };
  /** 轮数 = 用户消息数。 */
  turns: number;
  /** 累计用量；没有任何记录时为 null。 */
  usage: SessionUsageTotals | null;
  /** 「复制启动命令」：与标题栏菜单同一个处理函数。 */
  onCopyLaunchCommand?: () => void;
};

type Props = {
  sessionId: number;
  info: SessionInfoData;
};

/** 与标题栏菜单一致：只有这三类 CLI 后端有「启动命令」。 */
const LAUNCH_COMMAND_BACKENDS = new Set(["claudecode", "codex", "piagent"]);

/** 会话钉住的那份引擎配置的名字。查不到（没有这份配置 / 请求失败）返回 null，该行不显示。 */
function useEngineProfileName(engineProfileId: number): string | null {
  const [name, setName] = React.useState<string | null>(null);
  React.useEffect(() => {
    let cancelled = false;
    setName(null);
    if (engineProfileId <= 0) return;
    ListEngineProfiles()
      .then((res) => {
        if (cancelled) return;
        const found = res?.items?.find((p) => p.id === engineProfileId);
        setName(found?.name ? found.name : null);
      })
      .catch(() => {
        if (!cancelled) setName(null);
      });
    return () => {
      cancelled = true;
    };
  }, [engineProfileId]);
  return name;
}

/**
 * 「会话信息」工具窗桌面端适配器：解析桌面端的引擎配置名与工作根，构造宿主无关的
 * SessionInfoView 交给共享组件 SessionInfoPanel 渲染。
 */
export function SessionInfoToolWindow({ sessionId, info }: Props) {
  const { t } = useTranslation();
  const { session } = info;
  const engineName = useEngineProfileName(session?.engineProfileId ?? 0);
  const { roots, currentRoot } = useSessionRoot(sessionId);

  const view = React.useMemo<SessionInfoView | null>(() => {
    if (!session) return null;

    const otherWorktrees = currentRoot
      ? roots.filter((r) => r.isWorktree && r.path !== currentRoot.path).length
      : 0;

    const canCopyLaunch =
      LAUNCH_COMMAND_BACKENDS.has(session.backendType) &&
      info.onCopyLaunchCommand !== undefined;

    return {
      agent: {
        name: session.agentName,
        color: session.agentColor,
        iconKey: session.agentIcon,
        avatarDataUrl: session.agentAvatarDataUrl,
      },
      engineProfileName: engineName,
      deviceLabel: session.deviceID
        ? session.deviceName || session.deviceID
        : t("deviceTag.local"),
      modelLabel: info.modelLabel,
      reasoningEffort: info.reasoningEffort,
      permissionMode: info.permissionMode,
      contextUsage: info.contextUsage,
      usage: info.usage,
      carriedMemory: session.carriedMemory ?? [],
      location: currentRoot
        ? {
            name: currentRoot.name,
            isWorktree: currentRoot.isWorktree,
            otherWorktrees,
          }
        : null,
      createdAt: session.createtime,
      turns: info.turns,
      cliSessionId: session.providerSessionId,
      onCopyLaunchCommand: canCopyLaunch ? info.onCopyLaunchCommand : undefined,
    };
  }, [session, engineName, roots, currentRoot, info, t]);

  return <SessionInfoPanel view={view} />;
}
