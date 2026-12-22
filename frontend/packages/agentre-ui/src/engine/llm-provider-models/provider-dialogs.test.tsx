import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { EngineSettingsPortsProvider } from "../ports-context";
import type { EngineSettingsPorts } from "../ports";
import { AddModelDialog } from "./add-model-dialog";
import { BatchDeleteDialog } from "./batch-delete-dialog";
import { DefaultModelDialog } from "./default-model-dialog";
import { DeleteDialog } from "./delete-dialog";
import { DiscoverDialog } from "./discover-dialog";
import { ModelEditDialog } from "./model-edit-dialog";
import { ProviderFormDialog } from "./provider-form-dialog";
import type { Model, Provider } from "./index";

const provider = {
  id: 7,
  providerKey: "p-7",
  name: "Gateway",
  type: "anthropic",
  baseUrl: "https://api.anthropic.com",
  maskedApiKey: "••••1234",
  hasApiKey: true,
  enabled: true,
  defaultModelKey: "m-1",
} as unknown as Provider;

const model = {
  id: 2,
  providerId: 7,
  providerKey: "p-7",
  modelKey: "m-2",
  modelId: "claude-2",
  name: "Claude 2",
  contextWindow: 0,
  maxOutput: 0,
  enabled: true,
} as unknown as Model;

const REFUSED =
  'upstream request failed: Get "http://127.0.0.1:9/v1/models": dial tcp 127.0.0.1:9: connect: connection refused';

function renderDialog(
  node: React.ReactNode,
  overrides: Partial<EngineSettingsPorts> = {},
) {
  const ports = {
    listProviders: vi.fn().mockResolvedValue([provider]),
    listModels: vi.fn().mockResolvedValue([model]),
    listEngineProfiles: vi.fn().mockResolvedValue([]),
    previewModels: vi.fn().mockRejectedValue(new Error(REFUSED)),
    discoverModels: vi.fn().mockRejectedValue(new Error(REFUSED)),
    ...overrides,
  } as unknown as EngineSettingsPorts;
  return render(
    <EngineSettingsPortsProvider ports={ports}>
      {node}
    </EngineSettingsPortsProvider>,
  );
}

const noop = () => {};

describe("供应商设置里的弹窗", () => {
  it.each([
    [
      "new provider",
      <ProviderFormDialog
        mode={{ kind: "create" }}
        onClose={noop}
        onSubmit={vi.fn()}
      />,
    ],
    [
      "add model",
      <AddModelDialog provider={provider} onClose={noop} onImported={noop} />,
    ],
    [
      "edit model",
      <ModelEditDialog model={model} onClose={noop} onSaved={noop} />,
    ],
    [
      "discover models",
      <DiscoverDialog
        provider={provider}
        existingModels={[]}
        onClose={noop}
        onEditConnection={noop}
        onImported={noop}
      />,
    ],
    [
      "default model",
      <DefaultModelDialog
        target={{ provider, model }}
        onClose={noop}
        onSaved={noop}
      />,
    ],
    [
      "delete",
      <DeleteDialog
        target={{ kind: "model", model }}
        onClose={noop}
        onDeleted={noop}
      />,
    ],
    [
      "batch delete",
      <BatchDeleteDialog
        models={[model]}
        defaultModelKey="m-1"
        modelRefCounts={new Map()}
        onClose={noop}
        onDone={noop}
      />,
    ],
  ])(
    "Given the %s dialog, Then it uses the shared shell that docks to the bottom on phones",
    async (_name, node) => {
      renderDialog(node);
      expect(await screen.findByRole("dialog")).toHaveAttribute(
        "data-slot",
        "dialog-shell-content",
      );
    },
  );
});

