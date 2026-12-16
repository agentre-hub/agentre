import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { EventPluginNotice } from "../../event-kinds.gen";
import type { TranscriptBlockPluginNotice } from "../dto";
import { reduceFrames } from "../frames";
import type { TranscriptPorts } from "../ports";
import { TranscriptPortsProvider } from "../ports-context";
import {
  TranscriptRenderContext,
  TranscriptRowView,
} from "../transcript-row-view";
import { buildTranscriptRows } from "../transcript-rows";
import { PluginNoticeRow } from "./row";

function makePorts(overrides: Partial<TranscriptPorts> = {}): TranscriptPorts {
  return {
    answerToolPermission: vi.fn(async () => {}),
    answerUserQuestion: vi.fn(async () => {}),
    answerToolApproval: vi.fn(async () => {}),
    resolveExecApproval: vi.fn(async () => ({ status: "resolved" })),
    resolvePlanAction: vi.fn(async () => ({})),
    ...overrides,
  };
}

describe("PluginNoticeRow", () => {
  it.each([
    ["needs_config", /missing required configuration/i],
    ["needs_login", /not signed in/i],
    ["missing_runtime", /runtime not found/i],
    ["failed", /connection failed/i],
    ["stopped", /disabled/i],
    ["offline", /offline/i],
    ["something_future", /unavailable/i],
  ])(
    "Given state=%s, When rendered, Then it maps state to our own readable copy and hides raw error until expanded",
    async (state, expectedText) => {
      const user = userEvent.setup();
      const notice: TranscriptBlockPluginNotice = {
        pluginSyncId: "plg-linear",
        pluginName: "Linear",
        state,
        reason: "ECONNREFUSED 127.0.0.1:9999",
      };

      render(
        <TranscriptPortsProvider ports={makePorts()}>
          <PluginNoticeRow notice={notice} />
        </TranscriptPortsProvider>,
      );

      const status = screen.getByRole("status");
      expect(status.textContent).toContain("Linear");
      expect(status.textContent).toMatch(expectedText);
      // Raw error is hidden behind the toggle
      expect(screen.queryByText(/ECONNREFUSED/)).toBeNull();

      await user.click(
        screen.getByRole("button", { name: "Show raw details" }),
      );
      expect(screen.getByText("ECONNREFUSED 127.0.0.1:9999")).toBeDefined();
    },
  );

  it("Given openPluginSettings port is provided, When the action button is clicked, Then it calls openPluginSettings with pluginSyncId", async () => {
    const user = userEvent.setup();
    const openPluginSettings = vi.fn();

    render(
      <TranscriptPortsProvider ports={makePorts({ openPluginSettings })}>
        <PluginNoticeRow
          notice={{
            pluginSyncId: "plg-linear",
            pluginName: "Linear",
            state: "needs_login",
          }}
        />
      </TranscriptPortsProvider>,
    );

    const btn = screen.getByRole("button", { name: "Sign in" });
    await user.click(btn);

    expect(openPluginSettings).toHaveBeenCalledWith("plg-linear");
  });

  it("Given openPluginSettings port is omitted, When rendered, Then no action button is shown", () => {
    render(
      <TranscriptPortsProvider ports={makePorts()}>
        <PluginNoticeRow
          notice={{
            pluginSyncId: "plg-linear",
            pluginName: "Linear",
            state: "needs_login",
          }}
        />
      </TranscriptPortsProvider>,
    );

    expect(screen.queryByRole("button", { name: "Sign in" })).toBeNull();
  });

  it("Given a wire plugin_notice frame, When reduced and rendered through TranscriptRowView, Then PluginNoticeRow renders", () => {
    const messages = reduceFrames(
      [
        {
          seq: 1,
          event: {
            kind: EventPluginNotice,
            pluginSyncId: "plg-gh",
            pluginName: "GitHub",
            state: "needs_config",
            reason: "Missing GITHUB_TOKEN",
          },
        },
      ],
      9,
    );

    const { rows } = buildTranscriptRows({
      displayMessages: messages,
      autonomousIds: new Set(),
    });
    const noticeRow = rows.find((r) => r.item.type === "plugin_notice");
    expect(noticeRow).toBeDefined();

    render(
      <TranscriptPortsProvider
        ports={makePorts({ openPluginSettings: vi.fn() })}
      >
        <TranscriptRenderContext.Provider
          value={{ agentName: "A", agentAvatar: <span />, sessionId: 9 }}
        >
          <TranscriptRowView
            row={noticeRow!}
            liveTail=""
            liveBlocks={undefined}
            liveRetry={null}
            showIndicator={false}
            compacting={false}
            reconnecting={false}
          />
        </TranscriptRenderContext.Provider>
      </TranscriptPortsProvider>,
    );

    expect(screen.getByTestId("plugin-notice-row")).toBeDefined();
    expect(screen.getByRole("status").textContent).toContain("GitHub");
  });
});
