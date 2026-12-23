import type React from "react";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import { LlmProvidersPanel } from "./llm-providers";
import { buildPickerCatalog } from "./model-target-picker";
import type { EngineSettingsPorts, ModelView, ProviderView } from "./ports";

const PROVIDER: ProviderView = {
  id: 7,
  providerKey: "p-7",
  name: "GLM",
  type: "openai-chat",
  baseUrl: "https://example.invalid",
  hasApiKey: true,
  enabled: true,
  defaultModelKey: "m-1",
};

function model(id: number, over: Partial<ModelView>): ModelView {
  return {
    id,
    providerId: 7,
    providerKey: "p-7",
    modelKey: `m-${id}`,
    modelId: `model-${id}`,
    name: "",
    contextWindow: 0,
    maxOutput: 0,
    enabled: true,
    ...over,
  };
}

// 留空跟随资料 / 用户填过 / 资料里也没有。
const FOLLOWS = model(1, {
  modelId: "glm-5.4",
  catalogContextWindow: 1_000_000,
});
const FILLED = model(2, {
  modelId: "glm-5.4-air",
  contextWindow: 600_000,
  catalogContextWindow: 1_000_000,
});
const UNKNOWN = model(3, { modelId: "glm-5.9" });
const MODELS = [FOLLOWS, FILLED, UNKNOWN];

function createPorts(
  overrides: Partial<EngineSettingsPorts> = {},
): EngineSettingsPorts {
  return {
    listProviders: vi.fn().mockResolvedValue([PROVIDER]),
    listModels: vi.fn().mockResolvedValue(MODELS),
    createProvider: vi.fn().mockResolvedValue(PROVIDER),
    updateProvider: vi.fn().mockResolvedValue(PROVIDER),
    deleteProvider: vi.fn().mockResolvedValue(undefined),
    setProviderEnabled: vi.fn().mockResolvedValue(PROVIDER),
    setModelEnabled: vi.fn().mockResolvedValue(FOLLOWS),
    createModels: vi.fn().mockResolvedValue([]),
    updateModel: vi.fn().mockResolvedValue(FOLLOWS),
    deleteModel: vi.fn().mockResolvedValue(undefined),
    setDefaultModel: vi.fn().mockResolvedValue(PROVIDER),
    listEngineProfiles: vi.fn().mockResolvedValue([]),
    createEngineProfile: vi.fn(),
    updateEngineProfile: vi.fn(),
    deleteEngineProfile: vi.fn(),
    engineProfiles: {
      references: vi.fn().mockResolvedValue({ agents: [], departments: [] }),
      setAccountDefault: vi.fn(),
      deviceStatus: vi.fn().mockResolvedValue([]),
    },
    ...overrides,
  };
}

function renderPanel(ports: EngineSettingsPorts): void {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    lng: "en",
    fallbackLng: "en",
    resources: { en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en } },
    react: { useSuspense: false },
  });
  const node: React.ReactNode = <LlmProvidersPanel ports={ports} />;
  render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>);
}

const windowInput = (dialog: HTMLElement) =>
  within(dialog).getByLabelText("Context Window");

