import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { AddPluginDialog } from "./add-plugin-dialog";
import { PluginBindDialog } from "./plugin-bind-dialog";
import { PluginLogDialog } from "./plugin-log-dialog";
import { PluginSecretDialog } from "./plugin-secret-dialog";
import { UninstallPluginDialog } from "./uninstall-plugin-dialog";
import { UpdatePluginDiffDialog } from "./update-plugin-diff-dialog";
import type { PluginView, PluginsPort } from "./types";
import {
  createMockPluginsPort,
  sampleDevices,
  sampleGithubPlugin,
  sampleTelegramPlugin,
} from "./__testing__/fixtures";

describe("PluginSecretDialog", () => {
  it("Given secret fields and mixed online/offline devices, When opened, Then password inputs are never prefilled, offline devices are disabled, and saving sends secrets only to chosen online devices", async () => {
    const port = createMockPluginsPort();
    const onSaved = vi.fn();
    render(
      <PluginSecretDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleGithubPlugin}
        devices={sampleDevices}
        port={port}
        onSaved={onSaved}
      />,
    );

    const tokenInput = screen.getByLabelText("Personal Access Token", {
      selector: "input",
    });
    expect(tokenInput).toHaveAttribute("type", "password");
    expect(tokenInput).toHaveValue("");

    const macCheckbox = screen.getByRole("checkbox", { name: /MacBook Pro/i });
    const buildCheckbox = screen.getByRole("checkbox", {
      name: /build-server/i,
    });
    const gpuCheckbox = screen.getByRole("checkbox", { name: /gpu-box/i });

    expect(macCheckbox).toBeEnabled();
    expect(buildCheckbox).toBeEnabled();
    expect(gpuCheckbox).toBeDisabled();

    await userEvent.type(tokenInput, "ghp_secret_123");
    if (!buildCheckbox.getAttribute("data-state")?.includes("checked")) {
      await userEvent.click(buildCheckbox);
    }
    await userEvent.click(screen.getByRole("button", { name: /^Save$/i }));

    await waitFor(() => {
      expect(port.setSecrets).toHaveBeenCalledWith(
        "plg-github",
        expect.objectContaining({
          secrets: { GITHUB_TOKEN: "ghp_secret_123" },
          deviceFingerprints: expect.arrayContaining(["dev-build"]),
        }),
      );
    });
    expect(onSaved).toHaveBeenCalled();
  });

  it("Given open secret dialog with typed value and changed device selection, When re-rendered with new plugin and devices object identities, Then typed secret and selection are preserved", async () => {
    const port = createMockPluginsPort();
    const { rerender } = render(
      <PluginSecretDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleGithubPlugin}
        devices={sampleDevices}
        port={port}
      />,
    );

    const tokenInput = screen.getByLabelText("Personal Access Token", {
      selector: "input",
    });
    await userEvent.type(tokenInput, "ghp_unsaved_draft");

    const macCheckbox = screen.getByRole("checkbox", { name: /MacBook Pro/i });
    const initiallyChecked =
      macCheckbox.getAttribute("data-state") === "checked";
    await userEvent.click(macCheckbox);

    const refreshedPlugin: PluginView = {
      ...sampleGithubPlugin,
      devices: sampleGithubPlugin.devices.map((d) =>
        d.fingerprint === "dev-build"
          ? { ...d, state: "failed", reason: "blip" }
          : { ...d },
      ),
    };
    rerender(
      <PluginSecretDialog
        open
        onOpenChange={vi.fn()}
        plugin={refreshedPlugin}
        devices={sampleDevices.map((d) => ({ ...d }))}
        port={port}
      />,
    );

    expect(
      screen.getByLabelText("Personal Access Token", { selector: "input" }),
    ).toHaveValue("ghp_unsaved_draft");
    expect(
      screen
        .getByRole("checkbox", { name: /MacBook Pro/i })
        .getAttribute("data-state") === "checked",
    ).toBe(!initiallyChecked);
  });
});

