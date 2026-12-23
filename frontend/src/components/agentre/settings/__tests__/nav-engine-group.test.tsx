import "@testing-library/jest-dom/vitest";

import { render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";

import { settingsNavSections } from "../pages";
import { SettingsNav } from "../nav";

// 规格「引擎配置」：设置导航的「引擎」组依次为 LLM 供应商、引擎配置、设备、用量；
// 原「Agent 后端」改名「引擎配置」，原「集成 › 远端」挪进来改名「设备」。
describe("settings nav engine group", () => {
  it("引擎组依次是 LLM 供应商、引擎配置、设备、用量，集成组不再有远端", () => {
    const engine = settingsNavSections.find(
      (section) => section.labelKey === "settings.nav.engine",
    );
    expect(engine?.items.map((item) => item.id)).toEqual([
      "llm-providers",
      "engine-profile",
      "remote-devices",
      "usage",
    ]);
    const integrations = settingsNavSections.find(
      (section) => section.labelKey === "settings.nav.integrations",
    );
    expect(integrations?.items.map((item) => item.id)).not.toContain(
      "remote-devices",
    );
  });

  it("两种语言的标签：引擎配置 / 设备", () => {
    expect(i18n.t("settings.nav.engineProfile", { lng: "zh-CN" })).toBe(
      "引擎配置",
    );
    expect(i18n.t("settings.nav.remoteDevices", { lng: "zh-CN" })).toBe("设备");
    expect(i18n.t("settings.engineProfile.title", { lng: "zh-CN" })).toBe(
      "引擎配置",
    );
    expect(i18n.t("settings.nav.engineProfile", { lng: "en" })).toBe(
      "Engine Profiles",
    );
    expect(i18n.t("settings.nav.remoteDevices", { lng: "en" })).toBe("Devices");
    expect(i18n.t("settings.nav.usage", { lng: "zh-CN" })).toBe("用量");
    expect(i18n.t("settings.nav.usage", { lng: "en" })).toBe("Usage");
  });

  it("导航里三个入口按序渲染", () => {
    render(
      <SettingsNav
        activePage="appearance"
        backendGap={0}
        onPageChange={vi.fn()}
        syncEnabled={false}
      />,
    );
    const order = ["llm-providers", "engine-profile", "remote-devices"].map(
      (id) => screen.getByTestId(`settings-nav-${id}`),
    );
    expect(within(order[1]).getByText("Engine Profiles")).toBeInTheDocument();
    expect(within(order[2]).getByText("Devices")).toBeInTheDocument();
    expect(
      order[0].compareDocumentPosition(order[1]) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      order[1].compareDocumentPosition(order[2]) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });
});
