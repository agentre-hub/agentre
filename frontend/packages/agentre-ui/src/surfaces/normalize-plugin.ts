/**
 * 将宿主中立的插件行归一化为登记表输入（`SurfacePluginInput<SurfacePlugin>`）。
 */

import type { SurfacePlugin } from "./port";
import { SURFACE_ACTIONS, type SurfaceAction } from "./protocol";
import type { SurfaceClaim, SurfacePluginInput } from "./registry";

const VALID_SURFACE_ACTIONS: ReadonlySet<string> = new Set<string>(
  SURFACE_ACTIONS,
);

export interface SurfacePluginRowClaim {
  readonly placement?: string;
  readonly name?: string;
}

export interface SurfacePluginRowAsset {
  readonly path?: string;
  readonly sha256?: string;
}

/** 宿主拉取并映射到共享层的插件行形状。 */
export interface SurfacePluginRow {
  readonly key: string;
  readonly version: string;
  readonly entryHash: string;
  readonly claims?:
    | readonly (SurfacePluginRowClaim | null | undefined)[]
    | null;
  readonly actions?: readonly string[] | null;
  readonly domains?: readonly string[] | null;
  readonly assets?:
    | Readonly<Record<string, string>>
    | readonly (SurfacePluginRowAsset | null | undefined)[]
    | null;
  readonly config?: Readonly<Record<string, unknown>> | null;
  readonly apiVersion?: number;
}

export interface NormalizeSurfacePluginOptions {
  /** 允许的最高界面接口版本；提供时缺少 `apiVersion` 或高于上限的行会被忽略。 */
  maxApiVersion?: number;
}

export function isSurfaceAction(value: string): value is SurfaceAction {
  return VALID_SURFACE_ACTIONS.has(value);
}

function isSurfaceClaim(
  claim: SurfacePluginRowClaim | null | undefined,
): claim is SurfaceClaim {
  return Boolean(
    claim &&
    (claim.placement === "tag" || claim.placement === "fence") &&
    claim.name,
  );
}

function sortedRecord<T>(
  record: Readonly<Record<string, T>> | null | undefined,
): Record<string, T> {
  if (!record) return {};
  const keys = Object.keys(record).sort();
  const out: Record<string, T> = {};
  for (const key of keys) {
    out[key] = record[key]!;
  }
  return out;
}

function sortedAssets(
  assets: SurfacePluginRow["assets"],
): Record<string, string> {
  if (!assets) return {};
  if (Array.isArray(assets)) {
    const pairs: Array<[string, string]> = [];
    for (const item of assets) {
      if (item?.path && item?.sha256) {
        pairs.push([item.path, item.sha256]);
      }
    }
    pairs.sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
    const out: Record<string, string> = {};
    for (const [path, sha256] of pairs) {
      out[path] = sha256;
    }
    return out;
  }
  return sortedRecord(assets as Readonly<Record<string, string>>);
}

export function normalizeSurfacePlugins(
  rows: readonly (SurfacePluginRow | null | undefined)[] | null | undefined,
  options: NormalizeSurfacePluginOptions = {},
): SurfacePluginInput<SurfacePlugin>[] {
  if (!rows?.length) return [];
  const inputs: SurfacePluginInput<SurfacePlugin>[] = [];
  for (const row of rows) {
    if (!row || !row.key || !row.entryHash) continue;
    if (
      options.maxApiVersion !== undefined &&
      (typeof row.apiVersion !== "number" ||
        !Number.isFinite(row.apiVersion) ||
        row.apiVersion > options.maxApiVersion)
    ) {
      continue;
    }
    const claims: SurfaceClaim[] = (row.claims ?? [])
      .filter(isSurfaceClaim)
      .map((c) => ({ placement: c.placement, name: c.name }));
    if (claims.length === 0) continue;

    inputs.push({
      pluginKey: row.key,
      version: row.version,
      entryHash: row.entryHash,
      enabled: true,
      claims,
      ref: {
        actions: (row.actions ?? []).filter(isSurfaceAction),
        domains: [...(row.domains ?? [])],
        assets: sortedAssets(row.assets),
        config: sortedRecord(row.config),
      },
    });
  }
  return inputs;
}
