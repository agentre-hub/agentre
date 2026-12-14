import { describe, expect, it } from "vitest";

import { resolveTextOnlyModelName } from "./text-only";
import type { PickerProvider } from "./types";

const catalog: PickerProvider[] = [
  {
    providerKey: "deepseek",
    id: 1,
    name: "DeepSeek",
    type: "openai-chat",
    enabled: true,
    defaultModel: {
      modelKey: "mk-r1",
      modelId: "deepseek-reasoner",
      name: "DeepSeek R1",
      enabled: true,
      textOnly: true,
    },
    models: [
      {
        modelKey: "mk-r1",
        modelId: "deepseek-reasoner",
        name: "DeepSeek R1",
        enabled: true,
        textOnly: true,
      },
      {
        modelKey: "mk-chat",
        modelId: "deepseek-chat",
        name: "",
        enabled: true,
        textOnly: true,
      },
      {
        modelKey: "mk-vl",
        modelId: "deepseek-vl",
        name: "DeepSeek VL",
        enabled: true,
        textOnly: false,
      },
      {
        modelKey: "mk-default-cap",
        modelId: "deepseek-v4",
        name: "DeepSeek V4",
        enabled: true,
      },
    ],
  },
  {
    providerKey: "anthropic",
    id: 2,
    name: "Anthropic",
    type: "anthropic",
    enabled: true,
    defaultModel: {
      modelKey: "mk-sonnet",
      modelId: "claude-sonnet-4-5",
      name: "Claude Sonnet 4.5",
      enabled: true,
    },
    models: [
      {
        modelKey: "mk-sonnet",
        modelId: "claude-sonnet-4-5",
        name: "Claude Sonnet 4.5",
        enabled: true,
      },
    ],
  },
  {
    providerKey: "no-default",
    id: 3,
    name: "No Default",
    type: "openai-chat",
    enabled: true,
    defaultModel: null,
    models: [],
  },
];

describe("resolveTextOnlyModelName", () => {
  it("Given a fixed textOnly model with a display name, When resolved, Then returns its display name", () => {
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "deepseek",
        modelKey: "mk-r1",
      }),
    ).toBe("DeepSeek R1");
  });

  it("Given a fixed textOnly model without a display name, When resolved, Then falls back to modelId", () => {
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "deepseek",
        modelKey: "mk-chat",
      }),
    ).toBe("deepseek-chat");
  });

  it("Given a fixed model that supports images (false or omitted), When resolved, Then returns undefined", () => {
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "deepseek",
        modelKey: "mk-vl",
      }),
    ).toBeUndefined();
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "deepseek",
        modelKey: "mk-default-cap",
      }),
    ).toBeUndefined();
  });

  it("Given an empty modelKey (provider default), When the default model is textOnly, Then returns its display name", () => {
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "deepseek",
        modelKey: "",
      }),
    ).toBe("DeepSeek R1");
  });

  it("Given an empty modelKey, When the default model supports images or is null, Then returns undefined", () => {
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "anthropic",
        modelKey: "",
      }),
    ).toBeUndefined();
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "no-default",
        modelKey: "",
      }),
    ).toBeUndefined();
  });

  it("Given CLI login (empty providerKey) or null/undefined target, When resolved, Then returns undefined", () => {
    expect(
      resolveTextOnlyModelName(catalog, { providerKey: "", modelKey: "" }),
    ).toBeUndefined();
    expect(
      resolveTextOnlyModelName(catalog, { providerKey: "", modelKey: "mk-r1" }),
    ).toBeUndefined();
    expect(resolveTextOnlyModelName(catalog, null)).toBeUndefined();
    expect(resolveTextOnlyModelName(catalog, undefined)).toBeUndefined();
  });

  it("Given an unknown provider or unknown modelKey, When resolved, Then returns undefined", () => {
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "missing",
        modelKey: "mk-r1",
      }),
    ).toBeUndefined();
    expect(
      resolveTextOnlyModelName(catalog, {
        providerKey: "deepseek",
        modelKey: "mk-missing",
      }),
    ).toBeUndefined();
  });
});
