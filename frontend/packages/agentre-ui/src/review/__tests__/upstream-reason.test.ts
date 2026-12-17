import { describe, expect, it } from "vitest";

import { parseUpstreamReason } from "../upstream-reason";

describe("parseUpstreamReason", () => {
  it("splits the stored `code: detail` and maps the code to the UI key", () => {
    expect(parseUpstreamReason("auth_failed: token rejected")).toEqual({
      code: "authFailed",
      reason: "token rejected",
    });
    expect(parseUpstreamReason("diverged")).toEqual({ code: "diverged" });
  });

  it("keeps text without a known code as the reason", () => {
    expect(parseUpstreamReason("remote: permission denied")).toEqual({
      reason: "remote: permission denied",
    });
    expect(parseUpstreamReason("")).toEqual({});
    expect(parseUpstreamReason(undefined)).toEqual({});
  });
});
