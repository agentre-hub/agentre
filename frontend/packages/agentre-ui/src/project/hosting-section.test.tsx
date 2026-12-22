import "@testing-library/jest-dom/vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ProjectSettingsDialog } from "./project-settings-dialog";
import type {
  ProjectHostingOutcome,
  ProjectHostingPort,
  ProjectHostingView,
  ProjectSettingsPorts,
  ProjectSettingsView,
  ProjectWriteOutcome,
} from "./ports";

/**
 * 项目设置里的「Agentre 托管」一节（规格 2026-12-10「Git 托管」）。
 *
 * 三档状态各有各的版面：没登录只有一句话；没启用给「启用」与可选的上游地址 / 令牌；
 * 启用后是地址、上游、只写令牌、上次同步、用量、各机器的 remote 状态与停用 / 删除。
 * 网页端只挂 `load`（`readonly`），于是同一节退成「状态 + 地址」。
 *
 * 这一节的失败**就地**说：服务端那句话原样显示，用户填的东西留在输入框里。
 */

const PROJECT: ProjectSettingsView = {
  id: "p1",
  name: "Atlas",
  description: "",
  parentId: "",
  members: [],
  candidates: [],
};

const OK: ProjectWriteOutcome = { ok: true };

const ENABLED: ProjectHostingView = {
  state: "enabled",
  repoUrl: "https://app.agentrehub.com/git/p1.git",
  upstreamUrl: "https://github.com/demo/atlas.git",
  tokenSet: true,
  lastSync: {
    at: Date.UTC(2026, 11, 10, 9, 0, 0),
    ok: false,
    code: "auth_failed",
    reason: "fatal: Authentication failed",
  },
  usage: { bytes: 1.2 * 1024 ** 3, quotaBytes: 5 * 1024 ** 3 },
  machines: [
    { id: "m1", name: "wangyz-mbp", online: true, remote: "ok" },
    {
      id: "m2",
      name: "build-01",
      online: true,
      remote: "conflict",
      remoteUrl: "https://gitea.icodef.com/me/atlas.git",
    },
  ],
};

const DISABLED: ProjectHostingView = {
  state: "disabled",
  repoUrl: "https://app.agentrehub.com/git/p1.git",
};

function basePorts(hosting?: ProjectHostingPort): ProjectSettingsPorts {
  return {
    updateFields: vi.fn(async () => OK),
    addMember: vi.fn(async () => OK),
    removeMember: vi.fn(async () => OK),
    listMachines: vi.fn(async () => []),
    setMachinePath: vi.fn(async () => OK),
    clearMachinePath: vi.fn(async () => OK),
    fs: {
      listDir: vi.fn(async (_machine: string, path: string) => ({
        ok: true as const,
        result: { path: path || "/srv", entries: [], truncated: false },
      })),
      mkdir: vi.fn(async () => ({ ok: true as const, result: undefined })),
    },
    hosting,
  };
}

function open(hosting?: ProjectHostingPort) {
  return render(
    <ProjectSettingsDialog
      open
      onOpenChange={() => {}}
      project={PROJECT}
      parentOptions={[{ id: "p1", name: "Atlas" }]}
      ports={basePorts(hosting)}
      onChanged={() => {}}
    />,
  );
}

function hostingPort(
  load: () => Promise<ProjectHostingView>,
  over: Partial<ProjectHostingPort> = {},
): ProjectHostingPort {
  return {
    load: vi.fn(load),
    write: vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({ ok: true, view: ENABLED }),
    ),
    ...over,
  };
}

async function hostingSection() {
  return screen.findByTestId("project-section-hosting");
}

beforeEach(() => {
  vi.clearAllMocks();
  Element.prototype.scrollIntoView = vi.fn();
});

