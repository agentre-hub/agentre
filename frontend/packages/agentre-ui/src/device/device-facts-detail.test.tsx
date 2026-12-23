import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import {
  NATIVE_LOGIN_METHODS,
  NATIVE_LOGIN_STATES,
} from "../engine/dispatch-vocabulary.gen";
import { agentreUiResources } from "../i18n";
import { DeviceFactsDetail } from "./device-facts-detail";
import type {
  DeviceDetailPorts,
  DeviceFactsReportDTO,
  DeviceListItemView,
} from "./types";

// spec 2026-11-25「设备页」展开一行：运行时（每种一行：版本与路径，或「没找到」；原生登录
// 「已登录 · <方式>」/「未登录」/「未知」）、可达端点与凭据状态、项目路径、技能包，以及最后上报时间
// 与「刷新」。可编辑：标签；仅此设备的覆盖（各运行时的 CLI 路径，空＝自动探测）。

const NOW = 1_800_000_000_000;

const FACTS: DeviceFactsReportDTO = {
  collected_at: NOW - 120_000,
  runtimes: [
    {
      runtime: "claudecode",
      found: true,
      version: "2.1.0",
      path: "/usr/local/bin/claude",
      below_minimum: false,
      native_login: "loggedIn",
    },
    {
      runtime: "codex",
      found: true,
      version: "0.1.0",
      path: "/usr/bin/codex",
      minimum_version: "0.5.0",
      below_minimum: true,
      native_login: "unknown",
    },
    { runtime: "piagent", found: false, below_minimum: false },
  ],
  acp_engines: [{ engine_sync_id: "eng-acp", resolvable: false }],
  service_engines: [
    {
      engine_sync_id: "eng-hermes",
      runtime: "hermes",
      credential_present: true,
      last_connection: "succeeded",
    },
    {
      engine_sync_id: "eng-gone",
      runtime: "openclaw",
      credential_present: false,
      last_connection: "never",
    },
  ],
  skill_packs: [{ runtime: "claudecode", pack_ids: ["superpowers", "docs"] }],
  local_paths: [
    { project_sync_id: "proj-1", path: "/work/agentre" },
    { project_sync_id: "proj-x", path: "/work/unknown" },
  ],
};

function device(over: Partial<DeviceListItemView> = {}): DeviceListItemView {
  return {
    fingerprint: "sha256:box",
    name: "gpu-box",
    kind: "agentred",
    isSelf: false,
    online: true,
    lastSeenAt: NOW,
    labels: ["gpu"],
    facts: FACTS,
    reportedAt: NOW - 120_000,
    ...over,
  };
}

const NAMES: Pick<DeviceDetailPorts, "engineName" | "projectName"> = {
  engineName: (id) =>
    ({ "eng-acp": "Gemini ACP", "eng-hermes": "Hermes prod" })[id],
  projectName: (id) => ({ "proj-1": "Agentre" })[id],
};

function renderDetail(
  ports: DeviceDetailPorts = NAMES,
  over: Partial<DeviceListItemView> = {},
) {
  return render(
    <DeviceFactsDetail device={device(over)} now={NOW} ports={ports} />,
  );
}

