import type React from "react";
import {
  act,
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
import { TouchProvider } from "../ui/touch";
import { LlmProvidersPanel } from "./llm-providers";
import { ModelTargetPicker, buildPickerCatalog } from "./model-target-picker";
import type { EngineSettingsPorts, ModelView, ProviderView } from "./ports";

const PROVIDER: ProviderView = {
  id: 7,
  providerKey: "p-7",
  name: "DeepSeek",
  type: "openai-chat",
  baseUrl: "https://api.deepseek.com",
  maskedApiKey: "••••1234",
  hasApiKey: true,
  enabled: true,
  defaultModelKey: "m-1",
};

const MODELS: ModelView[] = [
  {
    id: 1,
    providerId: 7,
    providerKey: "p-7",
    modelKey: "m-1",
    modelId: "deepseek-chat",
    name: "DeepSeek Chat",
    contextWindow: 128000,
    maxOutput: 8192,
    textOnly: false,
    enabled: true,
  },
  {
    id: 2,
    providerId: 7,
    providerKey: "p-7",
    modelKey: "m-2",
    modelId: "deepseek-reasoner",
    name: "DeepSeek Reasoner",
    contextWindow: 128000,
    maxOutput: 8192,
    textOnly: true,
    enabled: true,
  },
];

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
    setModelEnabled: vi.fn().mockResolvedValue(MODELS[0]),
    createModels: vi.fn().mockResolvedValue([]),
    updateModel: vi.fn().mockImplementation(async (_id, input) => ({
      ...MODELS[0],
      ...input,
    })),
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

function renderWithTranslations(
  node: React.ReactNode,
  lng: "en" | "zh-CN" = "en",
) {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    lng,
    fallbackLng: "en",
    resources: {
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
    },
    react: { useSuspense: false },
  });
  return render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>);
}