describe("Agentre 托管：三档状态", () => {
  it("Given a host without a hosting port, When the dialog renders, Then the section is absent", async () => {
    open();
    await screen.findByTestId("project-section-identity");
    expect(screen.queryByTestId("project-section-hosting")).toBeNull();
  });

  it("Given the dialog moves to another project while the first is still loading, When the late answer arrives, Then it is not shown for the new project", async () => {
    let answerFirst: (view: ProjectHostingView) => void = () => {};
    const port = hostingPort(async () => ENABLED, {
      load: vi.fn((id: string) =>
        id === "p1"
          ? new Promise<ProjectHostingView>((resolve) => {
              answerFirst = resolve;
            })
          : Promise.resolve<ProjectHostingView>({ state: "signedOut" }),
      ),
    });
    const ports = basePorts(port);
    const dialog = (id: string) => (
      <ProjectSettingsDialog
        open
        onOpenChange={() => {}}
        project={{ ...PROJECT, id }}
        parentOptions={[]}
        ports={ports}
        onChanged={() => {}}
      />
    );
    const { rerender } = render(dialog("p1"));
    await hostingSection();
    rerender(dialog("p2"));
    await screen.findByTestId("hosting-need-login");

    await act(async () => answerFirst(ENABLED));
    expect(screen.getByTestId("hosting-need-login")).toBeInTheDocument();
    expect(screen.queryByTestId("hosting-repo")).toBeNull();
  });

  it("Given hosting needs a login, When the section loads, Then it only says so and offers no controls", async () => {
    open(hostingPort(async () => ({ state: "signedOut" })));
    const section = await hostingSection();

    expect(
      await within(section).findByTestId("hosting-need-login"),
    ).toBeTruthy();
    expect(within(section).queryByTestId("hosting-enable")).toBeNull();
    expect(within(section).queryByTestId("hosting-repo")).toBeNull();
  });

  it("Given the hosting state cannot be read, When the section renders, Then it says so and offers a retry instead of spinning forever", async () => {
    const load = vi
      .fn<() => Promise<ProjectHostingView>>()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce(DISABLED);
    open(hostingPort(load));

    const failed = await screen.findByTestId("hosting-failed");
    fireEvent.click(within(failed).getByRole("button"));

    expect(await screen.findByTestId("hosting-enable")).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });
});

describe("Agentre 托管：启用", () => {
  it("Given hosting is off, When an https upstream and a token are entered and enabled, Then the write carries both and the token field is cleared", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({ ok: true, view: ENABLED }),
    );
    open(hostingPort(async () => DISABLED, { write }));

    fireEvent.change(await screen.findByTestId("hosting-upstream"), {
      target: { value: "https://github.com/demo/atlas.git" },
    });
    fireEvent.change(screen.getByTestId("hosting-token"), {
      target: { value: "ghp_secret" },
    });
    fireEvent.click(screen.getByTestId("hosting-enable"));

    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", {
        kind: "enable",
        upstreamUrl: "https://github.com/demo/atlas.git",
        token: "ghp_secret",
      }),
    );
    // 视图换成已启用；令牌从不预填，存完立刻清空。
    expect(await screen.findByTestId("hosting-repo")).toBeTruthy();
    expect(
      (screen.getByTestId("hosting-token") as HTMLInputElement).value,
    ).toBe("");
  });

  it("Given hosting is off, When it is enabled without an upstream, Then no token is sent and no upstream is required", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({ ok: true, view: ENABLED }),
    );
    open(hostingPort(async () => DISABLED, { write }));

    fireEvent.click(await screen.findByTestId("hosting-enable"));

    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", {
        kind: "enable",
        upstreamUrl: "",
      }),
    );
  });

  // 规格「停用托管：只停止同步与新审阅使用托管，不删除仓库；删除仓库需要在设置里单独确认」
  const DISABLED_KEPT: ProjectHostingView = {
    ...DISABLED,
    upstreamUrl: "https://github.com/demo/atlas.git",
    tokenSet: true,
    repoExists: true,
  };

  it("Given hosting was disabled with its repository kept, When re-enabled, Then the saved upstream is sent back unchanged and the token is left as it is", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({ ok: true, view: ENABLED }),
    );
    open(hostingPort(async () => DISABLED_KEPT, { write }));

    const upstream = (await screen.findByTestId(
      "hosting-upstream",
    )) as HTMLInputElement;
    expect(upstream.value).toBe("https://github.com/demo/atlas.git");
    expect(
      (screen.getByTestId("hosting-token") as HTMLInputElement).placeholder,
    ).toBe("Set");

    fireEvent.click(screen.getByTestId("hosting-enable"));
    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", {
        kind: "enable",
        upstreamUrl: "https://github.com/demo/atlas.git",
      }),
    );
  });

  it("Given hosting was disabled with its repository kept, When delete is confirmed, Then the repository is deleted", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({
        ok: true,
        view: DISABLED,
      }),
    );
    open(hostingPort(async () => DISABLED_KEPT, { write }));

    fireEvent.click(await screen.findByTestId("hosting-delete"));
    expect(write).not.toHaveBeenCalled();
    fireEvent.click(await screen.findByTestId("hosting-delete-confirm"));
    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", {
        kind: "deleteRepo",
      }),
    );
  });

  it("Given hosting was never enabled, Then there is no repository to delete", async () => {
    open(hostingPort(async () => DISABLED));
    await screen.findByTestId("hosting-enable");
    expect(screen.queryByTestId("hosting-delete")).toBeNull();
  });

  it.each([
    "http://github.com/demo/atlas.git",
    "git@github.com:demo/atlas.git",
  ])(
    "Given the upstream %s is not https, When hosting is enabled, Then nothing is written and the field says https is required",
    async (upstreamUrl) => {
      const write = vi.fn();
      open(hostingPort(async () => DISABLED, { write }));

      fireEvent.change(await screen.findByTestId("hosting-upstream"), {
        target: { value: upstreamUrl },
      });
      fireEvent.click(screen.getByTestId("hosting-enable"));

      expect(await screen.findByTestId("hosting-upstream-error")).toBeTruthy();
      expect(write).not.toHaveBeenCalled();
    },
  );
});

