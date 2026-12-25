import * as React from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useChatAgentsStore } from "@/stores/chat-agents-store";

import type { engine_profile_svc } from "../../../../../wailsjs/go/models";
import { OrgChartPage } from "../../org-chart-page";
import { OrgIndex, type OrgIndexProps } from "../org-index";
import type { OrgAgent, OrgDepartment } from "../types";

// 只有「深链落地」那组用到整页：组织数据换成夹具，索引与视图状态走真实现。
const orgDataMock = vi.hoisted(() => ({ useOrgData: vi.fn() }));
vi.mock("../use-org-data", () => ({ useOrgData: orgDataMock.useOrgData }));

function dept(p: Partial<OrgDepartment> & { id: number }): OrgDepartment {
  return {
    id: p.id,
    name: p.name ?? `d${p.id}`,
    description: "",
    icon: "hammer",
    accentColor: "agent-2",
    parentId: p.parentId ?? 0,
    leadAgentId: p.leadAgentId ?? 0,
    leadAgentName: p.leadAgentName ?? "",
    sortOrder: p.sortOrder ?? 0,
    directAgentCount: 0,
    subdepartmentCount: 0,
    memberCount: p.memberCount ?? 0,
    createtime: 0,
    updatetime: 0,
  } as OrgDepartment;
}

// engineId 是**夹具自己的**便捷参数：LoadOrg 给每名成员带上按继承链解析出的生效引擎
// 配置（effectiveEngine）；不给就是「解析不到任何一份」。
const profileName: Record<number, string> = { 5: "Claude Code", 6: "Codex" };

function agent(
  p: Partial<OrgAgent> & { id: number; engineId?: number | null },
): OrgAgent {
  const engineId = p.engineId === undefined ? 5 : p.engineId;
  return {
    id: p.id,
    name: p.name ?? `a${p.id}`,
    description: p.description ?? "",
    avatarColor: "agent-1",
    avatarIcon: "",
    avatarDataUrl: "",
    systemBadge: p.systemBadge ?? "",
    departmentId: p.departmentId ?? 0,
    departmentName: "",
    parentAgentId: p.parentAgentId ?? 0,
    parentAgentName: "",
    sortOrder: p.sortOrder ?? 0,
    prompt: [],
    effectiveEngine:
      engineId === null
        ? undefined
        : {
            engineProfileId: engineId,
            engineProfileName: profileName[engineId],
            runtimeType: "claudecode",
            source: "account_default",
          },
  } as unknown as OrgAgent;
}

const engineProfiles = [
  { id: 5, name: "Claude Code", type: "claudecode" },
  { id: 6, name: "Codex", type: "codex" },
] as engine_profile_svc.EngineProfileItem[];

const departments = [
  dept({
    id: 1,
    name: "工程部",
    sortOrder: 1,
    leadAgentId: 2,
    leadAgentName: "Eva",
  }),
  dept({ id: 2, name: "平台组", parentId: 1, sortOrder: 1 }),
  dept({ id: 3, name: "产品部", sortOrder: 2 }),
];

const agents = [
  agent({ id: 1, name: "CEO 助手", systemBadge: "DEFAULT" }),
  agent({
    id: 2,
    name: "Eva",
    description: "工程总监",
    departmentId: 1,
    sortOrder: 1,
    engineId: 5,
  }),
  agent({ id: 3, name: "Bob", parentAgentId: 2, sortOrder: 1 }),
  agent({
    id: 5,
    name: "Dan",
    departmentId: 1,
    sortOrder: 2,
    engineId: 6,
  }),
  agent({ id: 6, name: "Ann", departmentId: 2, sortOrder: 1 }),
  agent({
    id: 7,
    name: "Doc",
    departmentId: 3,
    sortOrder: 1,
    engineId: null,
  }),
];

function setup(overrides: Partial<OrgIndexProps> = {}) {
  const props: OrgIndexProps = {
    departments,
    agents,
    engineProfiles,
    selected: null,
    onSelect: vi.fn(),
    onMoveAgent: vi.fn(),
    onMoveDepartment: vi.fn(),
    onReorderAgent: vi.fn(),
    onCreateDepartment: vi.fn(),
    onCreateAgent: vi.fn(),
    ...overrides,
  };
  const user = userEvent.setup({ pointerEventsCheck: 0 });
  render(<OrgIndex {...props} />);
  return { props, user };
}

