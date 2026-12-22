import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  ListChatAgents: vi.fn(),
  ProjectAddMember: vi.fn(),
  ProjectClearLocalPath: vi.fn(),
  ProjectGet: vi.fn(),
  ProjectLocationList: vi.fn(),
  ProjectLocationRemove: vi.fn(),
  ProjectLocationUpsert: vi.fn(),
  ProjectRemoveMember: vi.fn(),
  ProjectListTree: vi.fn(),
  ProjectMove: vi.fn(),
  ProjectSetLocalPath: vi.fn(),
  ProjectUpdate: vi.fn(),
  GetProjectDefaultDevice: vi.fn(),
  SetProjectDefaultDevice: vi.fn(),
  RemoteDeviceFingerprint: vi.fn(),
  RemoteDeviceList: vi.fn(),
  RemoteFsListDir: vi.fn(),
  RemoteFsMkdir: vi.fn(),
  SelectDirectory: vi.fn(),
}));

vi.mock("../../../../wailsjs/go/app/App", () => appMocks);
// 登录流程自己在 remote-devices 那边测过；这里只问「登录完成」有没有接回托管那一节。
vi.mock("../remote-devices/use-server-login", () => ({
  useServerLogin: () => ({ state: null, loading: false }),
}));
vi.mock("../remote-devices/login-dialog", () => ({
  LoginDialog: (p: { onLoggedIn: () => void; onClose: () => void }) => (
    <button
      type="button"
      data-testid="stub-login-done"
      onClick={() => {
        p.onLoggedIn();
        p.onClose();
      }}
    />
  ),
}));

import { useChatAgentsStore } from "@/stores/chat-agents-store";

import { ProjectSettingsDrawer } from "../project-settings-drawer";

/**
 * 桌面端这一侧的**接缝**（规格 2026-08-22 B 段）。
 *
 * 弹窗本身住在共享包里、在那边测过了；这里只问一件事：wails 那几个绑定翻成
 * `ProjectSettingsPorts` 有没有翻对。包的测试全绿证明不了宿主接对了
 * （`docs/frontend.md`：a green package suite alone does not prove either host
 * wired the ports correctly）。
 */

function setupUser() {
  return userEvent.setup({ pointerEventsCheck: 0 });
}

function renderDrawer(onChanged = vi.fn()) {
  render(
    <ProjectSettingsDrawer
      projectID={1}
      onClose={() => {}}
      onChanged={onChanged}
    />,
  );
  return { onChanged };
}

