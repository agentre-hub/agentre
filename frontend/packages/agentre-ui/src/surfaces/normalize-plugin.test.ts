import { describe, expect, it } from "vitest";

import { SURFACE_ACTIONS } from "./protocol";
import {
  isSurfaceAction,
  normalizeSurfacePlugins,
  type SurfacePluginRow,
} from "./normalize-plugin";

describe("normalizeSurfacePlugins", () => {
  it("Given protocol actions, When checking isSurfaceAction, Then it matches SURFACE_ACTIONS exactly", () => {
    for (const action of SURFACE_ACTIONS) {
      expect(isSurfaceAction(action)).toBe(true);
    }
    expect(isSurfaceAction("unknown-future-action")).toBe(false);
    expect(isSurfaceAction("")).toBe(false);
  });

  it("Given rows with record assets and pair-array assets, When normalized, Then both produce identical sorted SurfacePluginInput", () => {
    const hash = "a".repeat(64);
    const assetA = "1".repeat(64);
    const assetB = "2".repeat(64);

    const recordRow: SurfacePluginRow = {
      key: "quill-ui",
      version: "1.0.0",
      entryHash: hash,
      claims: [
        { placement: "tag", name: "quill" },
        { placement: "fence", name: "spark" },
        { placement: "invalid", name: "ignored" },
        { placement: "tag", name: "" },
      ],
      actions: ["message", "expand", "future-action"],
      domains: ["https://api.quill.example"],
      assets: {
        "assets/z.js": assetB,
        "assets/a.js": assetA,
      },
      config: {
        z: "last",
        a: "first",
      },
    };

    const arrayRow: SurfacePluginRow = {
      ...recordRow,
      assets: [
        { path: "assets/z.js", sha256: assetB },
        { path: "", sha256: assetA },
        { path: "assets/missing.js", sha256: "" },
        { path: "assets/a.js", sha256: assetA },
      ],
      config: {
        a: "first",
        z: "last",
      },
    };

    const fromRecord = normalizeSurfacePlugins([recordRow]);
    const fromArray = normalizeSurfacePlugins([arrayRow]);

    expect(fromRecord).toEqual(fromArray);
    expect(JSON.stringify(fromRecord)).toBe(JSON.stringify(fromArray));
    expect(fromRecord).toEqual([
      {
        pluginKey: "quill-ui",
        version: "1.0.0",
        entryHash: hash,
        enabled: true,
        claims: [
          { placement: "tag", name: "quill" },
          { placement: "fence", name: "spark" },
        ],
        ref: {
          actions: ["message", "expand"],
          domains: ["https://api.quill.example"],
          assets: {
            "assets/a.js": assetA,
            "assets/z.js": assetB,
          },
          config: {
            a: "first",
            z: "last",
          },
        },
      },
    ]);
  });

  it("Given maxApiVersion option, When rows have missing, supported, or newer apiVersion, Then only supported rows pass", () => {
    const base = {
      version: "1.0.0",
      entryHash: "a".repeat(64),
      claims: [{ placement: "tag", name: "quill" }],
    };

    const rows: SurfacePluginRow[] = [
      { ...base, key: "v1-ok", apiVersion: 1 },
      { ...base, key: "v2-too-new", apiVersion: 2 },
      { ...base, key: "missing-api" },
      { ...base, key: "nan-api", apiVersion: Number.NaN },
    ];

    expect(
      normalizeSurfacePlugins(rows, { maxApiVersion: 1 }).map(
        (p) => p.pluginKey,
      ),
    ).toEqual(["v1-ok"]);

    // Without maxApiVersion, apiVersion is not gated.
    expect(normalizeSurfacePlugins(rows).map((p) => p.pluginKey)).toEqual([
      "v1-ok",
      "v2-too-new",
      "missing-api",
      "nan-api",
    ]);
  });

  it("Given nullish input or incomplete rows, When normalized, Then invalid rows are skipped", () => {
    expect(normalizeSurfacePlugins(null)).toEqual([]);
    expect(normalizeSurfacePlugins(undefined)).toEqual([]);
    expect(
      normalizeSurfacePlugins([
        null,
        undefined,
        {
          key: "",
          version: "1",
          entryHash: "h",
          claims: [{ placement: "tag", name: "a" }],
        },
        {
          key: "no-hash",
          version: "1",
          entryHash: "",
          claims: [{ placement: "tag", name: "a" }],
        },
        { key: "no-claims", version: "1", entryHash: "h", claims: [] },
      ]),
    ).toEqual([]);
  });
});