function renderIndex() {
  const props: OrgIndexProps = {
    departments,
    agents,
    engineProfiles,
    selected: null,
    onSelect: vi.fn(),
    onMoveAgent: vi.fn(),
    onMoveDepartment: vi.fn(),
    onReorderAgent: vi.fn(),
    onCreateDepartment: vi.fn(),
    onCreateAgent: vi.fn(),
  };
  const view = render(<OrgIndex {...props} />);
  return {
    rerender: (next: OrgAgent[]) =>
      view.rerender(<OrgIndex {...props} agents={next} />),
  };
}

function announcement(): string {
  return screen.getByTestId("org-index-announcer").textContent ?? "";
}

async function pickUp(
  user: ReturnType<typeof userEvent.setup>,
  testId: string,
) {
  const handle = screen.getByTestId(testId);
  handle.focus();
  await user.keyboard(" ");
}

async function moveUntil(
  user: ReturnType<typeof userEvent.setup>,
  pattern: RegExp,
) {
  for (let step = 0; step < 40; step += 1) {
    if (pattern.test(announcement())) return;
    await user.keyboard("{ArrowDown}");
  }
  throw new Error(
    `no drop target matched ${pattern} (last announcement: ${announcement()})`,
  );
}

/** 元素及其后代上所有画边 / 分隔线的类名（状态色条另行断言）。 */
function lineTokens(root: Element): string[] {
  return [root, ...Array.from(root.querySelectorAll("*"))]
    .flatMap((el) => (el.getAttribute("class") ?? "").split(/\s+/))
    .filter((token) => !token.startsWith("file:")) // 文件选择按钮的内部样式
    .map((token) => token.replace(/^(?:[a-z-]+:)+/, ""))
    .filter((token) => /^(?:border|divide)(?:-|$)/.test(token));
}

describe("OrgIndex 一屏之内", () => {
  it("工具条与筛选 chip 行之间不画线，筛选入口是填充按钮", () => {
    const { container } = render(
      <OrgIndex
        departments={departments}
        agents={agents}
        engineProfiles={engineProfiles}
        selected={null}
        onSelect={vi.fn()}
        onMoveAgent={vi.fn()}
        onMoveDepartment={vi.fn()}
        onReorderAgent={vi.fn()}
        onCreateDepartment={vi.fn()}
        onCreateAgent={vi.fn()}
      />,
    );

    expect(lineTokens(container)).toEqual([]);
  });

  // 决策 12「筛选不常驻占位」：顶栏只有搜索框与**一个**筛选入口，两维筛选都收在
  // 那个入口里。否决过的正是「常驻两个下拉」——未筛选时它们既不说明用途也占掉一行。
  it("顶栏只有搜索框与一个筛选入口：两维不各占一个常驻下拉", () => {
    setup();

    expect(screen.getByLabelText("Search agents")).toBeInTheDocument();
    expect(screen.getByTestId("org-filter-entry")).toBeInTheDocument();
    expect(screen.queryByTestId("org-filter-engine")).toBeNull();
    expect(screen.queryByTestId("org-filter-reportsTo")).toBeNull();
  });

  // 索引列是宿主给的 300px 固定宽、overflow-hidden。搜索框若写死宽度（曾是 w-60），
  // 加上内边距与筛选按钮就超出列宽，筛选按钮被列边裁掉一半。让位的只能是搜索框。
  it("搜索框吃剩余宽度、不写死宽度，筛选入口不收缩：窄列里按钮不被裁", () => {
    setup();

    const input = screen.getByLabelText("Search agents");
    const field = input.parentElement as HTMLElement;
    expect(field).toHaveClass("flex-1", "min-w-0");
    expect(input).toHaveClass("w-full");
    expect(
      Array.from(input.classList).filter((c) => /^w-(?!full$)/.test(c)),
    ).toEqual([]);
    expect(screen.getByTestId("org-filter-entry")).toHaveClass("shrink-0");
  });

  it("两维筛选都在那一个入口里：打开就能各选各的", async () => {
    const { user } = setup();

    await user.click(screen.getByTestId("org-filter-entry"));

    expect(
      await screen.findByTestId("org-filter-engine-option-6"),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("org-filter-reportsTo-option-2"),
    ).toBeInTheDocument();
  });

  it("没筛选时 chip 不占行，命中后长出可清除的 chip", async () => {
    const { user } = setup();

    expect(screen.queryByTestId("org-index-chips")).toBeNull();

    await user.click(screen.getByTestId("org-filter-entry"));
    await user.click(await screen.findByTestId("org-filter-engine-option-6"));

    const chip = await screen.findByRole("button", {
      name: "Clear filter Engine profile: Codex",
    });
    expect(screen.getByTestId("org-index-chips")).toBeInTheDocument();
    // 只剩生效配置是它的那一个 Agent
    expect(screen.getByTestId("org-row-5")).toBeInTheDocument();
    expect(screen.queryByTestId("org-row-2")).toBeNull();

    await user.click(chip);
    expect(screen.queryByTestId("org-index-chips")).toBeNull();
    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
  });

  it("搜索自己不长 chip：搜索框已经把词摆在那儿了", async () => {
    const { user } = setup();

    await user.type(screen.getByLabelText("Search agents"), "Eva");

    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
    expect(screen.queryByTestId("org-index-chips")).toBeNull();
  });
});

