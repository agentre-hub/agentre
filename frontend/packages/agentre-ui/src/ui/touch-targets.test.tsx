import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { AppsView } from "../apps/apps-view";
import { createMockAppsPort } from "../apps/__testing__/fixtures";
import { TaskExecPills } from "../board/exec-pills";
import { TaskProjectPill, TaskStagePill } from "../board/task-form-pills";
import { RevealKeyButton } from "../engine/llm-provider-models/provider-form-fields";
import { MarketView } from "../market/market-view";
import { createMockPluginsPort } from "../plugins/__testing__/fixtures";
import { FailureDetail } from "../transcript/failure-detail";
import { Button } from "./button";
import { Checkbox } from "./checkbox";
import { Input } from "./input";
import { PageHeaderSlotProvider } from "./page-header-slot";
import { SearchInput } from "./search-input";
import { SegmentedControl, SegmentedControlItem } from "./segmented-control";
import { Select, SelectTrigger, SelectValue } from "./select";
import { Switch } from "./switch";
import { Textarea } from "./textarea";
import { TouchProvider } from "./touch";

/**
 * 触屏档的尺寸底线：能点的 44px 高，能打字的 16px 字（iOS 聚焦更小的字会放大整页）。
 * 调用方常给 `h-7 text-xs` 压密度，那是桌面的密度，触屏上要让位。jsdom 不排版，
 * 这里只守类名；真实尺寸由网页端手机 e2e 测量。
 */
const controls = (
  <>
    <Input aria-label="name" className="h-7 text-xs" />
    <Textarea aria-label="note" className="text-xs" />
    <SearchInput aria-label="find" value="" onChange={() => {}} size="xs" />
    <Select>
      <SelectTrigger aria-label="pick" className="h-7">
        <SelectValue placeholder="-" />
      </SelectTrigger>
    </Select>
    <SegmentedControl value="a" onValueChange={() => {}}>
      <SegmentedControlItem value="a" className="h-6">
        A
      </SegmentedControlItem>
    </SegmentedControl>
    <Button size="icon-xs" aria-label="more" />
    <Switch aria-label="on" />
    <Checkbox aria-label="agree" />
  </>
);

describe("触屏档的尺寸底线", () => {
  it("Given 触屏档 When 调用方用了桌面密度 Then 文字输入 16px、可点高度 44px", () => {
    render(<TouchProvider>{controls}</TouchProvider>);
    for (const name of ["name", "note", "find"]) {
      const cls = screen.getByLabelText(name).className;
      expect(cls).toContain("text-base");
      expect(cls).not.toMatch(/(?:^|\s)(?:md:)?text-(?:xs|sm|2xs)(?:\s|$)/);
    }
    expect(screen.getByLabelText("name")).toHaveClass("min-h-11");
    expect(
      screen.getByLabelText("find").closest('[data-slot="search-input"]'),
    ).toHaveClass("min-h-11");
    expect(screen.getByRole("combobox", { name: "pick" })).toHaveClass(
      "min-h-11",
    );
    expect(screen.getByRole("tab", { name: "A" })).toHaveClass("min-h-11");
    for (const el of [
      screen.getByRole("button", { name: "more" }),
      screen.getByRole("switch", { name: "on" }),
      screen.getByRole("checkbox", { name: "agree" }),
    ]) {
      expect(el).toHaveClass("relative", "before:absolute", "before:min-h-11");
    }
  });

  it("Given 桌面 Then 一个尺寸类都不多", () => {
    const { container } = render(controls);
    expect(container.innerHTML).not.toContain("min-h-11");
    expect(screen.getByLabelText("name")).toHaveClass("h-7", "text-xs");
  });

  it("Given 触屏档里绝对定位的按钮 Then 定位方式仍由调用方说了算", () => {
    render(
      <TouchProvider>
        <Button aria-label="close" className="absolute right-0" />
      </TouchProvider>,
    );
    const close = screen.getByRole("button", { name: "close" });
    expect(close).toHaveClass("absolute");
    expect(close).not.toHaveClass("relative");
  });

  it("Given 触屏档 When 看市场列表 Then 分类筛选也有 44px 高", async () => {
    render(
      <TouchProvider>
        <MarketView port={createMockPluginsPort()} />
      </TouchProvider>,
    );
    const group = await screen.findByRole("group", { name: /categor/i });
    for (const chip of within(group).getAllByRole("button")) {
      expect(chip).toHaveClass("min-h-11");
    }
  });

  const compact = (
    <>
      <SearchInput
        aria-label="bare"
        variant="bare"
        value=""
        onChange={() => {}}
      />
      <FailureDetail detail="boom" />
      <TaskStagePill stage="todo" onChange={() => {}} />
      <TaskProjectPill
        projectId={1}
        projects={[{ id: 1, name: "Web", depth: 0 }]}
        onChange={() => {}}
      />
      <TaskExecPills
        agentId={null}
        projectId={null}
        engineProfileId={null}
        agentOptions={[]}
        onAgentChange={() => {}}
      />
    </>
  );

  it("Given 触屏档 When 点搜索框空白处、失败详情、任务胶囊 Then 点按区都有 44px 高", () => {
    render(<TouchProvider>{compact}</TouchProvider>);
    // bare 款外框 44px 而输入只有一行字高时，点外框空白处不会聚焦。
    expect(screen.getByLabelText("bare")).toHaveClass("min-h-11");
    for (const el of [
      screen.getByText("Details"),
      screen.getByTestId("task-pill-stage"),
      screen.getByTestId("task-pill-project"),
      screen.getByTestId("task-pill-project-clear"),
      screen.getByTestId("task-pill-agent"),
    ]) {
      expect(el).toHaveClass("relative", "before:absolute", "before:min-h-11");
    }
  });

  it("Given 桌面 Then 这几处也不多尺寸类", () => {
    const { container } = render(compact);
    expect(container.innerHTML).not.toContain("min-h-11");
  });

  it("Given 触屏档 When 看应用列表 Then 卡片标题能点的有 44px 高；页头由宿主画时不留一个孤零零的数字", async () => {
    render(
      <TouchProvider>
        <PageHeaderSlotProvider
          render={({ title }) => <header>{title}</header>}
        >
          <AppsView
            port={createMockAppsPort()}
            selected={null}
            onSelect={() => {}}
          />
        </PageHeaderSlotProvider>
      </TouchProvider>,
    );
    const title = (await screen.findByText("Status Board")).closest("button");
    expect(title).toHaveClass("relative", "before:min-h-11");
    const count = document.querySelectorAll('[data-slot="app-card"]').length;
    expect(screen.queryByText(String(count))).toBeNull();
  });

  it("Given 触屏档 When 填供应商密钥 Then 「显示」键有 44×44 的点按区", () => {
    render(
      <TouchProvider>
        <RevealKeyButton shown={false} onToggle={() => {}} />
      </TouchProvider>,
    );
    expect(screen.getByRole("button", { name: "Show API Key" })).toHaveClass(
      "before:absolute",
      "before:size-11",
    );
  });
});
