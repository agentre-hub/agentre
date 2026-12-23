import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  PeerRun: vi.fn(),
  PeerSteer: vi.fn(),
}));

import { PeerRun, PeerSteer } from "../../../../../wailsjs/go/app/App";
import {
  peerKeyOf,
  usePeerSessionsStore,
} from "../../../../stores/peer-session-store";
import { PEER_CARD_SESSION_ID, usePeerTranscriptPorts } from "../peer-ports";
import { createPeerTranscript } from "../peer-transcript";

const fingerprint = "sha256:peer-desktop";
const conversationId = "0198f4c1-a000-7c0d-8b21-000000000007";
const reply = {
  message: 0,
  surface: "tag:quiz",
  index: 0,
  digest: "dig",
  values: { tb: 8 },
  text: "8 TB",
};

function connect(
  lifecycleState: string,
  status: "ready" | "attaching" = "ready",
) {
  const key = peerKeyOf(fingerprint, conversationId);
  usePeerSessionsStore.setState({
    sessions: {
      [key]: {
        key,
        fingerprint,
        conversationId,
        title: "t",
        deviceName: "MacBook Pro",
        status,
        lifecycleState,
        highWater: 0,
        sending: false,
        transcript: createPeerTranscript(),
      },
    },
  });
  return renderHook(
    () =>
      usePeerTranscriptPorts({
        fingerprint,
        conversationId,
        onOutcome: vi.fn(),
      }),
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <MemoryRouter>{children}</MemoryRouter>
      ),
    },
  ).result.current.surfaceReplies!;
}

const input = { sessionId: PEER_CARD_SESSION_ID, reply };

describe("usePeerTranscriptPorts · surfaceReplies", () => {
  beforeEach(() => {
    vi.mocked(PeerRun)
      .mockReset()
      .mockResolvedValue({} as never);
    vi.mocked(PeerSteer)
      .mockReset()
      .mockResolvedValue(undefined as never);
  });

  it.each([
    { state: "idle", used: PeerRun, unused: PeerSteer },
    { state: "running", used: PeerSteer, unused: PeerRun },
  ])(
    "Given the other device's session is $state, When a surface sends, Then exactly one message goes to that device",
    async ({ state, used, unused }) => {
      const port = connect(state);

      expect(port.unavailableReason).toBeUndefined();
      await port.send(input);

      expect(used).toHaveBeenCalledTimes(1);
      expect(used).toHaveBeenCalledWith(
        expect.objectContaining({
          fingerprint,
          conversationId,
          text: "8 TB",
          surfaceReplies: [reply],
        }),
      );
      expect(unused).not.toHaveBeenCalled();
    },
  );

  it("Given the other device refuses the message, When a surface sends, Then it rejects without the raw error text", async () => {
    vi.mocked(PeerRun).mockRejectedValue(new Error("raw: dial tcp"));

    await expect(connect("idle").send(input)).rejects.toThrow(
      /^(?!.*dial tcp).+$/,
    );
  });

  it("Given the session is not connected yet, When a surface sends, Then the reason is stated and nothing is sent", async () => {
    const port = connect("", "attaching");

    expect(port.unavailableReason).toBeTruthy();
    await expect(port.send(input)).rejects.toThrow(port.unavailableReason);
    expect(PeerRun).not.toHaveBeenCalled();
    expect(PeerSteer).not.toHaveBeenCalled();
  });

  it("Given two peer conversations sharing the placeholder sessionId, When saving surface drafts, Then each conversation stays isolated", () => {
    localStorage.clear();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <MemoryRouter>{children}</MemoryRouter>
    );
    const a = renderHook(
      () =>
        usePeerTranscriptPorts({
          fingerprint,
          conversationId: "conv-a",
          onOutcome: vi.fn(),
        }),
      { wrapper },
    ).result.current.surfaceDrafts!;
    const b = renderHook(
      () =>
        usePeerTranscriptPorts({
          fingerprint,
          conversationId: "conv-b",
          onOutcome: vi.fn(),
        }),
      { wrapper },
    ).result.current.surfaceDrafts!;
    const id = {
      message: 1,
      surface: "tag:quiz",
      index: 0,
      digest: "0123456789abcd",
    };

    a.save(-1, id, { choice: "a" });
    b.save(-1, id, { choice: "b" });

    expect(a.load(-1, id)).toEqual({ choice: "a" });
    expect(b.load(-1, id)).toEqual({ choice: "b" });
  });
});