describe("OrgIndex 组头与行", () => {
  it("组头带皇冠（负责人）+ 某某，子部门缩在父部门里", () => {
    setup();

    const header = screen.getByTestId("org-group-1");
    expect(header).toHaveTextContent("工程部");
    expect(
      within(header).getByRole("img", { name: "Leader" }),
    ).toBeInTheDocument();
    expect(header).toHaveTextContent("Eva");
    expect(header).not.toHaveTextContent("Lead");
    expect(screen.getByTestId("org-group-2")).toHaveAttribute(
      "data-depth",
      "1",
    );
    expect(header).toHaveAttribute("data-depth", "0");
  });

  it("空部门照常摆组头", () => {
    setup();

    expect(screen.getByTestId("org-group-3")).toHaveTextContent("产品部");
  });

  it("行缩在自己的部门头下一级，部门外的行不缩", () => {
    setup();

    // 部门里的行比组头缩一级 —— 否则成员与部门名挤在同一条左缘，读不出归属。
    expect(screen.getByTestId("org-group-1")).toHaveAttribute(
      "data-depth",
      "0",
    );
    expect(screen.getByTestId("org-row-2")).toHaveAttribute("data-indent", "1");
    // 系统 Agent 不属于任何部门，与顶层部门头平齐。
    expect(screen.getByTestId("org-row-1")).toHaveAttribute("data-indent", "0");
  });

  it("下属 Agent 与主管平排，行内带 ↳ 主管", () => {
    setup();

    const bob = screen.getByTestId("org-row-3");
    expect(bob).toHaveTextContent("↳ Eva");
    // 平排：下属行不靠缩进表达从属，缩进只跟着所在部门走 —— 主管与下属同为 1。
    expect(bob).toHaveAttribute("data-indent", "1");
    expect(screen.getByTestId("org-row-2")).toHaveAttribute("data-indent", "1");
    expect(screen.getByTestId("org-row-2")).not.toHaveTextContent("↳");
    // 子部门里的行跟着子部门缩一级（层级只剩「部门套部门」这一种）
    expect(screen.getByTestId("org-row-6")).toHaveAttribute("data-indent", "2");
  });

  it("↳ 主管随数据变化：落定后行内那句跟着新上级走", () => {
    const { rerender } = renderIndex();

    expect(screen.getByTestId("org-row-3")).toHaveTextContent("↳ Eva");

    // 落定后 useOrgData 会重取；这里直接给新的上级，行内那句必须跟着改
    rerender(
      agents.map((a) =>
        a.id === 3
          ? ({ ...a, parentAgentId: 5, parentAgentName: "Eva" } as OrgAgent)
          : a,
      ),
    );

    expect(screen.getByTestId("org-row-3")).toHaveTextContent("↳ Dan");
  });

  it("点行选中 Agent，点组头选中部门，选中态落在行上", async () => {
    const { props, user } = setup({ selected: { kind: "agent", id: 2 } });

    expect(screen.getByTestId("org-row-2")).toHaveAttribute(
      "aria-current",
      "true",
    );
    expect(screen.getByTestId("org-row-3")).not.toHaveAttribute("aria-current");

    await user.click(screen.getByTestId("org-row-select-5"));
    expect(props.onSelect).toHaveBeenCalledWith({ kind: "agent", id: 5 });

    await user.click(screen.getByTestId("org-group-select-3"));
    expect(props.onSelect).toHaveBeenCalledWith({ kind: "department", id: 3 });
  });
});

