import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  EventToolApprovalRequested,
  EventToolApprovalResolved,
} from "../../event-kinds.gen";
import type { TranscriptBlockToolApproval } from "../dto";
import { reduceFrames } from "../frames";
import type { TranscriptPorts } from "../ports";
import { TranscriptPortsProvider } from "../ports-context";
import { ToolApprovalCard } from "./card";

const answerToolApproval = vi.fn();

function makePorts(): TranscriptPorts {
  return {
    answerToolPermission: vi.fn(async () => {}),
    answerUserQuestion: vi.fn(async () => {}),
    answerToolApproval,
    resolveExecApproval: vi.fn(async () => ({ status: "resolved" })),
    resolvePlanAction: vi.fn(async () => ({})),
  };
}

function renderCard(approval: TranscriptBlockToolApproval) {
  return render(
    <TranscriptPortsProvider ports={makePorts()}>
      <ToolApprovalCard approval={approval} sessionId={7} />
    </TranscriptPortsProvider>,
  );
}

describe("Plugin 4-way ToolApprovalCard", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    answerToolApproval.mockResolvedValue(undefined);
  });

  const pluginPending = (
    overrides: Partial<TranscriptBlockToolApproval> = {},
  ): TranscriptBlockToolApproval => ({
    toolKey: "plugin",
    requestId: "req-gh-1",
    toolName: "create_issue",
    toolInput: { repo: "example/demo", title: "Safari blank screen" },
    status: "pending",
    pluginSyncId: "plg-github",
    pluginName: "GitHub",
    pluginIcon: "🐙",
    offers: ["once", "session", "always", "deny"],
    ...overrides,
  });

  it("Given offers with session and always, When pending, Then it shows plugin icon, plugin name, tool name, and all four decision buttons with Allow once as primary", () => {
    renderCard(pluginPending());

    expect(screen.getByText("🐙")).toBeDefined();
    expect(screen.getByText("GitHub")).toBeDefined();
    expect(screen.getByText("create_issue")).toBeDefined();

    const once = screen.getByRole("button", { name: "Allow once" });
    const session = screen.getByRole("button", { name: "Allow for session" });
    const always = screen.getByRole("button", { name: "Always allow" });
    const deny = screen.getByRole("button", { name: "Reject" });

    expect(once).toHaveAttribute("data-variant", "default");
    expect(session).toHaveAttribute("data-variant", "outline");
    expect(always).toHaveAttribute("data-variant", "outline");
    expect(deny).toHaveAttribute("data-variant", "ghost");
  });

  it.each([
    ["Allow once", { allow: true, decision: "once" }],
    ["Allow for session", { allow: true, decision: "session" }],
    ["Always allow", { allow: true, decision: "always" }],
    ["Reject", { allow: false, decision: "deny" }],
  ] as const)(
    "Given a 4-way approval, When %s is clicked, Then answerToolApproval receives decision and allow",
    async (label, expected) => {
      const user = userEvent.setup();
      renderCard(pluginPending());

      await user.click(screen.getByRole("button", { name: label }));

      await waitFor(() => {
        expect(answerToolApproval).toHaveBeenCalledWith({
          sessionId: 7,
          requestId: "req-gh-1",
          ...expected,
        });
      });
    },
  );

  it("Given offers without always, When pending, Then it only renders offered choices", () => {
    renderCard(pluginPending({ offers: ["once", "session", "deny"] }));

    expect(screen.getByRole("button", { name: "Allow once" })).toBeDefined();
    expect(
      screen.getByRole("button", { name: "Allow for session" }),
    ).toBeDefined();
    expect(screen.queryByRole("button", { name: "Always allow" })).toBeNull();
    expect(screen.getByRole("button", { name: "Reject" })).toBeDefined();
  });

  it("Given offers with only once and deny, When pending, Then it keeps the two-button card unchanged", async () => {
    const user = userEvent.setup();
    renderCard(pluginPending({ offers: ["once", "deny"] }));

    expect(screen.getByRole("button", { name: "Approve" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Reject" })).toBeDefined();
    expect(
      screen.queryByRole("button", { name: "Allow for session" }),
    ).toBeNull();
    expect(screen.queryByRole("button", { name: "Always allow" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "Approve" }));
    await waitFor(() => {
      expect(answerToolApproval).toHaveBeenCalledWith({
        sessionId: 7,
        requestId: "req-gh-1",
        allow: true,
      });
    });
  });

  it("Given a long tool input on a plugin approval, When rendered, Then input is collapsed by default and can expand to show full text", async () => {
    const user = userEvent.setup();
    const tailMarker = "END_OF_LONG_PAYLOAD_MARKER";
    const longBody = `${"line of details\n".repeat(20)}${tailMarker}`;
    renderCard(pluginPending({ toolInput: { body: longBody } }));

    expect(screen.queryByText(new RegExp(tailMarker))).toBeNull();

    const expandBtn = screen.getByRole("button", { name: "Show full input" });
    await user.click(expandBtn);

    expect(screen.getByText(new RegExp(tailMarker))).toBeDefined();
    expect(screen.getByRole("button", { name: "Collapse" })).toBeDefined();
  });

  it("Given a resolved plugin approval with decision and answeredBy, When rendered, Then it displays the decision label and who handled it from where", () => {
    renderCard(
      pluginPending({
        status: "approved",
        decision: "always",
        answeredBy: "Alice · Telegram",
        result: "Created example/demo#128",
      }),
    );

    expect(screen.getByText("Always allowed")).toBeDefined();
    expect(screen.getByText(/Alice · Telegram/)).toBeDefined();
    expect(screen.getByText("Created example/demo#128")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Allow once" })).toBeNull();
  });

  it("Given plugin approval frames over wire, When reduced, Then plugin fields, offers, decision and answeredBy are preserved", () => {
    const [msg] = reduceFrames(
      [
        {
          seq: 1,
          event: {
            kind: EventToolApprovalRequested,
            toolKey: "plugin",
            requestId: "req-wire-1",
            toolName: "create_issue",
            toolInput: { title: "Bug" },
            pluginSyncId: "plg-gh",
            pluginName: "GitHub",
            pluginIcon: "🐙",
          },
        },
        {
          seq: 2,
          event: {
            kind: EventToolApprovalResolved,
            requestId: "req-wire-1",
            status: "approved",
            result: "ok",
            decision: "session",
            answeredBy: "Bob · Slack",
          },
        },
      ],
      7,
    );

    expect(msg.blocks[0].toolApproval).toMatchObject({
      toolKey: "plugin",
      requestId: "req-wire-1",
      toolName: "create_issue",
      pluginSyncId: "plg-gh",
      pluginName: "GitHub",
      pluginIcon: "🐙",
      offers: ["once", "session", "always", "deny"],
      status: "approved",
      decision: "session",
      answeredBy: "Bob · Slack",
      result: "ok",
    });
  });

  it("Given a plugin approval card, When status changes or submission fails, Then screen readers get polite status and alert announcements", async () => {
    const user = userEvent.setup();
    answerToolApproval.mockRejectedValueOnce(new Error("relay offline"));
    const { rerender } = renderCard(pluginPending());

    const liveStatus = screen.getByRole("status");
    expect(liveStatus.getAttribute("aria-live")).toBe("polite");

    await user.click(screen.getByRole("button", { name: "Allow once" }));
    const errAlert = await screen.findByRole("alert");
    expect(errAlert.textContent).toBeTruthy();

    rerender(
      <TranscriptPortsProvider ports={makePorts()}>
        <ToolApprovalCard
          approval={pluginPending({
            status: "approved",
            decision: "once",
            answeredBy: "Telegram · Alice",
          })}
          sessionId={7}
        />
      </TranscriptPortsProvider>,
    );
    expect(screen.getByRole("status").textContent).toMatch(/Allowed once/);
  });
});