describe("新增供应商", () => {
  function openCreate(overrides: Partial<EngineSettingsPorts> = {}) {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    renderDialog(
      <ProviderFormDialog
        mode={{ kind: "create" }}
        onClose={noop}
        onSubmit={onSubmit}
      />,
      overrides,
    );
    return { onSubmit };
  }
  const nameInput = () => screen.getByRole("textbox", { name: "Name" });
  const keyInput = () => screen.getByLabelText("API Key");

  it("Given the dialog opens, Then focus is on the first required field", async () => {
    openCreate();
    await waitFor(() => expect(nameInput()).toHaveFocus());
  });

  it("Given required fields are empty, When submitting, Then each one says so underneath, the first is focused and nothing is sent", async () => {
    const user = userEvent.setup();
    const { onSubmit } = openCreate();
    await user.click(screen.getByRole("button", { name: "Create" }));

    expect(nameInput()).toBeInvalid();
    expect(nameInput()).toHaveAccessibleDescription("Name is required");
    expect(nameInput()).toHaveFocus();
    expect(keyInput()).toBeInvalid();
    expect(keyInput()).toHaveAccessibleDescription("API Key is required");
    expect(onSubmit).not.toHaveBeenCalled();

    // 补上哪一格，哪一格的错误就收回。
    await user.type(nameInput(), "Relay");
    expect(nameInput()).toBeValid();
    expect(keyInput()).toBeInvalid();
    await user.type(keyInput(), "sk-1");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(onSubmit).toHaveBeenCalledOnce();
  });

  it("Given fetching models fails, Then the reason is stated and the upstream text stays folded", async () => {
    const user = userEvent.setup();
    openCreate();
    await user.click(screen.getByRole("button", { name: "Fetch models" }));

    const alert = await screen.findByRole("alert");
    expect(
      within(alert).getByText(
        "Can't reach the provider. Check the network or the Base URL.",
      ),
    ).toBeInTheDocument();
    expect(
      within(alert).getByText(REFUSED).closest("details"),
    ).not.toHaveAttribute("open");
  });

  it("Given fetched models that were never typed, When the backdrop is clicked, Then the draft is kept", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    renderDialog(
      <ProviderFormDialog
        mode={{ kind: "create" }}
        onClose={onClose}
        onSubmit={vi.fn()}
      />,
      {
        previewModels: vi
          .fn()
          .mockResolvedValue([
            { id: "m", vendor: "", contextWindow: 0, maxOutput: 0 },
          ]),
      },
    );
    await user.click(screen.getByRole("button", { name: "Fetch models" }));
    await screen.findByRole("textbox", { name: "Model ID" });
    fireEvent.pointerDown(
      document.querySelector('[data-slot="dialog-shell-overlay"]')!,
      { button: 0 },
    );
    expect(onClose).not.toHaveBeenCalled();
  });
});

describe("模型弹窗的必填项", () => {
  it("Given the add-model dialog, When it opens and is submitted empty, Then the model ID is focused and carries its own error", async () => {
    const user = userEvent.setup();
    renderDialog(
      <AddModelDialog provider={provider} onClose={noop} onImported={noop} />,
    );
    const id = screen.getByRole("textbox", { name: "Model ID" });
    await waitFor(() => expect(id).toHaveFocus());
    await user.click(screen.getByRole("button", { name: "Add" }));
    expect(id).toBeInvalid();
    expect(id).toHaveAccessibleDescription("Model ID is required");
  });

  it("Given the edit-model dialog, When the model ID is cleared and saved, Then the error sits under that field", async () => {
    const user = userEvent.setup();
    renderDialog(
      <ModelEditDialog model={model} onClose={noop} onSaved={noop} />,
    );
    const id = screen.getByRole("textbox", { name: "Model ID" });
    await user.clear(id);
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(id).toHaveAccessibleDescription("Model ID is required");
  });
});

describe("发现模型", () => {
  const openDiscover = (raw: string) =>
    renderDialog(
      <DiscoverDialog
        provider={provider}
        existingModels={[]}
        onClose={noop}
        onEditConnection={noop}
        onImported={noop}
      />,
      { discoverModels: vi.fn().mockRejectedValue(new Error(raw)) },
    );

  it("Given the provider type cannot list models, Then no Retry is offered", async () => {
    openDiscover("unsupported provider type");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Add them manually");
    expect(within(alert).queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("Given the provider rejects the key, Then it says so and Retry stays", async () => {
    openDiscover("upstream returned HTTP status 401");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Authentication failed (401)");
    expect(within(alert).getByRole("button", { name: "Retry" })).toBeVisible();
  });
});