describe("OrgIndex 组头上的入口与收放", () => {
  // 「新建部门 / 加 Agent」今天只在空态里出现，有了部门之后索引里就没有入口了。
  // 组头的 ＋ 补的正是这个（规格决策 12 也不允许把它顶到顶栏上）。
  it("每个组头上都有「往这个部门加 Agent」，不必回空态去找", async () => {
    const { props, user } = setup();

    await user.click(
      screen.getByRole("button", { name: "Add agent to 工程部" }),
    );

    expect(props.onCreateAgent).toHaveBeenCalledWith(1);
  });

  it("宿主不给这条能力时组头上就没有那个 ＋", () => {
    setup({ onCreateAgent: undefined });

    expect(
      screen.queryByRole("button", { name: "Add agent to 工程部" }),
    ).toBeNull();
  });

  it("收起一个部门：它自己的行与子部门整块收走，组头留在原地", async () => {
    const { user } = setup();

    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
    expect(screen.getByTestId("org-group-2")).toBeInTheDocument();

    const toggle = screen.getByTestId("org-group-toggle-1");
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    await user.click(toggle);

    expect(screen.getByTestId("org-group-1")).toBeInTheDocument();
    expect(screen.getByTestId("org-group-toggle-1")).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(screen.queryByTestId("org-row-2")).toBeNull();
    // 子部门连同它的行一起收走：只收一层会让「质量」浮在收起的「研发」下面。
    expect(screen.queryByTestId("org-group-2")).toBeNull();
    expect(screen.queryByTestId("org-row-6")).toBeNull();
    // 别的部门不受影响
    expect(screen.getByTestId("org-group-3")).toBeInTheDocument();

    await user.click(screen.getByTestId("org-group-toggle-1"));
    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
  });
});

// B3：新建成功后宿主把选中态交给索引；索引负责让那一行真的露出来 —— 收起的祖先
// 展开、滚到可见。新节点要等那次重拉落地才进数据，所以「选中了却还找不到」时要等着。
describe("OrgIndex 选中的那一行露出来", () => {
  function props(overrides: Partial<OrgIndexProps> = {}): OrgIndexProps {
    return {
      departments,
      agents,
      engineProfiles,
      selected: null,
      onSelect: vi.fn(),
      onMoveAgent: vi.fn(),
      onMoveDepartment: vi.fn(),
      onReorderAgent: vi.fn(),
      onCreateDepartment: vi.fn(),
      ...overrides,
    };
  }

  let scrollIntoView: ReturnType<typeof vi.fn>;
  const nativeScrollIntoView = Object.getOwnPropertyDescriptor(
    Element.prototype,
    "scrollIntoView",
  );
  beforeEach(() => {
    scrollIntoView = vi.fn();
    Element.prototype.scrollIntoView =
      scrollIntoView as unknown as Element["scrollIntoView"];
  });
  afterEach(() => {
    // 还原成测试环境原来的样子（有就放回去，没有才删），不留给后面的用例一个缺口。
    if (nativeScrollIntoView) {
      Object.defineProperty(
        Element.prototype,
        "scrollIntoView",
        nativeScrollIntoView,
      );
    } else {
      delete (Element.prototype as Partial<Element>).scrollIntoView;
    }
  });

  it("Given 祖先部门已收起且新 Agent 还没进数据, When 选中它、随后数据落地, Then 祖先展开、行被选中并滚到可见", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const view = render(<OrgIndex {...props()} />);
    await user.click(screen.getByTestId("org-group-toggle-1"));
    expect(screen.queryByTestId("org-group-2")).toBeNull();

    const selected = { kind: "agent" as const, id: 9 };
    view.rerender(<OrgIndex {...props({ selected })} />);
    const zoe = agent({ id: 9, name: "Zoe", departmentId: 2, sortOrder: 2 });
    view.rerender(
      <OrgIndex {...props({ selected, agents: [...agents, zoe] })} />,
    );

    const row = await screen.findByTestId("org-row-9");
    expect(row).toHaveAttribute("aria-current", "true");
    expect(screen.getByTestId("org-group-toggle-1")).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    expect(scrollIntoView.mock.contexts.at(-1)).toBe(row);
  });

  it("Given 父部门已收起, When 选中它下面新建的子部门, Then 父部门展开、子部门组头被选中并滚到可见", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const view = render(<OrgIndex {...props()} />);
    await user.click(screen.getByTestId("org-group-toggle-1"));

    const design = dept({ id: 4, name: "设计组", parentId: 1, sortOrder: 2 });
    view.rerender(
      <OrgIndex
        {...props({
          selected: { kind: "department", id: 4 },
          departments: [...departments, design],
        })}
      />,
    );

    const header = await screen.findByTestId("org-group-4");
    expect(header).toHaveAttribute("aria-current", "true");
    expect(scrollIntoView.mock.contexts.at(-1)).toBe(header);
  });

  it("Given 用户自己收起了一个部门, When 选中别处的行, Then 不去动那个收起", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const view = render(<OrgIndex {...props()} />);
    await user.click(screen.getByTestId("org-group-toggle-1"));

    view.rerender(
      <OrgIndex {...props({ selected: { kind: "agent", id: 7 } })} />,
    );

    expect(screen.getByTestId("org-row-7")).toHaveAttribute(
      "aria-current",
      "true",
    );
    expect(screen.getByTestId("org-group-toggle-1")).toHaveAttribute(
      "aria-expanded",
      "false",
    );
  });
});

