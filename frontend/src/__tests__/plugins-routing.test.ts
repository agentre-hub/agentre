import { describe, expect, it } from "vitest";

import {
  getPageBreadcrumbKey,
  isKnownPath,
  navItems,
  pageBreadcrumbKeys,
  parsePluginMarketSelection,
  pluginMarketPath,
  pluginSettingsPath,
  pluginsPath,
} from "@/lib/app-routing";

describe("plugins page routing", () => {
  it("Given the rail, Then Plugins is present after Memory and /plugins is a known path with breadcrumb", () => {
    const paths = navItems.map((item) => item.path);
    expect(paths.indexOf(pluginsPath)).toBe(paths.indexOf("/memory") + 1);
    expect(isKnownPath(pluginsPath)).toBe(true);
    expect(pageBreadcrumbKeys[pluginsPath]).toBe("nav.plugins");
    expect(getPageBreadcrumbKey("/plugins")).toBe("nav.plugins");
    expect(getPageBreadcrumbKey("/plugins/plg-linear")).toBe("nav.plugins");
  });

  it("Given market selection helpers, When building and parsing URLs, Then view and item round-trip cleanly", () => {
    expect(pluginMarketPath()).toBe("/plugins?view=market");
    expect(pluginMarketPath("official:github")).toBe(
      "/plugins?view=market&item=official%3Agithub",
    );
    expect(parsePluginMarketSelection("?view=market")).toEqual({
      isMarket: true,
      itemId: null,
    });
    expect(
      parsePluginMarketSelection("?view=market&item=official%3Agithub"),
    ).toEqual({
      isMarket: true,
      itemId: "official:github",
    });
    expect(parsePluginMarketSelection("")).toEqual({
      isMarket: false,
      itemId: null,
    });
    expect(pluginSettingsPath("plg-1")).toBe("/plugins/plg-1");
  });
});