describe("Agentre 托管：已启用", () => {
  it("Given hosting is on, When the section renders, Then the address is selectable text and the token stays write-only", async () => {
    open(hostingPort(async () => ENABLED));
    const section = await hostingSection();

    const repo = await within(section).findByTestId("hosting-repo");
    expect(repo.textContent).toBe(ENABLED.repoUrl);
    // 可选中文本，不是复制按钮。
    expect(repo.dataset.selectableText).toBe("true");
    expect(
      (within(section).getByTestId("hosting-upstream") as HTMLInputElement)
        .value,
    ).toBe("https://github.com/demo/atlas.git");

    const token = within(section).getByTestId(
      "hosting-token",
    ) as HTMLInputElement;
    expect(token.value).toBe("");
    expect(token.placeholder).toBe("Set");
    expect(within(section).getByTestId("hosting-token-remove")).toBeTruthy();
  });

  it("Given hosting is on, Then the last sync result with its reason, the usage and the per-machine remotes are shown", async () => {
    open(hostingPort(async () => ENABLED));
    const section = await hostingSection();

    const lastSync = await within(section).findByTestId("hosting-last-sync");
    expect(lastSync).toHaveTextContent("the upstream refused access");
    // server 的原文只在默认收起的详情里。
    expect(
      within(lastSync).getByText(/fatal: Authentication/),
    ).not.toBeVisible();
    const usage = within(section).getByTestId("hosting-usage").textContent;
    expect(usage).toContain("1.2 GB");
    expect(usage).toContain("5.0 GB");
    expect(within(section).getByTestId("hosting-remote-m1").textContent).toBe(
      "wangyz-mbpConfigured",
    );
    expect(
      within(section).getByTestId("hosting-remote-m2").textContent,
    ).toContain("remote name conflict");
    expect(within(section).getByTestId("hosting-sync-now")).toBeTruthy();
    expect(within(section).getByTestId("hosting-disable")).toBeTruthy();
    expect(within(section).getByTestId("hosting-delete")).toBeTruthy();
  });

  it("Given the server rejects a change, When the upstream is saved, Then its own text shows in place and the typed value stays", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({
        ok: false,
        message: "上游仓库需要访问令牌",
      }),
    );
    open(hostingPort(async () => ENABLED, { write }));

    const upstream = await screen.findByTestId("hosting-upstream");
    fireEvent.change(upstream, {
      target: { value: "https://gitea.icodef.com/me/atlas.git" },
    });
    fireEvent.click(screen.getByTestId("hosting-save"));

    expect(await screen.findByTestId("hosting-error")).toHaveTextContent(
      "上游仓库需要访问令牌",
    );
    expect(
      (screen.getByTestId("hosting-upstream") as HTMLInputElement).value,
    ).toBe("https://gitea.icodef.com/me/atlas.git");
  });

  it("Given hosting is on, When sync now is pressed, Then the write asks for a sync and the fresh view replaces the last result", async () => {
    const synced: ProjectHostingView = {
      ...ENABLED,
      lastSync: { at: Date.UTC(2026, 11, 10, 12, 0, 0), ok: true },
    };
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({ ok: true, view: synced }),
    );
    open(hostingPort(async () => ENABLED, { write }));

    fireEvent.click(await screen.findByTestId("hosting-sync-now"));

    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", { kind: "sync" }),
    );
    await waitFor(() =>
      expect(screen.getByTestId("hosting-last-sync").textContent).not.toContain(
        "令牌已过期",
      ),
    );
  });

  it("Given a token is set, When a new one is saved, Then the write replaces it and the field is cleared again", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({ ok: true, view: ENABLED }),
    );
    open(hostingPort(async () => ENABLED, { write }));

    fireEvent.change(await screen.findByTestId("hosting-token"), {
      target: { value: "ghp_new" },
    });
    fireEvent.click(screen.getByTestId("hosting-save"));

    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", {
        kind: "updateUpstream",
        upstreamUrl: ENABLED.upstreamUrl,
        token: "ghp_new",
      }),
    );
    expect(
      (screen.getByTestId("hosting-token") as HTMLInputElement).value,
    ).toBe("");
  });

  it("Given a token is set, When it is removed, Then the write asks to clear it", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({
        ok: true,
        view: { ...ENABLED, tokenSet: false },
      }),
    );
    open(hostingPort(async () => ENABLED, { write }));

    fireEvent.click(await screen.findByTestId("hosting-token-remove"));

    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", {
        kind: "clearToken",
      }),
    );
    expect(screen.queryByTestId("hosting-token-remove")).toBeNull();
  });

  it("Given hosting is on, When disable is pressed, Then the write disables it", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({
        ok: true,
        view: DISABLED,
      }),
    );
    open(hostingPort(async () => ENABLED, { write }));

    fireEvent.click(await screen.findByTestId("hosting-disable"));

    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", {
        kind: "disable",
      }),
    );
    expect(await screen.findByTestId("hosting-enable")).toBeTruthy();
  });

  it("Given hosting is on, When delete is pressed once, Then nothing happens until it is confirmed", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({
        ok: true,
        view: DISABLED,
      }),
    );
    open(hostingPort(async () => ENABLED, { write }));

    fireEvent.click(await screen.findByTestId("hosting-delete"));
    expect(write).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("hosting-delete-cancel"));
    expect(write).not.toHaveBeenCalled();
    expect(screen.queryByTestId("hosting-delete-confirm")).toBeNull();

    fireEvent.click(screen.getByTestId("hosting-delete"));
    fireEvent.click(await screen.findByTestId("hosting-delete-confirm"));

    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", {
        kind: "deleteRepo",
      }),
    );
  });
});

