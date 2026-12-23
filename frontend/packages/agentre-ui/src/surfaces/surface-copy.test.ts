import { describe, expect, it } from "vitest";

import { SurfaceConversation } from "./conversation";
import { surfaceDigest, surfaceSlotKey } from "./identity";
import type { SurfacePlugin } from "./port";
import { MAX_SURFACE_TEXT_BYTES } from "./protocol";
import { SurfaceRegistry, type SurfacePluginInput } from "./registry";
import { resolveSurfaceText } from "./surface-copy";

function plugin(
  key: string,
  name: string,
  version = "1.0.0",
  entryHash = `${key}@${version}`,
): SurfacePluginInput<SurfacePlugin> {
  return {
    pluginKey: key,
    version,
    entryHash,
    claims: [{ placement: "tag", name }],
    ref: {
      actions: ["text"],
      domains: [],
      assets: {},
      config: {},
    },
  };
}

describe("resolveSurfaceText", () => {
  const SOURCE = "<poll>tea or coffee</poll>";
  const TEXT = `Before\n\n${SOURCE}\n\nAfter`;
  const DIGEST = surfaceDigest(SOURCE);
  const SLOT_KEY = surfaceSlotKey({
    message: 5,
    surface: "tag:poll",
    index: 0,
  });

  it("Given a plugin supplied a text version for a surface, When resolved, Then that plain text replaces the raw block", () => {
    const v1 = plugin("acme.poll", "poll", "1.0.0", "hash-v1");
    const registry = new SurfaceRegistry([v1]);
    const conversation = new SurfaceConversation();
    conversation.rememberText(SLOT_KEY, "tag:poll", {
      digest: DIGEST,
      pluginKey: "acme.poll",
      version: "1.0.0",
      entryHash: "hash-v1",
      text: "Poll: Tea or Coffee (plain <b>not markup</b>)",
    });

    const out = resolveSurfaceText(5, TEXT, registry, conversation);
    expect(out).toBe(
      "Before\n\nPoll: Tea or Coffee (plain <b>not markup</b>)\n\nAfter",
    );
  });

  it("Given the plugin never ran, When resolved, Then the original text is kept", () => {
    const registry = new SurfaceRegistry([plugin("acme.poll", "poll")]);
    const conversation = new SurfaceConversation();

    expect(resolveSurfaceText(5, TEXT, registry, conversation)).toBe(TEXT);
  });

  it("Given a plugin update, different digest, or disabled plugin, When resolved, Then it falls back to original text", () => {
    const v1 = plugin("acme.poll", "poll", "1.0.0", "hash-v1");
    const v2 = plugin("acme.poll", "poll", "2.0.0", "hash-v2");
    const conversation = new SurfaceConversation();
    conversation.rememberText(SLOT_KEY, "tag:poll", {
      digest: DIGEST,
      pluginKey: "acme.poll",
      version: "1.0.0",
      entryHash: "hash-v1",
      text: "Poll summary",
    });

    // Plugin updated to v2
    expect(
      resolveSurfaceText(5, TEXT, new SurfaceRegistry([v2]), conversation),
    ).toBe(TEXT);

    // Different digest in the same slot
    const changed = "Before\n\n<poll>juice or water</poll>\n\nAfter";
    expect(
      resolveSurfaceText(5, changed, new SurfaceRegistry([v1]), conversation),
    ).toBe(changed);

    // Plugin disabled / uninstalled
    expect(
      resolveSurfaceText(5, TEXT, SurfaceRegistry.empty(), conversation),
    ).toBe(TEXT);
  });

  it("Given a text version exceeding MAX_SURFACE_TEXT_BYTES, When remembered, Then it is ignored and original text is used", () => {
    const v1 = plugin("acme.poll", "poll", "1.0.0", "hash-v1");
    const registry = new SurfaceRegistry([v1]);
    const conversation = new SurfaceConversation();
    conversation.rememberText(SLOT_KEY, "tag:poll", {
      digest: DIGEST,
      pluginKey: "acme.poll",
      version: "1.0.0",
      entryHash: "hash-v1",
      text: "x".repeat(MAX_SURFACE_TEXT_BYTES + 1),
    });

    expect(resolveSurfaceText(5, TEXT, registry, conversation)).toBe(TEXT);
  });

  it("Given a plugin explicitly supplied an empty string, When resolved, Then empty string replaces the raw block", () => {
    const v1 = plugin("acme.poll", "poll", "1.0.0", "hash-v1");
    const registry = new SurfaceRegistry([v1]);
    const conversation = new SurfaceConversation();
    conversation.rememberText(SLOT_KEY, "tag:poll", {
      digest: DIGEST,
      pluginKey: "acme.poll",
      version: "1.0.0",
      entryHash: "hash-v1",
      text: "",
    });

    expect(resolveSurfaceText(5, TEXT, registry, conversation)).toBe(
      "Before\n\n\n\nAfter",
    );
  });
});