function mockProject(over: Record<string, unknown> = {}) {
  appMocks.ProjectGet.mockResolvedValue({
    project: {
      color: "agent-1",
      description: "",
      icon: "folder",
      id: 1,
      name: "agentre",
      path: "/Users/me/Code/agentre",
      localPathMissing: false,
      ...over,
    },
    directMembers: [],
    inheritedMembers: [],
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  useChatAgentsStore.getState().__reset();
  appMocks.ListChatAgents.mockResolvedValue({ agents: [] });
  appMocks.ProjectLocationList.mockResolvedValue([]);
  appMocks.RemoteDeviceList.mockResolvedValue([]);
  appMocks.RemoteDeviceFingerprint.mockResolvedValue("sha256:self");
  appMocks.GetProjectDefaultDevice.mockResolvedValue("");
  appMocks.SetProjectDefaultDevice.mockResolvedValue(undefined);
  appMocks.ProjectListTree.mockResolvedValue([]);
  appMocks.ProjectMove.mockResolvedValue({ id: 1 });
  Element.prototype.scrollIntoView = vi.fn();
});

afterEach(() => {
  localStorage.clear();
});

/**
 * 即时保存的写是「写 → 重取」两步，而弹窗随时可以关。关窗之后才回来的那次重取若
 * 照样落进 state，下一次打开**另一个项目**时弹窗就带着上一个项目的数据挂出来：
 * 名字 / 简介两格的草稿只在挂载时取一次，于是一直留着上一个项目的字，一失焦就把
 * 它写到新项目头上。
 */
describe("换一个项目打开", () => {
  function detailOf(id: number, name: string) {
    return {
      project: {
        color: "agent-1",
        description: "",
        icon: "folder",
        id,
        name,
        path: `/tmp/${name}`,
        localPathMissing: false,
      },
      directMembers: [],
      inheritedMembers: [],
    };
  }

  it("上一个项目迟到的重取不会被当成这一个项目挂出来", async () => {
    const user = setupUser();
    let lateReload: (detail: unknown) => void = () => {};
    appMocks.ProjectGet.mockResolvedValueOnce(detailOf(1, "alpha"));
    appMocks.ProjectUpdate.mockResolvedValue({ id: 1 });
    const view = render(
      <ProjectSettingsDrawer
        projectID={1}
        onClose={() => {}}
        onChanged={() => {}}
      />,
    );
    const name = await screen.findByTestId("project-settings-name");

    // 改名 → 写成了 → 重取在路上，这时把窗关掉。写完之后还跟着一次 onChanged 的
    // 重取，它同样是关窗之后才回来的。
    appMocks.ProjectGet.mockResolvedValue(detailOf(1, "alpha2"));
    appMocks.ProjectGet.mockImplementationOnce(
      () => new Promise((resolve) => (lateReload = resolve)),
    );
    await user.clear(name);
    await user.type(name, "alpha2");
    fireEvent.blur(name);
    await waitFor(() => expect(appMocks.ProjectUpdate).toHaveBeenCalled());
    view.rerender(
      <ProjectSettingsDrawer
        projectID={0}
        onClose={() => {}}
        onChanged={() => {}}
      />,
    );
    await act(async () => lateReload(detailOf(1, "alpha2")));
    await waitFor(() => expect(appMocks.ProjectGet).toHaveBeenCalledTimes(3));

    // 打开另一个项目，它自己的数据还没回来。
    let arrive: (detail: unknown) => void = () => {};
    appMocks.ProjectGet.mockImplementation(
      () => new Promise((resolve) => (arrive = resolve)),
    );
    view.rerender(
      <ProjectSettingsDrawer
        projectID={2}
        onClose={() => {}}
        onChanged={() => {}}
      />,
    );
    expect(screen.queryByTestId("project-settings-name")).toBeNull();

    await act(async () => arrive(detailOf(2, "beta")));
    expect(
      (await screen.findByTestId("project-settings-name")) as HTMLInputElement,
    ).toHaveValue("beta");
  });
});

describe("成员", () => {
  it("Given direct, inherited and candidate preset keys When settings opens Then the adapter preserves every key", async () => {
    mockProject();
    const detail = await appMocks.ProjectGet();
    appMocks.ProjectGet.mockResolvedValue({
      ...detail,
      directMembers: [
        {
          agentID: 5,
          agentName: "Builder",
          avatarIcon: "preset:agent-architect",
        },
      ],
      inheritedMembers: [
        { agentID: 6, agentName: "Scout", avatarIcon: "preset:brand-claude" },
      ],
    });
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        { id: 7, name: "Candidate", avatarIcon: "preset:agent-architect" },
      ],
    });
    renderDrawer();
    expect(
      (await screen.findByTestId("project-member-row-5")).querySelector("img"),
    ).not.toBeNull();
    expect(
      screen.getByTestId("project-member-row-inherited-6").querySelector("img"),
    ).not.toBeNull();
    fireEvent.click(screen.getByTestId("project-member-add-open"));
    expect(
      (await screen.findByTestId("project-member-add-7")).querySelector("img"),
    ).not.toBeNull();
  });
  it("ProjectGet 带回来的显示名压过 Agent #id 那个兜底", async () => {
    mockProject();
    appMocks.ProjectGet.mockResolvedValue({
      project: {
        color: "agent-1",
        description: "",
        icon: "folder",
        id: 1,
        name: "Agentre",
        path: "/tmp/agentre",
      },
      directMembers: [
        {
          agentID: 5,
          agentName: "Builder",
          avatarColor: "agent-2",
          inherited: false,
        },
      ],
      inheritedMembers: [],
    });

    renderDrawer();

    expect(await screen.findByText("Builder")).toBeInTheDocument();
    expect(screen.queryByText("Agent #5")).not.toBeInTheDocument();
  });

  it("移除成员经 ProjectRemoveMember，成员 id 翻回数字", async () => {
    appMocks.ProjectGet.mockResolvedValue({
      project: {
        color: "agent-1",
        description: "",
        icon: "folder",
        id: 1,
        name: "Agentre",
        path: "",
      },
      directMembers: [{ agentID: 5, agentName: "Builder", inherited: false }],
      inheritedMembers: [],
    });

    renderDrawer();

    fireEvent.click(await screen.findByTestId("project-member-remove-5"));
    await waitFor(() =>
      expect(appMocks.ProjectRemoveMember).toHaveBeenCalledWith(1, 5),
    );
  });

  // 成员不再绑在某台设备上（规格 2026-11-25）：新会话在哪跑由派发算，加成员不再看
  // 「那台设备配没配路径」。夹具故意带着旧载荷里的 deviceID，证明宿主不再读它。
  it("Given 一名 Agent 旧载荷里带着一台没配路径的设备, When 打开加成员, Then 候选照常可选、不写「先配远端路径」", async () => {
    mockProject();
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        {
          id: 7,
          name: "Remote",
          avatarColor: "agent-2",
          deviceID: "sha256:fp-42",
          online: true,
        },
      ],
    });

    renderDrawer();

    fireEvent.click(await screen.findByTestId("project-member-add-open"));
    const candidate = await screen.findByTestId("project-member-add-7");
    expect(candidate).not.toBeDisabled();
    expect(candidate.closest("li")!.textContent).not.toContain(
      "Configure Remote Paths first",
    );
  });
});

