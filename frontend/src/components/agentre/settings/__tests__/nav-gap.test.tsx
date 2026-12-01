import "@testing-library/jest-dom/vitest";

import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";

import { SettingsNav } from "../nav";

function renderNav(backendGap: number) {
  return render(
    <SettingsNav
      activePage="appearance"
      backendGap={backendGap}
      onPageChange={vi.fn()}
      syncEnabled={false}
    />,
  );
}

describe("settings nav gap", () => {
  it("缺口（含几个 Agent）并入按钮可读名（点本身仍 aria-hidden）", () => {
    const { container } = renderNav(2);
    expect(
      screen.getByRole("button", {
        name: "Engine Profiles, 2 agents have no engine profile yet",
      }),
    ).toBeInTheDocument();
    expect(
      container.querySelector('[data-gap-dot="engine-profile"]'),
    ).toHaveAttribute("aria-hidden", "true");
  });

  // 规格 S2 的例句：「引擎配置，有 2 个 Agent 未配置」—— 中文用全角逗号，带上数。
  it("中文可读名是规格那句：全角逗号 + Agent 数", () => {
    expect(
      i18n.t("settings.nav.engineProfileGap", {
        lng: "zh-CN",
        label: "引擎配置",
        count: 2,
      }),
    ).toBe("引擎配置，有 2 个 Agent 未配置");
  });

  it("没缺口：可读名就是标签", () => {
    renderNav(0);
    expect(
      screen.getByRole("button", { name: "Engine Profiles" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "LLM Providers" }),
    ).toBeInTheDocument();
  });
});
