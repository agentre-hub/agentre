import { describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  listCLIModels: vi.fn(),
}));
vi.mock("../../../wailsjs/go/app/App", () => ({
  ListCLIModels: mocks.listCLIModels,
}));

import { listCLIModels } from "./cli-models-port";

describe("desktop CLI model adapter", () => {
  it("Given CLI wire fields, When the shared editor queries, Then display names and model identities are mapped without losing groups, legacy or errors", async () => {
    mocks.listCLIModels.mockResolvedValue({
      models: [
        {
          value: "sonnet",
          displayName: "CLI Sonnet",
          modelId: "actual-id",
          group: "account",
          legacy: true,
        },
      ],
      effectiveValue: "sonnet",
      effectiveModelId: "actual-id",
      error: "raw error",
    });
    const result = await listCLIModels({
      backendId: 7,
      refresh: true,
    });
    expect(mocks.listCLIModels).toHaveBeenCalledWith({
      backendId: 7,
      refresh: true,
    });
    expect(result).toEqual({
      models: [
        {
          value: "sonnet",
          label: "CLI Sonnet",
          modelId: "actual-id",
          group: "account",
          legacy: true,
        },
      ],
      effectiveValue: "sonnet",
      effectiveModelId: "actual-id",
      error: "raw error",
    });
  });
});
