import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { AppsView } from "../apps/apps-view";
import { createMockAppsPort } from "../apps/__testing__/fixtures";
import { PluginsView } from "../plugins/plugins-view";
import { createMockPluginsPort } from "../plugins/__testing__/fixtures";

const boom = () => vi.fn().mockRejectedValue(new Error("dial tcp: refused"));

describe("整页读取失败", () => {
  it("Given 插件列表读不出来且原因不明 Then 只说没读到什么，不说「操作失败」，原文在详情里，能重试", async () => {
    const listPlugins = boom();
    render(
      <PluginsView
        port={createMockPluginsPort({ listPlugins })}
        selected="plg-x"
        onSelect={vi.fn()}
      />,
    );
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Couldn't load plugins");
    expect(alert).not.toHaveTextContent(/operation|plugins page/i);
    expect(
      screen.getByText("dial tcp: refused").closest("details"),
    ).not.toBeNull();
    await userEvent.click(screen.getAllByRole("button", { name: "Retry" })[0]);
    expect(listPlugins).toHaveBeenCalledTimes(2);
  });

  it("Given 宽屏两栏 Then 左栏那一份只在窄屏单栏时露出，不左右各报一次", async () => {
    render(
      <PluginsView
        port={createMockPluginsPort({ listPlugins: boom() })}
        selected={null}
        onSelect={vi.fn()}
      />,
    );
    await screen.findAllByRole("alert");
    const inList = screen
      .getAllByText("Couldn't load plugins")
      .filter((el) => el.closest("aside"));
    expect(inList).toHaveLength(1);
    expect(inList[0].closest(".md\\:hidden")).not.toBeNull();
  });

  it("Given 应用读不出来 Then 说的是没读到应用", async () => {
    render(
      <AppsView
        port={createMockAppsPort({ listApps: boom() })}
        selected={null}
        onSelect={vi.fn()}
      />,
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't load apps",
    );
  });
});
