import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { PluginErrorText, resolvePluginError } from "./error-text";

describe("PluginErrorText", () => {
  it("Given a needs_config code with missing fields, When rendered, Then it names the missing items and gives the next step", () => {
    render(
      <PluginErrorText
        code="needs_config"
        missingConfig={["GITHUB_TOKEN", "ORG_SLUG"]}
      />,
    );

    expect(screen.getByText(/GITHUB_TOKEN/)).toBeInTheDocument();
    expect(screen.getByText(/ORG_SLUG/)).toBeInTheDocument();
  });

  it("Given a missing_runtime code with command name, When rendered, Then it names the command without narrating the adjacent button", () => {
    render(<PluginErrorText code="missing_runtime" missingCommand="node" />);

    expect(screen.getByText(/node/)).toBeInTheDocument();
    expect(screen.queryByText(/re-check/i)).not.toBeInTheDocument();
  });

  it("Given a needs_login code, When rendered, Then it states the fact without narrating the Sign in button", () => {
    render(<PluginErrorText code="needs_login" />);

    expect(screen.getByText(/Not signed in/i)).toBeInTheDocument();
    expect(screen.queryByText(/click/i)).not.toBeInTheDocument();
  });

  it("Given a raw English backend error alongside a reason code, When rendered, Then friendly guidance shows first and raw text is expandable", async () => {
    const raw = "dial tcp 127.0.0.1:9999: connect: connection refused";
    render(<PluginErrorText code="connect_failed" raw={raw} />);

    expect(screen.getByText(/Failed to connect/i)).toBeInTheDocument();
    expect(screen.queryByText(/click retry/i)).not.toBeInTheDocument();
    expect(screen.queryByText(raw)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /details/i }));
    expect(screen.getByText(raw)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /hide/i }));
    expect(screen.queryByText(raw)).not.toBeInTheDocument();
  });

  it("Given an unrecognized raw error without a code, When resolved, Then it classifies known patterns or falls back to a safe generic hint", () => {
    expect(
      resolvePluginError({ raw: "ECONNREFUSED 127.0.0.1:8080" }).code,
    ).toBe("connect_failed");
    expect(
      resolvePluginError({ raw: "duplicate plugin key: github" }).code,
    ).toBe("duplicate_key");
    expect(resolvePluginError({ raw: "something totally custom" }).code).toBe(
      "unknown",
    );
  });
});