describe("OrgIndex 行的密度", () => {
  it("Given members with an effective engine profile, When the index renders, Then each row tail is that profile's name and a member without one has no tail", () => {
    setup();

    expect(screen.getByTestId("org-row-tail-2")).toHaveTextContent(
      /^Claude Code$/,
    );
    expect(screen.getByTestId("org-row-tail-5")).toHaveTextContent(/^Codex$/);
    // 没有执行目标也不再标「无目标」：解析不到配置就不写行尾。
    expect(screen.queryByTestId("org-row-tail-7")).toBeNull();
    expect(screen.queryByText("No target")).toBeNull();
  });

  // 规格 2026-12-10「组织索引」：LoadOrg 只给适用的模型覆盖；有就在配置名后接型号。
  it("Given members whose model override applies, When the index renders, Then the tail adds the model and a CLI-default override reads CLI default", () => {
    setup({
      agents: agents.map((a) =>
        a.id === 2
          ? ({
              ...a,
              modelOverride: { source: "provider", label: "Sonnet 4.5" },
            } as OrgAgent)
          : a.id === 5
            ? ({
                ...a,
                modelOverride: { source: "cli", label: "" },
              } as OrgAgent)
            : a,
      ),
    });

    expect(screen.getByTestId("org-row-tail-2")).toHaveTextContent(
      /^Claude Code · Sonnet 4\.5$/,
    );
    expect(screen.getByTestId("org-row-tail-5")).toHaveTextContent(
      /^Codex · CLI default$/,
    );
    expect(screen.getByTestId("org-row-tail-6")).toHaveTextContent(
      /^Claude Code$/,
    );
  });

  it("索引里的头像是 18px 的小方块，不是详情里那枚 32px", () => {
    setup();

    const avatar = screen
      .getByTestId("org-row-2")
      .querySelector('[role="img"]');
    expect(avatar?.className).toContain("size-4.5");
    expect(avatar?.className).not.toContain("size-8");
  });

  it("索引里的行不带描述第二行", () => {
    setup();

    expect(screen.queryByText("工程总监")).toBeNull();
  });
});

