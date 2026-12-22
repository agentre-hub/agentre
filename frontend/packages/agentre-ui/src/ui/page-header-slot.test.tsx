import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { describe, expect, it, vi } from "vitest";

import { AppsView } from "../apps/apps-view";
import {
  createMockAppsPort,
  sampleRunningProgramApp,
} from "../apps/__testing__/fixtures";
import * as pkg from "../index";
import { MarketView } from "../market/market-view";
import {
  createMockPluginsPort,
  sampleCatalogItems,
  sampleGithubPlugin,
} from "../plugins/__testing__/fixtures";
import { PluginsView } from "../plugins/plugins-view";
import { PageHeaderSlotProvider } from "./page-header-slot";

/** 手机宿主的页头替身：有返回就是返回键，没有就是菜单键。 */
function Phone({ children }: { children: React.ReactNode }) {
  return (
    <PageHeaderSlotProvider
      render={({ title, onBack, actions }) => (
        <header data-testid="host-header">
          {onBack ? (
            <button type="button" onClick={onBack}>
              host-back
            </button>
          ) : (
            <button type="button">host-menu</button>
          )}
          <h1>{title}</h1>
          {actions}
        </header>
      )}
    >
      {children}
    </PageHeaderSlotProvider>
  );
}

describe("宿主页头插槽", () => {
  it("Given 手机宿主画页头 When 看应用列表 Then 标题只出现一次，左边是菜单", async () => {
    render(
      <Phone>
        <AppsView
          port={createMockAppsPort()}
          selected={null}
          onSelect={vi.fn()}
        />
      </Phone>,
    );
    await screen.findByText(sampleRunningProgramApp.name);
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(screen.getByText("host-menu")).toBeInTheDocument();
  });

  it("Given 手机宿主画页头 When 看应用详情 Then 名称与返回都只有页头那一份，更多操作在页头里", async () => {
    const onSelect = vi.fn();
    render(
      <Phone>
        <AppsView
          port={createMockAppsPort()}
          selected={sampleRunningProgramApp.id}
          onSelect={onSelect}
        />
      </Phone>,
    );
    await screen.findByRole("heading", { name: sampleRunningProgramApp.name });
    const header = screen.getByTestId("host-header");
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "Back to apps" })).toBeNull();
    expect(
      within(header).getByRole("button", { name: /More/i }),
    ).toBeInTheDocument();
    await userEvent.click(within(header).getByText("host-back"));
    expect(onSelect).toHaveBeenCalledWith(null);
  });

  it("Given 应用没取回来 When 停在详情 Then 仍有带返回的页头，不会走不出去", async () => {
    render(
      <Phone>
        <AppsView
          port={createMockAppsPort({
            listApps: vi.fn().mockRejectedValue(new Error("offline")),
          })}
          selected="app-x"
          onSelect={vi.fn()}
        />
      </Phone>,
    );
    await screen.findByRole("alert");
    expect(screen.getByText("host-back")).toBeInTheDocument();
  });

  it("Given 手机宿主画页头 When 看市场条目 Then 返回先回市场，再回插件列表", async () => {
    const onBackToList = vi.fn();
    render(
      <Phone>
        <MarketView
          port={createMockPluginsPort()}
          onBackToList={onBackToList}
        />
      </Phone>,
    );
    const item = sampleCatalogItems[0];
    await userEvent.click(await screen.findByText(item.name));
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      item.name,
    );
    await userEvent.click(screen.getByText("host-back"));
    expect(onBackToList).not.toHaveBeenCalled();
    await userEvent.click(screen.getByText("host-back"));
    expect(onBackToList).toHaveBeenCalledTimes(1);
  });

  it("Given 手机宿主画页头 When 看插件列表与详情 Then 标题只有一份，添加与更多都在页头里", async () => {
    const onSelect = vi.fn();
    const port = createMockPluginsPort();
    const view = render(
      <Phone>
        <PluginsView port={port} selected={null} onSelect={onSelect} />
      </Phone>,
    );
    const listHeader = screen.getByTestId("host-header");
    expect(within(listHeader).getByText("host-menu")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Add plugin" })).toHaveLength(
      1,
    );
    expect(
      within(listHeader).getByRole("button", { name: "Add plugin" }),
    ).toBeInTheDocument();
    view.unmount();

    render(
      <Phone>
        <PluginsView
          port={port}
          selected={sampleGithubPlugin.syncId}
          onSelect={onSelect}
        />
      </Phone>,
    );
    const title = await screen.findByRole("heading", {
      level: 1,
      name: sampleGithubPlugin.name,
    });
    const header = title.closest("header")!;
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(
      within(header).getByRole("button", { name: /More/i }),
    ).toBeInTheDocument();
    await userEvent.click(within(header).getByText("host-back"));
    expect(onSelect).toHaveBeenCalledWith(null);
  });

  it("从 barrel 出得去", () => {
    expect(
      ["PageHeaderSlotProvider", "usePageHeaderSlot"].filter(
        (n) => !(n in pkg),
      ),
    ).toEqual([]);
  });
});
