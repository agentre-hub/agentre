import { describe, expect, it } from "vitest";

import { followsMemberEngine } from "./member-engine-follow";

describe("followsMemberEngine (Go dispatch.SessionUsesMemberEngine 同判据)", () => {
  it("Given 选了成员生效的那份 When 判断 Then 跟随", () => {
    expect(followsMemberEngine(3, 3)).toBe(true);
    expect(followsMemberEngine("sync-a", "sync-a")).toBe(true);
  });

  it("Given 没选配置而成员有生效配置 When 判断 Then 用的就是成员的，跟随", () => {
    expect(followsMemberEngine(0, 3)).toBe(true);
    expect(followsMemberEngine(undefined, 3)).toBe(true);
    expect(followsMemberEngine("", "sync-a")).toBe(true);
    expect(followsMemberEngine(null, "sync-a")).toBe(true);
  });

  it("Given 选了另一份配置 When 判断 Then 不跟随", () => {
    expect(followsMemberEngine(5, 3)).toBe(false);
    expect(followsMemberEngine("sync-b", "sync-a")).toBe(false);
    expect(followsMemberEngine(5, 0)).toBe(false);
    expect(followsMemberEngine("sync-b", "")).toBe(false);
  });

  it("Given 没选配置且成员也没有生效配置 When 判断 Then 不跟随（空不算）", () => {
    expect(followsMemberEngine(0, 0)).toBe(false);
    expect(followsMemberEngine("", "")).toBe(false);
    expect(followsMemberEngine(null, undefined)).toBe(false);
    expect(followsMemberEngine(undefined, null)).toBe(false);
  });
});