describe("本机那一行", () => {
  it("路径来自 project.path，改它走 ProjectSetLocalPath 而不是 ProjectUpdate", async () => {
    const user = setupUser();
    mockProject();
    appMocks.ProjectSetLocalPath.mockResolvedValue({ id: 1 });

    renderDrawer();

    const input = await screen.findByDisplayValue("/Users/me/Code/agentre");
    await user.clear(input);
    await user.type(input, "/Users/me/Code/agentre-moved");
    fireEvent.blur(input);

    await waitFor(() =>
      expect(appMocks.ProjectSetLocalPath).toHaveBeenCalledWith({
        id: 1,
        path: "/Users/me/Code/agentre-moved",
      }),
    );
    expect(appMocks.ProjectUpdate).not.toHaveBeenCalled();
  });

  it("移除本机路径走 ProjectClearLocalPath —— 给 ProjectSetLocalPath 递空串只会换来「路径不能为空」", async () => {
    mockProject();
    appMocks.ProjectClearLocalPath.mockResolvedValue({ id: 1 });

    renderDrawer();

    fireEvent.click(await screen.findByTestId("project-path-remove-"));

    await waitFor(() =>
      expect(appMocks.ProjectClearLocalPath).toHaveBeenCalledWith(1),
    );
    expect(appMocks.ProjectSetLocalPath).not.toHaveBeenCalled();
  });

  it("只改名字时本机路径纹丝不动", async () => {
    const user = setupUser();
    mockProject();
    appMocks.ProjectUpdate.mockResolvedValue({ id: 1 });

    renderDrawer();

    const name = await screen.findByTestId("project-settings-name");
    await user.clear(name);
    await user.type(name, "agentre2");
    fireEvent.blur(name);

    await waitFor(() =>
      // 包只递改动的那一格；这一端的 ProjectUpdate 收整份，adapter 负责合。
      expect(appMocks.ProjectUpdate).toHaveBeenCalledWith(
        expect.objectContaining({ id: 1, name: "agentre2", icon: "folder" }),
      ),
    );
    expect(appMocks.ProjectSetLocalPath).not.toHaveBeenCalled();
  });

  it("「选择…」走系统原生对话框，挑完**立刻落库**（即时保存，不再等一颗「保存」）", async () => {
    mockProject({ path: "", localPathMissing: true });
    appMocks.SelectDirectory.mockResolvedValue("/Users/me/Code/agentre-hub");
    appMocks.ProjectSetLocalPath.mockResolvedValue({ id: 1 });

    const { onChanged } = renderDrawer();

    fireEvent.click(await screen.findByTestId("project-path-choose-"));
    await waitFor(() => expect(appMocks.SelectDirectory).toHaveBeenCalled());
    await waitFor(() =>
      expect(appMocks.ProjectSetLocalPath).toHaveBeenCalledWith({
        id: 1,
        path: "/Users/me/Code/agentre-hub",
      }),
    );
    await waitFor(() => expect(onChanged).toHaveBeenCalled());
  });

  it("原生对话框被取消时什么都不写", async () => {
    mockProject();
    appMocks.SelectDirectory.mockResolvedValue("");

    renderDrawer();

    fireEvent.click(await screen.findByTestId("project-path-choose-"));
    await waitFor(() => expect(appMocks.SelectDirectory).toHaveBeenCalled());
    expect(appMocks.ProjectSetLocalPath).not.toHaveBeenCalled();
  });

  async function typeLocalPath(next: string) {
    const user = setupUser();
    const input = await screen.findByDisplayValue("/Users/me/Code/agentre");
    await user.clear(input);
    await user.type(input, next);
    fireEvent.blur(input);
  }

  it("Given the local path write fails coded ProjectPathNotExist When saving Then the shared pathNotFound sentence shows instead of the backend text", async () => {
    mockProject();
    appMocks.ProjectSetLocalPath.mockRejectedValue(
      "agentre-code:18004 path does not exist",
    );

    renderDrawer();
    await typeLocalPath("/Users/me/Code/gone");

    expect(
      await screen.findByText("That machine has no such directory."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/path does not exist/)).toBeNull();
  });

  it("Given the local path write fails coded ProjectInvalidPath When saving Then the shared invalidPath sentence shows", async () => {
    mockProject();
    appMocks.ProjectSetLocalPath.mockRejectedValue(
      new Error("agentre-code:18003 invalid project path"),
    );

    renderDrawer();
    await typeLocalPath("/Users/me/Code/bad");

    expect(
      await screen.findByText("That path cannot be used."),
    ).toBeInTheDocument();
  });

  it("Given the write fails with uncoded machine text When saving Then the generic sentence shows and the raw text does not", async () => {
    mockProject();
    appMocks.ProjectSetLocalPath.mockRejectedValue(
      new Error("sql: database is locked"),
    );

    renderDrawer();
    await typeLocalPath("/Users/me/Code/gone");

    expect(
      await screen.findByText("That change did not go through."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/database is locked/)).toBeNull();
  });
});

