import type { TaskFormValue } from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import type { NewSessionSeed } from "@/stores/chat-tabs-store";

/** 开始会话要的 Agent 信息：只认 id、能不能对话与已知的后端类型。 */
type StartAgent = { id: number; chattable?: boolean; backendType?: string };

export type StartSessionPlan = {
  projectId: number;
  agentId: number;
  seed: NewSessionSeed;
};

/**
 * 输入框预填：任务标题，有描述时空一行再接描述；默认追加一句提醒 agent 完成后
 * 用 `agrctl create review` 交审阅的话，用户发之前可见可改。
 */
export function startSessionText(
  task: TaskFormValue,
  options?: { includeReviewHint?: boolean },
): string {
  const body = task.description.trim();
  const base = body ? `${task.title}\n\n${body}` : task.title;
  if (options?.includeReviewHint === false) {
    return base;
  }
  const hint = i18n.t("issues.startSession.reviewHint").trim();
  return hint ? `${base}\n\n${hint}` : base;
}

/** 仅在明确知道目标引擎不能运行 agrctl（未覆盖引擎配置且为内置后端）时省略提示。 */
function shouldIncludeReviewHint(
  task: TaskFormValue,
  agent: StartAgent,
  assigned: boolean,
): boolean {
  if (assigned && task.engineProfileId) return true;
  if (agent.backendType === "builtin") return false;
  return true;
}

/**
 * 「开始会话」要打开的新建会话：项目取任务所属项目，Agent / 引擎配置 / 设备 / 模型取任务上指定
 * 的值；没指定（或指定的 Agent 已不可对话）的维度走新建会话的默认——Agent 先取上次
 * 用过的，再取第一个可对话的。没有任何可对话的 Agent 时返回 null。
 */
export function planStartSession(
  task: TaskFormValue,
  agents: readonly StartAgent[],
  lastAgentId: number | null,
): StartSessionPlan | null {
  const chattable = agents.filter((agent) => agent.chattable !== false);
  const assigned = chattable.find((agent) => agent.id === task.assigneeAgentId);
  const fallback =
    chattable.find((agent) => agent.id === lastAgentId) ?? chattable[0];
  const agent = assigned ?? fallback;
  if (!agent) return null;

  const seed: NewSessionSeed = {
    text: startSessionText(task, {
      includeReviewHint: shouldIncludeReviewHint(
        task,
        agent,
        Boolean(assigned),
      ),
    }),
    issueId: task.id,
  };
  // 引擎配置、设备与模型是指定给那个 Agent 的：换了 Agent 就不再成立。引擎配置作本会话
  // 换用的那份、设备作手动指定的那台，规则同新会话（已删的引擎配置由新会话丢掉）。
  if (assigned) {
    if (task.engineProfileId) seed.engineProfileId = task.engineProfileId;
    if (task.deviceFingerprint) seed.execDevice = task.deviceFingerprint;
    if (task.llmProviderKey) {
      seed.providerKey = task.llmProviderKey;
      seed.modelKey = task.llmModelKey;
    }
  }
  return { projectId: task.projectId ?? 0, agentId: agent.id, seed };
}