describe("Agentre 托管：网页端只读", () => {
  it("Given the web console can only read, When hosting is on, Then only the state and the address are drawn", async () => {
    open({ readonly: true, load: vi.fn(async () => ENABLED) });
    const section = await hostingSection();

    expect(
      (await within(section).findByTestId("hosting-state")).textContent,
    ).toBe("Enabled");
    expect(within(section).getByTestId("hosting-repo").textContent).toBe(
      ENABLED.repoUrl,
    );
    expect(within(section).queryByTestId("hosting-upstream")).toBeNull();
    expect(within(section).queryByTestId("hosting-token")).toBeNull();
    expect(within(section).queryByTestId("hosting-save")).toBeNull();
    expect(within(section).queryByTestId("hosting-sync-now")).toBeNull();
    expect(within(section).queryByTestId("hosting-disable")).toBeNull();
    expect(within(section).queryByTestId("hosting-delete")).toBeNull();
  });

  it("Given the web console can only read and hosting is off, Then it says not enabled and still shows the address", async () => {
    open({ readonly: true, load: vi.fn(async () => DISABLED) });
    const section = await hostingSection();

    expect(
      (await within(section).findByTestId("hosting-state")).textContent,
    ).toBe("Not enabled");
    expect(within(section).getByTestId("hosting-repo").textContent).toBe(
      DISABLED.repoUrl,
    );
    expect(within(section).queryByTestId("hosting-enable")).toBeNull();
  });

  it("Given hosting is enabled without upstream and empty, When rendered on desktop, Then basePush shows problems and pushes on click", async () => {
    const emptyView: ProjectHostingView = {
      state: "enabled",
      repoUrl: ENABLED.repoUrl,
      upstreamUrl: "",
      tokenSet: false,
      basePush: {
        problems: [
          {
            machine: "Mac",
            code: "push_failed",
            detail: "fatal: remote rejected",
          },
        ],
      },
      machines: [
        { id: "off", name: "OfflineBox", online: false },
        { id: "on", name: "OnlineBox", online: true, remote: "ok" },
      ],
    };
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({
        ok: true,
        view: { ...emptyView, basePush: undefined },
      }),
    );
    open(hostingPort(async () => emptyView, { write }));
    const section = await hostingSection();

    expect(
      await within(section).findByTestId("hosting-base-push-empty"),
    ).toBeTruthy();
    const problems = within(section).getByTestId("hosting-base-push-problems");
    expect(problems.textContent).toContain("Mac");
    expect(problems.textContent).toContain("Push failed");
    expect(problems.textContent).toContain("fatal: remote rejected");

    // 离线且 remote 未给定时不显示「Not configured」标签
    const offRow = within(section).getByTestId("hosting-remote-off");
    expect(offRow.textContent).toBe("OfflineBox");
    expect(offRow.textContent).not.toContain("Not configured");

    fireEvent.click(within(section).getByTestId("hosting-push-base"));
    await waitFor(() =>
      expect(write).toHaveBeenCalledExactlyOnceWith("p1", { kind: "pushBase" }),
    );
    await waitFor(() =>
      expect(within(section).queryByTestId("hosting-push-base")).toBeNull(),
    );
  });

  it("Given another write is running on an empty repository, Then the push button is disabled but does not claim to be pushing", async () => {
    const emptyView: ProjectHostingView = {
      state: "enabled",
      repoUrl: ENABLED.repoUrl,
      upstreamUrl: "",
      tokenSet: false,
      basePush: {},
    };
    const write = vi.fn(() => new Promise<ProjectHostingOutcome>(() => {}));
    open(hostingPort(async () => emptyView, { write }));
    const section = await hostingSection();

    fireEvent.click(await within(section).findByTestId("hosting-disable"));
    await waitFor(() => expect(write).toHaveBeenCalled());
    const push = within(section).getByTestId("hosting-push-base");
    expect((push as HTMLButtonElement).disabled).toBe(true);
    expect(push.textContent).toBe("Push");
  });

  it("Given hosting is empty and host is readonly, Then only the empty sentence is shown without a push button", async () => {
    const emptyView: ProjectHostingView = {
      state: "enabled",
      repoUrl: ENABLED.repoUrl,
      upstreamUrl: "",
      tokenSet: false,
      basePush: { problems: [{ machine: "Mac", code: "no_machine" }] },
    };
    open({ readonly: true, load: vi.fn(async () => emptyView) });
    const section = await hostingSection();

    expect(
      await within(section).findByTestId("hosting-base-push-empty"),
    ).toBeTruthy();
    expect(within(section).queryByTestId("hosting-push-base")).toBeNull();
    expect(
      within(section).queryByTestId("hosting-base-push-problems"),
    ).toBeNull();
  });
});

