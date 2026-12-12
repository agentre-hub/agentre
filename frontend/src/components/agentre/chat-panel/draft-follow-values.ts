import { followsMemberEngine } from "@agentre-hub/agentre-ui";

import type { NewSessionTarget } from "./new-session-device-host";

type DraftTarget = Pick<
  NewSessionTarget,
  "cliModel" | "llmProviderKey" | "llmModelKey" | "reasoningEffort"
>;

/** 新会话草稿里模型 / 力度胶囊「跟随」那一项实际跟的值。 */
export type DraftFollowValues = {
  cliModel?: string;
  providerKey?: string;
  modelKey?: string;
  reasoningEffort: string;
};

/**
 * 新会话草稿「跟随」的值（规格 2026-12-10 决策 3/4）：派发计划到了就用它算好的那一份；还没到
 * 或没有设备能跑（target 为 null）时，换用了另一份引擎配置就是那份配置自己的值，否则是成员
 * 这一层之后的值（ListAgents 已叠上成员覆盖）。成员生效的那份取自 agent.engineProfileId ——
 * 不能取自计划，计划缺席时正要靠它判断。
 */
export function draftFollowValues({
  target,
  engineOverride,
  agent,
  engine,
}: {
  target: DraftTarget | null | undefined;
  engineOverride: number;
  agent:
    | {
        engineProfileId: number;
        agentCLIModel: string;
        llmProviderKey: string;
        llmModelKey: string;
        reasoningEffort: string;
      }
    | undefined;
  engine:
    | {
        defaultModel: string;
        llmProviderKey: string;
        llmModelKey: string;
        reasoningEffort: string;
      }
    | undefined;
}): DraftFollowValues {
  if (target) {
    return {
      cliModel: target.cliModel,
      providerKey: target.llmProviderKey,
      modelKey: target.llmModelKey,
      reasoningEffort: target.reasoningEffort,
    };
  }
  if (!followsMemberEngine(engineOverride, agent?.engineProfileId)) {
    return {
      cliModel: engine?.defaultModel,
      providerKey: engine?.llmProviderKey,
      modelKey: engine?.llmModelKey,
      reasoningEffort: engine?.reasoningEffort ?? "",
    };
  }
  return {
    cliModel: agent?.agentCLIModel ?? engine?.defaultModel,
    providerKey: agent?.llmProviderKey,
    modelKey: agent?.llmModelKey,
    reasoningEffort: agent?.reasoningEffort ?? engine?.reasoningEffort ?? "",
  };
}
