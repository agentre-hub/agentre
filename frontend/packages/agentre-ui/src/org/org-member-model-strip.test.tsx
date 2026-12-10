import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, describe, expect, it, vi } from "vitest";

import type { PickerProvider } from "../engine/model-target-picker";
import {
  OrgMemberModelStrip,
  type OrgMemberModelProfile,
  type OrgMemberModelStripProps,
} from "./org-member-model-strip";

// 成员详情「执行」栏引擎卡下沿的「模型」「力度」两行（规格 2026-12-10「成员详情『执行』
// 栏」）：跟随 / 已覆盖 / CLI 来源 / 不适用 / 不显示 五种状态；每次选择只发回调，写入归宿主。

beforeAll(() => {
  // happy-dom 没有 scrollIntoView；弹层打开时会把活动项滚进可视区。
  Element.prototype.scrollIntoView ??= vi.fn();
});

const OPUS = {
  modelKey: "opus",
  modelId: "claude-opus-4-5",
  name: "Claude Opus 4.5",
  enabled: true,
};
const SONNET = {
  modelKey: "sonnet",
  modelId: "claude-sonnet-4-5",
  name: "Claude Sonnet 4.5",
  enabled: true,
};

const CATALOG: PickerProvider[] = [
  {
    providerKey: "anthropic",
    id: 1,
    name: "Anthropic",
    type: "anthropic",
    enabled: true,
    defaultModel: OPUS,
    models: [OPUS, SONNET],
  },
  {
    providerKey: "relay",
    id: 2,
    name: "Relay",
    type: "anthropic",
    enabled: true,
    defaultModel: null,
    models: [
      {
        modelKey: "relay-haiku",
        modelId: "claude-haiku-4-5",
        name: "Relay Haiku",
        enabled: true,
      },
    ],
  },
];

const PROVIDER_PROFILE: OrgMemberModelProfile = {
  name: "Standard",
  runtime: "claudecode",
  providerKey: "anthropic",
  modelKey: "",
  cliModel: "",
  reasoningEffort: "high",
};

const CLI_PROFILE: OrgMemberModelProfile = {
  name: "Codex login",
  runtime: "codex",
  providerKey: "",
  modelKey: "",
  cliModel: "",
  reasoningEffort: "",
};

const CLI_CATALOG = {
  models: [
    {
      value: "gpt-5.5-codex",
      label: "GPT-5.5 Codex",
      modelId: "gpt-5.5-codex",
    },
    { value: "gpt-5.5-mini", label: "GPT-5.5 mini", modelId: "gpt-5.5-mini" },
  ],
  effectiveValue: "gpt-5.5-codex",
  effectiveModelId: "gpt-5.5-codex",
};

function renderStrip(over: Partial<OrgMemberModelStripProps> = {}) {
  const props: OrgMemberModelStripProps = {
    profile: PROVIDER_PROFILE,
    modelOverride: null,
    modelOverrideApplicable: false,
    reasoningEffortOverride: "",
    catalog: CATALOG,
    onModelChange: vi.fn(),
    onReasoningEffortChange: vi.fn(),
    ...over,
  };
  render(<OrgMemberModelStrip {...props} />);
  return props;
}

const modelTrigger = () => screen.getByRole("button", { name: "Model" });
const effortTrigger = () => screen.getByRole("combobox", { name: "Effort" });

