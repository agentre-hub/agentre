import { describe, expect, it } from "vitest";

import {
  appDetailPath,
  appsPath,
  getPageBreadcrumbKey,
  isKnownPath,
  isNavItemActive,
  navItems,
  pageBreadcrumbKeys,
  pluginMarketPath,
} from "@/lib/app-routing";

describe("apps page routing", () => {
  it("Given the rail, Then /apps is registered as a known page with its nav entry and breadcrumb", () => {
    const paths = navItems.map((item) => item.path);
    expect(paths).toContain("/apps");
    expect(appsPath).toBe("/apps");
    expect(isKnownPath("/apps")).toBe(true);
    expect(pageBreadcrumbKeys["/apps"]).toBe(
      navItems.find((item) => item.path === "/apps")?.labelKey,
    );
  });

  it("Given an app id, Then appDetailPath encodes it under /apps and breadcrumb + active state still match /apps", () => {
    const detail = appDetailPath("my app/1");
    expect(detail).toBe("/apps/my%20app%2F1");
    expect(appDetailPath("")).toBe("/apps");
    expect(isNavItemActive(detail, "/apps")).toBe(true);
    expect(getPageBreadcrumbKey(detail)).toBe(pageBreadcrumbKeys["/apps"]);
    expect(getPageBreadcrumbKey("/apps")).toBe(pageBreadcrumbKeys["/apps"]);
    expect(getPageBreadcrumbKey("/unknown")).toBeUndefined();
  });

  it("Given a raw app id and optional deviceFingerprint, Then appDetailPath encodes composite remote ids without double-encoding", () => {
    expect(appDetailPath("status-panel", "sha256:dev-remote")).toBe(
      "/apps/sha256%3Adev-remote%3A%3Astatus-panel",
    );
    expect(
      appDetailPath("sha256:dev-remote::status-panel", "sha256:dev-remote"),
    ).toBe("/apps/sha256%3Adev-remote%3A%3Astatus-panel");
  });

  it("Given pluginMarketPath, Then it builds /plugins?view=market with optional item query param", () => {
    expect(pluginMarketPath()).toBe("/plugins?view=market");
    expect(pluginMarketPath("  ")).toBe("/plugins?view=market");
    expect(pluginMarketPath("status/panel")).toBe(
      "/plugins?view=market&item=status%2Fpanel",
    );
  });
});
