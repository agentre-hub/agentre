import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { AddDirectoryAppDialog } from "./add-directory-app-dialog";
import { AgentAccessDialog } from "./agent-access-dialog";
import { AppSecretDialog } from "./app-secret-dialog";
import { DeleteAppDialog } from "./delete-app-dialog";
import { ShareDialog } from "./share-dialog";
import type { AppView } from "./types";
import {
  createMockAppsPort,
  sampleAppAgents,
  sampleAppDevices,
  sampleDirectoryApp,
  sampleRunningProgramApp,
  sampleWebApp,
} from "./__testing__/fixtures";

describe("AgentAccessDialog", () => {
  it("Given an app requesting agent access, When user selects agents and allows, Then onAnswer receives allow=true and chosen agents", async () => {
    const onAnswer = vi.fn(async () => {});
    const onOpenChange = vi.fn();

    render(
      <AgentAccessDialog
        open
        onOpenChange={onOpenChange}
        appId="app-notes"
        appName="Local Notes"
        agents={sampleAppAgents}
        onAnswer={onAnswer}
      />,
    );

    expect(
      screen.getByText(/Allow "Local Notes" to use agents\?/i),
    ).toBeInTheDocument();
    expect(screen.getByText(/background/i)).toBeInTheDocument();
    expect(screen.getByText(/credits/i)).toBeInTheDocument();

    const allowBtn = screen.getByRole("button", { name: /^Allow$/i });
    expect(allowBtn).toBeDisabled();

    await userEvent.click(screen.getByText("Developer"));
    await userEvent.click(screen.getByText("SRE Assistant"));
    expect(allowBtn).toBeEnabled();

    await userEvent.click(allowBtn);
    await waitFor(() => {
      expect(onAnswer).toHaveBeenCalledWith({
        allow: true,
        agentSyncIds: ["agent-dev", "agent-ops"],
      });
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("Given user clicks Deny, Then onAnswer receives allow=false", async () => {
    const onAnswer = vi.fn(async () => {});
    const onOpenChange = vi.fn();

    render(
      <AgentAccessDialog
        open
        onOpenChange={onOpenChange}
        appId="app-notes"
        appName="Local Notes"
        agents={sampleAppAgents}
        onAnswer={onAnswer}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /Deny/i }));
    await waitFor(() => {
      expect(onAnswer).toHaveBeenCalledWith({
        allow: false,
        agentSyncIds: [],
      });
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("Given background refresh delivers new agents array while dialog is open, Then selected checkboxes are preserved", async () => {
    const onAnswer = vi.fn(async () => {});
    const { rerender } = render(
      <AgentAccessDialog
        open
        onOpenChange={vi.fn()}
        appId="app-notes"
        appName="Local Notes"
        agents={sampleAppAgents}
        onAnswer={onAnswer}
      />,
    );

    await userEvent.click(screen.getByText("Developer"));

    rerender(
      <AgentAccessDialog
        open
        onOpenChange={vi.fn()}
        appId="app-notes"
        appName="Local Notes"
        agents={sampleAppAgents.map((a) => ({ ...a }))}
        onAnswer={onAnswer}
      />,
    );

    const allowBtn = screen.getByRole("button", { name: /^Allow$/i });
    expect(allowBtn).toBeEnabled();
  });
});

describe("ShareDialog", () => {
  it("Given user is not logged in, Then ShareDialog explains login is required and hides share controls", () => {
    const app: AppView = {
      ...sampleWebApp,
      share: {
        enabled: false,
        hasPassword: false,
        expiry: "7d",
        openCount: 0,
        unavailableReason: "not_logged_in",
      },
    };
    const port = createMockAppsPort();

    render(<ShareDialog open onOpenChange={vi.fn()} app={app} port={port} />);

    expect(screen.getByText(/Sign in to your account/i)).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Enable sharing/i }),
    ).not.toBeInTheDocument();
  });

  it("Given server has no app domain configured, Then ShareDialog explains the server is not configured", () => {
    const app: AppView = {
      ...sampleWebApp,
      share: {
        enabled: false,
        hasPassword: false,
        expiry: "7d",
        openCount: 0,
        unavailableReason: "domain_not_configured",
      },
    };
    const port = createMockAppsPort();

    render(<ShareDialog open onOpenChange={vi.fn()} app={app} port={port} />);

    expect(screen.getByText(/app domain/i)).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Enable sharing/i }),
    ).not.toBeInTheDocument();
  });

  it("Given a program app that is not visitor-aware and uses agents, When share is off, Then visitor warnings + required ack + password >= 6 validation gate enabling", async () => {
    const port = createMockAppsPort();
    const onShareChanged = vi.fn();

    render(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={sampleDirectoryApp}
        port={port}
        onShareChanged={onShareChanged}
      />,
    );

    // Both warnings must be visible
    expect(
      screen.getByText(/Visitors can use all features of this app/i),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Visitor actions may call agents and use your credits/i),
    ).toBeInTheDocument();

    const enableBtn = screen.getByRole("button", { name: /Enable sharing/i });
    expect(enableBtn).toBeDisabled();

    // Short password shows validation error and keeps Enable disabled
    const pwInput = screen.getByLabelText(/Password/i);
    await userEvent.type(pwInput, "12345");
    expect(screen.getByText(/at least 6 characters/i)).toBeInTheDocument();

    // Tick ack checkbox -> still disabled because password < 6
    await userEvent.click(
      screen.getByRole("checkbox", { name: /understand/i }),
    );
    expect(enableBtn).toBeDisabled();

    // Fix password to 6+ chars -> enabled
    await userEvent.type(pwInput, "6");
    expect(
      screen.queryByText(/at least 6 characters/i),
    ).not.toBeInTheDocument();
    expect(enableBtn).toBeEnabled();

    await userEvent.click(enableBtn);
    await waitFor(() => {
      expect(port.updateAppShare).toHaveBeenCalledWith(sampleDirectoryApp.id, {
        enabled: true,
        password: "123456",
        expiry: "7d",
        visitorRiskAcknowledged: true,
      });
    });
    expect(onShareChanged).toHaveBeenCalled();
  });

  it("Given an active web app share, Then link, open count, copy, update shared content, rotate with confirm, and stop sharing all work", async () => {
    const port = createMockAppsPort();
    const onShareChanged = vi.fn();

    render(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={sampleWebApp}
        port={port}
        onShareChanged={onShareChanged}
      />,
    );

    expect(
      screen.getByDisplayValue("https://apps.example.com/s/calc-xyz"),
    ).toBeInTheDocument();
    expect(screen.getByText("5")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /Copy link/i }),
    ).toBeInTheDocument();

    // Update shared content for outdated web app
    await userEvent.click(
      screen.getByRole("button", { name: /Update shared content/i }),
    );
    await waitFor(() => {
      expect(port.refreshWebAppShare).toHaveBeenCalledWith(sampleWebApp.id);
    });

    // Rotate requires confirmation before calling rotateAppShare
    await userEvent.click(screen.getByRole("button", { name: /Change link/i }));
    expect(port.rotateAppShare).not.toHaveBeenCalled();
    expect(screen.getByText(/permanently stop working/i)).toBeInTheDocument();

    await userEvent.click(
      screen.getByRole("button", { name: /Confirm change/i }),
    );
    await waitFor(() => {
      expect(port.rotateAppShare).toHaveBeenCalledWith(sampleWebApp.id);
    });

    // Stop sharing
    await userEvent.click(
      screen.getByRole("button", { name: /Stop sharing/i }),
    );
    await waitFor(() => {
      expect(port.updateAppShare).toHaveBeenCalledWith(sampleWebApp.id, {
        enabled: false,
      });
    });
  });

  it("Given ShareDialog is open during background refresh with new app reference, Then typed password draft is preserved", async () => {
    const port = createMockAppsPort();
    const { rerender } = render(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={sampleRunningProgramApp}
        port={port}
      />,
    );

    const pwInput = screen.getByLabelText(/Password/i);
    await userEvent.type(pwInput, "secret99");

    rerender(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={{
          ...sampleRunningProgramApp,
          share: { ...sampleRunningProgramApp.share!, openCount: 15 },
        }}
        port={port}
      />,
    );

    expect(pwInput).toHaveValue("secret99");
    expect(screen.getByText("15")).toBeInTheDocument();
  });

  it("Given a visitor-aware program app, Then no full-access warning or acknowledgement checkbox blocks enabling", async () => {
    const visitorAwareApp: AppView = {
      ...sampleDirectoryApp,
      id: "app-visitor-aware",
      visitorAware: true,
      usesAgents: true,
    };
    const port = createMockAppsPort();

    render(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={visitorAwareApp}
        port={port}
      />,
    );

    expect(
      screen.queryByText(/Visitors can use all features/i),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("checkbox", { name: /understand/i }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /Enable sharing/i }),
    ).toBeEnabled();
  });

  it("Given an active password-protected share, When user removes password and saves, Then updateAppShare receives empty password string", async () => {
    const port = createMockAppsPort();

    render(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={sampleWebApp}
        port={port}
      />,
    );

    await userEvent.click(
      screen.getByRole("button", { name: /Remove password/i }),
    );
    await userEvent.click(
      screen.getByRole("button", { name: /Save settings/i }),
    );

    await waitFor(() => {
      expect(port.updateAppShare).toHaveBeenCalledWith(sampleWebApp.id, {
        enabled: true,
        password: "",
        expiry: "30d",
      });
    });
  });

  it("Given an enabled share with expiresAt (ms), Then ShareDialog displays localized expiry date, and omits it for expiry='never'", () => {
    const expiresAt = Date.UTC(2027, 0, 15, 10, 30, 0);
    const port = createMockAppsPort();

    const { rerender } = render(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={{
          ...sampleRunningProgramApp,
          share: {
            ...sampleRunningProgramApp.share!,
            enabled: true,
            expiry: "7d",
            expiresAt,
          },
        }}
        port={port}
      />,
    );

    expect(screen.getByTestId("share-expires-at")).toHaveTextContent(/2027/);

    rerender(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={{
          ...sampleRunningProgramApp,
          share: {
            ...sampleRunningProgramApp.share!,
            enabled: true,
            expiry: "never",
            expiresAt,
          },
        }}
        port={port}
      />,
    );

    expect(screen.queryByTestId("share-expires-at")).not.toBeInTheDocument();
  });

  it("Given an expired share, Then ShareDialog warns visitors cannot open it and offers Reopen even without changes", async () => {
    const expiredAt = Date.now() - 60_000;
    const port = createMockAppsPort();

    render(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={{
          ...sampleRunningProgramApp,
          share: {
            ...sampleRunningProgramApp.share!,
            enabled: true,
            expiry: "7d",
            expiresAt: expiredAt,
          },
        }}
        port={port}
      />,
    );

    expect(screen.getByText(/expired/i)).toBeInTheDocument();
    const reopenBtn = screen.getByRole("button", { name: /^Reopen$/i });
    expect(reopenBtn).toBeEnabled();

    await userEvent.click(reopenBtn);
    await waitFor(() => {
      expect(port.updateAppShare).toHaveBeenCalledWith(
        sampleRunningProgramApp.id,
        {
          enabled: true,
          password: undefined,
          expiry: "7d",
        },
      );
    });
  });

  it("Given user changes expiry in ShareDialog, Then dialog is marked dirty (outside pointerdown does not close it)", async () => {
    const port = createMockAppsPort();
    const onOpenChange = vi.fn();

    render(
      <ShareDialog
        open
        onOpenChange={onOpenChange}
        app={sampleRunningProgramApp}
        port={port}
      />,
    );

    const trigger = screen.getByRole("combobox", { name: /Expires/i });
    await userEvent.click(trigger);
    await userEvent.click(
      await screen.findByRole("option", { name: /30 days/i }),
    );

    // Clicking outside when dirty must NOT close the dialog
    const overlay = document.querySelector(
      '[data-slot="dialog-shell-overlay"]',
    ) as HTMLElement;
    fireEvent.pointerDown(overlay);
    expect(onOpenChange).not.toHaveBeenCalledWith(false);
  });

  it("Given user types an unsaved password in ShareDialog, When rotating the link or refreshing web content, Then the typed password draft is preserved", async () => {
    const port = createMockAppsPort();

    render(
      <ShareDialog
        open
        onOpenChange={vi.fn()}
        app={sampleWebApp}
        port={port}
      />,
    );

    const pwInput = screen.getByLabelText(/Password/i);
    await userEvent.type(pwInput, "unsaved-pw-123");
    expect(pwInput).toHaveValue("unsaved-pw-123");

    // Refresh web content
    await userEvent.click(
      screen.getByRole("button", { name: /Update shared content/i }),
    );
    await waitFor(() => {
      expect(port.refreshWebAppShare).toHaveBeenCalledWith(sampleWebApp.id);
    });
    expect(pwInput).toHaveValue("unsaved-pw-123");

    // Rotate link
    await userEvent.click(screen.getByRole("button", { name: /Change link/i }));
    await userEvent.click(
      screen.getByRole("button", { name: /Confirm change/i }),
    );
    await waitFor(() => {
      expect(port.rotateAppShare).toHaveBeenCalledWith(sampleWebApp.id);
    });
    expect(pwInput).toHaveValue("unsaved-pw-123");
  });
});

