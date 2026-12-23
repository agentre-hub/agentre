import i18next from "i18next";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { PluginUISummaryList } from "./plugin-ui-summary";
import type { PluginManifestUIView } from "./types";

const baseUI: PluginManifestUIView = {
  api: 1,
  supported: true,
  claims: [{ placement: "tag", name: "poll" }],
  actions: ["message", "call"],
  domains: ["https://api.example.com"],
};

describe("PluginUISummaryList", () => {
  it("Given a manifest declaring the call action, When rendered in setup and confirm variants, Then both show the localized call-tools line in zh-CN and en", async () => {
    await i18next.changeLanguage("zh-CN");
    const { rerender } = render(
      <PluginUISummaryList ui={baseUI} variant="setup" />,
    );
    expect(
      screen.getByText("你点按钮时，直接运行它自己的工具"),
    ).toBeInTheDocument();

    rerender(<PluginUISummaryList ui={baseUI} variant="confirm" />);
    expect(
      screen.getByText("你点按钮时，直接运行它自己的工具"),
    ).toBeInTheDocument();

    await i18next.changeLanguage("en");
    rerender(<PluginUISummaryList ui={baseUI} variant="setup" />);
    expect(
      screen.getByText("Runs its own tools directly when you click a button"),
    ).toBeInTheDocument();

    rerender(<PluginUISummaryList ui={baseUI} variant="confirm" />);
    expect(
      screen.getByText("Runs its own tools directly when you click a button"),
    ).toBeInTheDocument();

    await i18next.changeLanguage("zh-CN");
  });

  it("Given a manifest without the call action, When rendered, Then the call-tools line is omitted", async () => {
    await i18next.changeLanguage("zh-CN");
    render(
      <PluginUISummaryList
        ui={{ ...baseUI, actions: ["message"] }}
        variant="confirm"
      />,
    );
    expect(
      screen.queryByText("你点按钮时，直接运行它自己的工具"),
    ).not.toBeInTheDocument();
  });
});
