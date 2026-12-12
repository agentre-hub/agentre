import { vi } from "vitest";

import type { MemberEngineWrites } from "../member-engine";

// 渲染成员 / 部门详情的用例里，那些不看「执行」栏的只需要一组什么都不做的引擎写口。
export function noEngineWrites(): MemberEngineWrites {
  return {
    setMemberEngine: vi.fn().mockResolvedValue(undefined),
    setMemberExecConstraint: vi.fn().mockResolvedValue(undefined),
    setMemberSkillGrants: vi.fn().mockResolvedValue(undefined),
    setMemberModelOverride: vi.fn().mockResolvedValue(undefined),
    setMemberReasoningEffortOverride: vi.fn().mockResolvedValue(undefined),
  };
}
