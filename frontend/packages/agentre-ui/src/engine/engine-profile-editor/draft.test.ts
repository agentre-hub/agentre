import { describe, expect, it, vi } from "vitest";

import type { EngineProfile, Translate } from "../engine-profiles-shared";

import {
  buildEngineProfileDraft,
  changedEngineProfileFields,
  saveEngineProfileDraft,
  type EngineProfileDraft,
  type EngineProfileDraftFields,
} from "./draft";

function draft(
  overrides: Partial<EngineProfileDraft> = {},
): EngineProfileDraft {
  return {
    type: "claudecode",
    name: "Claude Code",
    llmProviderKey: "",
    llmModelKey: "",
    modelRoutes: {} as EngineProfileDraft["modelRoutes"],
    sandbox: "",
    approval: "",
    envJson: "",
    reasoningEffort: "" as EngineProfileDraft["reasoningEffort"],
    defaultPermissionMode: "",
    defaultModel: "",
    openClawGatewayUrl: "",
    openClawAgentId: "",
    openClawDefaultModel: "",
    openClawSessionMode: "",
    hermesUrl: "",
    hermesAuthProvider: "",
    hermesUserId: "",
    ...overrides,
  };
}

function bridge() {
  return {
    CreateEngineProfile: vi.fn(),
    CreateOpenClawEngineProfile: vi.fn(),
    UpdateEngineProfile: vi.fn(),
    UpdateOpenClawEngineProfile: vi.fn(),
  };
}

const t = ((key: string) => key) as unknown as Translate;

describe("saveEngineProfileDraft", () => {
  // 端口契约里 EngineProfileInput.type 是必填：宿主可以据此判断能不能落这一类后端。
  it("编辑保存时把后端类型一并交给 UpdateEngineProfile", async () => {
    const editing = { id: 7, type: "claudecode" } as EngineProfile;
    const ports = bridge();

    await saveEngineProfileDraft({
      draft: draft(),
      baseline: draft(),
      state: { kind: "edit", backend: editing },
      editing,
      openClawToken: "",
      clearOpenClawToken: false,
      bridge: ports,
      onSaved: vi.fn(),
      t,
    });

    expect(ports.UpdateEngineProfile).toHaveBeenCalledWith(
      expect.objectContaining({ id: 7, type: "claudecode" }),
    );
  });

  it("OpenClaw 的编辑保存同样带上类型", async () => {
    const editing = { id: 8, type: "openclaw" } as EngineProfile;
    const ports = bridge();

    await saveEngineProfileDraft({
      draft: draft({ type: "openclaw" }),
      baseline: draft({ type: "openclaw" }),
      state: { kind: "edit", backend: editing },
      editing,
      openClawToken: "token",
      clearOpenClawToken: false,
      bridge: ports,
      onSaved: vi.fn(),
      t,
    });

    expect(ports.UpdateOpenClawEngineProfile).toHaveBeenCalledWith(
      expect.objectContaining({ id: 8, type: "openclaw" }),
      "token",
      false,
    );
  });
});

describe("changedEngineProfileFields", () => {
  it("Given an edit baseline, When the name and a Claude tier route differ, Then both are named, the route under config", () => {
    const baseline = draft({ name: "Claude Code" });
    const next = draft({
      name: "Claude Code (work)",
      modelRoutes: {
        OPUS: { providerKey: "anthropic", modelKey: "opus" },
      } as EngineProfileDraft["modelRoutes"],
    });

    expect(changedEngineProfileFields(baseline, next)).toEqual([
      "name",
      "config.modelRoutes",
    ]);
  });

  it("Given no baseline (create), When the env table is empty, Then envJson is not reported as populated", () => {
    expect(
      changedEngineProfileFields(null, draft({ envJson: "{}", name: "" })),
    ).toEqual(["type"]);
  });
});

function fields(
  overrides: Partial<EngineProfileDraftFields> = {},
): EngineProfileDraftFields {
  return {
    type: "codex",
    name: "codex",
    llmProviderKey: "",
    llmModelKey: "",
    routes: {
      OPUS: { providerKey: "", modelKey: "" },
      SONNET: { providerKey: "", modelKey: "" },
      HAIKU: { providerKey: "", modelKey: "" },
    },
    sandbox: "",
    approval: "",
    envEntries: [],
    reasoningEffort: "",
    defaultPermissionMode: "",
    defaultModel: "",
    openClawGatewayURL: "",
    openClawAgentID: "",
    openClawDefaultModel: "",
    hermesUrl: "",
    hermesAuthProvider: "",
    hermesUserId: "",
    ...overrides,
  };
}

describe("buildEngineProfileDraft default model", () => {
  // spec 2026-10-26 决策 7：CLI 登录态下三种 CLI 都能存一个默认模型，codex 用自己的
  // 模型 id、pi 用 "provider/id"；绑定供应商期间该值保留但被忽略。
  it("Given a codex backend, When a CLI model is chosen, Then defaultModel is kept (trimmed) instead of cleared", () => {
    expect(
      buildEngineProfileDraft(
        fields({ type: "codex", defaultModel: " gpt-6-luna " }),
      ).defaultModel,
    ).toBe("gpt-6-luna");
  });

  it("Given a pi-agent backend, When a CLI model is chosen, Then defaultModel is kept as provider/id", () => {
    expect(
      buildEngineProfileDraft(
        fields({ type: "piagent", defaultModel: " zhipu/glm-5.3 " }),
      ).defaultModel,
    ).toBe("zhipu/glm-5.3");
  });

  it("Given a Claude Code backend, Then defaultModel is still kept", () => {
    expect(
      buildEngineProfileDraft(
        fields({ type: "claudecode", defaultModel: " sonnet " }),
      ).defaultModel,
    ).toBe("sonnet");
  });

  it("Given a backend that has no CLI model binding, Then defaultModel is cleared", () => {
    expect(
      buildEngineProfileDraft(fields({ type: "builtin", defaultModel: "x" }))
        .defaultModel,
    ).toBe("");
    expect(
      buildEngineProfileDraft(fields({ type: "openclaw", defaultModel: "x" }))
        .defaultModel,
    ).toBe("");
  });
});
