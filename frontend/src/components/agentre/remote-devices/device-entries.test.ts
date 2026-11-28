import { describe, expect, it } from "vitest";

import type {
  device_facts_svc,
  device_pref_svc,
  server_svc,
} from "../../../../wailsjs/go/models";

import { composeDeviceEntries } from "./device-entries";
import type { DeviceRowModel, DeviceView } from "./use-remote-devices";

// spec 2026-11-25「设备页」：这台电脑、其它桌面端、agentred 同列（不含 cli）；列表顺序即
// 账号设备顺序（本机优先开着时本机第一）；未登录账号时只有这台电脑与已配对的 agentred。

const SELF = "sha256:self";

function pref(
  fingerprint: string,
  over: Partial<device_pref_svc.DeviceItem> = {},
): device_pref_svc.DeviceItem {
  return {
    fingerprint,
    name: "",
    isSelf: fingerprint === SELF,
    kind: fingerprint === SELF ? "desktop" : "agentred",
    labels: [],
    ...over,
  } as device_pref_svc.DeviceItem;
}

function lanRow(id: number, fingerprint: string): DeviceRowModel {
  return {
    key: `lan:${id}`,
    name: `box-${id}`,
    online: true,
    lastSeenAt: 0,
    lan: { id, daemonFingerprint: fingerprint, url: "ws://x" } as DeviceView,
    paths: [],
    signedOut: false,
    viaRelay: false,
  };
}

function account(
  over: Partial<server_svc.Device> & { fingerprint: string },
): server_svc.Device {
  return {
    id: 1,
    name: over.fingerprint,
    kind: "desktop",
    platform: "darwin",
    version: "0.9.0",
    lastSeenAt: 0,
    status: 1,
    online: true,
    isThisDevice: false,
    ...over,
  } as server_svc.Device;
}

function facts(
  fingerprint: string,
  over: Partial<device_facts_svc.DeviceFactsView> = {},
): device_facts_svc.DeviceFactsView {
  return {
    fingerprint,
    name: "",
    kind: "agentred",
    isSelf: false,
    reportedAt: 5,
    reachable: true,
    ...over,
  } as device_facts_svc.DeviceFactsView;
}