describe("OrgIndex 两种空态", () => {
  it("搜索无结果时说出哪些条件同时生效，并一键清除", async () => {
    const { user } = setup();

    await user.click(screen.getByTestId("org-filter-entry"));
    await user.click(await screen.findByTestId("org-filter-engine-option-6"));
    await user.type(screen.getByLabelText("Search agents"), "zzz");

    expect(await screen.findByText("No agents found")).toBeInTheDocument();
    const conditions = screen.getByTestId("org-index-no-match-conditions");
    expect(conditions).toHaveTextContent("Search: zzz");
    expect(conditions).toHaveTextContent("Engine profile: Codex");
    expect(screen.queryByTestId("org-group-1")).toBeNull();

    await user.click(screen.getByRole("button", { name: "Clear all filters" }));

    expect(screen.getByTestId("org-group-1")).toBeInTheDocument();
    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
  });

  it("一个部门都没建时给出路：新建部门 / 添加 Agent", async () => {
    const { props, user } = setup({ departments: [], agents: [agents[0]] });

    expect(screen.getByText("No departments created")).toBeInTheDocument();
    // 系统 Agent 那一行仍在
    expect(screen.getByTestId("org-row-1")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "New Department" }));
    expect(props.onCreateDepartment).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Add Agent" }));
    expect(props.onCreateAgent).toHaveBeenCalledTimes(1);
  });

  it("没有可挂载节点时不给「添加 Agent」这条出路", () => {
    setup({ departments: [], agents: [], onCreateAgent: undefined });

    expect(screen.getByText("No departments created")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add Agent" })).toBeNull();
  });
});

describe("OrgIndex 键盘拖拽：拾起 / 移动 / 落下 / 取消", () => {
  it("落在组头上 → moveAgent{ newDepartmentId, newParentAgentId: 0 }", async () => {
    const { props, user } = setup();

    await pickUp(user, "org-row-handle-3");
    expect(announcement()).toContain("Picked up Bob");

    await moveUntil(user, /move into 产品部/);
    await user.keyboard("{Enter}");

    expect(props.onMoveAgent).toHaveBeenCalledWith(3, {
      departmentId: 3,
      parentAgentId: 0,
    });
    expect(props.onReorderAgent).not.toHaveBeenCalled();
  });

  it("落在另一行上 → moveAgent{ newDepartmentId: 0, newParentAgentId }", async () => {
    const { props, user } = setup();

    await pickUp(user, "org-row-handle-5");
    await moveUntil(user, /report to Bob/);
    await user.keyboard("{Enter}");

    expect(props.onMoveAgent).toHaveBeenCalledWith(5, {
      departmentId: 0,
      parentAgentId: 3,
    });
  });

  it("落在行间细线上 → reorderAgents(部门, 上级, 新次序)", async () => {
    const { props, user } = setup();

    await pickUp(user, "org-row-handle-5");
    await moveUntil(user, /place before Eva/);
    await user.keyboard("{Enter}");

    expect(props.onReorderAgent).toHaveBeenCalledWith(1, 0, [5, 2]);
    expect(props.onMoveAgent).not.toHaveBeenCalled();
  });

  it("部门落在部门组头上 → moveDepartment", async () => {
    const { props, user } = setup();

    await pickUp(user, "org-group-handle-2");
    await moveUntil(user, /move into 产品部/);
    await user.keyboard("{Enter}");

    expect(props.onMoveDepartment).toHaveBeenCalledWith(2, 3);
  });

  it("当前落点属于哪一类不只靠颜色：三类各自被读出来", async () => {
    const { user } = setup();
    const seen: string[] = [];

    await pickUp(user, "org-row-handle-5");
    for (let step = 0; step < 12; step += 1) {
      await user.keyboard("{ArrowDown}");
      seen.push(announcement());
    }

    expect(seen.some((s) => s.includes("Reorder"))).toBe(true);
    expect(seen.some((s) => s.includes("Change manager"))).toBe(true);
    expect(seen.some((s) => s.includes("Change department"))).toBe(true);
  });

  it("非法落点保持可见并显示为拒绝态，落下也不发写操作", async () => {
    const { props, user } = setup();

    // Eva 拖到自己的下属 Bob 上会成环
    await pickUp(user, "org-row-handle-2");
    await moveUntil(user, /report to Bob/);

    expect(announcement()).toContain("can't drop");
    expect(announcement()).toContain("own subordinate");
    // 落点没有消失，只是画成拒绝态
    expect(screen.getByTestId("org-row-3")).toHaveAttribute(
      "data-drop-state",
      "invalid",
    );

    await user.keyboard("{Enter}");
    expect(props.onMoveAgent).not.toHaveBeenCalled();
    expect(props.onReorderAgent).not.toHaveBeenCalled();
    // 仍在拖拽中：拒绝不等于取消
    expect(screen.getByTestId("org-row-3")).toHaveAttribute(
      "data-drop-state",
      "invalid",
    );
  });

  it("系统 Agent 那一行也是拒绝态：读得出拒绝的理由", async () => {
    const { props, user } = setup();

    await pickUp(user, "org-row-handle-5");
    await moveUntil(user, /report to CEO/);

    expect(announcement()).toContain("doesn't accept drops");
    expect(screen.getByTestId("org-row-1")).toHaveAttribute(
      "data-drop-state",
      "invalid",
    );

    await user.keyboard("{Enter}");
    expect(props.onMoveAgent).not.toHaveBeenCalled();
  });

  it("部门落到自己的子部门上被拒绝", async () => {
    const { props, user } = setup();

    await pickUp(user, "org-group-handle-1");
    await moveUntil(user, /move into 平台组/);

    expect(announcement()).toContain("can't drop");
    await user.keyboard("{Enter}");
    expect(props.onMoveDepartment).not.toHaveBeenCalled();
  });

  it("Esc 取消，落点全部收起且不发写操作", async () => {
    const { props, user } = setup();

    await pickUp(user, "org-row-handle-5");
    await moveUntil(user, /move into 产品部/);
    await user.keyboard("{Escape}");

    expect(announcement()).toContain("Drag cancelled");
    expect(screen.getByTestId("org-group-3")).not.toHaveAttribute(
      "data-drop-state",
    );
    await user.keyboard("{Enter}");
    expect(props.onMoveAgent).not.toHaveBeenCalled();
  });

  it("系统 Agent 不可拖动：它那一行没有拖拽柄", () => {
    setup();

    expect(screen.queryByTestId("org-row-handle-1")).toBeNull();
    expect(screen.getByTestId("org-row-handle-5")).toBeInTheDocument();
  });
});

