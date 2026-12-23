// ⌘P 查找模式共用的数据类型：筛选标签、会话行投影与筛选候选条目。

import type { AgentSlim } from "@/hooks/use-chat-agents";
import type { AttentionReason } from "@/stores/attention-store";

import type { AgentColor, AgentStatus } from "../types";

export type FindFilterTag =
  | { kind: "project"; projectId: number }
  | { kind: "agent"; agentId: number };

export type FindSessionItem = {
  key: string;
  sessionId: number;
  projectId: number;
  projectName: string;
  projectColor?: string;
  projectIcon?: string;
  agentId: number;
  agentName: string;
  agentColor: AgentColor;
  agentAvatarIcon?: string;
  agentAvatarDataUrl?: string;
  conversationId?: string;
  providerSessionId?: string;
  title: string;
  status: AgentStatus;
  needsAttention: boolean;
  bgRunning: boolean;
  lastMessageAt: number;
  lastReadAt?: number;
  attentionReason: AttentionReason | null;
  /** 服务端 ListChatIndexSessions 为该次请求命中的键，用于在后端命中但本地缺字段时保留行。 */
  remoteMatchKey?: string;
};

export type FindFilterOption = {
  key: string;
  tag: FindFilterTag;
  label: string;
  /** 父项目路径（子项目行尾灰字展示，用于区分不同父项目下的同名子项目）。 */
  parentPath?: string;
  project?: { name: string; color?: string; icon?: string } | null;
  agent?: AgentSlim;
  /** filterScopeRows 仅用于撑路径的祖先项目（压暗，默认游标跳过）。 */
  ancestorOnly?: boolean;
};