describe("AddPluginDialog", () => {
  it("Given port without pickDirectory, When opened, Then Local directory tab is hidden", () => {
    const port = createMockPluginsPort({ pickDirectory: undefined });
    render(
      <AddPluginDialog
        open
        onOpenChange={vi.fn()}
        devices={sampleDevices}
        port={port}
        onAdded={vi.fn()}
      />,
    );

    expect(screen.getByRole("tab", { name: /Remote/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Command/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Git/i })).toBeInTheDocument();
    expect(
      screen.queryByRole("tab", { name: /Directory/i }),
    ).not.toBeInTheDocument();
  });

  it("Given port with pickDirectory, When user inspects a git source, Then confirmation shows subprocess warning, unreviewed notice, callbacks and required device picker before installing", async () => {
    const port = createMockPluginsPort();
    const onAdded = vi.fn();
    render(
      <AddPluginDialog
        open
        onOpenChange={vi.fn()}
        devices={sampleDevices}
        port={port}
        onAdded={onAdded}
      />,
    );

    expect(screen.getByRole("tab", { name: /Directory/i })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("tab", { name: /Git/i }));
    await userEvent.type(
      screen.getByLabelText(/Repository URL/i),
      "https://github.com/acme/demo",
    );
    await userEvent.click(screen.getByRole("button", { name: /Next/i }));

    expect(await screen.findByText(/Demo Git Plugin/)).toBeInTheDocument();
    expect(screen.getByText(/without a sandbox/i)).toBeInTheDocument();
    expect(screen.getByText(/Unreviewed/i)).toBeInTheDocument();
    expect(screen.getByText(/node index\.mjs/)).toBeInTheDocument();
    expect(
      screen.getByText(/Network access, Run local programs/),
    ).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^Install$/i }));

    await waitFor(() => {
      expect(port.addPlugin).toHaveBeenCalledWith(
        expect.objectContaining({
          type: "git",
          url: "https://github.com/acme/demo",
          // 装的是预览过的那个提交，不是确认时的最新一个。
          commit: "abc1234",
          placement: { mode: "device", deviceFingerprint: "dev-mac" },
        }),
      );
    });
    expect(onAdded).toHaveBeenCalledWith(sampleGithubPlugin);
  });

  describe("When the device list is read again while the dialog is open", () => {
    const freshDevices = () => sampleDevices.map((device) => ({ ...device }));
    const offline = (fingerprint: string) =>
      freshDevices().map((device) =>
        device.fingerprint === fingerprint
          ? { ...device, online: false }
          : device,
      );
    const dialog = (
      port: PluginsPort,
      devices: typeof sampleDevices,
      open = true,
    ) => (
      <AddPluginDialog
        open={open}
        onOpenChange={vi.fn()}
        devices={devices}
        port={port}
        onAdded={vi.fn()}
      />
    );
    const urlInput = () => screen.getByLabelText(/Repository URL/i);
    const reachReview = async () => {
      await userEvent.type(urlInput(), "https://github.com/acme/demo");
      await userEvent.click(screen.getByRole("button", { name: /Next/i }));
      await screen.findByText(/Demo Git Plugin/);
    };
    const installedOn = async (port: PluginsPort) => {
      await userEvent.click(screen.getByRole("button", { name: /^Install$/i }));
      await waitFor(() => expect(port.addPlugin).toHaveBeenCalledTimes(1));
      const [input] = vi.mocked(port.addPlugin).mock.calls[0];
      return "placement" in input ? input.placement : undefined;
    };

    it("Then the typed source stays", async () => {
      const port = createMockPluginsPort();
      const { rerender } = render(dialog(port, []));
      await userEvent.type(urlInput(), "https://github.com/acme/demo");

      rerender(dialog(port, freshDevices()));

      expect(urlInput()).toHaveValue("https://github.com/acme/demo");
    });

    it("Then the confirmation step and the chosen device stay", async () => {
      const port = createMockPluginsPort();
      const { rerender } = render(dialog(port, sampleDevices));
      await reachReview();
      await userEvent.click(screen.getByRole("combobox"));
      await userEvent.click(
        await screen.findByRole("option", { name: /build-server/i }),
      );

      rerender(dialog(port, freshDevices()));

      expect(screen.getByText(/Demo Git Plugin/)).toBeInTheDocument();
      expect(await installedOn(port)).toEqual({
        mode: "device",
        deviceFingerprint: "dev-build",
      });
    });

    it("Then devices that arrive late still give a default one", async () => {
      const port = createMockPluginsPort();
      const { rerender } = render(dialog(port, []));
      await reachReview();

      rerender(dialog(port, freshDevices()));

      expect(await installedOn(port)).toEqual({
        mode: "device",
        deviceFingerprint: "dev-mac",
      });
    });

    it("Then a chosen device that went offline is replaced by one that is online", async () => {
      const port = createMockPluginsPort();
      const { rerender } = render(dialog(port, sampleDevices));
      await reachReview();

      rerender(dialog(port, offline("dev-mac")));

      expect(await installedOn(port)).toEqual({
        mode: "device",
        deviceFingerprint: "dev-build",
      });
    });

    it("Then closing and opening again starts from an empty form", async () => {
      const port = createMockPluginsPort();
      const { rerender } = render(dialog(port, sampleDevices));
      await userEvent.type(urlInput(), "https://github.com/acme/demo");

      rerender(dialog(port, sampleDevices, false));
      rerender(dialog(port, sampleDevices));

      expect(urlInput()).toHaveValue("");
    });
  });

  it("Given the typed source has moved on to the confirmation step, When the backdrop is clicked, Then the dialog stays open", async () => {
    const onOpenChange = vi.fn();
    render(
      <AddPluginDialog
        open
        onOpenChange={onOpenChange}
        devices={sampleDevices}
        port={createMockPluginsPort()}
        onAdded={vi.fn()}
      />,
    );
    await userEvent.click(screen.getByRole("tab", { name: /Git/i }));
    await userEvent.type(
      screen.getByLabelText(/Repository URL/i),
      "https://github.com/acme/demo",
    );
    await userEvent.click(screen.getByRole("button", { name: /Next/i }));
    await screen.findByText(/Demo Git Plugin/);

    // 输入框已经随第一步卸载，只看输入框会以为什么都没填。
    fireEvent.pointerDown(
      document.querySelector('[data-slot="dialog-shell-overlay"]')!,
      { button: 0 },
    );
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it.each([
    ["source_dir_not_found", /directory doesn't exist/i],
    ["source_manifest_missing", /no plugin\.json/i],
    ["manifest_invalid", /manifest/i],
    // 人就在插件页，兜底也不能让他「到插件页检查」。
    ["plugin_failed", /something went wrong/i],
  ])(
    "Given inspecting the source fails with %s, Then the dialog says what is wrong and keeps the raw text behind details",
    async (code, message) => {
      const raw = "open /tmp/x: no such file or directory";
      const port = createMockPluginsPort({
        inspectPluginSource: vi.fn(async () => {
          throw Object.assign(new Error(raw), { code });
        }),
      });
      render(
        <AddPluginDialog
          open
          onOpenChange={vi.fn()}
          devices={sampleDevices}
          port={port}
          onAdded={vi.fn()}
        />,
      );
      await userEvent.click(screen.getByRole("tab", { name: /Git/i }));
      await userEvent.type(
        screen.getByLabelText(/Repository URL/i),
        "https://github.com/acme/demo",
      );
      await userEvent.click(screen.getByRole("button", { name: /Next/i }));

      const alert = await screen.findByRole("alert");
      expect(alert).toHaveTextContent(message);
      expect(alert).not.toHaveTextContent(/Plugins page/i);
      expect(alert).not.toHaveTextContent(raw);
      await userEvent.click(screen.getByRole("button", { name: /details/i }));
      expect(alert).toHaveTextContent(raw);
    },
  );

  it("Given remote source submission fails with duplicate key, Then friendly error is displayed", async () => {
    const port = createMockPluginsPort({
      addPlugin: vi.fn(async () => {
        throw Object.assign(new Error("duplicate plugin key: linear"), {
          code: "duplicate_key",
        });
      }),
    });
    render(
      <AddPluginDialog
        open
        onOpenChange={vi.fn()}
        devices={sampleDevices}
        port={port}
        onAdded={vi.fn()}
      />,
    );

    await userEvent.click(screen.getByRole("tab", { name: /Remote/i }));
    await userEvent.type(screen.getByLabelText(/^Name/i), "Linear");
    await userEvent.type(
      screen.getByLabelText(/^URL/i),
      "https://mcp.linear.app/mcp",
    );
    await userEvent.click(screen.getByRole("button", { name: /^Add$/i }));

    expect(
      await screen.findByText(/Uninstall the existing one/i),
    ).toBeInTheDocument();
  });
});

describe("UpdatePluginDiffDialog", () => {
  it("Given an available update with permission and tool changes, When confirmed, Then updatePlugin is called", async () => {
    const port = createMockPluginsPort();
    const onUpdated = vi.fn();
    render(
      <UpdatePluginDiffDialog
        open
        onOpenChange={vi.fn()}
        pluginName={sampleGithubPlugin.name}
        currentVersion={sampleGithubPlugin.version}
        update={sampleGithubPlugin.updateAvailable!}
        syncId={sampleGithubPlugin.syncId}
        port={port}
        onUpdated={onUpdated}
      />,
    );

    expect(screen.getByText(/2\.0\.0/)).toBeInTheDocument();
    expect(screen.getByText(/2\.1\.0/)).toBeInTheDocument();
    expect(screen.getByText(/delete_branch/)).toBeInTheDocument();
    expect(
      screen.getByText(/Network access: uploads\.github\.com/),
    ).toBeInTheDocument();

    await userEvent.click(
      screen.getByRole("button", { name: /Confirm update/i }),
    );
    await waitFor(() => {
      expect(port.updatePlugin).toHaveBeenCalledWith("plg-github");
    });
    expect(onUpdated).toHaveBeenCalled();
  });
});

describe("PluginBindDialog", () => {
  it("Given bind starts and code is claimed, When user confirms, Then pollBindStatus confirm=true is sent and onBound fires", async () => {
    let polls = 0;
    const port = createMockPluginsPort({
      pollBindStatus: vi.fn(async (_syncId, _code, opts) => {
        if (opts?.confirm) {
          return {
            state: "confirmed" as const,
            externalId: "@demo2",
            name: "Demo Two",
          };
        }
        polls += 1;
        return polls >= 1
          ? {
              state: "claimed" as const,
              externalId: "@demo2",
              name: "Demo Two",
            }
          : { state: "waiting" as const };
      }),
    });
    const onBound = vi.fn();
    render(
      <PluginBindDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleTelegramPlugin}
        port={port}
        pollIntervalMs={10}
        onBound={onBound}
      />,
    );

    expect(await screen.findByText("Demo Two")).toBeInTheDocument();
    expect(screen.getByText("@demo2")).toBeInTheDocument();

    await userEvent.click(
      screen.getByRole("button", { name: /Yes, that's me/i }),
    );
    await waitFor(() => {
      expect(port.pollBindStatus).toHaveBeenCalledWith(
        "plg-telegram",
        "482913",
        {
          confirm: true,
        },
      );
    });
    expect(onBound).toHaveBeenCalled();
  });

  it("Given bind code expires, Then user can generate a new code", async () => {
    const port = createMockPluginsPort({
      pollBindStatus: vi.fn(async () => ({ state: "expired" as const })),
    });
    render(
      <PluginBindDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleTelegramPlugin}
        port={port}
        pollIntervalMs={10}
        onBound={vi.fn()}
      />,
    );

    expect(await screen.findByText(/expired/i)).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: /Generate new code/i }),
    );
    await waitFor(() => {
      expect(port.startBind).toHaveBeenCalledTimes(2);
    });
  });

  it("Given a transient poll failure, Then code stays visible and polling recovers when the next poll succeeds", async () => {
    let calls = 0;
    const pollBindStatus = vi.fn(async () => {
      calls += 1;
      if (calls === 1) {
        throw new Error("dial tcp: connection refused");
      }
      return {
        state: "claimed" as const,
        externalId: "@recovered",
        name: "Recovered User",
      };
    });
    const port = createMockPluginsPort({ pollBindStatus });

    render(
      <PluginBindDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleTelegramPlugin}
        port={port}
        pollIntervalMs={15}
      />,
    );

    expect(await screen.findByText("482 913")).toBeInTheDocument();
    expect(await screen.findByText("Recovered User")).toBeInTheDocument();
    expect(pollBindStatus.mock.calls.length).toBeGreaterThanOrEqual(2);
  });

  it("Given polls take longer than pollIntervalMs, Then polls never overlap", async () => {
    let inFlight = 0;
    let maxInFlight = 0;
    let calls = 0;
    const pollBindStatus = vi.fn(async () => {
      inFlight += 1;
      maxInFlight = Math.max(maxInFlight, inFlight);
      await new Promise((r) => setTimeout(r, 35));
      inFlight -= 1;
      calls += 1;
      return calls >= 2
        ? { state: "claimed" as const, externalId: "@u", name: "User" }
        : { state: "waiting" as const };
    });
    const port = createMockPluginsPort({ pollBindStatus });

    render(
      <PluginBindDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleTelegramPlugin}
        port={port}
        pollIntervalMs={5}
      />,
    );

    expect(await screen.findByText("User")).toBeInTheDocument();
    expect(maxInFlight).toBe(1);
  });

  it("Given claimed state, When closed, Then cancel is sent; and unmounting while waiting also cancels", async () => {
    const pollBindStatus = vi.fn(async () => ({
      state: "claimed" as const,
      externalId: "@demo2",
      name: "Demo Two",
    }));
    const port = createMockPluginsPort({ pollBindStatus });
    const onOpenChange = vi.fn();

    const { unmount } = render(
      <PluginBindDialog
        open
        onOpenChange={onOpenChange}
        plugin={sampleTelegramPlugin}
        port={port}
        pollIntervalMs={10}
      />,
    );

    expect(await screen.findByText("Demo Two")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /^Cancel$/i }));
    expect(pollBindStatus).toHaveBeenCalledWith("plg-telegram", "482913", {
      cancel: true,
    });
    unmount();

    // Now test unmount while waiting
    const pollWaiting = vi.fn(async () => ({ state: "waiting" as const }));
    const port2 = createMockPluginsPort({ pollBindStatus: pollWaiting });
    const view2 = render(
      <PluginBindDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleTelegramPlugin}
        port={port2}
        pollIntervalMs={1000}
      />,
    );
    expect(await screen.findByText("482 913")).toBeInTheDocument();
    view2.unmount();
    expect(pollWaiting).toHaveBeenCalledWith("plg-telegram", "482913", {
      cancel: true,
    });
  });

  it("Given terminal bind error (bind_too_many_attempts), Then error is shown immediately without waiting 15s", async () => {
    const pollBindStatus = vi.fn(async () => {
      throw Object.assign(new Error("too many attempts"), {
        code: "bind_too_many_attempts",
      });
    });
    const port = createMockPluginsPort({ pollBindStatus });

    render(
      <PluginBindDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleTelegramPlugin}
        port={port}
        pollIntervalMs={10}
      />,
    );

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(pollBindStatus).toHaveBeenCalledTimes(1);
  });

  it("Given consecutive transient poll failures exceeding timeout, Then error is shown and polling stops", async () => {
    const pollBindStatus = vi.fn(async () => {
      throw new Error("dial tcp: connection refused");
    });
    const port = createMockPluginsPort({ pollBindStatus });

    render(
      <PluginBindDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleTelegramPlugin}
        port={port}
        pollIntervalMs={10}
        pollErrorTimeoutMs={30}
      />,
    );

    expect(await screen.findByText("482 913")).toBeInTheDocument();
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    const callsAtError = pollBindStatus.mock.calls.length;
    expect(callsAtError).toBeGreaterThanOrEqual(2);
    await new Promise((r) => setTimeout(r, 40));
    expect(pollBindStatus.mock.calls.length).toBe(callsAtError);
  });
});