/** 「待配置」受控于宿主：这里用一个最小的宿主把开关接上。 */
function NeedsSetupHost(
  props: Partial<OrgIndexProps> & { initialNeedsSetup?: boolean },
) {
  const { initialNeedsSetup = false, ...rest } = props;
  const [needsSetup, setNeedsSetup] = React.useState(initialNeedsSetup);
  return (
    <OrgIndex
      departments={departments}
      agents={agents}
      engineProfiles={engineProfiles}
      selected={null}
      onSelect={vi.fn()}
      onMoveAgent={vi.fn()}
      onMoveDepartment={vi.fn()}
      onReorderAgent={vi.fn()}
      onCreateDepartment={vi.fn()}
      needsSetupReasons={
        new Map([
          [5, "No agent backend configured"],
          [6, "No engine profile yet"],
        ])
      }
      needsSetup={needsSetup}
      onNeedsSetupChange={setNeedsSetup}
      {...rest}
    />
  );
}

describe("OrgIndex 「待配置」筛选", () => {
  it("筛选入口里多一项「待配置」，选上后只剩缺口 Agent，并长出可清除的 chip", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<NeedsSetupHost />);

    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
    await user.click(screen.getByTestId("org-filter-entry"));
    await user.click(await screen.findByTestId("org-filter-setup-option-1"));

    expect(screen.getByTestId("org-row-5")).toBeInTheDocument();
    expect(screen.getByTestId("org-row-6")).toBeInTheDocument();
    expect(screen.queryByTestId("org-row-2")).toBeNull();
    expect(screen.queryByTestId("org-row-1")).toBeNull();

    await user.click(
      screen.getByRole("button", { name: "Clear filter Needs setup" }),
    );
    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
  });

  it("不能对话的 Agent 行带 status-waiting 点与可读名里它自己缺的那一环，能对话的没有", () => {
    render(<NeedsSetupHost />);

    const gapRow = screen.getByTestId("org-row-5");
    expect(gapRow.querySelector("[data-gap-dot]")).not.toBeNull();
    expect(screen.getByTestId("org-row-select-5")).toHaveAccessibleName(
      /, No agent backend configured$/,
    );
    expect(screen.getByTestId("org-row-select-6")).toHaveAccessibleName(
      /, No engine profile yet$/,
    );

    const okRow = screen.getByTestId("org-row-2");
    expect(okRow.querySelector("[data-gap-dot]")).toBeNull();
    expect(screen.getByTestId("org-row-select-2")).not.toHaveAttribute(
      "aria-label",
    );
  });

  it("开着「待配置」却没有缺口时走无结果空态，「清除全部条件」把它也关掉", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<NeedsSetupHost initialNeedsSetup needsSetupReasons={new Map()} />);

    expect(await screen.findByText("No agents found")).toBeInTheDocument();
    expect(
      screen.getByTestId("org-index-no-match-conditions"),
    ).toHaveTextContent("Needs setup");

    await user.click(screen.getByRole("button", { name: "Clear all filters" }));
    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
  });

  it("宿主不给缺口名单时没有这一维（与 server 侧/旧调用方一致）", async () => {
    const { user } = setup();

    await user.click(screen.getByTestId("org-filter-entry"));
    await screen.findByTestId("org-filter-engine-option-6");
    expect(screen.queryByTestId("org-filter-setup-option-1")).toBeNull();
  });
});