describe("model image input capability UI", () => {
  it("Given models with and without textOnly, When rendered in ModelsTable and touch ModelsList, Then only textOnly models show the Text only badge", async () => {
    const ports = createPorts();
    const { unmount } = renderWithTranslations(
      <LlmProvidersPanel ports={ports} />,
    );

    const table = await screen.findByRole("table");
    const rows = within(table).getAllByRole("row");
    const chatRow = rows.find((r) => r.textContent?.includes("deepseek-chat"))!;
    const reasonerRow = rows.find((r) =>
      r.textContent?.includes("deepseek-reasoner"),
    )!;
    expect(within(chatRow).queryByText("Text only")).toBeNull();
    expect(within(reasonerRow).getByText("Text only")).toBeInTheDocument();
    unmount();

    renderWithTranslations(
      <TouchProvider touch={true}>
        <LlmProvidersPanel ports={ports} layer="detail" selectedId={7} />
      </TouchProvider>,
    );
    const list = await screen.findByRole("list", { name: /models/i });
    const items = within(list).getAllByRole("listitem");
    const chatItem = items.find((i) =>
      i.textContent?.includes("deepseek-chat"),
    )!;
    const reasonerItem = items.find((i) =>
      i.textContent?.includes("deepseek-reasoner"),
    )!;
    expect(within(chatItem).queryByText("Text only")).toBeNull();
    expect(within(reasonerItem).getByText("Text only")).toBeInTheDocument();
  });

  it("Given a model in ModelEditDialog, When toggling Supports image input and saving, Then updateModel receives the updated textOnly flag", async () => {
    const updateModel = vi
      .fn()
      .mockResolvedValue({ ...MODELS[1], textOnly: false });
    const ports = createPorts({ updateModel });
    const user = userEvent.setup();
    renderWithTranslations(<LlmProvidersPanel ports={ports} />);

    await screen.findByRole("table");
    await user.click(
      screen.getByRole("button", { name: /Edit deepseek-reasoner/i }),
    );
    const dialog = await screen.findByRole("dialog");
    const sw = within(dialog).getByRole("switch", {
      name: "Supports image input",
    });
    expect(sw).not.toBeChecked();

    // Clicking the label text toggles the switch as well.
    await user.click(within(dialog).getByText("Supports image input"));
    expect(sw).toBeChecked();

    await user.click(
      within(dialog).getByRole("button", { name: "Save changes" }),
    );
    await waitFor(() => {
      expect(updateModel).toHaveBeenCalledWith(
        2,
        expect.objectContaining({ textOnly: false }),
      );
    });
  });

  it("Given AddModelDialog with lookupModel, When a textOnly model matches, Then switch turns off, hint mentions image input, and user overrides are preserved on re-blur", async () => {
    const lookupModel = vi.fn().mockResolvedValue({
      id: "deepseek-reasoner",
      name: "deepseek",
      vendor: "deepseek",
      contextWindow: 128000,
      maxOutput: 8192,
      textOnly: true,
    });
    const createModels = vi.fn().mockResolvedValue([]);
    const ports = createPorts({ lookupModel, createModels });
    const user = userEvent.setup();
    renderWithTranslations(<LlmProvidersPanel ports={ports} />);

    await screen.findByRole("table");
    await user.click(
      screen.getByRole("button", { name: "Add model manually" }),
    );
    const dialog = await screen.findByRole("dialog");

    const sw = within(dialog).getByRole("switch", {
      name: "Supports image input",
    });
    expect(sw).toBeChecked();

    const modelIdInput = within(dialog).getByLabelText("Model ID");
    fireEvent.change(modelIdInput, { target: { value: "deepseek-reasoner" } });
    fireEvent.blur(modelIdInput);

    await waitFor(() => {
      expect(lookupModel).toHaveBeenCalledWith("deepseek-reasoner");
      expect(sw).not.toBeChecked();
    });
    expect(
      within(dialog).getByText(/context window, max output, and image input/i),
    ).toBeInTheDocument();

    // User flips it back on; blurring the same ID again must not overwrite.
    await user.click(sw);
    expect(sw).toBeChecked();
    fireEvent.blur(modelIdInput);
    expect(sw).toBeChecked();

    await user.click(within(dialog).getByRole("button", { name: "Add" }));
    await waitFor(() => {
      expect(createModels).toHaveBeenCalledWith(7, [
        expect.objectContaining({
          modelId: "deepseek-reasoner",
          textOnly: false,
        }),
      ]);
    });
  });

  it("Given DiscoverDialog, When discovered models include textOnly items, Then Text only badge is shown and textOnly is preserved on import", async () => {
    const discoverModels = vi.fn().mockResolvedValue([
      {
        id: "r1-text",
        vendor: "deepseek",
        contextWindow: 64000,
        maxOutput: 8192,
        textOnly: true,
      },
      {
        id: "vl-vision",
        vendor: "deepseek",
        contextWindow: 64000,
        maxOutput: 8192,
        textOnly: false,
      },
    ]);
    const createModels = vi.fn().mockResolvedValue([]);
    const ports = createPorts({ discoverModels, createModels });
    const user = userEvent.setup();
    renderWithTranslations(<LlmProvidersPanel ports={ports} />);

    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Discover models" }));
    const dialog = await screen.findByRole("dialog");

    await within(dialog).findByText("r1-text");
    const textOnlyBadges = within(dialog).getAllByText("Text only");
    expect(textOnlyBadges).toHaveLength(1);

    await user.click(within(dialog).getByRole("button", { name: /Import 2/i }));
    await waitFor(() => {
      expect(createModels).toHaveBeenCalledWith(
        7,
        expect.arrayContaining([
          expect.objectContaining({ modelId: "r1-text", textOnly: true }),
          expect.objectContaining({ modelId: "vl-vision", textOnly: false }),
        ]),
      );
    });
  });

  it("Given Create Provider dialog without previewModels port, Then Fetch models is hidden and empty copy only mentions Add model", async () => {
    const ports = createPorts({ listProviders: vi.fn().mockResolvedValue([]) });
    const user = userEvent.setup();
    renderWithTranslations(<LlmProvidersPanel ports={ports} />);

    await user.click(
      await screen.findByRole("button", { name: /Add First Provider/i }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).queryByRole("button", { name: "Fetch models" }),
    ).toBeNull();
    expect(
      within(dialog).getByText(/Use Add model to enter one manually/i),
    ).toBeInTheDocument();

    // Manually added row defaults to image input enabled and can be toggled.
    await user.click(within(dialog).getByRole("button", { name: "Add model" }));
    const toggle = within(dialog).getByRole("button", {
      name: /#1.*Supports image input/i,
    });
    expect(toggle).toHaveAttribute("aria-pressed", "true");
    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-pressed", "false");
  });

  it("Given ModelTargetPicker with textOnly and multimodal models, When opened, Then only textOnly fixed rows show the Text only badge", async () => {
    const catalog = buildPickerCatalog([PROVIDER], new Map([[7, MODELS]]));
    expect(catalog[0].models[1].textOnly).toBe(true);

    const user = userEvent.setup();
    renderWithTranslations(
      <ModelTargetPicker
        scenario="chat"
        backendType="piagent"
        catalog={catalog}
        selected={{ providerKey: "p-7", modelKey: "m-1" }}
        onChange={vi.fn()}
      />,
    );

    await user.click(screen.getByRole("button"));
    const listbox = await screen.findByRole("listbox");
    const options = within(listbox).getAllByRole("option");
    const chatOpt = options.find((o) =>
      o.textContent?.includes("deepseek-chat"),
    )!;
    const reasonerOpt = options.find((o) =>
      o.textContent?.includes("deepseek-reasoner"),
    )!;
    expect(within(chatOpt).queryByText("Text only")).toBeNull();
    expect(within(reasonerOpt).getByText("Text only")).toBeInTheDocument();
  });

  it("Given a slow lookupModel in AddModelDialog, When modelId changes or the dialog closes and reopens before it resolves, Then the stale lookup result is ignored", async () => {
    let resolveFirst!: (
      value: Awaited<
        ReturnType<NonNullable<EngineSettingsPorts["lookupModel"]>>
      >,
    ) => void;
    let resolveSecond!: (
      value: Awaited<
        ReturnType<NonNullable<EngineSettingsPorts["lookupModel"]>>
      >,
    ) => void;
    const lookupModel = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveSecond = resolve;
          }),
      );
    const ports = createPorts({ lookupModel });
    const user = userEvent.setup();
    renderWithTranslations(<LlmProvidersPanel ports={ports} />);

    await screen.findByRole("table");
    await user.click(
      screen.getByRole("button", { name: "Add model manually" }),
    );
    let dialog = await screen.findByRole("dialog");

    // 场景 A：查询在途时用户改了 modelId，晚到的旧结果不得覆写字段。
    const modelIdInput = within(dialog).getByLabelText("Model ID");
    fireEvent.change(modelIdInput, { target: { value: "deepseek-reasoner" } });
    fireEvent.blur(modelIdInput);
    expect(lookupModel).toHaveBeenCalledWith("deepseek-reasoner");

    fireEvent.change(modelIdInput, { target: { value: "my-vision-model" } });
    await act(async () => {
      resolveFirst({
        id: "deepseek-reasoner",
        name: "deepseek",
        vendor: "deepseek",
        contextWindow: 128000,
        maxOutput: 8192,
        textOnly: true,
      });
    });

    expect(
      within(dialog).getByRole("switch", { name: "Supports image input" }),
    ).toBeChecked();
    expect(within(dialog).getByLabelText("Context Window")).toHaveValue(null);
    expect(within(dialog).getByLabelText("Max Output Tokens")).toHaveValue(
      null,
    );

    // 场景 B：查询在途时关闭再重开对话框，晚到的旧结果不得污染新开的表单。
    fireEvent.blur(modelIdInput);
    expect(lookupModel).toHaveBeenCalledWith("my-vision-model");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await user.click(
      screen.getByRole("button", { name: "Add model manually" }),
    );
    dialog = await screen.findByRole("dialog");

    await act(async () => {
      resolveSecond({
        id: "my-vision-model",
        name: "deepseek",
        vendor: "deepseek",
        contextWindow: 64000,
        maxOutput: 4096,
        textOnly: true,
      });
    });

    expect(
      within(dialog).getByRole("switch", { name: "Supports image input" }),
    ).toBeChecked();
    expect(within(dialog).getByLabelText("Context Window")).toHaveValue(null);
  });

  it("Given a slow previewModels in Create Provider dialog, When provider type changes or the dialog closes and reopens, Then fetching resets and the stale response is discarded", async () => {
    let resolveFirst!: (
      value: Awaited<
        ReturnType<NonNullable<EngineSettingsPorts["previewModels"]>>
      >,
    ) => void;
    let resolveSecond!: (
      value: Awaited<
        ReturnType<NonNullable<EngineSettingsPorts["previewModels"]>>
      >,
    ) => void;
    const previewModels = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveSecond = resolve;
          }),
      );
    const ports = createPorts({
      listProviders: vi.fn().mockResolvedValue([]),
      previewModels,
    });
    const user = userEvent.setup();
    renderWithTranslations(<LlmProvidersPanel ports={ports} />);

    await user.click(
      await screen.findByRole("button", { name: /Add First Provider/i }),
    );
    let dialog = await screen.findByRole("dialog");

    // 场景 A：拉取在途时切走供应商类型，按钮立即恢复可点，旧响应到达后不得填入列表。
    await user.click(
      within(dialog).getByRole("button", { name: "Fetch models" }),
    );
    expect(
      within(dialog).getByRole("button", { name: "Fetch models" }),
    ).toBeDisabled();

    const typeTrigger = within(dialog).getByRole("combobox");
    typeTrigger.focus();
    await user.keyboard("{ArrowDown}");
    await user.click(
      await screen.findByRole("option", { name: /OpenAI \/ Compatible/i }),
    );

    expect(
      within(dialog).getByRole("button", { name: "Fetch models" }),
    ).toBeEnabled();

    await act(async () => {
      resolveFirst([
        {
          id: "claude-stale",
          name: "anthropic",
          vendor: "anthropic",
          contextWindow: 200000,
          maxOutput: 8192,
          textOnly: false,
        },
      ]);
    });

    expect(within(dialog).queryByDisplayValue("claude-stale")).toBeNull();

    // 场景 B：拉取在途时关闭并重开新建弹窗，新弹窗不得卡在 fetching 态，旧响应不得写回。
    await user.click(
      within(dialog).getByRole("button", { name: "Fetch models" }),
    );
    expect(
      within(dialog).getByRole("button", { name: "Fetch models" }),
    ).toBeDisabled();

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await user.click(
      await screen.findByRole("button", { name: /Add First Provider/i }),
    );
    dialog = await screen.findByRole("dialog");

    expect(
      within(dialog).getByRole("button", { name: "Fetch models" }),
    ).toBeEnabled();

    await act(async () => {
      resolveSecond([
        {
          id: "gpt-stale",
          name: "openai",
          vendor: "openai",
          contextWindow: 128000,
          maxOutput: 4096,
          textOnly: true,
        },
      ]);
    });

    expect(within(dialog).queryByDisplayValue("gpt-stale")).toBeNull();
  });
});