describe("DeviceFactsDetail", () => {
  it("lists each known runtime with version and path, or Not found, and the native sign-in state", () => {
    renderDetail();

    const claude = screen.getByTestId("device-runtime-claudecode");
    expect(claude).toHaveTextContent("Claude Code");
    expect(claude).toHaveTextContent("2.1.0");
    expect(claude).toHaveTextContent("/usr/local/bin/claude");
    expect(claude).toHaveTextContent("Signed in");

    const codex = screen.getByTestId("device-runtime-codex");
    expect(codex).toHaveTextContent("Unknown");
    expect(codex).toHaveTextContent("Too old (needs 0.5.0)");

    expect(screen.getByTestId("device-runtime-piagent")).toHaveTextContent(
      "Not found",
    );
    // 没上报的已知运行时同样占一行，写「没找到」，不让它在界面上消失。
    expect(screen.getByTestId("device-runtime-antigravity")).toHaveTextContent(
      "Not found",
    );
  });

  it("says a local Hermes needs no credential instead of flagging it as missing", () => {
    const base = device();
    renderDetail(NAMES, {
      facts: base.facts && {
        ...base.facts,
        service_engines: [
          {
            engine_sync_id: "eng-hermes",
            runtime: "hermes",
            credential_present: false,
            credential_optional: true,
            last_connection: "never",
          },
        ],
      },
    });

    const label = screen.getByText("No credential needed");
    expect(label).not.toHaveClass("text-status-waiting-text");
    expect(screen.queryByText("No credential")).not.toBeInTheDocument();
  });

  it("shows endpoint engines with their credential state, naming deleted profiles as such", () => {
    renderDetail();

    const endpoints = screen.getByTestId("device-endpoints");
    expect(endpoints).toHaveTextContent("Gemini ACP");
    expect(endpoints).toHaveTextContent("Command not found");
    expect(endpoints).toHaveTextContent("Hermes prod");
    expect(endpoints).toHaveTextContent("Has credential");
    expect(endpoints).toHaveTextContent("Last connection succeeded");
    expect(endpoints).toHaveTextContent("Deleted engine profile");
    expect(endpoints).toHaveTextContent("No credential");
    expect(endpoints).toHaveTextContent("Never connected");
  });

  it("shows project paths with project names when known and skill packs per runtime", () => {
    renderDetail();

    const projects = screen.getByTestId("device-projects");
    expect(projects).toHaveTextContent("Agentre");
    expect(projects).toHaveTextContent("/work/agentre");
    expect(projects).toHaveTextContent("/work/unknown");
    expect(screen.getByTestId("device-skill-packs")).toHaveTextContent(
      "superpowers, docs",
    );
  });

  it("Given no report yet, Then it says nothing was received and lists no runtimes", () => {
    renderDetail(NAMES, { facts: null, reportedAt: 0 });

    expect(
      screen.getByText("Nothing reported by this device yet"),
    ).toBeInTheDocument();
    expect(
      screen.queryByTestId("device-runtime-claudecode"),
    ).not.toBeInTheDocument();
  });

  it("Given no report yet but editable CLI overrides, Then the CLI path fields are still offered without claiming anything is missing", async () => {
    const get = vi.fn().mockResolvedValue("");
    const set = vi.fn().mockResolvedValue(undefined);
    renderDetail(
      { ...NAMES, cliPaths: { get, set } },
      {
        facts: null,
        reportedAt: 0,
      },
    );

    expect(
      await screen.findByRole("textbox", { name: "Claude Code CLI path" }),
    ).toBeInTheDocument();
    expect(screen.queryByText("Not found")).not.toBeInTheDocument();
    expect(
      screen.getByText("Nothing reported by this device yet"),
    ).toBeInTheDocument();
  });

  it("shows when the facts were reported and refreshes on demand", async () => {
    const refresh = vi.fn().mockResolvedValue(undefined);
    renderDetail({ ...NAMES, refresh });

    expect(screen.getByText("Reported 2m ago")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(refresh).toHaveBeenCalledTimes(1);
  });

  it("Given a refresh that fails, Then the failure is said in the row", async () => {
    const refresh = vi.fn().mockRejectedValue(new Error("unreachable"));
    renderDetail({ ...NAMES, refresh });

    await userEvent.click(screen.getByRole("button", { name: "Refresh" }));

    expect(await screen.findByText("Refresh failed")).toBeInTheDocument();
  });

  it("Given no refresh port, Then there is no refresh button", () => {
    renderDetail();

    expect(
      screen.queryByRole("button", { name: "Refresh" }),
    ).not.toBeInTheDocument();
  });

  it("adds and removes labels through the labels port", async () => {
    const saveLabels = vi.fn().mockResolvedValue(undefined);
    renderDetail({ ...NAMES, saveLabels });

    const input = screen.getByRole("textbox", { name: "Add label" });
    await userEvent.type(input, " fast {Enter}");
    expect(saveLabels).toHaveBeenLastCalledWith(["gpu", "fast"]);

    await userEvent.click(
      screen.getByRole("button", { name: "Remove label gpu" }),
    );
    expect(saveLabels).toHaveBeenLastCalledWith([]);
  });

  it("does not save a duplicate or blank label", async () => {
    const saveLabels = vi.fn().mockResolvedValue(undefined);
    renderDetail({ ...NAMES, saveLabels });

    const input = screen.getByRole("textbox", { name: "Add label" });
    await userEvent.type(input, "gpu{Enter}");
    await userEvent.type(input, "   {Enter}");

    expect(saveLabels).not.toHaveBeenCalled();
  });

  it("Given no labels port, Then labels are read-only", () => {
    renderDetail();

    expect(
      screen.queryByRole("textbox", { name: "Add label" }),
    ).not.toBeInTheDocument();
  });

  it("loads this device's CLI path overrides and saves an edited one on blur; empty means auto-detect", async () => {
    const get = vi.fn(async (runtime: string) =>
      runtime === "claudecode" ? "/custom/claude" : "",
    );
    const set = vi.fn().mockResolvedValue(undefined);
    renderDetail({ ...NAMES, cliPaths: { get, set } });

    const claude = await screen.findByRole("textbox", {
      name: "Claude Code CLI path",
    });
    await waitFor(() => expect(claude).toHaveValue("/custom/claude"));
    const codex = screen.getByRole("textbox", { name: "Codex CLI path" });
    expect(codex).toHaveAttribute("placeholder", "Auto-detect");

    await userEvent.clear(claude);
    await userEvent.tab();
    expect(set).toHaveBeenCalledWith("claudecode", "");

    await userEvent.type(codex, "/opt/codex");
    await userEvent.tab();
    expect(set).toHaveBeenCalledWith("codex", "/opt/codex");
    expect(set).toHaveBeenCalledTimes(2);
  });

  it("Given a host that hands over fresh port closures on each render, Then the path being typed is not reloaded over", async () => {
    const set = vi.fn().mockResolvedValue(undefined);
    const firstGet = vi.fn().mockResolvedValue("/stored");
    const { rerender } = renderDetail({
      ...NAMES,
      cliPaths: { get: firstGet, set },
    });
    const claude = await screen.findByRole("textbox", {
      name: "Claude Code CLI path",
    });
    await waitFor(() => expect(claude).toHaveValue("/stored"));
    await userEvent.type(claude, "-edited");

    const nextGet = vi.fn().mockResolvedValue("/stored");
    rerender(
      <DeviceFactsDetail
        device={device()}
        now={NOW}
        ports={{ ...NAMES, cliPaths: { get: nextGet, set } }}
      />,
    );

    await new Promise((r) => setTimeout(r, 0));
    expect(nextGet).not.toHaveBeenCalled();
    expect(claude).toHaveValue("/stored-edited");
  });

  it("does not write a CLI path that did not change", async () => {
    const get = vi.fn().mockResolvedValue("");
    const set = vi.fn().mockResolvedValue(undefined);
    renderDetail({ ...NAMES, cliPaths: { get, set } });

    const claude = await screen.findByRole("textbox", {
      name: "Claude Code CLI path",
    });
    await userEvent.click(claude);
    await userEvent.tab();

    expect(set).not.toHaveBeenCalled();
  });

  it("Given a CLI path save that fails, Then the runtime line says so", async () => {
    const get = vi.fn().mockResolvedValue("");
    const set = vi.fn().mockRejectedValue(new Error("nope"));
    renderDetail({ ...NAMES, cliPaths: { get, set } });

    const codex = await screen.findByRole("textbox", {
      name: "Codex CLI path",
    });
    await userEvent.type(codex, "/bad");
    await userEvent.tab();

    expect(
      await within(screen.getByTestId("device-runtime-codex")).findByText(
        "Couldn't save the CLI path",
      ),
    ).toBeInTheDocument();
  });
});

describe("DeviceFactsDetail sign-in method", () => {
  function withLogin(native_login: string, native_login_method?: string) {
    return device({
      facts: {
        ...FACTS,
        runtimes: [
          {
            runtime: "codex",
            found: true,
            below_minimum: false,
            native_login,
            native_login_method,
          },
        ],
      },
    });
  }
  const lineOf = (d: DeviceListItemView) => {
    render(<DeviceFactsDetail device={d} now={NOW} ports={NAMES} />);
    return screen.getByTestId("device-runtime-codex");
  };

  it.each([
    ["chatgpt", "Signed in · ChatGPT"],
    ["claudeAccount", "Signed in · Claude account"],
    ["apiKey", "Signed in · API key"],
  ])("Given signed in with %s, Then the line names how", (method, text) => {
    expect(lineOf(withLogin("loggedIn", method))).toHaveTextContent(text);
  });

  it("Given signed in without a known method, Then it only says Signed in", () => {
    const line = lineOf(withLogin("loggedIn", "somethingNew"));
    expect(line).toHaveTextContent("Signed in");
    expect(line).not.toHaveTextContent("·");
  });

  it("Given not signed in, Then a stale method is not shown", () => {
    const line = lineOf(withLogin("loggedOut", "chatgpt"));
    expect(line).toHaveTextContent("Not signed in");
    expect(line).not.toHaveTextContent("ChatGPT");
  });
});

// 词表由 Go 常量生成（dispatch-vocabulary.gen.ts），文案不能少一个值，也不能多出没有值会
// 用到的。
describe("native login copy", () => {
  it.each(["zh-CN", "en"] as const)(
    "%s has exactly one entry per login state and method",
    (language) => {
      const { method, ...states } =
        agentreUiResources[language].devices.facts.login;
      expect(Object.keys(states).sort()).toEqual(
        [...NATIVE_LOGIN_STATES, "loggedInVia"].sort(),
      );
      expect(Object.keys(method).sort()).toEqual(
        [...NATIVE_LOGIN_METHODS].sort(),
      );
    },
  );
});

describe("DeviceFactsDetail project paths", () => {
  it("Given a project paths port, Then each known project's path is editable and saved on blur", async () => {
    const set = vi.fn().mockResolvedValue(undefined);
    renderDetail({ ...NAMES, projectPaths: { set } });

    const field = screen.getByRole("textbox", { name: "Agentre path" });
    expect(field).toHaveValue("/work/agentre");
    await userEvent.clear(field);
    await userEvent.type(field, "/work/agentre-2");
    await userEvent.tab();

    expect(set).toHaveBeenCalledWith("proj-1", "/work/agentre-2");
    // 认不出的项目（这台电脑上没有这一行）没法写，只显示路径。
    expect(screen.getByTestId("device-projects")).toHaveTextContent(
      "/work/unknown",
    );
    expect(screen.getAllByRole("textbox", { name: / path$/ })).toHaveLength(1);
  });

  it("does not write a path that did not change", async () => {
    const set = vi.fn().mockResolvedValue(undefined);
    renderDetail({ ...NAMES, projectPaths: { set } });

    await userEvent.click(
      screen.getByRole("textbox", { name: "Agentre path" }),
    );
    await userEvent.tab();

    expect(set).not.toHaveBeenCalled();
  });

  it("Given a save that fails, Then the project line says so and keeps the typed path", async () => {
    const set = vi.fn().mockRejectedValue(new Error("nope"));
    renderDetail({ ...NAMES, projectPaths: { set } });

    const field = screen.getByRole("textbox", { name: "Agentre path" });
    await userEvent.type(field, "x");
    await userEvent.tab();

    expect(
      await within(screen.getByTestId("device-projects")).findByText(
        "Couldn't save the project path",
      ),
    ).toBeInTheDocument();
    expect(field).toHaveValue("/work/agentrex");
  });

  it("Given no project paths port, Then paths are read-only", () => {
    renderDetail();
    expect(
      screen.queryByRole("textbox", { name: "Agentre path" }),
    ).not.toBeInTheDocument();
  });
});

// 项目路径由宿主自己持有的设备（桌面端：配对的 agentred，路径在这台桌面端的
// project_locations 里，agentred 不上报）：宿主给出那几行，并能给还没有路径的项目添一条
// ——与项目设置同一份数据，不冒充上报。
describe("DeviceFactsDetail host-held project paths", () => {
  const PROJECTS = [
    { syncId: "proj-1", name: "Agentre" },
    { syncId: "proj-2", name: "Docs" },
  ];

  it("Given host-held rows for a device that reports none, Then they are listed and editable", async () => {
    const set = vi.fn().mockResolvedValue(undefined);
    renderDetail(
      {
        ...NAMES,
        projectPaths: {
          set,
          rows: [{ project_sync_id: "proj-1", path: "/srv/agentre" }],
          projects: PROJECTS,
        },
      },
      { facts: { ...FACTS, local_paths: [] } },
    );

    const field = screen.getByRole("textbox", { name: "Agentre path" });
    expect(field).toHaveValue("/srv/agentre");
    await userEvent.clear(field);
    await userEvent.type(field, "/srv/agentre-2");
    await userEvent.tab();
    expect(set).toHaveBeenCalledWith("proj-1", "/srv/agentre-2");
    expect(
      within(screen.getByTestId("device-projects")).queryByText(
        "No project paths",
      ),
    ).toBeNull();
  });

  it("Given a project without a path on this device, When it is picked under Add a project path and a path typed, Then the host writes it", async () => {
    const set = vi.fn().mockResolvedValue(undefined);
    renderDetail(
      {
        ...NAMES,
        projectName: (id) => PROJECTS.find((p) => p.syncId === id)?.name,
        projectPaths: {
          set,
          rows: [{ project_sync_id: "proj-1", path: "/srv/agentre" }],
          projects: PROJECTS,
        },
      },
      { facts: { ...FACTS, local_paths: [] } },
    );

    await userEvent.click(
      screen.getByRole("combobox", { name: "Add a project path" }),
    );
    // 已经有路径的项目不再出现在可添加的里面。
    expect(screen.queryByRole("option", { name: "Agentre" })).toBeNull();
    await userEvent.click(screen.getByRole("option", { name: "Docs" }));

    const field = screen.getByRole("textbox", { name: "Docs path" });
    expect(field).toHaveValue("");
    await userEvent.type(field, "/srv/docs");
    await userEvent.tab();
    expect(set).toHaveBeenCalledWith("proj-2", "/srv/docs");
  });

  it("Given a picked project left empty, When the field loses focus, Then nothing is written", async () => {
    const set = vi.fn().mockResolvedValue(undefined);
    renderDetail(
      {
        ...NAMES,
        projectName: (id) => PROJECTS.find((p) => p.syncId === id)?.name,
        projectPaths: { set, rows: [], projects: PROJECTS },
      },
      { facts: { ...FACTS, local_paths: [] } },
    );

    await userEvent.click(
      screen.getByRole("combobox", { name: "Add a project path" }),
    );
    await userEvent.click(screen.getByRole("option", { name: "Docs" }));
    screen.getByRole("textbox", { name: "Docs path" }).focus();
    await userEvent.tab();
    expect(set).not.toHaveBeenCalled();
  });

  it("Given a device that never reported, When the host holds its paths, Then the project paths are still shown and addable", () => {
    renderDetail(
      {
        ...NAMES,
        projectPaths: {
          set: vi.fn(),
          rows: [{ project_sync_id: "proj-1", path: "/srv/agentre" }],
          projects: PROJECTS,
        },
      },
      { facts: null, reportedAt: 0 },
    );

    expect(
      screen.getByText("Nothing reported by this device yet"),
    ).toBeVisible();
    expect(screen.getByRole("textbox", { name: "Agentre path" })).toHaveValue(
      "/srv/agentre",
    );
    expect(
      screen.getByRole("combobox", { name: "Add a project path" }),
    ).toBeInTheDocument();
  });

  it("Given every project already has a path, Then there is nothing to add", () => {
    renderDetail(
      {
        ...NAMES,
        projectPaths: {
          set: vi.fn(),
          rows: [
            { project_sync_id: "proj-1", path: "/srv/agentre" },
            { project_sync_id: "proj-2", path: "/srv/docs" },
          ],
          projects: PROJECTS,
        },
      },
      { facts: { ...FACTS, local_paths: [] } },
    );
    expect(
      screen.queryByRole("combobox", { name: "Add a project path" }),
    ).toBeNull();
  });
});
