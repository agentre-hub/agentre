import { describe, expect, it } from "vitest";
import type { TaskFormValue } from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";

import { planStartSession, startSessionText } from "../start-session";

function makeTask(overrides: Partial<TaskFormValue> = {}): TaskFormValue {
  return {
    id: 12,
    title: "实现本地分支审阅",
    description: "按规格补全侧边工具窗与单文件 diff",
    stage: "todo",
    projectId: 3,
    assigneeAgentId: 7,
    labelIds: [],
    engineProfileId: null,
    deviceFingerprint: "",
    llmProviderKey: "",
    llmModelKey: "",
    ...overrides,
  };
}

describe("board/start-session", () => {
  it("appends the agrctl review hint line to startSessionText by default", () => {
    const hint = i18n.t("issues.startSession.reviewHint");
    const withBody = startSessionText(makeTask());
    expect(withBody).toBe(
      `实现本地分支审阅\n\n按规格补全侧边工具窗与单文件 diff\n\n${hint}`,
    );

    const titleOnly = startSessionText(makeTask({ description: "   " }));
    expect(titleOnly).toBe(`实现本地分支审阅\n\n${hint}`);
  });

  it("omits the agrctl review hint when the target engine is known to be builtin", () => {
    const hint = i18n.t("issues.startSession.reviewHint");
    const plan = planStartSession(
      makeTask(),
      [{ id: 7, chattable: true, backendType: "builtin" }],
      null,
    );
    expect(plan).not.toBeNull();
    expect(plan!.seed.text).not.toContain(hint);
    expect(plan!.seed.text).toBe(
      "实现本地分支审阅\n\n按规格补全侧边工具窗与单文件 diff",
    );
  });

  it("includes the agrctl review hint when the target engine can run agrctl or overrides engineProfileId", () => {
    const hint = i18n.t("issues.startSession.reviewHint");
    const ccPlan = planStartSession(
      makeTask(),
      [{ id: 7, chattable: true, backendType: "claudecode" }],
      null,
    );
    expect(ccPlan?.seed.text).toContain(hint);

    // 任务指定了 engineProfileId 覆盖默认引擎时，不知道覆盖后的引擎类型，保留提示
    const overridePlan = planStartSession(
      makeTask({ engineProfileId: 99 }),
      [{ id: 7, chattable: true, backendType: "builtin" }],
      null,
    );
    expect(overridePlan?.seed.text).toContain(hint);
  });
});
