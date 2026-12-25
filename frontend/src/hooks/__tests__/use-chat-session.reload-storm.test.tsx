import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../../../wailsjs/go/app/App", () => ({
  LoadChatSession: vi.fn(),
  LoadChatMessageBlocks: vi.fn(),
  LoadChatSessionBlocksByType: vi.fn(),
}));

import { LoadChatSession } from "../../../wailsjs/go/app/App";
import { useTurnSettledCleanup } from "@/components/agentre/chat-panel/use-turn-settled-cleanup";
import { useChatStreamsStore } from "@/stores/chat-streams-store";
import { useSessionConnStore } from "@/stores/session-conn-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import { useChatSession } from "../use-chat-session";

const loadChatSession = LoadChatSession as ReturnType<typeof vi.fn>;

// 后台子代理每收尾一次就触发一次会话重载。一次加载要把几 MB 正文读出、解压、过桥,
// 收尾比加载快时,不合并的重载会在后端越堆越多(实测一条会话同时在途 340 个,
// 进程涨到 10 GB)。这里用手动放行的假后端钉住「在途数」与「最后落下的是新数据」。

type Pending = { sessionId: number; respond: () => void };

let pending: Pending[] = [];
let peakInFlight = 0;
// 后端此刻的正文;请求发出那一刻快照,晚回来的响应因此带着旧数据。
let stored = "v0";

function response(sessionId: number, content: string) {
  return {
    session: {
      id: sessionId,
      agentId: 1,
      agentName: "Eng",
      title: `s${sessionId}`,
      agentStatus: "idle",
      lastMessageAt: 0,
      createtime: 0,
    },
    messages: [
      {
        id: sessionId * 10,
        sessionId,
        role: "assistant",
        seq: 1,
        createtime: 1,
        blocksLoaded: true,
        blocks: [{ type: "text", text: content }],
      },
    ],
  };
}

function usePanel(sessionId: number) {
  const s = useChatSession(sessionId);
  useTurnSettledCleanup({
    sessionId,
    setMessages: s.setMessages,
    reloadSession: s.reload,
  });
  return s;
}

function finishBackgroundActivity(sessionId: number, content: string) {
  const messageId = sessionId * 10;
  act(() => {
    useChatStreamsStore.getState().openStream({
      name: `chat:event:${sessionId}:${messageId}`,
      sessionId,
      assistantMessageId: messageId,
      streamStartedAt: 1,
      background: true,
    });
  });
  stored = content;
  act(() => {
    useChatStreamsStore
      .getState()
      .finishStream(sessionId, messageId, { kind: "done" });
  });
}

async function respondNext() {
  await act(async () => {
    pending.shift()!.respond();
  });
}

function shownText(messages: { blocks?: unknown[] }[]): string | undefined {
  return (messages[0]?.blocks?.[0] as { text?: string } | undefined)?.text;
}

describe("useChatSession reload storm", () => {
  beforeEach(() => {
    pending = [];
    peakInFlight = 0;
    stored = "v0";
    loadChatSession.mockReset();
    loadChatSession.mockImplementation(
      ({ sessionId }: { sessionId: number }) =>
        new Promise((resolve) => {
          const snapshot = stored;
          pending.push({
            sessionId,
            respond: () => resolve(response(sessionId, snapshot)),
          });
          peakInFlight = Math.max(peakInFlight, pending.length);
        }),
    );
    useChatStreamsStore.setState({ streams: new Map() });
    useSessionConnStore.getState().__reset();
    useSessionMetaStore.getState().__reset();
    useSessionStatusStore.getState().__reset();
  });

  it("Given a reload in flight, When many background activities finish, Then they share one follow-up that lands the newest data", async () => {
    const { result } = renderHook(() => usePanel(9));
    await respondNext();
    expect(result.current.loading).toBe(false);

    for (let i = 1; i <= 20; i++) finishBackgroundActivity(9, `v${i}`);
    expect(pending).toHaveLength(1);

    await respondNext();
    await waitFor(() => expect(pending).toHaveLength(1));
    await respondNext();

    expect(peakInFlight).toBe(1);
    expect(loadChatSession).toHaveBeenCalledTimes(3);
    expect(shownText(result.current.messages)).toBe("v20");
  });

  it("Given background activities that keep finishing during every load, When a load returns, Then it still lands instead of starving the view", async () => {
    const { result } = renderHook(() => usePanel(9));
    finishBackgroundActivity(9, "v1");
    await respondNext();
    expect(shownText(result.current.messages)).toBe("v0");

    finishBackgroundActivity(9, "v2");
    await respondNext();
    expect(shownText(result.current.messages)).toBe("v1");

    await respondNext();
    expect(shownText(result.current.messages)).toBe("v2");
    expect(pending).toHaveLength(0);
  });

  it("Given a reload in flight, When another caller awaits reload, Then it resolves only after data read since its call has landed", async () => {
    const { result } = renderHook(() => usePanel(9));
    await respondNext();

    act(() => void result.current.reload());
    stored = "written-before-second-call";
    let settled = false;
    act(() => {
      void result.current.reload().then(() => {
        settled = true;
      });
    });

    await respondNext();
    expect(settled).toBe(false);
    await respondNext();
    expect(settled).toBe(true);
    expect(shownText(result.current.messages)).toBe(
      "written-before-second-call",
    );
  });

  it("Given a queued follow-up, When the panel switches session, Then the new session loads at once and the old follow-up never runs", async () => {
    const { result, rerender } = renderHook(({ id }) => usePanel(id), {
      initialProps: { id: 9 },
    });
    finishBackgroundActivity(9, "v1");
    rerender({ id: 8 });
    expect(pending.map((p) => p.sessionId)).toEqual([9, 8]);

    await respondNext();
    await respondNext();

    expect(result.current.session?.id).toBe(8);
    expect(loadChatSession).toHaveBeenCalledTimes(2);
  });

  it("Given a queued follow-up, When the panel unmounts, Then nothing more is loaded", async () => {
    const { unmount } = renderHook(() => usePanel(9));
    finishBackgroundActivity(9, "v1");
    unmount();

    await respondNext();

    expect(loadChatSession).toHaveBeenCalledTimes(1);
  });

  it("Given a load in flight, When two user turns finish one after another, Then neither pre-finish snapshot lands", async () => {
    const { result } = renderHook(() => useChatSession(9));
    for (const v of ["v1", "v2"]) {
      stored = v;
      act(() => {
        useSessionStatusStore.getState().bumpDone(9, { kind: "done" });
      });
      await respondNext();
      expect(result.current.messages).toEqual([]);
    }
    await respondNext();
    expect(shownText(result.current.messages)).toBe("v2");
  });
});