describe("composeDeviceEntries", () => {
  it("Given the account order, Then rows follow it with this computer and paired agentreds reorderable", () => {
    const entries = composeDeviceEntries({
      prefs: [pref("fp-b"), pref(SELF), pref("fp-a")],
      rows: [lanRow(1, "fp-a"), lanRow(2, "fp-b")],
      account: { known: false, devices: [] },
      facts: [facts("fp-a"), facts(SELF, { isSelf: true, kind: "desktop" })],
    });

    expect(entries.map((e) => [e.type, e.fingerprint, e.reorderable])).toEqual([
      ["agentred", "fp-b", true],
      ["self", SELF, true],
      ["agentred", "fp-a", true],
    ]);
    expect(entries[2].facts?.fingerprint).toBe("fp-a");
    expect(entries[1].facts?.isSelf).toBe(true);
  });

  it("Given a logged-out desktop, Then only this computer and the paired agentreds are listed", () => {
    const entries = composeDeviceEntries({
      prefs: [pref(SELF), pref("fp-a")],
      rows: [lanRow(1, "fp-a")],
      account: { known: false, devices: [] },
      facts: [],
    });

    expect(entries.map((e) => e.type)).toEqual(["self", "agentred"]);
    expect(entries[0].type === "self" && entries[0].account).toBeUndefined();
  });

  it("Given the account list, Then other desktops follow the ordered devices, this computer takes its account identity, and cli devices are left out", () => {
    const thisMac = account({
      fingerprint: SELF,
      name: "this-mac",
      isThisDevice: true,
    });
    const studio = account({ id: 2, fingerprint: "fp-studio", name: "studio" });
    const cli = account({ id: 3, fingerprint: "fp-cli", kind: "cli" });
    const entries = composeDeviceEntries({
      prefs: [pref(SELF), pref("fp-a")],
      rows: [lanRow(1, "fp-a")],
      account: { known: true, devices: [thisMac, studio, cli] },
      facts: [facts("fp-studio", { kind: "desktop" })],
    });

    expect(entries.map((e) => [e.type, e.fingerprint, e.reorderable])).toEqual([
      ["self", SELF, true],
      ["agentred", "fp-a", true],
      ["desktop", "fp-studio", false],
    ]);
    expect(entries[0].type === "self" && entries[0].account?.name).toBe(
      "this-mac",
    );
    expect(entries[2].facts?.fingerprint).toBe("fp-studio");
  });

  it("Given another desktop in the account order, Then it takes its place there, reorderable and with its labels", () => {
    const studio = account({ id: 2, fingerprint: "fp-studio", name: "studio" });
    const entries = composeDeviceEntries({
      prefs: [
        pref(SELF),
        pref("fp-studio", { kind: "desktop", labels: ["win"] }),
        pref("fp-a"),
      ],
      rows: [lanRow(1, "fp-a")],
      account: { known: true, devices: [studio] },
      facts: [facts("fp-studio", { kind: "desktop" })],
    });

    expect(entries.map((e) => [e.type, e.fingerprint, e.reorderable])).toEqual([
      ["self", SELF, true],
      ["desktop", "fp-studio", true],
      ["agentred", "fp-a", true],
    ]);
    expect(entries[1].labels).toEqual(["win"]);
    expect(entries[1].type === "desktop" && entries[1].account.name).toBe(
      "studio",
    );
    expect(entries[1].facts?.fingerprint).toBe("fp-studio");
  });

  it("Given an ordered desktop the account snapshot no longer lists, Then it still keeps its place under the name the order knows", () => {
    const entries = composeDeviceEntries({
      prefs: [pref(SELF), pref("fp-gone", { kind: "desktop", name: "old-pc" })],
      rows: [],
      account: { known: true, devices: [] },
      facts: [],
    });

    expect(entries.map((e) => [e.type, e.fingerprint, e.reorderable])).toEqual([
      ["self", SELF, true],
      ["desktop", "fp-gone", true],
    ]);
    expect(entries[1].type === "desktop" && entries[1].account.name).toBe(
      "old-pc",
    );
  });

  it("Given an agentred row that is not in the account order yet, Then it is listed after the ordered ones and cannot be dragged", () => {
    const entries = composeDeviceEntries({
      prefs: [pref(SELF)],
      rows: [lanRow(1, "fp-new"), lanRow(2, "")],
      account: { known: false, devices: [] },
      facts: [],
    });

    expect(entries.map((e) => [e.fingerprint, e.reorderable])).toEqual([
      [SELF, true],
      ["fp-new", false],
      ["", false],
    ]);
  });

  it("Given device prefs that failed to load, Then this computer still comes first and nothing is reorderable", () => {
    const entries = composeDeviceEntries({
      prefs: null,
      selfFingerprint: SELF,
      rows: [lanRow(1, "fp-a")],
      account: { known: false, devices: [] },
      facts: [],
    });

    expect(entries.map((e) => [e.type, e.reorderable])).toEqual([
      ["self", false],
      ["agentred", false],
    ]);
  });

  it("carries each ordered device's labels", () => {
    const entries = composeDeviceEntries({
      prefs: [
        pref(SELF, { labels: ["home"] }),
        pref("fp-a", { labels: ["gpu"] }),
      ],
      rows: [lanRow(1, "fp-a")],
      account: { known: false, devices: [] },
      facts: [],
    });

    expect(entries.map((e) => e.labels)).toEqual([["home"], ["gpu"]]);
  });
});

describe("composeDeviceEntries without a known self fingerprint", () => {
  it("Given only the account list knows this computer, Then it is still listed once, first", () => {
    const thisMac = account({
      fingerprint: SELF,
      name: "this-mac",
      isThisDevice: true,
    });
    const entries = composeDeviceEntries({
      prefs: null,
      rows: [],
      account: { known: true, devices: [thisMac] },
      facts: [],
    });

    expect(entries.map((e) => [e.type, e.fingerprint])).toEqual([
      ["self", SELF],
    ]);
  });
});
