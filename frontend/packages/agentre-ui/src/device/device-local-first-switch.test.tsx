import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { DeviceLocalFirstSwitch } from "./device-local-first-switch";

describe("DeviceLocalFirstSwitch", () => {
  it("reflects the setting and reports a toggle", async () => {
    const onCheckedChange = vi.fn();
    render(
      <DeviceLocalFirstSwitch checked onCheckedChange={onCheckedChange} />,
    );

    const sw = screen.getByRole("switch", {
      name: "On this computer, always put this computer first",
    });
    expect(sw).toBeChecked();
    await userEvent.click(sw);
    expect(onCheckedChange).toHaveBeenCalledWith(false);
  });

  it("Given a pending write, Then the switch is disabled", () => {
    render(
      <DeviceLocalFirstSwitch
        checked={false}
        disabled
        onCheckedChange={vi.fn()}
      />,
    );

    expect(screen.getByRole("switch")).toBeDisabled();
  });
});