describe("远端设备那几行", () => {
  /**
   * 「机器与路径」那一节回答的是「这个项目在哪」，不是「账号里有哪些机器」——
   * 所以包只直接列本机与已配路径的那几台。成员不再绑在某台设备上（规格 2026-11-25），
   * 宿主答不出「有成员在上面」，`hasMember` 不再给。
   */
  it("Given 成员旧载荷里带着那台设备的指纹, When 打开项目设置, Then 那台设备不因成员而直接在列，仍收在「＋」后面", async () => {
    appMocks.ProjectGet.mockResolvedValue({
      project: {
        color: "agent-1",
        description: "",
        icon: "rocket",
        id: 1,
        name: "agentre",
        path: "/Users/me/Code/agentre",
        localPathMissing: false,
      },
      directMembers: [{ agentID: 7, agentName: "Remote" }],
      inheritedMembers: [],
    });
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        {
          id: 7,
          name: "Remote",
          avatarColor: "agent-2",
          deviceID: "sha256:fp-42",
        },
      ],
    });
    appMocks.RemoteDeviceList.mockResolvedValue([
      {
        id: 42,
        name: "build-01",
        online: true,
        daemonFingerprint: "sha256:fp-42",
      },
    ]);

    renderDrawer();

    await screen.findByTestId("project-paths-add-open");
    expect(screen.queryByTestId("project-path-row-42")).toBeNull();
  });

  it("成员不在那台设备上时它收在「＋」后面 —— 八台 agentred 不该摊成八行空的", async () => {
    mockProject();
    appMocks.RemoteDeviceList.mockResolvedValue([
      { id: 42, name: "build-01", online: true },
    ]);

    renderDrawer();

    await screen.findByTestId("project-paths-add-open");
    expect(screen.queryByTestId("project-path-row-42")).toBeNull();
  });

  it("写路径经 ProjectLocationUpsert；设备离线也配得了（位置表在本机的库里）", async () => {
    const user = setupUser();
    mockProject();
    appMocks.RemoteDeviceList.mockResolvedValue([
      { id: 42, name: "build-01", online: false },
    ]);
    appMocks.ProjectLocationUpsert.mockResolvedValue({});

    renderDrawer();

    // 它没有路径、没有成员、也不是本机 —— 这一节只列相关的，所以先从「＋」里
    // 把它挑出来（2026-08-27）。
    fireEvent.click(await screen.findByTestId("project-paths-add-open"));
    fireEvent.click(await screen.findByTestId("project-paths-add-42"));

    const input = await screen.findByTestId("project-path-input-42");
    expect(input).not.toBeDisabled();
    await user.type(input, "/srv/work/atlas");
    fireEvent.blur(input);

    await waitFor(() =>
      expect(appMocks.ProjectLocationUpsert).toHaveBeenCalledWith(
        1,
        "42",
        "/srv/work/atlas",
      ),
    );
  });

  it("离线的设备答不出目录里有什么，所以只有「选择…」是停的", async () => {
    mockProject();
    appMocks.RemoteDeviceList.mockResolvedValue([
      { id: 42, name: "build-01", online: false },
    ]);

    renderDrawer();

    fireEvent.click(await screen.findByTestId("project-paths-add-open"));
    fireEvent.click(await screen.findByTestId("project-paths-add-42"));

    expect(await screen.findByTestId("project-path-choose-42")).toBeDisabled();
  });

  it("移除那台设备上的路径经 ProjectLocationRemove", async () => {
    mockProject();
    appMocks.RemoteDeviceList.mockResolvedValue([
      { id: 42, name: "build-01", online: true },
    ]);
    appMocks.ProjectLocationList.mockResolvedValue([
      {
        deviceId: "42",
        path: "/srv/work/atlas",
        deviceName: "build-01",
        online: true,
      },
    ]);
    appMocks.ProjectLocationRemove.mockResolvedValue(undefined);

    renderDrawer();

    fireEvent.click(await screen.findByTestId("project-path-remove-42"));
    await waitFor(() =>
      expect(appMocks.ProjectLocationRemove).toHaveBeenCalledWith(1, "42"),
    );
  });
});

