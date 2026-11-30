import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";

import type { DeviceKind } from "./types";

/** The three fields a device contributes to the list-wide label rule. */
export type DeviceLabelEntry = {
  name: string;
  kind?: string;
  fingerprint?: string;
};

/**
 * The name part is always the item's own name. `kind` and `fingerprint` are the
 * extra disambiguation computed from the whole displayed list.
 */
export type DeviceLabelParts = {
  name: string;
  kind: "" | DeviceKind;
  fingerprint: string;
};

export type DeviceLabelTranslate = (
  key: string,
  options?: Record<string, unknown>,
) => string;

export type DeviceLabelProps = {
  parts: DeviceLabelParts;
  className?: string;
  nameClassName?: string;
  suffixClassName?: string;
  title?: string;
};

function shortFingerprint(fingerprint: string): string {
  const colon = fingerprint.indexOf(":");
  return (colon >= 0 ? fingerprint.slice(colon + 1) : fingerprint).slice(0, 6);
}

function knownKind(kind: string | undefined): "" | DeviceKind {
  return kind === "agentred" || kind === "desktop" ? kind : "";
}

type LabelGroup<T> = {
  entry: DeviceLabelEntry;
  members: T[];
  nameKey: string;
  kind: "" | DeviceKind;
  fingerprint: string;
};

/**
 * Computes the display labels for a whole device list exactly once.
 *
 * The returned resolver is keyed by the list item itself, not by a string id:
 * fingerprint-less devices (a local computer) must keep their own name instead
 * of all colliding on `""`. Items sharing a non-empty fingerprint are the same
 * device and therefore count once; every copy receives the same suffix. An item
 * that is not in `devices` (a copied object) gets its plain name and no suffix.
 *
 * Names are compared after trimming and case folding, matching the machine
 * search that already treats `Build` and `build` as the same shown name.
 */
export function deviceLabels<T>(
  devices: readonly T[],
  read: (device: T) => DeviceLabelEntry,
): (device: T) => DeviceLabelParts {
  const entries = new Map<T, DeviceLabelEntry>();
  const groups: LabelGroup<T>[] = [];
  const byFingerprint = new Map<string, LabelGroup<T>>();

  for (const device of devices) {
    const entry = read(device);
    entries.set(device, entry);
    const fingerprint = entry.fingerprint ?? "";

    if (fingerprint) {
      const existing = byFingerprint.get(fingerprint);
      if (existing) {
        existing.members.push(device);
        continue;
      }
    }

    const group: LabelGroup<T> = {
      entry,
      members: [device],
      nameKey: entry.name.trim().toLowerCase(),
      kind: knownKind(entry.kind),
      fingerprint,
    };
    groups.push(group);
    if (fingerprint) byFingerprint.set(fingerprint, group);
  }

  const nameCounts = new Map<string, number>();
  for (const group of groups) {
    nameCounts.set(group.nameKey, (nameCounts.get(group.nameKey) ?? 0) + 1);
  }

  const sameKindCounts = new Map<string, number>();
  for (const group of groups) {
    if ((nameCounts.get(group.nameKey) ?? 0) < 2) continue;
    const key = `${group.nameKey}\u0000${group.kind}`;
    sameKindCounts.set(key, (sameKindCounts.get(key) ?? 0) + 1);
  }

  const labels = new Map<T, DeviceLabelParts>();
  for (const group of groups) {
    let kind: "" | DeviceKind = "";
    let fingerprint = "";
    if ((nameCounts.get(group.nameKey) ?? 0) > 1) {
      kind = group.kind;
      if (
        (sameKindCounts.get(`${group.nameKey}\u0000${kind}`) ?? 0) > 1 &&
        group.fingerprint
      ) {
        fingerprint = shortFingerprint(group.fingerprint);
      }
    }

    for (const member of group.members) {
      const own = entries.get(member) ?? read(member);
      labels.set(member, { name: own.name, kind, fingerprint });
    }
  }

  return (device) => {
    const known = labels.get(device);
    if (known) return known;
    return { name: read(device).name, kind: "", fingerprint: "" };
  };
}

export function deviceLabelSuffix(
  parts: DeviceLabelParts,
  t: DeviceLabelTranslate,
): string {
  if (parts.kind && parts.fingerprint) {
    return t("devices.label.kindAndFingerprint", {
      kind: t(`devices.row.kind.${parts.kind}`),
      fingerprint: parts.fingerprint,
    });
  }
  if (parts.kind) {
    return t("devices.label.kind", {
      kind: t(`devices.row.kind.${parts.kind}`),
    });
  }
  if (parts.fingerprint) {
    return t("devices.label.fingerprint", {
      fingerprint: parts.fingerprint,
    });
  }
  return "";
}

export function deviceLabelText(
  parts: DeviceLabelParts,
  t: DeviceLabelTranslate,
): string {
  return `${parts.name}${deviceLabelSuffix(parts, t)}`;
}

/**
 * One name-plus-suffix presentation for every list and picker. The name
 * truncates; the suffix stays visible. Callers keep their own visual classes
 * through `nameClassName` / `suffixClassName`, and the wrapper through
 * `className`.
 */
export function DeviceLabel({
  parts,
  className,
  nameClassName,
  suffixClassName,
  title,
}: DeviceLabelProps) {
  const { t } = useUiTranslation();
  const suffix = deviceLabelSuffix(parts, t);
  return (
    <span
      title={title}
      className={cn("flex min-w-0 items-baseline gap-0.5", className)}
    >
      <span className={cn("min-w-0 truncate", nameClassName)}>
        {parts.name}
      </span>
      {suffix ? (
        <span className={cn("shrink-0", suffixClassName)}>{suffix}</span>
      ) : null}
    </span>
  );
}
