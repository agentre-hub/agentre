import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { presetForKey } from "../presets/preset-registry";

import { RowSecondaryLine } from "./row-secondary-line";

const agent = { name: "Atlas", color: "agent-3" };
const project = { name: "Agentre", color: "agent-7" };
const machine = { name: "书房小主机", online: true };

/** 第二行里说了哪几维，按它们出现的先后。 */
function dimensions(): string[] {
  return [...screen.getByTestId("row-secondary-line").children].map(
    (part) => (part as HTMLElement).dataset.dimension ?? "",
  );
}

describe("RowSecondaryLine", () => {
  it("时间轴没有组头也没有行首，三维全落第二行（决策 8）", () => {
    render(
      <RowSecondaryLine
        axis="time"
        agent={agent}
        project={project}
        machine={machine}
      />,
    );

    expect(dimensions()).toEqual(["agent", "project", "machine"]);
    const line = screen.getByTestId("row-secondary-line");
    expect(line.textContent).toContain("Atlas");
    expect(line.textContent).toContain("Agentre");
    expect(line.textContent).toContain("书房小主机");
  });

  it("按项目分组时第二行只说机器：项目在组头、Agent 在行首，重复一遍是浪费一行", () => {
    render(
      <RowSecondaryLine
        axis="project"
        agent={agent}
        project={project}
        machine={machine}
      />,
    );

    expect(dimensions()).toEqual(["machine"]);
  });

  it("按 Agent 分组时同理：组头说 Agent、行首说项目，第二行只剩机器", () => {
    render(
      <RowSecondaryLine
        axis="agent"
        agent={agent}
        project={project}
        machine={machine}
      />,
    );

    expect(dimensions()).toEqual(["machine"]);
  });

  it("按机器分组时第二行只说项目：组头已经说了是哪台机器、在不在线", () => {
    render(
      <RowSecondaryLine
        axis="machine"
        agent={agent}
        project={project}
        machine={{ name: "书房小主机", online: false }}
      />,
    );

    expect(dimensions()).toEqual(["project"]);
    expect(screen.getByTestId("row-secondary-line").textContent).not.toContain(
      "书房小主机",
    );
  });

  it("机器离线时在机器名后面跟一枚离线图标（名「离线」），不写字、也不让整条行变灰", () => {
    // 本体在 server 上：机器离线只影响能不能发新消息、不影响读。
    render(
      <RowSecondaryLine
        axis="agent"
        agent={agent}
        machine={{ name: "旧笔记本", online: false }}
      />,
    );

    const line = screen.getByTestId("row-secondary-line");
    expect(screen.getByRole("img", { name: "Offline" })).toBeInTheDocument();
    expect(line).toHaveTextContent("旧笔记本");
    expect(line).not.toHaveTextContent("Offline");
    expect(line).not.toHaveTextContent("·");
  });

  it("在线的机器不画任何在线标记", () => {
    render(<RowSecondaryLine axis="agent" agent={agent} machine={machine} />);

    expect(screen.getByTestId("row-secondary-line")).not.toHaveTextContent(
      "Offline",
    );
    expect(screen.queryByRole("img", { name: "Offline" })).toBeNull();
  });

  it("自由会话如实写宿主给的那句话并把字形置灰，不留半行空白（决策 7）", () => {
    render(
      <RowSecondaryLine
        axis="time"
        agent={agent}
        project={null}
        freeLabel="随手对话"
      />,
    );

    expect(dimensions()).toEqual(["agent", "project"]);
    expect(screen.getByTestId("row-secondary-line")).toHaveTextContent(
      "随手对话",
    );
  });

  it("项目缺席而宿主没给兜底文案时，那一段整个省略", () => {
    render(<RowSecondaryLine axis="time" agent={agent} project={null} />);

    expect(dimensions()).toEqual(["agent"]);
  });

  it("这一行没什么可说时不画一条空行", () => {
    render(<RowSecondaryLine axis="project" agent={agent} project={project} />);

    expect(screen.queryByTestId("row-secondary-line")).toBeNull();
  });

  it("Agent 头像用宿主那一枚，项目图标按自己的 key 解", () => {
    render(
      <RowSecondaryLine
        axis="time"
        agent={agent}
        project={{ ...project, icon: "rocket" }}
        agentGlyph={<span data-testid="host-agent">A</span>}
      />,
    );

    expect(screen.getByTestId("host-agent")).toBeInTheDocument();
    expect(
      screen
        .getByTestId("row-secondary-line")
        .querySelector("[data-kind='project-avatar'] svg")
        ?.getAttribute("class"),
    ).toContain("lucide-rocket");
  });

  describe("Agent 的完整身份（决策 17）", () => {
    const withIdentity = (identity: {
      avatarIcon?: string;
      avatarDataUrl?: string;
    }) => (
      <RowSecondaryLine
        axis="time"
        agent={{ ...agent, ...identity }}
        project={project}
      />
    );

    it("上传图片：第二行里画的是图片", () => {
      render(withIdentity({ avatarDataUrl: "data:image/png;base64,AAAA" }));

      expect(
        screen
          .getByRole("img", { name: "Atlas" })
          .querySelector("img")
          ?.getAttribute("src"),
      ).toBe("data:image/png;base64,AAAA");
    });

    it("预设 key：画注册表里的预设图", () => {
      render(withIdentity({ avatarIcon: "preset:agent-assistant" }));

      expect(
        screen
          .getByRole("img", { name: "Atlas" })
          .querySelector("img")
          ?.getAttribute("src"),
      ).toBe(presetForKey("preset:agent-assistant")?.src);
    });

    it("图标 key：画词表里的图标，而不是首字母", () => {
      render(withIdentity({ avatarIcon: "hammer" }));

      const glyph = screen.getByRole("img", { name: "Atlas" });
      expect(glyph.querySelector("svg")).not.toBeNull();
      expect(glyph).not.toHaveTextContent("A");
    });

    it("什么都没有：照旧画首字母", () => {
      render(withIdentity({}));

      expect(screen.getByRole("img", { name: "Atlas" })).toHaveTextContent("A");
    });
  });

  it("应用发起的会话在任意轴上都展示「来自「<应用>」」来源标记", () => {
    const { rerender } = render(
      <RowSecondaryLine
        axis="time"
        agent={agent}
        project={project}
        origin={{ kind: "app", name: "Status Board" }}
      />,
    );

    expect(dimensions()).toEqual(["agent", "project", "origin"]);
    expect(screen.getByTestId("row-secondary-line")).toHaveTextContent(
      /From "Status Board"|来自「Status Board」/,
    );

    rerender(
      <RowSecondaryLine
        axis="agent"
        agent={agent}
        project={project}
        origin={{ kind: "app", name: "Status Board" }}
      />,
    );
    expect(dimensions()).toEqual(["origin"]);
    expect(screen.getByTestId("row-secondary-line")).toHaveTextContent(
      /From "Status Board"|来自「Status Board」/,
    );
  });
});