describe("PluginLogDialog & UninstallPluginDialog", () => {
  it("Given log fetch fails then succeeds on retry, Then error shows first and retry loads log output", async () => {
    const getDeviceLog = vi
      .fn<PluginsPort["getDeviceLog"]>()
      .mockRejectedValueOnce(new Error("device offline"))
      .mockResolvedValueOnce("line 1\nline 2");
    const port = createMockPluginsPort({ getDeviceLog });

    render(
      <PluginLogDialog
        open
        onOpenChange={vi.fn()}
        pluginName="GitHub"
        syncId="plg-github"
        deviceFingerprint="dev-mac"
        deviceName="MacBook Pro"
        port={port}
      />,
    );

    expect(
      await screen.findByRole("button", { name: /Retry/i }),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Retry/i }));
    expect(await screen.findByText(/line 1/)).toBeInTheDocument();
  });

  it("Given UninstallPluginDialog, When confirmed, Then uninstallPlugin is called", async () => {
    const port = createMockPluginsPort();
    const onUninstalled = vi.fn();
    render(
      <UninstallPluginDialog
        open
        onOpenChange={vi.fn()}
        plugin={sampleGithubPlugin}
        port={port}
        onUninstalled={onUninstalled}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /^Uninstall$/i }));
    await waitFor(() => {
      expect(port.uninstallPlugin).toHaveBeenCalledWith("plg-github");
    });
    expect(onUninstalled).toHaveBeenCalled();
  });
});