describe("Agentre 托管：首次同步自动刷新", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  const PENDING_SYNC: ProjectHostingView = {
    state: "enabled",
    repoUrl: ENABLED.repoUrl,
    upstreamUrl: "https://github.com/demo/atlas.git",
    tokenSet: true,
    machines: ENABLED.machines,
  };

  it("Given hosting is enabled with an upstream and no first sync yet, When the background clone finishes, Then the last sync result appears without remounting and polling stops", async () => {
    vi.useFakeTimers();
    const synced: ProjectHostingView = {
      ...PENDING_SYNC,
      lastSync: { at: Date.now(), ok: true },
    };
    const load = vi
      .fn<() => Promise<ProjectHostingView>>()
      .mockResolvedValueOnce(DISABLED)
      .mockResolvedValueOnce(PENDING_SYNC)
      .mockResolvedValueOnce(synced);
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({
        ok: true,
        view: PENDING_SYNC,
      }),
    );

    open(hostingPort(load, { write }));
    await act(async () => {
      await Promise.resolve();
    });

    fireEvent.change(screen.getByTestId("hosting-upstream"), {
      target: { value: "https://github.com/demo/atlas.git" },
    });
    fireEvent.click(screen.getByTestId("hosting-enable"));
    await act(async () => {
      await Promise.resolve();
    });

    expect(screen.getByTestId("hosting-last-sync")).toHaveTextContent(
      "Never synced",
    );
    expect(load).toHaveBeenCalledTimes(1);

    // 第一次轮询仍无结果：保持「Never synced」，继续下一次退避轮询。
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByTestId("hosting-last-sync")).toHaveTextContent(
      "Never synced",
    );

    // 第二次轮询拿到首次同步成功：就地更新，不再继续轮询。
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });
    expect(load).toHaveBeenCalledTimes(3);
    expect(screen.getByTestId("hosting-last-sync")).toHaveTextContent("OK");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(load).toHaveBeenCalledTimes(3);
  });

  it("Given first sync polling is active, When a poll returns a failed sync result, Then the failure reason is shown and polling stops", async () => {
    vi.useFakeTimers();
    const failed: ProjectHostingView = {
      ...PENDING_SYNC,
      lastSync: { at: Date.now(), ok: false, code: "diverged", reason: "raw" },
    };
    const load = vi
      .fn<() => Promise<ProjectHostingView>>()
      .mockResolvedValueOnce(PENDING_SYNC)
      .mockResolvedValueOnce(failed);

    open(hostingPort(load));
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.getByTestId("hosting-last-sync")).toHaveTextContent(
      "Never synced",
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByTestId("hosting-last-sync")).toHaveTextContent(
      "commits the upstream doesn't have",
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("Given first sync polling is active, When the section unmounts, Then no further status reads happen", async () => {
    vi.useFakeTimers();
    const load = vi
      .fn<() => Promise<ProjectHostingView>>()
      .mockResolvedValue(PENDING_SYNC);

    const { unmount } = open(hostingPort(load));
    await act(async () => {
      await Promise.resolve();
    });
    expect(load).toHaveBeenCalledTimes(1);

    unmount();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("Given hosting is enabled without an upstream, Then no background polling is started", async () => {
    vi.useFakeTimers();
    const noUpstream: ProjectHostingView = {
      state: "enabled",
      repoUrl: ENABLED.repoUrl,
      upstreamUrl: "",
      tokenSet: false,
    };
    const load = vi
      .fn<() => Promise<ProjectHostingView>>()
      .mockResolvedValue(noUpstream);

    open(hostingPort(load));
    await act(async () => {
      await Promise.resolve();
    });
    expect(load).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("Given first sync never completes or transiently errors, Then polling stops after the bounded backoff limit without breaking the panel", async () => {
    vi.useFakeTimers();
    const load = vi
      .fn<() => Promise<ProjectHostingView>>()
      .mockResolvedValueOnce(PENDING_SYNC)
      .mockRejectedValueOnce(new Error("temporary"))
      .mockResolvedValue(PENDING_SYNC);

    open(hostingPort(load));
    await act(async () => {
      await Promise.resolve();
    });
    expect(load).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(120_000);
    });
    // 1 次初始加载 + 有限次退避轮询，不再无限请求，且瞬时失败不把面板打成 loadFailed。
    const callsAfterCap = load.mock.calls.length;
    expect(callsAfterCap).toBeGreaterThan(2);
    expect(callsAfterCap).toBeLessThanOrEqual(15);
    expect(screen.getByTestId("hosting-last-sync")).toHaveTextContent(
      "Never synced",
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(120_000);
    });
    expect(load).toHaveBeenCalledTimes(callsAfterCap);
  });
});

describe("Agentre 托管：出口与失败", () => {
  it("Given 宿主给了登录入口，When 登录完成，Then 重新读状态；没登录成就停在原处", async () => {
    const load = vi
      .fn<() => Promise<ProjectHostingView>>()
      .mockResolvedValueOnce({ state: "signedOut" })
      .mockResolvedValue(DISABLED);
    const signIn = vi
      .fn<() => Promise<boolean>>()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true);
    open(hostingPort(load, { signIn }));

    fireEvent.click(await screen.findByTestId("hosting-sign-in"));
    await waitFor(() => expect(signIn).toHaveBeenCalledTimes(1));
    expect(load).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId("hosting-sign-in"));
    expect(await screen.findByTestId("hosting-enable")).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("Given 宿主没给登录入口，When 需要登录，Then 只说这件事，不摆一颗没用的按钮", async () => {
    open(hostingPort(async () => ({ state: "signedOut" })));
    await screen.findByTestId("hosting-need-login");
    expect(screen.queryByTestId("hosting-sign-in")).toBeNull();
  });

  it("Given 要删除仓库，When 点删除，Then 写明是哪个仓库、不能恢复，以及本地代码与上游不动", async () => {
    open(hostingPort(async () => ENABLED));
    fireEvent.click(await screen.findByTestId("hosting-delete"));
    const text = screen.getByTestId("hosting-delete-confirm-text");
    expect(text).toHaveTextContent("app.agentrehub.com/git/p1.git");
    expect(text).toHaveTextContent("can't be restored");
    expect(text).toHaveTextContent("local code");
    expect(text).toHaveTextContent("upstream repository");
  });

  it("Given 没有上游，When 点删除，Then 不提上游仓库", async () => {
    open(hostingPort(async () => ({ ...ENABLED, upstreamUrl: "" })));
    fireEvent.click(await screen.findByTestId("hosting-delete"));
    expect(
      screen.getByTestId("hosting-delete-confirm-text"),
    ).not.toHaveTextContent("upstream");
  });

  it("Given remote 撞名，When 渲染，Then 直接写出它指向哪里、怎么处理；不知道指向时只说处理办法", async () => {
    open(
      hostingPort(async () => ({
        ...ENABLED,
        machines: [
          ...(ENABLED.state === "enabled" ? (ENABLED.machines ?? []) : []),
          { id: "m3", name: "box", online: true, remote: "conflict" },
        ],
      })),
    );
    const row = await screen.findByTestId("hosting-remote-m2");
    expect(row).toHaveTextContent("https://gitea.icodef.com/me/atlas.git");
    expect(row).toHaveTextContent("Sync now");
    const unknown = screen.getByTestId("hosting-remote-m3");
    expect(unknown).toHaveTextContent("Sync now");
    expect(unknown).not.toHaveTextContent("points to");
  });

  it("Given 写失败只有机器原话，When 渲染，Then 说清哪件事没成，原文进详情", async () => {
    const write = vi.fn(
      async (): Promise<ProjectHostingOutcome> => ({
        ok: false,
        message: "",
        detail: "server git hosting (500): boom",
      }),
    );
    open(hostingPort(async () => ENABLED, { write }));
    fireEvent.click(await screen.findByTestId("hosting-sync-now"));
    const error = await screen.findByTestId("hosting-error");
    expect(error).toHaveTextContent("Couldn't start the sync");
    expect(within(error).getByText(/boom/)).not.toBeVisible();
  });

  it("Given 同步失败没有原因码，When 渲染，Then 只说失败，原文进详情", async () => {
    open(
      hostingPort(async () => ({
        ...ENABLED,
        lastSync: { at: 1000, ok: false, reason: "weird" },
      })),
    );
    const lastSync = await screen.findByTestId("hosting-last-sync");
    expect(lastSync).toHaveTextContent("failed");
    expect(within(lastSync).getByText("weird")).not.toBeVisible();
  });
});