describe("「添加路径」聚焦那台设备（规格 2026-11-25「会话」）", () => {
  it("Given a paired agentred without a path, When the drawer opens focused on its fingerprint, Then its row is listed and its path input has focus", async () => {
    mockProject();
    appMocks.RemoteDeviceList.mockResolvedValue([
      {
        id: 42,
        name: "build-01",
        online: false,
        daemonFingerprint: "sha256:fp-42",
      },
    ]);

    render(
      <ProjectSettingsDrawer
        projectID={1}
        focusDevice="sha256:fp-42"
        onClose={() => {}}
        onChanged={vi.fn()}
      />,
    );

    const input = await screen.findByTestId("project-path-input-42");
    await waitFor(() => expect(document.activeElement).toBe(input));
  });

  it("Given this computer, When the drawer opens focused on its fingerprint, Then this computer's path input has focus", async () => {
    mockProject({ path: "" });

    render(
      <ProjectSettingsDrawer
        projectID={1}
        focusDevice="sha256:self"
        onClose={() => {}}
        onChanged={vi.fn()}
      />,
    );

    const input = await screen.findByTestId("project-path-input-");
    await waitFor(() => expect(document.activeElement).toBe(input));
  });
});

describe("默认设备（规格 2026-11-25「项目」）", () => {
  it("Given the project default is a paired agentred, When the paths load, Then that row carries the default mark keyed by its fingerprint and this computer offers 设为默认", async () => {
    mockProject();
    appMocks.ProjectLocationList.mockResolvedValue([
      {
        deviceId: "42",
        deviceFingerprint: "sha256:fp-42",
        path: "/srv/atlas",
        deviceName: "build-01",
        online: true,
      },
    ]);
    appMocks.RemoteDeviceList.mockResolvedValue([
      {
        id: 42,
        name: "build-01",
        online: true,
        daemonFingerprint: "sha256:fp-42",
      },
    ]);
    appMocks.GetProjectDefaultDevice.mockResolvedValue("sha256:fp-42");

    renderDrawer();

    expect(await screen.findByTestId("project-path-default-42")).toBeTruthy();
    expect(screen.getByTestId("project-path-set-default-")).toBeTruthy();
    expect(appMocks.GetProjectDefaultDevice).toHaveBeenCalledWith(1);
  });

  it("Given this computer has a path, When 设为默认 is clicked, Then SetProjectDefaultDevice gets this computer's fingerprint; When the mark is clicked again, Then it is cleared with an empty fingerprint", async () => {
    const user = setupUser();
    mockProject();
    renderDrawer();

    await user.click(await screen.findByTestId("project-path-set-default-"));
    await waitFor(() =>
      expect(appMocks.SetProjectDefaultDevice).toHaveBeenCalledWith(
        1,
        "sha256:self",
      ),
    );

    appMocks.GetProjectDefaultDevice.mockResolvedValue("sha256:self");
    appMocks.ProjectGet.mockClear();
    renderDrawer();
    const marks = await screen.findAllByTestId("project-path-default-");
    await user.click(marks[0]);
    await waitFor(() =>
      expect(appMocks.SetProjectDefaultDevice).toHaveBeenLastCalledWith(1, ""),
    );
  });
});

