import { describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  listEngineProfileCLIModels: vi.fn(),
}));
vi.mock("../../../wailsjs/go/app/App", () => ({
  ListEngineProfileCLIModels: mocks.listEngineProfileCLIModels,
}));

import { engineProfileCLIModelsOn } from "./cli-models-port";

describe("desktop CLI model adapter", () => {
  it("Given CLI wire fields, When the catalog is queried on a device, Then the request names that profile and device and display names and model identities are mapped without losing groups, legacy or errors", async () => {
    mocks.listEngineProfileCLIModels.mockResolvedValue({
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
    const result = await engineProfileCLIModelsOn("sha256:box")({
      engineProfileId: 7,
      refresh: true,
    });
    expect(mocks.listEngineProfileCLIModels).toHaveBeenCalledWith(
      expect.objectContaining({
        engineProfileId: 7,
        device: "sha256:box",
        refresh: true,
      }),
    );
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
