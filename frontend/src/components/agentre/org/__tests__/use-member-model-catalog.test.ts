import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { engine_profile_svc } from "../../../../../wailsjs/go/models";

const app = vi.hoisted(() => ({
  ListLLMProviders: vi.fn(),
  ListLLMModels: vi.fn(),
  ListEngineProfileCLIModels: vi.fn(),
}));
vi.mock("../../../../../wailsjs/go/app/App", async (importActual) => ({
  ...(await importActual<Record<string, unknown>>()),
  ...app,
}));

// 模型目录随 config:changed / sync:applied 静默重读：这里只要事件订阅不真的碰 window.runtime。
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn(() => vi.fn()),
}));

import { useMemberModelCatalog } from "../use-member-model-catalog";

function cliProfile(id: number) {
  return {
    id,
    name: `cli-${id}`,
    type: "claudecode",
    llmProviderKey: "",
  } as engine_profile_svc.EngineProfileItem;
}

beforeEach(() => {
  vi.clearAllMocks();
  app.ListLLMProviders.mockResolvedValue({ items: [] });
});

describe("useMemberModelCatalog", () => {
  // 成员生效的 CLI 配置从 A 换成 B（换引擎、换部门）后，B 的目录还没回来之前不能拿 A 的目录
  // 去解析 B 的 CLI 模型 —— 两份配置可以是不同的 CLI，型号名与「CLI 默认」都对不上。
  it("Given A 的 CLI 目录已读到 When 生效配置换成 B 而 B 的目录还在读 Then 不再交出 A 的目录", async () => {
    app.ListEngineProfileCLIModels.mockResolvedValueOnce({
      models: [{ value: "opus", displayName: "Opus A", modelId: "a-opus" }],
      effectiveValue: "opus",
      effectiveModelId: "a-opus",
    });
    const { result, rerender } = renderHook(
      ({ profile }) => useMemberModelCatalog(profile, ""),
      { initialProps: { profile: cliProfile(1) } },
    );
    await waitFor(() =>
      expect(result.current.cliCatalog?.models?.[0]?.label).toBe("Opus A"),
    );

    app.ListEngineProfileCLIModels.mockReturnValueOnce(new Promise(() => {}));
    rerender({ profile: cliProfile(2) });

    await waitFor(() => expect(result.current.cliCatalogLoading).toBe(true));
    expect(result.current.cliCatalog?.models ?? []).toEqual([]);
    expect(result.current.cliCatalog?.effectiveValue).toBeUndefined();
  });
});
