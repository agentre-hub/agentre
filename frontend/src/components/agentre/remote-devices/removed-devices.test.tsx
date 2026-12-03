import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { RemovedDevices } from "./removed-devices";

describe("RemovedDevices", () => {
  it("Given two removed machines without fingerprints that share a name, Then each keeps its own name and the suffix is separate", async () => {
    const user = userEvent.setup();
    render(
      <RemovedDevices
        devices={[
          { fingerprint: "", name: "box" },
          { fingerprint: "", name: "box" },
        ]}
        onRestore={vi.fn()}
      />,
    );

    await user.click(screen.getByRole("button", { name: /Removed/ }));
    const rows = screen.getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    for (const row of rows) {
      const name = within(row).getByText("box");
      const suffix = within(row).getByText("(agentred)");
      expect(name).toHaveClass("truncate");
      expect(suffix).toHaveClass("shrink-0");
      expect(suffix).not.toHaveClass("truncate");
    }
    expect(screen.queryByText(/undefined/)).toBeNull();
  });
});
