import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import "@/i18n";

import { ORG_SELECTED_STORAGE_KEY } from "@/lib/agent-setup-link";
import { useSettingsDialogStore } from "@/stores/settings-dialog-store";

import { NotChattableDialog } from "./not-chattable-dialog";

function LocationProbe() {
  const location = useLocation();
  return <output data-testid="location">{location.pathname}</output>;
}

beforeEach(() => {
  useSettingsDialogStore.setState({ open: false, page: "appearance" });
});

function renderDialog(onOpenChange: (open: boolean) => void = () => undefined) {
  return render(
    <MemoryRouter initialEntries={["/chat"]}>
      <LocationProbe />
      <NotChattableDialog
        agent={{ id: 42, name: "CEO" }}
        open
        onOpenChange={onOpenChange}
      />
    </MemoryRouter>,
  );
}

describe("NotChattableDialog primary action", () => {
  it("stores the selected Agent and navigates to the org chart for no-backend", () => {
    renderDialog();

    fireEvent.click(
      screen.getByRole("button", { name: "Configure an engine profile" }),
    );

    expect(localStorage.getItem(ORG_SELECTED_STORAGE_KEY)).toBe(
      JSON.stringify({ kind: "agent", id: 42 }),
    );
    expect(screen.getByTestId("location")).toHaveTextContent("/org");
  });

  it("closes itself before the settings dialog opens, so the two never stack", () => {
    let settingsOpenWhenClosed: boolean | null = null;
    const onOpenChange = vi.fn((open: boolean) => {
      if (!open) {
        settingsOpenWhenClosed = useSettingsDialogStore.getState().open;
      }
    });
    renderDialog(onOpenChange);

    fireEvent.click(
      screen.getByRole("button", { name: "Go to engine profile settings" }),
    );

    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(settingsOpenWhenClosed).toBe(false);
    expect(useSettingsDialogStore.getState()).toMatchObject({
      open: true,
      page: "engine-profile",
    });
  });
});
