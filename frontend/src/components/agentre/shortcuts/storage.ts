import { sameChord } from "./conflict";
import {
  PALETTE_COMMANDS_ID,
  REGISTRY,
  SESSION_LOCATE_ID,
  SESSION_NEXT_PENDING_ID,
  TAB_REOPEN_ID,
  getDefaultBindings,
  getDef,
} from "./registry";
import type { KeyChord, ModifierKind } from "./types";

export const STORAGE_KEY = "agentre.shortcuts";
const CURRENT_VERSION = 1;

/**
 * 新增的四个全局快捷键在启动读入时让位于用户既有覆盖：若用户把别的动作改绑到
 * 它们的默认组合，且未显式改绑它们自己，则让它们以未绑定（不在 bindings map
 * 中）落地，避免抢占用户既有绑定。
 */
const YIELD_ON_OVERRIDE_CONFLICT_IDS: readonly string[] = [
  PALETTE_COMMANDS_ID,
  SESSION_LOCATE_ID,
  SESSION_NEXT_PENDING_ID,
  TAB_REOPEN_ID,
];

/** 历史重命名的动作 id 映射，读入旧存储时保留用户自定义快捷键绑定。 */
const LEGACY_ACTION_ID_REDIRECTS: Readonly<Record<string, string>> = {
  "nav.hooks": "nav.automations",
};

const VALID_KEY_RE = /^[A-Z0-9,]$/;

type StoredShape = {
  version?: unknown;
  bindings?: unknown;
};

type ShortcutsState = {
  bindings: Map<string, KeyChord>;
};

function parseChord(raw: unknown): KeyChord | null {
  if (!raw || typeof raw !== "object") return null;
  const o = raw as { mod?: unknown; key?: unknown };
  const mod = o.mod;
  const key = o.key;
  if (mod !== "primary" && mod !== "primary-shift" && mod !== "primary-alt") {
    return null;
  }
  if (typeof key !== "string") return null;
  const upper = key.length === 1 ? key.toUpperCase() : key;
  if (!VALID_KEY_RE.test(upper)) return null;
  return { mod: mod as ModifierKind, key: upper };
}

export function loadShortcutsState(): ShortcutsState {
  const defaults = getDefaultBindings();

  let raw: string | null;
  try {
    raw = localStorage.getItem(STORAGE_KEY);
  } catch {
    return { bindings: defaults };
  }
  if (!raw) {
    return { bindings: defaults };
  }

  let parsed: StoredShape;
  try {
    parsed = JSON.parse(raw) as StoredShape;
  } catch {
    console.warn("[shortcuts] localStorage payload is not valid JSON; reset.");
    return { bindings: defaults };
  }

  if (parsed.version !== CURRENT_VERSION) {
    console.warn(
      `[shortcuts] unsupported version ${String(parsed.version)}; using defaults.`,
    );
    return { bindings: defaults };
  }

  const bindings = new Map(defaults);
  const overriddenIds = new Set<string>();
  const overrides = parsed.bindings;
  if (overrides && typeof overrides === "object") {
    const record = overrides as Record<string, unknown>;
    for (const [rawId, rawChord] of Object.entries(record)) {
      const redirected = LEGACY_ACTION_ID_REDIRECTS[rawId];
      // 如果新 id 已经有显式覆盖，不再被历史旧键覆盖。
      if (
        redirected &&
        Object.prototype.hasOwnProperty.call(record, redirected)
      ) {
        continue;
      }
      const id = redirected ?? rawId;
      if (!getDef(id)) {
        console.warn(`[shortcuts] unknown action id "${rawId}"; dropping.`);
        continue;
      }
      const chord = parseChord(rawChord);
      if (!chord) {
        console.warn(
          `[shortcuts] invalid chord for "${rawId}"; using default.`,
        );
        continue;
      }
      bindings.set(id, chord);
      overriddenIds.add(id);
    }
  }

  for (const id of YIELD_ON_OVERRIDE_CONFLICT_IDS) {
    if (overriddenIds.has(id)) continue;
    const defaultChord = bindings.get(id);
    if (!defaultChord) continue;
    for (const otherId of overriddenIds) {
      const otherChord = bindings.get(otherId);
      if (otherChord && sameChord(otherChord, defaultChord)) {
        bindings.delete(id);
        break;
      }
    }
  }

  return { bindings };
}

export function saveShortcutsState(state: ShortcutsState): void {
  const overrides: Record<string, KeyChord> = {};
  for (const def of REGISTRY) {
    const current = state.bindings.get(def.id);
    if (!current) continue;
    if (!sameChord(current, def.defaultBinding)) {
      overrides[def.id] = current;
    }
  }

  const payload = {
    version: CURRENT_VERSION,
    bindings: overrides,
  };

  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(payload));
  } catch {
    console.warn("[shortcuts] failed to persist to localStorage.");
  }
}

export function clearShortcutsState(): void {
  try {
    localStorage.removeItem(STORAGE_KEY);
  } catch {
    // ignore
  }
}