describe("父项目", () => {
  it("列出树上其余项目，改它经 ProjectMove", async () => {
    mockProject();
    appMocks.ProjectListTree.mockResolvedValue([
      { project: { id: 1, name: "agentre" }, children: [] },
      { project: { id: 2, name: "platform" }, children: [] },
    ]);

    renderDrawer();

    fireEvent.click(await screen.findByTestId("project-settings-parent"));
    // 候选里没有它自己 —— 指向自己是最短的那个环。
    const options = (await screen.findAllByRole("option")).map((o) =>
      o.textContent?.trim(),
    );
    expect(options).toEqual(["None (top level)", "platform"]);

    fireEvent.click(screen.getByRole("option", { name: "platform" }));
    await waitFor(() =>
      expect(appMocks.ProjectMove).toHaveBeenCalledWith({ id: 1, parentID: 2 }),
    );
  });

  it("改父项目不顺手把别的字段一起重写 —— ProjectUpdate 不该被叫到", async () => {
    mockProject();
    appMocks.ProjectListTree.mockResolvedValue([
      { project: { id: 1, name: "agentre" }, children: [] },
      { project: { id: 2, name: "platform" }, children: [] },
    ]);

    renderDrawer();

    fireEvent.click(await screen.findByTestId("project-settings-parent"));
    fireEvent.click(await screen.findByRole("option", { name: "platform" }));
    await waitFor(() => expect(appMocks.ProjectMove).toHaveBeenCalled());
    expect(appMocks.ProjectUpdate).not.toHaveBeenCalled();
  });

  it("树上只有它自己时那一格不画 —— 没有可选的父项目", async () => {
    mockProject();
    appMocks.ProjectListTree.mockResolvedValue([
      { project: { id: 1, name: "agentre" }, children: [] },
    ]);
    renderDrawer();
    await screen.findByTestId("project-section-identity");
    expect(screen.queryByTestId("project-settings-parent")).toBeNull();
  });
});