describe("OrgChartPage 「待配置」", () => {
  beforeEach(() => {
    localStorage.clear();
    orgDataMock.useOrgData.mockReturnValue({
      loading: false,
      error: null,
      departments,
      agents,
      engineProfiles,
      availableTools: [],
      moveAgent: vi.fn(),
      moveDepartment: vi.fn(),
      reorderAgents: vi.fn(),
      updateDepartment: vi.fn(),
      deleteDepartment: vi.fn(),
      updateAgent: vi.fn(),
      deleteAgent: vi.fn(),
      uploadAgentAvatar: vi.fn(),
      deleteAgentAvatar: vi.fn(),
      createDepartment: vi.fn(),
      createAgent: vi.fn(),
    });
    useChatAgentsStore.getState().__reset();
    vi.spyOn(useChatAgentsStore.getState(), "load").mockResolvedValue();
    useChatAgentsStore.setState({
      agents: [
        { id: 2, name: "Eva", chattable: true, blockReason: "" },
        { id: 5, name: "Dan", chattable: false, blockReason: "no-backend" },
        {
          id: 6,
          name: "Ann",
          chattable: false,
          blockReason: "no-backend",
        },
      ] as never,
      loading: false,
      error: null,
    });
  });

  it("筛「待配置」时只列出不能对话的 Agent", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(
      <MemoryRouter initialEntries={["/org"]}>
        <OrgChartPage />
      </MemoryRouter>,
    );
    await user.click(screen.getByTestId("org-filter-entry"));
    await user.click(await screen.findByTestId("org-filter-setup-option-1"));

    expect(
      await screen.findByRole("button", { name: "Clear filter Needs setup" }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("org-row-5")).toBeInTheDocument();
    expect(screen.getByTestId("org-row-6")).toBeInTheDocument();
    expect(screen.queryByTestId("org-row-2")).toBeNull();
  });

  // 规格 S2「可读名带原因」：原因是这个 Agent 的 blockReason 说的那一环，
  // 与对话侧「暂不能对话」弹窗同一句短文案，不是一句笼统的「需要配置」。
  it("索引行的可读名带上各自 blockReason 的原因", () => {
    render(
      <MemoryRouter initialEntries={["/org"]}>
        <OrgChartPage />
      </MemoryRouter>,
    );

    expect(screen.getByTestId("org-row-select-5")).toHaveAccessibleName(
      /, No engine profile yet$/,
    );
    expect(screen.getByTestId("org-row-select-6")).toHaveAccessibleName(
      /, No engine profile yet$/,
    );
    expect(screen.getByTestId("org-row-select-2")).not.toHaveAttribute(
      "aria-label",
    );
  });

  it("进来时不预选", () => {
    render(
      <MemoryRouter initialEntries={["/org"]}>
        <OrgChartPage />
      </MemoryRouter>,
    );

    expect(screen.queryByTestId("org-index-chips")).toBeNull();
    expect(screen.getByTestId("org-row-2")).toBeInTheDocument();
  });
});