describe("DeleteAppDialog", () => {
  it("Given a managed program app, Then confirm text says Agentre-managed files, data, and secrets will be deleted", async () => {
    const port = createMockAppsPort();
    const onDeleted = vi.fn();

    render(
      <DeleteAppDialog
        open
        onOpenChange={vi.fn()}
        app={sampleRunningProgramApp}
        port={port}
        onDeleted={onDeleted}
      />,
    );

    expect(
      screen.getByText(/deletes Agentre-managed files, data, and secrets/i),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(/directory will not be deleted/i),
    ).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^Delete$/i }));
    await waitFor(() => {
      expect(port.deleteApp).toHaveBeenCalledWith(sampleRunningProgramApp.id);
    });
    expect(onDeleted).toHaveBeenCalled();
  });

  it("Given a directory-registered program app, Then confirm text states the local directory will NOT be deleted and displays the path", () => {
    const port = createMockAppsPort();

    render(
      <DeleteAppDialog
        open
        onOpenChange={vi.fn()}
        app={sampleDirectoryApp}
        port={port}
      />,
    );

    expect(
      screen.getByText(/local directory will not be deleted/i),
    ).toBeInTheDocument();
    expect(screen.getByText("/Users/me/tools/local-notes")).toBeInTheDocument();
  });

  it("Given a web app, Then confirm text explains the web app is removed from the account", () => {
    const port = createMockAppsPort();

    render(
      <DeleteAppDialog
        open
        onOpenChange={vi.fn()}
        app={sampleWebApp}
        port={port}
      />,
    );

    expect(
      screen.getByText(/removes it from your account/i),
    ).toBeInTheDocument();
  });
});