describe("OrgMemberModelStrip — 不显示", () => {
  it.each(["openclaw", "hermes", "acp"])(
    "Given the effective profile runs on %s, When rendered, Then neither row is shown",
    (runtime) => {
      renderStrip({
        profile: { ...PROVIDER_PROFILE, runtime, providerKey: "" },
      });
      expect(screen.queryByRole("button", { name: "Model" })).toBeNull();
      expect(screen.queryByRole("combobox", { name: "Effort" })).toBeNull();
    },
  );

  it("Given the member has no usable engine profile, When rendered, Then neither row is shown", () => {
    renderStrip({ profile: null });
    expect(screen.queryByRole("button", { name: "Model" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Effort" })).toBeNull();
  });

  it("Given an antigravity profile that does not take a reasoning effort, When rendered, Then only the model row is shown", () => {
    renderStrip({
      profile: { ...PROVIDER_PROFILE, runtime: "antigravity", providerKey: "" },
      catalog: [],
    });
    expect(modelTrigger()).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Effort" })).toBeNull();
  });
});

describe("OrgMemberModelStrip — 跟随", () => {
  it("Given no overrides, When rendered, Then the model row shows the profile's resolved model with the follow badge and the effort row shows the profile's level with a follow badge", () => {
    renderStrip();
    expect(modelTrigger()).toHaveTextContent("Claude Opus 4.5");
    expect(modelTrigger()).toHaveTextContent("Follows engine profile");
    expect(effortTrigger()).toHaveTextContent("high");
    expect(effortTrigger()).toHaveTextContent("Follows");
  });

  it("Given the profile pins a fixed model and sets no effort, When rendered, Then the model row names that model and the effort row says Default", () => {
    renderStrip({
      profile: { ...PROVIDER_PROFILE, modelKey: "sonnet", reasoningEffort: "" },
    });
    expect(modelTrigger()).toHaveTextContent("Claude Sonnet 4.5");
    expect(effortTrigger()).toHaveTextContent("Default");
    expect(effortTrigger()).toHaveTextContent("Follows");
  });
});

describe("OrgMemberModelStrip — 已覆盖", () => {
  it("Given applicable model and effort overrides, When rendered, Then both rows show the overridden values without a follow badge", () => {
    renderStrip({
      modelOverride: {
        source: "provider",
        providerKey: "anthropic",
        modelKey: "sonnet",
        runtime: "",
        cliModel: "",
      },
      modelOverrideApplicable: true,
      reasoningEffortOverride: "max",
    });
    expect(modelTrigger()).toHaveTextContent("Claude Sonnet 4.5");
    expect(modelTrigger()).not.toHaveTextContent("Follows");
    expect(effortTrigger()).toHaveTextContent("max");
    expect(effortTrigger()).not.toHaveTextContent("Follows");
  });
});

describe("OrgMemberModelStrip — 供应商来源的弹层", () => {
  it("Given a provider-bound profile, When the picker opens, Then the first item follows the engine profile naming it and its model, and only that provider's models are listed", async () => {
    const user = userEvent.setup();
    renderStrip();
    await user.click(modelTrigger());

    const follow = screen.getByRole("option", {
      name: /Follow engine profile/,
    });
    expect(follow).toHaveTextContent("Standard · Claude Opus 4.5");
    expect(
      screen.getByRole("option", { name: /Claude Sonnet 4\.5/ }),
    ).toBeInTheDocument();
    expect(screen.queryByText("Relay Haiku")).toBeNull();
  });

  it("Given the picker, When the user picks a fixed model or the provider default, Then a provider override is reported", async () => {
    const user = userEvent.setup();
    const props = renderStrip();
    await user.click(modelTrigger());
    await user.click(
      screen.getByRole("option", { name: /Claude Sonnet 4\.5/ }),
    );
    expect(props.onModelChange).toHaveBeenLastCalledWith({
      source: "provider",
      providerKey: "anthropic",
      modelKey: "sonnet",
      runtime: "",
      cliModel: "",
    });

    await user.click(modelTrigger());
    await user.click(
      screen.getByRole("option", { name: /Follow this provider's default/ }),
    );
    expect(props.onModelChange).toHaveBeenLastCalledWith({
      source: "provider",
      providerKey: "anthropic",
      modelKey: "",
      runtime: "",
      cliModel: "",
    });
  });

  it("Given an applicable override, When the user picks Follow engine profile, Then the override is cleared", async () => {
    const user = userEvent.setup();
    const props = renderStrip({
      modelOverride: {
        source: "provider",
        providerKey: "anthropic",
        modelKey: "sonnet",
        runtime: "",
        cliModel: "",
      },
      modelOverrideApplicable: true,
    });
    await user.click(modelTrigger());
    await user.click(
      screen.getByRole("option", { name: /Follow engine profile/ }),
    );
    expect(props.onModelChange).toHaveBeenCalledWith(null);
  });

  it("Given the member already follows, When the user picks Follow engine profile again, Then nothing is written", async () => {
    const user = userEvent.setup();
    const props = renderStrip();
    await user.click(modelTrigger());
    await user.click(
      screen.getByRole("option", { name: /Follow engine profile/ }),
    );
    expect(props.onModelChange).not.toHaveBeenCalled();
  });
});

describe("OrgMemberModelStrip — CLI 来源", () => {
  it("Given a CLI-login profile following the CLI default, When rendered, Then the model row shows the CLI's resolved default with the follow badge", () => {
    renderStrip({ profile: CLI_PROFILE, catalog: [], cliCatalog: CLI_CATALOG });
    expect(modelTrigger()).toHaveTextContent("GPT-5.5 Codex");
    expect(modelTrigger()).toHaveTextContent("Follows engine profile");
  });

  it("Given a CLI-login profile, When the picker opens, Then it lists Follow engine profile, Follow CLI default, the CLI catalog and a manual model id, and each choice reports a CLI override", async () => {
    const user = userEvent.setup();
    const props = renderStrip({
      profile: CLI_PROFILE,
      catalog: [],
      cliCatalog: CLI_CATALOG,
    });
    await user.click(modelTrigger());

    const follow = screen.getByRole("option", {
      name: /Follow engine profile/,
    });
    expect(follow).toHaveTextContent("Codex login · GPT-5.5 Codex");
    await user.click(screen.getByRole("option", { name: /GPT-5\.5 mini/ }));
    expect(props.onModelChange).toHaveBeenLastCalledWith({
      source: "cli",
      providerKey: "",
      modelKey: "",
      runtime: "codex",
      cliModel: "gpt-5.5-mini",
    });

    await user.click(modelTrigger());
    await user.click(
      screen.getByRole("option", { name: /Follow CLI default/ }),
    );
    expect(props.onModelChange).toHaveBeenLastCalledWith({
      source: "cli",
      providerKey: "",
      modelKey: "",
      runtime: "codex",
      cliModel: "",
    });

    await user.click(modelTrigger());
    await user.type(
      screen.getByRole("textbox", { name: "Enter another model ID" }),
      "my-model{Enter}",
    );
    expect(props.onModelChange).toHaveBeenLastCalledWith({
      source: "cli",
      providerKey: "",
      modelKey: "",
      runtime: "codex",
      cliModel: "my-model",
    });
  });

  it("Given an applicable CLI override, When rendered, Then the model row names it without a follow badge", () => {
    renderStrip({
      profile: CLI_PROFILE,
      catalog: [],
      cliCatalog: CLI_CATALOG,
      modelOverride: {
        source: "cli",
        providerKey: "",
        modelKey: "",
        runtime: "codex",
        cliModel: "gpt-5.5-mini",
      },
      modelOverrideApplicable: true,
    });
    expect(modelTrigger()).toHaveTextContent("GPT-5.5 mini");
    expect(modelTrigger()).not.toHaveTextContent("Follows");
  });
});

describe("OrgMemberModelStrip — 不适用", () => {
  const stale = {
    modelOverride: {
      source: "provider" as const,
      providerKey: "anthropic",
      modelKey: "sonnet",
      runtime: "",
      cliModel: "",
    },
    modelOverrideApplicable: false,
  };

  it("Given a provider override the current CLI profile cannot use, When rendered, Then the row warns, keeps the stored model and says what runs now", () => {
    renderStrip({
      profile: CLI_PROFILE,
      cliCatalog: CLI_CATALOG,
      ...stale,
    });
    const trigger = modelTrigger();
    expect(trigger).toHaveTextContent("Claude Sonnet 4.5");
    expect(trigger).not.toHaveTextContent("Follows");
    expect(
      within(trigger).getByTestId("model-target-trigger-sub"),
    ).toHaveTextContent(
      "Not applicable to the current engine · now runs GPT-5.5 Codex",
    );
  });

  it("Given the inapplicable override, When the user opens the picker and picks a model of the current source, Then that choice replaces the override", async () => {
    const user = userEvent.setup();
    const props = renderStrip({
      profile: CLI_PROFILE,
      cliCatalog: CLI_CATALOG,
      ...stale,
    });
    await user.click(modelTrigger());
    expect(screen.queryByRole("option", { name: /Claude Sonnet/ })).toBeNull();
    await user.click(screen.getByRole("option", { name: /GPT-5\.5 mini/ }));
    expect(props.onModelChange).toHaveBeenCalledWith({
      source: "cli",
      providerKey: "",
      modelKey: "",
      runtime: "codex",
      cliModel: "gpt-5.5-mini",
    });
  });

  it("Given the inapplicable override, When the user picks Follow engine profile, Then the override is cleared", async () => {
    const user = userEvent.setup();
    const props = renderStrip({
      profile: CLI_PROFILE,
      cliCatalog: CLI_CATALOG,
      ...stale,
    });
    await user.click(modelTrigger());
    await user.click(
      screen.getByRole("option", { name: /Follow engine profile/ }),
    );
    expect(props.onModelChange).toHaveBeenCalledWith(null);
  });
});

describe("OrgMemberModelStrip — 力度下拉", () => {
  it("Given the effort dropdown, When it opens, Then the first item follows the engine profile with its level and low…max follow", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    renderStrip();
    await user.click(effortTrigger());
    const labels = screen.getAllByRole("option").map((o) => o.textContent);
    expect(labels).toEqual([
      "Follow engine profilehigh",
      "low",
      "medium",
      "high",
      "xhigh",
      "max",
    ]);
  });

  it("Given the effort dropdown, When the user picks a level, Then the effort override is reported, and picking the follow item clears it", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const props = renderStrip({ reasoningEffortOverride: "low" });
    await user.click(effortTrigger());
    await user.click(screen.getByRole("option", { name: "max" }));
    expect(props.onReasoningEffortChange).toHaveBeenLastCalledWith("max");

    await user.click(effortTrigger());
    await user.click(
      screen.getByRole("option", { name: /Follow engine profile/ }),
    );
    expect(props.onReasoningEffortChange).toHaveBeenLastCalledWith("");
  });
});
