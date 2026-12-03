import { beforeEach, describe, expect, it } from "vitest";

import { getInitialPath, lastPathStorageKey } from "../app-routing";

describe("getInitialPath", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("Given 上次在看板, Then 回到看板", () => {
    localStorage.setItem(lastPathStorageKey, "/issues");
    expect(getInitialPath()).toBe("/issues");
  });

  it.each(["/does-not-exist", "/settings", "", "{"])(
    "Given 存着的不是现有页面（%j）, Then 落到默认页，存着的值不动",
    (stored) => {
      localStorage.setItem(lastPathStorageKey, stored);
      expect(getInitialPath()).toBe("/chat");
      expect(localStorage.getItem(lastPathStorageKey)).toBe(stored);
    },
  );
});
