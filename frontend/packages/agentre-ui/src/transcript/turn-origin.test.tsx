import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { EventUserMessage } from "../event-kinds.gen";
import { reduceFrames } from "./frames";
import type { TranscriptPorts } from "./ports";
import { TranscriptPortsProvider } from "./ports-context";
import {
  TranscriptRenderContext,
  TranscriptRowView,
} from "./transcript-row-view";
import { buildTranscriptRows } from "./transcript-rows";
import {
  TurnOriginLabel,
  messageTurnOrigin,
  sessionTurnOrigin,
} from "./turn-origin";

const ports: TranscriptPorts = {
  answerToolPermission: vi.fn(async () => {}),
  answerUserQuestion: vi.fn(async () => {}),
  answerToolApproval: vi.fn(async () => {}),
  resolveExecApproval: vi.fn(async () => ({ status: "resolved" })),
  resolvePlanAction: vi.fn(async () => ({})),
};

describe("TurnOriginLabel and user message origin", () => {
  it("Given an app origin, When TurnOriginLabel renders, Then it shows the app origin copy", () => {
    render(<TurnOriginLabel origin={{ kind: "app", name: "Status Board" }} />);

    expect(screen.getByTestId("turn-origin-label").textContent).toBe(
      'From "Status Board"',
    );
  });

  it("Given a plugin origin with person, When TurnOriginLabel renders, Then it shows plugin and person", () => {
    render(
      <TurnOriginLabel
        origin={{ kind: "plugin", name: "Telegram", person: "Alice" }}
      />,
    );

    expect(screen.getByTestId("turn-origin-label").textContent).toBe(
      "From Telegram · Alice",
    );
  });

  it("Given a wire user_message with origin, When reduced and rendered through TranscriptRowView, Then the user row shows the origin label", () => {
    const messages = reduceFrames(
      [
        {
          seq: 1,
          event: {
            kind: EventUserMessage,
            text: "Check docs latency",
            origin: { kind: "app", name: "Status Board" },
          },
        },
      ],
      3,
    );

    expect(messageTurnOrigin(messages[0])).toEqual({
      kind: "app",
      name: "Status Board",
    });
    expect(sessionTurnOrigin(messages)).toEqual({
      kind: "app",
      name: "Status Board",
    });

    const { rows } = buildTranscriptRows({
      displayMessages: messages,
      autonomousIds: new Set(),
    });

    render(
      <TranscriptPortsProvider ports={ports}>
        <TranscriptRenderContext.Provider
          value={{ agentName: "A", agentAvatar: <span />, sessionId: 3 }}
        >
          <TranscriptRowView
            row={rows[0]}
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

    expect(screen.getByTestId("turn-origin-label").textContent).toBe(
      'From "Status Board"',
    );
  });

  it("Given originByMessageId passed to buildTranscriptRows, When rendered, Then user row shows the plugin + person origin", () => {
    const messages = [
      {
        id: 10,
        sessionId: 3,
        role: "user",
        blocks: [{ type: "text", text: "Fix timeout" }],
        model: "",
        promptTokens: 0,
        completionTokens: 0,
        cachedTokens: 0,
        cacheCreationTokens: 0,
        reasoningTokens: 0,
        totalInputTokens: 0,
        durationMs: 0,
        errorText: "",
        seq: 1,
        createtime: 1700000000000,
      },
    ];
    const { rows } = buildTranscriptRows({
      displayMessages: messages,
      autonomousIds: new Set(),
      originByMessageId: new Map([
        [10, { kind: "plugin", name: "Feishu", person: "Wang" }],
      ]),
    });

    render(
      <TranscriptPortsProvider ports={ports}>
        <TranscriptRenderContext.Provider
          value={{ agentName: "A", agentAvatar: <span />, sessionId: 3 }}
        >
          <TranscriptRowView
            row={rows[0]}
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

    expect(screen.getByTestId("turn-origin-label").textContent).toBe(
      "From Feishu · Wang",
    );
  });
});
