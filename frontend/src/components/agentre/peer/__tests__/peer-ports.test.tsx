import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn(() => () => {}),
  BrowserOpenURL: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  PeerRun: vi.fn(),
  PeerSteer: vi.fn(),
  AttachPluginCallPage: vi.fn(() => Promise.resolve("peer-page-1")),
  OpenPluginCall: vi.fn(() =>
    Promise.resolve({
      heldOpen: true,
      maxMessageBytes: 256 * 1024,
      windowBytes: 1024 * 1024,
      windowMessages: 16,
    }),
  ),
  AckPluginCall: vi.fn(() => Promise.resolve()),
  CancelPluginCall: vi.fn(() => Promise.resolve()),
  ListPluginSurfaces: vi.fn(() =>
    Promise.resolve([
      {
        syncId: "plg-quill",
        key: "quill",
        version: "1.0.0",
        entryHash: "a".repeat(64),
        claims: [{ placement: "tag", name: "quill" }],
        actions: ["call"],
        domains: [],
        assets: {},
        config: {},
      },
    ]),
  ),
}));

import {
  CancelPluginCall,
  OpenPluginCall,
  PeerRun,
  PeerSteer,
} from "../../../../../wailsjs/go/app/App";
import {
  peerKeyOf,
  usePeerSessionsStore,
} from "../../../../stores/peer-session-store";
import { noteDelivered, noteTurnEnded } from "@agentre-hub/agentre-ui";
import { showQueue } from "../../../../__tests__/helpers/message-queue";
import {
  messageQueueStore,
  queuedIdsOf,
  useMessageQueueStore,
} from "../../../../stores/message-queue-store";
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

function connectPorts(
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
        backendType: "claudecode",
        caps: null,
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
  ).result.current;
}

const connect = (...args: Parameters<typeof connectPorts>) =>
  connectPorts(...args).surfaceReplies!;

const input = { sessionId: PEER_CARD_SESSION_ID, reply };

describe("usePeerTranscriptPorts · surfaceReplies", () => {
  beforeEach(() => {
    vi.mocked(PeerRun)
      .mockReset()
      .mockResolvedValue({} as never);
    vi.mocked(PeerSteer)
      .mockReset()
      .mockResolvedValue({ queuedId: "q-1", cancellable: true } as never);
    useMessageQueueStore.getState().__reset();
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

  it("Given the message waits in the other device's queue, When the AI reads it, Then the reply still counts until that turn ends", async () => {
    const port = connect("running");
    await port.send(input);
    expect(port.queued?.getSnapshot(PEER_CARD_SESSION_ID)).toEqual([reply]);

    const key = peerKeyOf(fingerprint, conversationId);
    const [sent] = useMessageQueueStore.getState().queues.get(key)!.local;
    useMessageQueueStore
      .getState()
      .update(key, (state) => noteDelivered(state, [sent.id]));
    expect(port.queued?.getSnapshot(PEER_CARD_SESSION_ID)).toEqual([reply]);

    useMessageQueueStore.getState().update(key, noteTurnEnded);
    expect(port.queued?.getSnapshot(PEER_CARD_SESSION_ID)).toEqual([]);
  });

  it("Given the AI on the other device reads the message before that device answers, When the queue and the answer arrive, Then nothing is left being sent", async () => {
    const key = peerKeyOf(fingerprint, conversationId);
    vi.mocked(PeerSteer).mockImplementation(async () => {
      showQueue(key);
      const { snapshot } = messageQueueStore(key).get();
      return { queueRevision: snapshot!.revision } as never;
    });

    await connect("running").send(input);

    expect(queuedIdsOf(key)).toEqual([]);
  });

  it("Given the reply to the send is lost, When a surface sends, Then it neither rejects nor sends again", async () => {
    vi.mocked(PeerSteer).mockRejectedValue(
      new Error("agentre-code:20502 websocket closed"),
    );

    await connect("running").send(input);

    expect(PeerRun).not.toHaveBeenCalled();
  });

  it("Given the turn just ended on the other device, When a surface sends, Then the message starts a new turn", async () => {
    vi.mocked(PeerSteer).mockRejectedValue(
      new Error("没有进行中的对话可以插入消息"),
    );
    await connect("running").send(input);

    expect(PeerRun).toHaveBeenCalledWith(
      expect.objectContaining({ text: "8 TB", surfaceReplies: [reply] }),
    );
  });

  it("Given the running session refuses the message, When a surface sends, Then it rejects without the raw error text and nothing stays queued", async () => {
    vi.mocked(PeerSteer).mockRejectedValue(new Error("raw: dial tcp"));
    const port = connect("running");

    await expect(port.send(input)).rejects.toThrow(/^(?!.*dial tcp).+$/);
    expect(PeerRun).not.toHaveBeenCalled();
    expect(port.queued?.getSnapshot(PEER_CARD_SESSION_ID)).toEqual([]);
  });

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

  it("Given the session is not connected, When a plugin page asks for its host, Then it cannot call tools or fill the composer until the connection is back", () => {
    const waiting = connectPorts("", "attaching");
    expect(waiting.callPluginPage).toBeUndefined();
    expect(waiting.fillComposer).toBeUndefined();

    const ready = connectPorts("idle");
    expect(ready.callPluginPage).toBeDefined();
    expect(ready.fillComposer).toBeDefined();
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

  it("Given a peer tab surface opening a plugin call, When opened and later unmounted, Then OpenPluginCall carries conversationId and deviceFingerprint and unmount cancels with uiClosed=true", async () => {
    vi.mocked(OpenPluginCall).mockClear();
    vi.mocked(CancelPluginCall).mockClear();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <MemoryRouter>{children}</MemoryRouter>
    );
    const { result, unmount } = renderHook(
      () =>
        usePeerTranscriptPorts({
          fingerprint,
          conversationId,
          onOutcome: vi.fn(),
        }),
      { wrapper },
    );

    // Trigger registry load so syncIdByKey is populated.
    const off = result.current.surfaces!.registry.subscribe(() => {});
    await new Promise((r) => setTimeout(r, 0));
    off();

    const ends: unknown[] = [];
    const handle = result.current.surfaces!.openCall!({
      sessionId: PEER_CARD_SESSION_ID,
      plugin: {
        pluginKey: "quill",
        version: "1.0.0",
        entryHash: "a".repeat(64),
        ref: { actions: ["call"], domains: [], assets: {}, config: {} },
      },
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "1:tag:quill:0:a",
      },
      tool: "inspect",
      arguments: { ok: true },
      userActivated: true,
    });
    handle.onEnd((e) => ends.push(e));
    await new Promise((r) => setTimeout(r, 0));

    expect(ends).toEqual([]);
    expect(OpenPluginCall).toHaveBeenCalledWith(
      expect.objectContaining({
        conversationId,
        deviceFingerprint: fingerprint,
        pluginSyncId: "plg-quill",
        tool: "inspect",
      }),
    );
    const callId = vi.mocked(OpenPluginCall).mock.calls[0]![0].callId;
    unmount();
    expect(CancelPluginCall).toHaveBeenCalledWith(callId, true);
  });
});
