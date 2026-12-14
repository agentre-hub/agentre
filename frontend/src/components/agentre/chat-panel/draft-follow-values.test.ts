import { describe, expect, it } from "vitest";

import { draftFollowValues } from "./draft-follow-values";

// 成员生效的是 3 号配置，成员覆盖把它跑成 m-opus / xhigh；5 号是另一份配置（m-haiku / low）。
const agent = {
  engineProfileId: 3,
  agentCLIModel: "opus",
  llmProviderKey: "prov-a",
  llmModelKey: "m-opus",
  reasoningEffort: "xhigh",
};
const otherEngine = {
  defaultModel: "haiku",
  llmProviderKey: "prov-b",
  llmModelKey: "m-haiku",
  reasoningEffort: "low",
};

describe("draftFollowValues", () => {
  it("Given 派发计划已到 When 取跟随值 Then 用计划算好的那一份", () => {
    expect(
      draftFollowValues({
        target: {
          cliModel: "c",
          llmProviderKey: "p",
          llmModelKey: "m",
          reasoningEffort: "high",
        },
        engineOverride: 5,
        agent,
        engine: otherEngine,
      }),
    ).toEqual({
      cliModel: "c",
      providerKey: "p",
      modelKey: "m",
      reasoningEffort: "high",
    });
  });

  // 计划还没回来（看板种子刚带着引擎配置打开）或没有设备能跑所选配置（计划为 null）时，换用了
  // 另一份配置的草稿跟的是那份配置本身，而不是成员覆盖之后的值。
  it.each([undefined, null])(
    "Given 换用了另一份配置且计划为 %s When 取跟随值 Then 是那份配置自己的值",
    (target) => {
      expect(
        draftFollowValues({
          target,
          engineOverride: 5,
          agent,
          engine: otherEngine,
        }),
      ).toEqual({
        cliModel: "haiku",
        providerKey: "prov-b",
        modelKey: "m-haiku",
        reasoningEffort: "low",
      });
    },
  );

  it("Given 没换用配置且计划未到 When 取跟随值 Then 是成员覆盖之后的值", () => {
    expect(
      draftFollowValues({
        target: undefined,
        engineOverride: 0,
        agent,
        engine: undefined,
      }),
    ).toEqual({
      cliModel: "opus",
      providerKey: "prov-a",
      modelKey: "m-opus",
      reasoningEffort: "xhigh",
    });
  });

  it("Given 换用的正是成员生效的那份 When 取跟随值 Then 仍是成员覆盖之后的值", () => {
    expect(
      draftFollowValues({
        target: null,
        engineOverride: 3,
        agent,
        engine: otherEngine,
      }).modelKey,
    ).toBe("m-opus");
  });

  it("Given 没换用配置且成员也没有生效配置 When 取跟随值 Then 不当作跟随成员（与 Go 同口径）", () => {
    expect(
      draftFollowValues({
        target: undefined,
        engineOverride: 0,
        agent: { ...agent, engineProfileId: 0 },
        engine: undefined,
      }),
    ).toEqual({
      cliModel: undefined,
      providerKey: undefined,
      modelKey: undefined,
      reasoningEffort: "",
    });
  });
});
