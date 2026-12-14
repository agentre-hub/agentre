import { describe, expect, it } from "vitest";

import { decodeProgramAppId, encodeProgramAppId } from "./program-app-id";

describe("program app id encoding", () => {
  it("encodes and decodes deviceFingerprint + rawAppId round-trip", () => {
    const encoded = encodeProgramAppId("sha256:agentred-1", "status-panel");
    expect(encoded).toBe("sha256:agentred-1::status-panel");
    expect(decodeProgramAppId(encoded)).toEqual({
      deviceFingerprint: "sha256:agentred-1",
      rawAppId: "status-panel",
    });
  });

  it("preserves colons inside rawAppId when decoding", () => {
    const encoded = encodeProgramAppId("sha256:dev-a", "ns:app::v2");
    expect(decodeProgramAppId(encoded)).toEqual({
      deviceFingerprint: "sha256:dev-a",
      rawAppId: "ns:app::v2",
    });
  });

  it("returns null for plain ids or malformed composite ids", () => {
    expect(decodeProgramAppId("status-panel")).toBeNull();
    expect(decodeProgramAppId("")).toBeNull();
    expect(decodeProgramAppId("::status-panel")).toBeNull();
    expect(decodeProgramAppId("sha256:dev-a::")).toBeNull();
  });
});