describe("provider model context window: empty follows the model catalogue", () => {
  it("Given models left empty, filled and unknown, When listed, Then each shows the number that will really be used", async () => {
    renderPanel(createPorts());
    const rows = within(await screen.findByRole("table")).getAllByRole("row");
    const cells = MODELS.map(
      (m) =>
        within(
          rows.find((r) => within(r).queryAllByText(m.modelId).length > 0)!,
        ).getAllByRole("cell")[2].textContent,
    );
    expect(cells).toEqual(["1M", "600k", "—"]);

    const [provider] = buildPickerCatalog([PROVIDER], new Map([[7, MODELS]]));
    expect(provider.models.map((m) => m.contextWindow)).toEqual([
      1_000_000, 600_000, 0,
    ]);
  });

  it("Given a model left empty, When edited, Then the field stays empty with the number as a placeholder and saving keeps it empty", async () => {
    const lookupModel = vi.fn().mockResolvedValue({
      id: "glm-4.6",
      vendor: "",
      contextWindow: 200_000,
      maxOutput: 0,
      known: false,
    });
    const ports = createPorts({ lookupModel });
    const user = userEvent.setup();
    renderPanel(ports);
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Edit glm-5.4" }));
    const dialog = await screen.findByRole("dialog");
    expect(windowInput(dialog)).toHaveValue(null);
    expect(windowInput(dialog)).toHaveAttribute("placeholder", "1000000");

    // 改了模型 ID:占位换成新名字的长度,而不是留着旧名字的。
    const id = within(dialog).getByLabelText("Model ID");
    fireEvent.change(id, { target: { value: "glm-4.6" } });
    expect(windowInput(dialog)).toHaveAttribute("placeholder", "—");
    fireEvent.blur(id);
    await waitFor(() =>
      expect(windowInput(dialog)).toHaveAttribute("placeholder", "200000"),
    );

    await user.click(
      within(dialog).getByRole("button", { name: "Save changes" }),
    );
    await waitFor(() =>
      expect(ports.updateModel).toHaveBeenCalledWith(
        1,
        expect.objectContaining({ modelId: "glm-4.6", contextWindow: 0 }),
      ),
    );
  });

  it("Given a filled number, When it is cleared, Then the model goes back to following the catalogue", async () => {
    const ports = createPorts();
    const user = userEvent.setup();
    renderPanel(ports);
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Edit glm-5.4-air" }));
    const dialog = await screen.findByRole("dialog");
    expect(windowInput(dialog)).toHaveValue(600_000);
    await user.clear(windowInput(dialog));
    expect(windowInput(dialog)).toHaveAttribute("placeholder", "1000000");
    await user.click(
      within(dialog).getByRole("button", { name: "Save changes" }),
    );
    await waitFor(() =>
      expect(ports.updateModel).toHaveBeenCalledWith(
        2,
        expect.objectContaining({ contextWindow: 0 }),
      ),
    );
  });

  it("Given a catalogue match in the add dialog, Then max output and image input are filled in but the window is only a placeholder", async () => {
    const lookupModel = vi.fn().mockResolvedValue({
      id: "deepseek-v4",
      vendor: "deepseek",
      contextWindow: 1_000_000,
      maxOutput: 8192,
      textOnly: true,
    });
    const ports = createPorts({ lookupModel });
    const user = userEvent.setup();
    renderPanel(ports);
    await screen.findByRole("table");
    await user.click(
      screen.getByRole("button", { name: "Add model manually" }),
    );
    const dialog = await screen.findByRole("dialog");
    const id = within(dialog).getByLabelText("Model ID");
    fireEvent.change(id, { target: { value: "deepseek-v4" } });
    fireEvent.blur(id);
    await waitFor(() =>
      expect(windowInput(dialog)).toHaveAttribute("placeholder", "1000000"),
    );
    expect(windowInput(dialog)).toHaveValue(null);
    expect(within(dialog).getByLabelText("Max Output Tokens")).toHaveValue(
      8192,
    );
    const note = within(dialog).getByText(/built-in catalog matched/i);
    expect(note).toHaveTextContent(/max output and image input/i);
    expect(note).not.toHaveTextContent(/context window/i);

    await user.click(within(dialog).getByRole("button", { name: "Add" }));
    await waitFor(() =>
      expect(ports.createModels).toHaveBeenCalledWith(7, [
        expect.objectContaining({
          modelId: "deepseek-v4",
          contextWindow: 0,
          maxOutput: 8192,
        }),
      ]),
    );
  });

  it("Given only the length is known for a name, When added, Then what the user typed for max output is left alone and nothing claims a match", async () => {
    const lookupModel = vi.fn().mockResolvedValue({
      id: "relay[1m]",
      vendor: "",
      contextWindow: 1_000_000,
      maxOutput: 0,
      known: false,
    });
    const ports = createPorts({ lookupModel });
    const user = userEvent.setup();
    renderPanel(ports);
    await screen.findByRole("table");
    await user.click(
      screen.getByRole("button", { name: "Add model manually" }),
    );
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Max Output Tokens"), {
      target: { value: "5000" },
    });
    const id = within(dialog).getByLabelText("Model ID");
    fireEvent.change(id, { target: { value: "relay[1m]" } });
    fireEvent.blur(id);
    await waitFor(() =>
      expect(windowInput(dialog)).toHaveAttribute("placeholder", "1000000"),
    );
    expect(within(dialog).getByLabelText("Max Output Tokens")).toHaveValue(
      5000,
    );
    expect(
      within(dialog).queryByText(/built-in catalog matched/i),
    ).not.toBeInTheDocument();
  });

  it("Given discovered models, When imported, Then the listed length is shown but saved empty", async () => {
    const ports = createPorts({
      discoverModels: vi.fn().mockResolvedValue([
        {
          id: "glm-6",
          vendor: "glm",
          contextWindow: 1_000_000,
          maxOutput: 4,
        },
      ]),
    });
    const user = userEvent.setup();
    renderPanel(ports);
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Discover models" }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText(/1M ctx/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: /Import 1/ }));
    await waitFor(() =>
      expect(ports.createModels).toHaveBeenCalledWith(7, [
        expect.objectContaining({
          modelId: "glm-6",
          contextWindow: 0,
          maxOutput: 4,
        }),
      ]),
    );
  });

  it("Given a new provider, When models are fetched or typed in, Then the lengths are placeholders and only a typed number is saved", async () => {
    const ports = createPorts({
      listProviders: vi.fn().mockResolvedValue([]),
      previewModels: vi.fn().mockResolvedValue([
        { id: "glm-5.4", vendor: "", contextWindow: 1_000_000, maxOutput: 0 },
        { id: "glm-4.6", vendor: "", contextWindow: 200_000, maxOutput: 0 },
      ]),
      lookupModel: vi.fn().mockResolvedValue({
        id: "gpt-5.4",
        vendor: "",
        contextWindow: 400_000,
        maxOutput: 0,
        known: false,
      }),
    });
    const user = userEvent.setup();
    renderPanel(ports);
    await user.click(
      await screen.findByRole("button", { name: /Add First Provider/i }),
    );
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Name"), {
      target: { value: "GLM" },
    });
    fireEvent.change(within(dialog).getByLabelText("API Key"), {
      target: { value: "k" },
    });
    await user.click(
      within(dialog).getByRole("button", { name: "Fetch models" }),
    );
    const windows = () => within(dialog).getAllByLabelText("Context");
    await waitFor(() => expect(windows()).toHaveLength(2));
    expect(windows()[0]).toHaveValue(null);
    expect(windows()[0]).toHaveAttribute("placeholder", "1000000");

    await user.click(within(dialog).getByRole("button", { name: "Add model" }));
    const typed = within(dialog).getAllByLabelText("Model ID")[2];
    fireEvent.change(typed, { target: { value: "gpt-5.4" } });
    fireEvent.blur(typed);
    await waitFor(() =>
      expect(windows()[2]).toHaveAttribute("placeholder", "400000"),
    );
    fireEvent.change(windows()[1], { target: { value: "150000" } });

    await user.click(within(dialog).getAllByRole("radio")[0]);
    await user.click(within(dialog).getByRole("button", { name: "Create" }));
    await waitFor(() =>
      expect(ports.createProvider).toHaveBeenCalledWith(
        expect.objectContaining({
          models: [
            expect.objectContaining({ modelId: "glm-5.4", contextWindow: 0 }),
            expect.objectContaining({
              modelId: "glm-4.6",
              contextWindow: 150_000,
            }),
            expect.objectContaining({ modelId: "gpt-5.4", contextWindow: 0 }),
          ],
        }),
      ),
    );
  });
});
