import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import {
  OrgEngineField,
  resolveOrgEngineCard,
  type OrgEngineProfileOption,
} from "./org-engine-field";

// 成员详情「执行」栏第一块与部门「成员默认引擎」共用的引擎卡 + 选择弹层（规格「成员详情
// 『执行』栏」1、「部门」）：卡上写生效配置的名称、运行时、模型来源与力度；跟随时标出跟随谁；
// 弹层第一项是「跟随 … · <配置名>」，下面全部配置带引用数，最后是「新建引擎配置」。

const PROFILES: OrgEngineProfileOption[] = [
  {
    id: 1,
    name: "Default Claude",
    runtime: "claudecode",
    reasoningEffort: "high",
    agentCount: 3,
  },
  {
    id: 2,
    name: "Team Codex",
    runtime: "codex",
    providerName: "OpenAI",
    modelName: "gpt-5",
    agentCount: 1,
  },
];

describe("resolveOrgEngineCard", () => {
  it("Given the holder references a live profile, Then that profile is shown and it is not following", () => {
    expect(resolveOrgEngineCard(2, PROFILES, PROFILES[0])).toEqual({
      profile: PROFILES[1],
      following: false,
    });
  });

  it("Given the holder follows, Then the inherited profile is shown as following", () => {
    expect(resolveOrgEngineCard(0, PROFILES, PROFILES[0])).toEqual({
      profile: PROFILES[0],
      following: true,
    });
  });

  it("Given the referenced profile is gone, Then it falls back to the inherited one, the same way the backend chain does", () => {
    expect(resolveOrgEngineCard(99, PROFILES, PROFILES[1])).toEqual({
      profile: PROFILES[1],
      following: true,
    });
  });

  it("Given it follows and nothing is inherited, Then there is no profile", () => {
    expect(resolveOrgEngineCard(0, PROFILES, null)).toEqual({
      profile: null,
      following: true,
    });
  });
});

