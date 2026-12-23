import { describe, expect, it, vi } from "vitest";

/** 模型的上下文窗口怎样从 Wails 绑定过到共享面板的端口。 */
const mocks = vi.hoisted(() => ({ listModels: vi.fn(), lookupModel: vi.fn() }));

vi.mock("../../../../wailsjs/go/app/App", () => ({
  ListLLMModels: mocks.listModels,
  LookupLLMModel: mocks.lookupModel,
}));

import { createDesktopEngineSettingsPorts } from "../engine-ports-desktop";

describe("desktop engine ports: model context window", () => {
  it("Given a model left empty, When listed, Then the filled value stays 0 and the catalogue number is handed over separately", async () => {
    mocks.listModels.mockResolvedValue({
      items: [
        {
          id: 1,
          modelId: "glm-5.4",
          contextWindow: 0,
          catalogContextWindow: 1_000_000,
        },
      ],
    });
    const [model] = await createDesktopEngineSettingsPorts().listModels(7);
    expect(model).toMatchObject({
      contextWindow: 0,
      catalogContextWindow: 1_000_000,
    });
  });

  it("Given a name of which only the length is known, When looked up, Then the length is returned and marked as nothing else known", async () => {
    const ports = createDesktopEngineSettingsPorts();
    mocks.lookupModel.mockResolvedValue({
      known: false,
      contextWindow: 1_000_000,
      maxOutput: 0,
    });
    await expect(ports.lookupModel!("relay[1m]")).resolves.toMatchObject({
      contextWindow: 1_000_000,
      known: false,
    });
    mocks.lookupModel.mockResolvedValue({ known: false, contextWindow: 0 });
    await expect(ports.lookupModel!("glm-5.9")).resolves.toBeNull();
  });
});
