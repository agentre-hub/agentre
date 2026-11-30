import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
  deviceLabels,
  deviceLabelSuffix,
  deviceLabelText,
  DeviceLabel,
  type DeviceLabelEntry,
} from "./device-label";
import { agentreUiResources } from "../i18n";

type Bundle = { [key: string]: string | Bundle };

function translator(language: "zh-CN" | "en") {
  const bundle = agentreUiResources[language] as Bundle;
  return (key: string, options: Record<string, unknown> = {}) => {
    let value: unknown = bundle;
    for (const part of key.split(".")) {
      value = (value as Bundle | undefined)?.[part];
    }
    if (typeof value !== "string") throw new Error(`missing key ${key}`);
    return value.replace(/\{\{(\w+)\}\}/g, (_, name: string) =>
      String(options[name] ?? ""),
    );
  };
}

const read = (device: DeviceLabelEntry) => ({
  name: device.name,
  kind: device.kind,
  fingerprint: device.fingerprint,
});

const device = (over: Partial<DeviceLabelEntry>): DeviceLabelEntry => ({
  fingerprint: "sha256:aaaaaa1111",
  name: "MacBook",
  kind: "desktop",
  ...over,
});

describe("deviceLabels", () => {
  it("Given two fingerprint-less items with different names, Then each keeps its own name", () => {
    const first = device({ fingerprint: "", name: "MacBook" });
    const second = device({ fingerprint: "", name: "office-mac" });
    const label = deviceLabels([first, second], read);

    expect(label(first)).toEqual({
      name: "MacBook",
      kind: "",
      fingerprint: "",
    });
    expect(label(second)).toEqual({
      name: "office-mac",
      kind: "",
      fingerprint: "",
    });
  });

  it("Given a local computer without a fingerprint next to an agentred with the same name, Then both add their kind", () => {
    const local = device({ fingerprint: "", name: "box", kind: "desktop" });
    const box = device({
      fingerprint: "sha256:aaaaaa1111",
      name: "box",
      kind: "agentred",
    });
    const label = deviceLabels([local, box], read);

    expect(label(local)).toEqual({
      name: "box",
      kind: "desktop",
      fingerprint: "",
    });
    expect(label(box)).toEqual({
      name: "box",
      kind: "agentred",
      fingerprint: "",
    });
  });

  it("Given the same non-empty fingerprint listed twice, Then it is one device and adds no suffix; a copied object gets the plain name", () => {
    const first = device({ fingerprint: "sha256:aaaaaa1111", name: "solo" });
    const second = { ...first };
    const copied = { ...first, name: "solo" };
    const label = deviceLabels([first, second], read);

    expect(label(first)).toEqual({ name: "solo", kind: "", fingerprint: "" });
    expect(label(second)).toEqual({ name: "solo", kind: "", fingerprint: "" });
    expect(label(copied)).toEqual({ name: "solo", kind: "", fingerprint: "" });
  });

  it("Given the same fingerprint twice in a same-name group, Then it counts once and every copy gets the same suffix", () => {
    const first = device({ fingerprint: "sha256:aaaaaa1111", name: "box" });
    const second = { ...first };
    const other = device({ fingerprint: "sha256:bbbbbb2222", name: "box" });
    const label = deviceLabels([first, second, other], read);

    expect(label(first)).toEqual({
      name: "box",
      kind: "desktop",
      fingerprint: "aaaaaa",
    });
    expect(label(second)).toEqual(label(first));
    expect(label(other)).toEqual({
      name: "box",
      kind: "desktop",
      fingerprint: "bbbbbb",
    });
  });

  it.each([
    ["surrounding spaces", "box", " box "],
    ["letter case", "Build", "build"],
  ])(
    "Given names that differ only in %s, Then they count as the same name and each keeps its own spelling",
    (_, firstName, secondName) => {
      const first = device({
        fingerprint: "sha256:aaaaaa1111",
        name: firstName,
      });
      const second = device({
        fingerprint: "sha256:bbbbbb2222",
        name: secondName,
      });
      const label = deviceLabels([first, second], read);

      expect(label(first)).toEqual({
        name: firstName,
        kind: "desktop",
        fingerprint: "aaaaaa",
      });
      expect(label(second)).toEqual({
        name: secondName,
        kind: "desktop",
        fingerprint: "bbbbbb",
      });
    },
  );

  it("Given one fingerprint listed under two names, Then each entry keeps its own name", () => {
    const first = device({ fingerprint: "sha256:aaaaaa1111", name: "old" });
    const second = device({ fingerprint: "sha256:aaaaaa1111", name: "new" });
    const label = deviceLabels([first, second], read);

    expect(label(first).name).toBe("old");
    expect(label(second).name).toBe("new");
  });

  it("Given a copied object from a duplicate-name list, Then it keeps its own plain name and invents no suffix", () => {
    const local = device({ fingerprint: "", name: "box", kind: "desktop" });
    const box = device({
      fingerprint: "sha256:aaaaaa1111",
      name: "box",
      kind: "agentred",
    });
    const label = deviceLabels([local, box], read);

    expect(label({ ...local })).toEqual({
      name: "box",
      kind: "",
      fingerprint: "",
    });
  });

  it("Given the same name on a desktop and an agentred, Then both add their kind and no fingerprint", () => {
    const local = device({ fingerprint: "sha256:desktop1", name: "MacBook" });
    const box = device({
      fingerprint: "sha256:agentred1",
      name: "MacBook",
      kind: "agentred",
    });
    const labels = deviceLabels([local, box], read);

    expect(labels(local)).toMatchObject({ kind: "desktop", fingerprint: "" });
    expect(labels(box)).toMatchObject({ kind: "agentred", fingerprint: "" });
  });

  it("Given three devices with the same name and mixed kinds, Then only the same-kind pair adds the fingerprint", () => {
    const first = device({ fingerprint: "sha256:aaaaaa1111" });
    const second = device({ fingerprint: "sha256:bbbbbb2222" });
    const third = device({
      fingerprint: "sha256:cccccc3333",
      kind: "agentred",
    });
    const labels = deviceLabels([first, second, third], read);

    expect(labels(first)).toEqual({
      name: "MacBook",
      kind: "desktop",
      fingerprint: "aaaaaa",
    });
    expect(labels(second)).toEqual({
      name: "MacBook",
      kind: "desktop",
      fingerprint: "bbbbbb",
    });
    expect(labels(third)).toEqual({
      name: "MacBook",
      kind: "agentred",
      fingerprint: "",
    });
  });

  it("Given two same-kind devices whose fingerprints share their first six characters, Then the suffixes are identical and nothing more is invented", () => {
    const first = device({ fingerprint: "sha256:abcdefAAAA" });
    const second = device({ fingerprint: "sha256:abcdefBBBB" });
    const labels = deviceLabels([first, second], read);

    expect(deviceLabelSuffix(labels(first), translator("en"))).toBe(
      deviceLabelSuffix(labels(second), translator("en")),
    );
    expect(labels(first)).toEqual({
      name: "MacBook",
      kind: "desktop",
      fingerprint: "abcdef",
    });
  });

  it("Given fingerprints without a scheme, Then the first six characters of the whole value are used", () => {
    const first = device({ fingerprint: "0123456789abcdef" });
    const second = device({ fingerprint: "fedcba9876543210" });
    const labels = deviceLabels([first, second], read);

    expect(labels(first).fingerprint).toBe("012345");
    expect(labels(second).fingerprint).toBe("fedcba");
  });

  it("Given two fingerprint-less items with the same name and kind, Then the kind is added and no fingerprint is invented", () => {
    const first = device({ fingerprint: "", name: "box", kind: "agentred" });
    const second = device({ fingerprint: "", name: "box", kind: "agentred" });
    const label = deviceLabels([first, second], read);

    expect(label(first)).toEqual({
      name: "box",
      kind: "agentred",
      fingerprint: "",
    });
    expect(label(second)).toEqual({
      name: "box",
      kind: "agentred",
      fingerprint: "",
    });
  });

  it("Given an empty list, Then there are no labels and an item outside it stays plain", () => {
    const lone = device({ fingerprint: "", name: "box" });
    const label = deviceLabels([], read);

    expect(label(lone)).toEqual({ name: "box", kind: "", fingerprint: "" });
  });

  it("Given the same devices in another order, Then each device keeps the same label", () => {
    const items = [
      device({ fingerprint: "sha256:aaaaaa1111", name: "box" }),
      device({
        fingerprint: "sha256:bbbbbb2222",
        name: "box",
        kind: "agentred",
      }),
      device({ fingerprint: "sha256:cccccc3333", name: "other" }),
    ];
    const forward = deviceLabels(items, read);
    const reverse = deviceLabels([...items].reverse(), read);

    expect(items.map((item) => forward(item))).toEqual(
      [...items]
        .reverse()
        .map((item) => reverse(item))
        .reverse(),
    );
  });
});

