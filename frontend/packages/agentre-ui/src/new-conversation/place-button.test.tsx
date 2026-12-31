import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import i18n from "i18next";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { NewSessionPlanView } from "../composer/new-session-device";
import { NewConversationPlaceButton } from "./index";

const PLAN: NewSessionPlanView = {
  found: true,
  chosen: "fp-self",
  chosenBy: "account_order",
  engine: { name: "Standard" },
  devices: [
    {
      fingerprint: "fp-self",
      name: "Study Mini",
      kind: "agentred",
      eligible: true,
      chosen: true,
    },
    {
      fingerprint: "fp-build",
      name: "build-server",
      kind: "agentred",
      eligible: true,
    },
  ],
};

function setup(plan: NewSessionPlanView = PLAN, disabled = false) {
  const picks = { agent: vi.fn(), project: vi.fn(), device: vi.fn() };
  render(
    <NewConversationPlaceButton
      agent={{
        agents: [
          { id: "a", name: "Alpha", available: true },
          { id: "b", name: "Bravo", available: true },
        ],
        value: "a",
        onPick: picks.agent,
      }}
      project={{
        projects: [{ id: "p1", name: "Shop" }],
        value: "",
        onPick: picks.project,
      }}
      device={{
        state: { kind: "ready", plan },
        agentName: "Alpha",
        onPickDevice: picks.device,
      }}
      disabled={disabled}
    />,
  );
  return picks;
}

beforeEach(async () => {
  if (i18n.language !== "en") await i18n.changeLanguage("en");
});

const place = () => screen.getByTestId("new-conversation-place");

describe("NewConversationPlaceButton", () => {
  it("Given a selection, When rendered, Then it reads who, which project and which device", () => {
    setup();
    expect(place()).toHaveTextContent("Alpha");
    expect(place()).toHaveTextContent("No project · Study Mini");
    expect(place()).toHaveAccessibleName(/Alpha.*No project.*Study Mini/);
  });

  it("Given it is tapped, When a tab is chosen and an item picked, Then that item applies and the sheet closes", async () => {
    const user = userEvent.setup();
    const picks = setup();
    await user.click(place());
    const sheet = await screen.findByRole("dialog");
    expect(within(sheet).getByRole("tab", { name: "Agent" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(within(sheet).getByRole("option", { name: /Alpha/ })).toBeVisible();

    await user.click(within(sheet).getByRole("tab", { name: "Project" }));
    await user.click(within(sheet).getByRole("option", { name: /Shop/ }));
    expect(picks.project).toHaveBeenCalledWith("p1");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await user.click(place());
    const again = await screen.findByRole("dialog");
    expect(within(again).getByRole("tab", { name: "Agent" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await user.click(within(again).getByRole("tab", { name: "Device" }));
    await user.click(
      within(again).getByRole("radio", { name: /build-server/ }),
    );
    expect(picks.device).toHaveBeenCalledWith("fp-build");
    expect(picks.agent).not.toHaveBeenCalled();
  });

  it("Given no device can run it, When rendered, Then the device part says so", () => {
    setup({
      ...PLAN,
      found: false,
      chosen: "",
      devices: PLAN.devices.map((d) => ({
        ...d,
        eligible: false,
        chosen: false,
      })),
    });
    expect(place()).toHaveTextContent("No device can run it");
  });

  it("Given sending has started, When disabled, Then it cannot be opened", () => {
    setup(PLAN, true);
    expect(place()).toBeDisabled();
  });
});