describe("这一端没有的那一格", () => {
  it("「危险」那一页没了，删除入口只剩组头 ⋮", async () => {
    mockProject();
    renderDrawer();
    await screen.findByTestId("project-section-identity");
    expect(
      screen.queryByRole("button", { name: /Delete Project/i }),
    ).toBeNull();
  });
});

describe("Agentre 托管接缝", () => {
  const hostingBindings = {
    ProjectHostingGet: vi.fn(),
    ProjectHostingEnable: vi.fn(),
    ProjectHostingPushBase: vi.fn(),
    ProjectHostingUpdateUpstream: vi.fn(),
    ProjectHostingClearToken: vi.fn(),
    ProjectHostingSync: vi.fn(),
    ProjectHostingDisable: vi.fn(),
    ProjectHostingDelete: vi.fn(),
  };

  beforeEach(() => {
    Object.values(hostingBindings).forEach((fn) => fn.mockReset());
    window.go = { app: { App: { ...hostingBindings } } };
  });

  afterEach(() => {
    delete window.go;
  });

  // 规格「停用托管：只停止同步与新审阅使用托管，不删除仓库；删除仓库需要在设置里单独确认」
  it("停用后仓库还在时带回上游地址并可删除仓库", async () => {
    mockProject();
    hostingBindings.ProjectHostingGet.mockResolvedValue({
      state: "disabled",
      repoUrl: "https://app.agentrehub.com/git/proj-1.git",
      upstreamUrl: "https://github.com/org/repo.git",
      tokenSet: true,
      repoExists: true,
    });

    renderDrawer();
    const upstream = (await screen.findByTestId(
      "hosting-upstream",
    )) as HTMLInputElement;
    expect(upstream.value).toBe("https://github.com/org/repo.git");
    expect(screen.getByTestId("hosting-delete")).toBeTruthy();
  });

  it("未登录时展示需要登录态", async () => {
    mockProject();
    hostingBindings.ProjectHostingGet.mockResolvedValue({ state: "signedOut" });

    renderDrawer();
    expect(await screen.findByTestId("hosting-need-login")).toBeTruthy();
    expect(hostingBindings.ProjectHostingGet).toHaveBeenCalledWith(1);
  });

  it("启用、同步、清令牌、停用与删除均经 Wails 绑定透传", async () => {
    mockProject();
    hostingBindings.ProjectHostingGet.mockResolvedValue({
      state: "disabled",
      repoUrl: "https://app.agentrehub.com/git/proj-1.git",
    });
    hostingBindings.ProjectHostingEnable.mockResolvedValue({
      state: "enabled",
      repoUrl: "https://app.agentrehub.com/git/proj-1.git",
      upstreamUrl: "https://github.com/org/repo.git",
      tokenSet: true,
      machines: [
        {
          id: "local",
          name: "Mac",
          online: true,
          remote: "conflict",
          remoteUrl: "https://other.example/repo.git",
        },
      ],
    });
    hostingBindings.ProjectHostingSync.mockResolvedValue({
      state: "enabled",
      repoUrl: "https://app.agentrehub.com/git/proj-1.git",
      upstreamUrl: "https://github.com/org/repo.git",
      tokenSet: true,
      lastSync: { at: Date.now(), ok: true },
    });
    hostingBindings.ProjectHostingClearToken.mockResolvedValue({
      state: "enabled",
      repoUrl: "https://app.agentrehub.com/git/proj-1.git",
      upstreamUrl: "https://github.com/org/repo.git",
      tokenSet: false,
    });
    hostingBindings.ProjectHostingDisable.mockResolvedValue({
      state: "disabled",
      repoUrl: "https://app.agentrehub.com/git/proj-1.git",
    });

    const user = setupUser();
    renderDrawer();

    const upstreamInput = await screen.findByTestId("hosting-upstream");
    await user.type(upstreamInput, "https://github.com/org/repo.git");
    await user.type(screen.getByTestId("hosting-token"), "ghp_secret");
    await user.click(screen.getByTestId("hosting-enable"));

    await waitFor(() =>
      expect(hostingBindings.ProjectHostingEnable).toHaveBeenCalledWith(
        1,
        "https://github.com/org/repo.git",
        "ghp_secret",
      ),
    );
    expect(await screen.findByTestId("hosting-sync-now")).toBeTruthy();

    await user.click(screen.getByTestId("hosting-sync-now"));
    await waitFor(() =>
      expect(hostingBindings.ProjectHostingSync).toHaveBeenCalledWith(1),
    );

    await user.click(screen.getByTestId("hosting-token-remove"));
    await waitFor(() =>
      expect(hostingBindings.ProjectHostingClearToken).toHaveBeenCalledWith(1),
    );

    await user.click(screen.getByTestId("hosting-disable"));
    await waitFor(() =>
      expect(hostingBindings.ProjectHostingDisable).toHaveBeenCalledWith(1),
    );
  });

  it("需要登录时走现有的登录弹窗，登录完成后重新读托管状态", async () => {
    mockProject();
    hostingBindings.ProjectHostingGet.mockResolvedValueOnce({
      state: "signedOut",
    }).mockResolvedValue({ state: "disabled", repoUrl: "https://h/git/1.git" });
    renderDrawer();

    fireEvent.click(await screen.findByTestId("hosting-sign-in"));
    fireEvent.click(await screen.findByTestId("stub-login-done"));

    expect(await screen.findByTestId("hosting-enable")).toBeTruthy();
    expect(hostingBindings.ProjectHostingGet).toHaveBeenCalledTimes(2);
    expect(screen.queryByTestId("stub-login-done")).toBeNull();
  });

  it("上游同步失败的原因码带给界面，原文只进详情；写失败的机器原话也不进正文", async () => {
    mockProject();
    hostingBindings.ProjectHostingGet.mockResolvedValue({
      state: "enabled",
      repoUrl: "https://h/git/1.git",
      upstreamUrl: "https://github.com/o/r.git",
      lastSync: {
        at: Date.now(),
        ok: false,
        code: "quota_exceeded",
        reason: "git storage quota exceeded",
      },
    });
    hostingBindings.ProjectHostingSync.mockRejectedValue(
      "server git hosting (500): boom",
    );
    renderDrawer();

    const lastSync = await screen.findByTestId("hosting-last-sync");
    expect(lastSync.textContent).toMatch(/托管空间已满|storage is full/);
    expect(
      within(lastSync).getByText("git storage quota exceeded"),
    ).not.toBeVisible();

    fireEvent.click(screen.getByTestId("hosting-sync-now"));
    const error = await screen.findByTestId("hosting-error");
    expect(within(error).getByText(/boom/)).not.toBeVisible();
  });

  it("空仓补推经 ProjectHostingPushBase 透传并剥离 agentre-code 前缀", async () => {
    mockProject();
    hostingBindings.ProjectHostingGet.mockResolvedValue({
      state: "enabled",
      repoUrl: "https://app.agentrehub.com/git/proj-1.git",
      upstreamUrl: "",
      tokenSet: false,
      basePush: {
        problems: [{ machine: "Mac", code: "no_commits" }],
      },
    });
    hostingBindings.ProjectHostingPushBase.mockRejectedValue(
      new Error("agentre-code:21401 请先登录 Agentre 账号"),
    );

    const user = setupUser();
    renderDrawer();

    await user.click(await screen.findByTestId("hosting-push-base"));
    await waitFor(() =>
      expect(hostingBindings.ProjectHostingPushBase).toHaveBeenCalledWith(1),
    );
    expect((await screen.findByTestId("hosting-error")).textContent).toBe(
      "请先登录 Agentre 账号",
    );
  });
});
