// 成员 / 部门引擎设置在桌面端的宿主那一侧：Wails DTO → 共享引擎卡的视图，以及经
// useOrgData.mutate 递进来的写口（写完整页 LoadOrg 重拉，索引行尾的配置名随之更新）。

import type {
  OrgEngineFollow,
  OrgEngineProfileOption,
  OrgMemberModelOverride,
  OrgMemberModelProfile,
} from "@agentre-hub/agentre-ui";

import type {
  engine_profile_svc,
  agent_svc,
  department_svc,
} from "../../../../wailsjs/go/models";

import type { OrgDepartment } from "./types";

// 写口的入参用这里自己的纯对象形状：Wails 生成的请求类带 convertValues，测试替身也不必
// 逐个补类。宿主（useOrgData）把它们原样交给绑定。
export type MemberEngineRequest = { agentId: number; engineProfileId: number };
export type MemberExecConstraintRequest = {
  agentId: number;
  constraint: { mode: string; labels: string[]; devices: string[] };
};
export type MemberSkillGrantsRequest = {
  agentId: number;
  skills: { id: string; enabled: boolean }[];
};
/** model 为 null = 改回跟随引擎配置。 */
export type MemberModelOverrideRequest = {
  agentId: number;
  model: OrgMemberModelOverride | null;
};
/** reasoningEffort 空 = 改回跟随引擎配置。 */
export type MemberReasoningEffortOverrideRequest = {
  agentId: number;
  reasoningEffort: string;
};
export type DepartmentEngineRequest = {
  departmentId: number;
  engineProfileId: number;
};

export type MemberEngineWrites = {
  setMemberEngine: (
    req: MemberEngineRequest,
  ) => Promise<agent_svc.MemberEngineView | void>;
  setMemberExecConstraint: (
    req: MemberExecConstraintRequest,
  ) => Promise<agent_svc.MemberEngineView | void>;
  setMemberSkillGrants: (
    req: MemberSkillGrantsRequest,
  ) => Promise<agent_svc.MemberEngineView | void>;
  setMemberModelOverride: (
    req: MemberModelOverrideRequest,
  ) => Promise<agent_svc.MemberEngineView | void>;
  setMemberReasoningEffortOverride: (
    req: MemberReasoningEffortOverrideRequest,
  ) => Promise<agent_svc.MemberEngineView | void>;
};

export type DepartmentEngineWrite = (
  req: DepartmentEngineRequest,
) => Promise<department_svc.DepartmentEngineView | void>;

export function engineProfileOption(
  p: engine_profile_svc.EngineProfileItem,
): OrgEngineProfileOption {
  return {
    id: p.id,
    name: p.name,
    runtime: p.type,
    providerName: p.llmProviderName || undefined,
    modelName: p.llmProviderModel || undefined,
    reasoningEffort: p.reasoningEffort || undefined,
    agentCount: p.agentCount,
  };
}

/** 卡下沿「模型」「力度」两行要的那几项：配置自己的模型来源、模型与力度。 */
export function memberModelProfile(
  p: engine_profile_svc.EngineProfileItem,
): OrgMemberModelProfile {
  return {
    name: p.name,
    runtime: p.type,
    providerKey: p.llmProviderKey ?? "",
    modelKey: p.llmModelKey ?? "",
    cliModel: p.defaultModel ?? "",
    reasoningEffort: p.reasoningEffort ?? "",
  };
}

/**
 * 继承链落到的那份配置：清单里有就用清单那份（带模型来源与力度），清单还没到或不含它
 * 时只画解析结果自带的名字与运行时。
 */
export function effectiveOption(
  view: department_svc.EffectiveEngineView | null | undefined,
  options: readonly OrgEngineProfileOption[],
): OrgEngineProfileOption | null {
  if (!view || !view.engineProfileId) return null;
  return (
    options.find((o) => o.id === view.engineProfileId) ?? {
      id: view.engineProfileId,
      name: view.engineProfileName,
      runtime: view.runtimeType,
    }
  );
}

/** 成员「跟随」跟的是谁：有部门跟部门，没有部门（CEO、挂在上级成员下）跟账号默认。 */
export function memberFollow(
  departmentId: number,
  departments: readonly OrgDepartment[],
  fallbackName: string,
): OrgEngineFollow {
  if (departmentId <= 0) return { kind: "accountDefault" };
  const name =
    departments.find((d) => d.id === departmentId)?.name || fallbackName;
  return { kind: "department", name };
}

/** 部门「跟随」跟的是谁：有上级部门跟上级，顶层跟账号默认。 */
export function departmentFollow(parentId: number): OrgEngineFollow {
  return parentId > 0
    ? { kind: "parentDepartment" }
    : { kind: "accountDefault" };
}
