import { describe, expect, it } from "vitest";

import { credentialDeviceGate, credentialGateMessage } from "./credential-gate";

const t = (key: string) => key;

describe("credentialDeviceGate", () => {
  it("Given a host with a local machine, When a credential action is asked for, Then the gate clears", () => {
    expect(credentialDeviceGate({ hasLocalDevice: true })).toBe("");
  });

  it("Given a host without a local machine, When a credential action is asked for, Then the gate is localOnly", () => {
    expect(credentialDeviceGate({ hasLocalDevice: false })).toBe("localOnly");
  });
});

describe("credentialGateMessage", () => {
  it("Given the localOnly gate, Then it maps to the shared local-only copy; the clear gate maps to nothing", () => {
    expect(credentialGateMessage("localOnly", t)).toBe(
      "engineProfiles.credential.localOnly",
    );
    expect(credentialGateMessage("", t)).toBe("");
  });
});