describe("OrgEngineField", () => {
  it("Given a member following its department, When rendered, Then the card names the inherited profile with runtime, CLI login and effort and marks whom it follows", () => {
    render(
      <OrgEngineField
        scope="member"
        value={0}
        profiles={PROFILES}
        inherited={PROFILES[0]}
        follow={{ kind: "department", name: "Engineering" }}
        onChange={vi.fn()}
      />,
    );

    expect(screen.getByRole("heading", { name: "Engine" })).toBeInTheDocument();
    const card = screen.getByRole("button", { name: /Default Claude/ });
    expect(within(card).getByText("Claude Code")).toBeInTheDocument();
    expect(within(card).getByText("Use CLI login state")).toBeInTheDocument();
    expect(within(card).getByText("High · high")).toBeInTheDocument();
    expect(within(card).getByText("Follows Engineering")).toBeInTheDocument();
  });

  it("Given a member with its own provider-bound profile, When rendered, Then the card shows provider › model and no follow mark", () => {
    render(
      <OrgEngineField
        scope="member"
        value={2}
        profiles={PROFILES}
        inherited={PROFILES[0]}
        follow={{ kind: "accountDefault" }}
        onChange={vi.fn()}
      />,
    );

    const card = screen.getByRole("button", { name: /Team Codex/ });
    expect(within(card).getByText("OpenAI › gpt-5")).toBeInTheDocument();
    expect(within(card).queryByText(/Follows/)).toBeNull();
  });

  it("Given the picker is opened, When the user picks the follow item or a profile, Then onChange gets 0 or that profile's id and re-picking the current one is not a change", async () => {
    const onChange = vi.fn();
    render(
      <OrgEngineField
        scope="member"
        value={2}
        profiles={PROFILES}
        inherited={PROFILES[0]}
        follow={{ kind: "department", name: "Engineering" }}
        onChange={onChange}
        onCreateProfile={vi.fn()}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /Team Codex/ }));
    const options = screen.getAllByRole("menuitemradio");
    expect(options.map((o) => o.textContent)).toEqual([
      expect.stringContaining("Follows Engineering · Default Claude"),
      expect.stringContaining("Default Claude"),
      expect.stringContaining("Team Codex"),
    ]);
    expect(options[2]).toHaveAttribute("aria-checked", "true");
    expect(options[1]).toHaveTextContent("3 members");
    expect(options[2]).toHaveTextContent("1 member");

    await userEvent.click(options[0]);
    expect(onChange).toHaveBeenLastCalledWith(0);

    // 宿主还没换值：卡上仍是 Team Codex。再开一次挑另一份；挑当前那份不算一次改动。
    await userEvent.click(screen.getByRole("button", { name: /Team Codex/ }));
    await userEvent.click(
      screen
        .getAllByRole("menuitemradio")
        .find((o) => o.textContent?.startsWith("Team Codex"))!,
    );
    expect(onChange).toHaveBeenCalledTimes(1);
    await userEvent.click(screen.getByRole("button", { name: /Team Codex/ }));
    await userEvent.click(
      screen
        .getAllByRole("menuitemradio")
        .find((o) => o.textContent?.startsWith("Default Claude"))!,
    );
    expect(onChange).toHaveBeenLastCalledWith(1);
  });

  it("Given a host that can create profiles, When the user picks New engine profile, Then the host is asked and nothing is selected", async () => {
    const onChange = vi.fn();
    const onCreateProfile = vi.fn();
    render(
      <OrgEngineField
        scope="member"
        value={0}
        profiles={PROFILES}
        inherited={PROFILES[0]}
        follow={{ kind: "accountDefault" }}
        onChange={onChange}
        onCreateProfile={onCreateProfile}
      />,
    );

    await userEvent.click(
      screen.getByRole("button", { name: /Default Claude/ }),
    );
    await userEvent.click(
      screen.getByRole("menuitem", { name: "New engine profile" }),
    );
    expect(onCreateProfile).toHaveBeenCalledTimes(1);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("Given a top-level department that follows with no account default, When rendered, Then the card says no profile is available and the follow item says so too", async () => {
    render(
      <OrgEngineField
        scope="department"
        value={0}
        profiles={[]}
        inherited={null}
        follow={{ kind: "accountDefault" }}
        onChange={vi.fn()}
      />,
    );

    expect(
      screen.getByRole("heading", { name: "Default engine for members" }),
    ).toBeInTheDocument();
    const card = screen.getByRole("button", {
      name: /No engine profile available/,
    });
    await userEvent.click(card);
    expect(screen.getByRole("menuitemradio")).toHaveTextContent(
      "Follows account default · none available",
    );
    expect(
      screen.queryByRole("menuitem", { name: "New engine profile" }),
    ).toBeNull();
  });

  it("Given a department below another, When the follow item renders, Then it says it follows the parent department", async () => {
    render(
      <OrgEngineField
        scope="department"
        value={2}
        profiles={PROFILES}
        inherited={PROFILES[0]}
        follow={{ kind: "parentDepartment" }}
        onChange={vi.fn()}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /Team Codex/ }));
    expect(screen.getAllByRole("menuitemradio")[0]).toHaveTextContent(
      "Follows parent department · Default Claude",
    );
  });

  it.each([
    ["openclaw", "Gateway default model"],
    ["hermes", "Hermes owns its model config"],
  ])(
    "Given a %s profile without a provider, When the card renders, Then the model source is not mislabelled as CLI login",
    (runtime, expected) => {
      render(
        <OrgEngineField
          scope="member"
          value={5}
          profiles={[{ id: 5, name: "Service", runtime }]}
          inherited={null}
          follow={{ kind: "accountDefault" }}
          onChange={vi.fn()}
        />,
      );
      const card = screen.getByRole("button", { name: /Service/ });
      expect(within(card).getByText(expected)).toBeInTheDocument();
      expect(within(card).queryByText("Use CLI login state")).toBeNull();
    },
  );
});