describe("AddDirectoryAppDialog", () => {
  it("Given local directory registration, When user browses and registers, Then registerDirectoryApp is called", async () => {
    const port = createMockAppsPort();
    const onAdded = vi.fn();
    const onOpenChange = vi.fn();

    render(
      <AddDirectoryAppDialog
        open
        onOpenChange={onOpenChange}
        devices={sampleAppDevices}
        port={port}
        onAdded={onAdded}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /Browse/i }));
    await waitFor(() => {
      expect(screen.getByLabelText(/Directory path/i)).toHaveValue(
        "/Users/me/picked-app",
      );
    });

    await userEvent.click(screen.getByRole("button", { name: /Register/i }));
    await waitFor(() => {
      expect(port.registerDirectoryApp).toHaveBeenCalledWith({
        path: "/Users/me/picked-app",
        deviceFingerprint: "dev-mac",
      });
    });
    expect(onAdded).toHaveBeenCalled();
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });
});

describe("AppSecretDialog", () => {
  it("Given secret fields on a program app, Then inputs are password type, never prefilled, and submit calls setAppSecrets", async () => {
    const port = createMockAppsPort();
    const onSaved = vi.fn();

    render(
      <AppSecretDialog
        open
        onOpenChange={vi.fn()}
        app={sampleRunningProgramApp}
        port={port}
        onSaved={onSaved}
      />,
    );

    const dialog = screen.getByRole("dialog");
    const input = within(dialog).getByLabelText("Webhook Secret");
    expect(input).toHaveAttribute("type", "password");
    expect(input).toHaveValue("");

    await userEvent.type(input, "whsec_test_value");
    await userEvent.click(
      within(dialog).getByRole("button", { name: /^Save$/i }),
    );

    await waitFor(() => {
      expect(port.setAppSecrets).toHaveBeenCalledWith(
        sampleRunningProgramApp.id,
        { secrets: { WEBHOOK_SECRET: "whsec_test_value" } },
      );
    });
    expect(onSaved).toHaveBeenCalled();
  });
});