describe("deviceLabelText", () => {
  it("Given English, Then the kind and fingerprint follow the name in that language's own wording", () => {
    const first = device({ fingerprint: "sha256:aaaaaa1111" });
    const second = device({ fingerprint: "sha256:bbbbbb2222" });
    const label = deviceLabels([first, second], read)(first);

    const t = translator("en");
    expect(deviceLabelSuffix(label, t)).toBe(" (Desktop · aaaaaa)");
    expect(deviceLabelText(label, t)).toBe("MacBook (Desktop · aaaaaa)");
  });

  it("Given Chinese, Then the same parts use the Chinese kind word", () => {
    const first = device({
      fingerprint: "sha256:aaaaaa1111",
      kind: "agentred",
    });
    const second = device({
      fingerprint: "sha256:bbbbbb2222",
      kind: "agentred",
    });
    const label = deviceLabels([first, second], read)(first);

    const t = translator("zh-CN");
    expect(deviceLabelSuffix(label, t)).toBe("（agentred · aaaaaa）");
    expect(deviceLabelText(label, t)).toBe("MacBook（agentred · aaaaaa）");
  });

  it("Given an unknown kind, Then the text never contains undefined or empty brackets", () => {
    const first = device({
      fingerprint: "sha256:aaaaaa1111",
      name: "box",
      kind: "mystery",
    });
    const second = device({
      fingerprint: "sha256:bbbbbb2222",
      name: "box",
      kind: "mystery",
    });
    const label = deviceLabels([first, second], read)(first);

    const text = deviceLabelText(label, translator("en"));
    expect(text).toBe("box (aaaaaa)");
    expect(text).not.toContain("undefined");
    expect(text).not.toContain("()");
    expect(text).not.toContain("( )");
  });
});

describe("DeviceLabel", () => {
  it("Given a long name and a suffix, Then the name truncates and the suffix is a separate non-truncating element", () => {
    render(
      <DeviceLabel
        parts={{
          name: "a-very-long-device-name-that-would-otherwise-hide-the-suffix",
          kind: "agentred",
          fingerprint: "abc123",
        }}
        nameClassName="name-cell"
        suffixClassName="suffix-cell"
      />,
    );

    const name = screen.getByText(/a-very-long/);
    const suffix = screen.getByText(/agentred · abc123/);
    expect(name).toHaveClass("truncate", "name-cell");
    expect(suffix).toHaveClass("shrink-0", "suffix-cell");
    expect(suffix).not.toHaveClass("truncate");
  });
});
