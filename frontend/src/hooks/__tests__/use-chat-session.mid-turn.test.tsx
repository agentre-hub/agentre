// 中途打开一条正在跑的会话:打开那一刻库里只有上一次 checkpoint 之前的部分,其余要靠后端在
// 同一条流上补一份快照。这里把读会话的 hook 与全局订阅器一起挂上,核对界面最终画出来的内容。
import { act, render, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const runtimeMocks = vi.hoisted(() => ({ EventsOn: vi.fn() }));
vi.mock("../../../wailsjs/runtime/runtime", () => runtimeMocks);
vi.mock("../../../wailsjs/go/app/App", () => ({
  LoadChatSession: vi.fn(),
  LoadChatMessageBlocks: vi.fn(),
  LoadChatSessionBlocksByType: vi.fn(),
  RequestChatLiveSnapshot: vi.fn(),
}));

import {
  LoadChatSession,
  RequestChatLiveSnapshot,
} from "../../../wailsjs/go/app/App";
import { ChatStreamsHost } from "@/components/agentre/chat-streams-host";
import { useTurnSettledCleanup } from "@/components/agentre/chat-panel/use-turn-settled-cleanup";
import {
  streamForMessage,
  useChatStreamsStore,
} from "@/stores/chat-streams-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import type { ChatStreamEvent } from "../use-chat-stream";
import { useChatSession } from "../use-chat-session";

const loadChatSession = vi.mocked(LoadChatSession);
const requestSnapshot = vi.mocked(RequestChatLiveSnapshot);

const STREAM = "chat:event:9:42";
const text = (t: string) => ({ type: "text", text: t });
const toolUse = (id: string) => ({ type: "tool_use", toolUseId: id });
const toolResult = (id: string) => ({
  type: "tool_result",
  toolUseId: id,
  text: "ok",
});

type Row = { id: number; role: string; blocks: unknown[]; version?: number };

function serve(rows: Row[], activeStream: string): void {
  loadChatSession.mockResolvedValue({
    session: { id: 9, agentStatus: "running", activeStream },
    messages: rows.map((r, i) => ({ seq: i + 1, blocksLoaded: true, ...r })),
    messageIds: rows.map((r) => r.id),
    version: Math.max(...rows.map((r) => r.version ?? 1)),
  } as never);
}

let subscribers: Map<string, Set<(ev: ChatStreamEvent) => void>>;
function emit(ev: ChatStreamEvent, stream = STREAM): void {
  act(() => {
    for (const fn of [...(subscribers.get(stream) ?? [])]) fn(ev);
  });
}

function openSession() {
  render(<ChatStreamsHost />);
  return renderHook(() => {
    const chat = useChatSession(9);
    useTurnSettledCleanup({
      sessionId: 9,
      setMessages: chat.setMessages,
      reloadSession: chat.reload,
    });
    return chat;
  });
}

type Drawn = { type?: string; text?: string; toolUseId?: string };

// drawn 按转录的规则(持久化正文 ++ liveBlocks ++ 没写完的正文)写出一条消息画出来的样子。
function drawn(
  messages: { id: number; blocks?: unknown[] }[],
  messageId: number,
): string {
  const live = streamForMessage(useChatStreamsStore.getState(), 9, messageId);
  const persisted = messages.find((m) => m.id === messageId)?.blocks ?? [];
  const blocks = [...persisted, ...(live?.liveBlocks ?? [])] as Drawn[];
  return (
    blocks
      .map((b) => (b.type === "text" ? b.text : `[${b.type}:${b.toolUseId}]`))
      .join("") + (live?.liveDelta ?? "")
  );
}

beforeEach(() => {
  useChatStreamsStore.setState({ streams: new Map(), endedTurns: new Map() });
  useChatStreamsStore.getState().__setDeltaFlushMs(0);
  useSessionStatusStore.getState().__reset();
  subscribers = new Map();
  runtimeMocks.EventsOn.mockReset();
  runtimeMocks.EventsOn.mockImplementation(
    (name: string, fn: (ev: ChatStreamEvent) => void) => {
      const set = subscribers.get(name) ?? new Set();
      subscribers.set(name, set.add(fn));
      return () => set.delete(fn);
    },
  );
  loadChatSession.mockReset();
  requestSnapshot.mockReset();
  requestSnapshot.mockResolvedValue({} as never);
});

describe("opening a session while its turn is running", () => {
  // 库里落到 tu-1 的结果为止,之后说的话、正在跑的 tu-2 都不在库里。
  const checkpointed = [
    text("先看测试。"),
    toolUse("tu-1"),
    toolResult("tu-1"),
  ];
  const snapshot: ChatStreamEvent = {
    kind: "live_snapshot",
    assistantMessage: { id: 42, role: "assistant", blocks: [] } as never,
    liveSnapshot: {
      blocks: [...checkpointed, text("再跑一遍。"), toolUse("tu-2")] as never,
      text: "等结果的",
    },
  };

  it("Given content the database does not have yet, When the subscription is up, Then a snapshot is requested on that stream and the transcript shows everything exactly once", async () => {
    serve([{ id: 42, role: "assistant", blocks: checkpointed }], STREAM);
    let subscribedWhenRequested = false;
    requestSnapshot.mockImplementation(async () => {
      subscribedWhenRequested = (subscribers.get(STREAM)?.size ?? 0) > 0;
      return {} as never;
    });
    const { result } = openSession();

    await waitFor(() => expect(requestSnapshot).toHaveBeenCalledTimes(1));
    expect(requestSnapshot).toHaveBeenCalledWith({
      sessionId: 9,
      stream: STREAM,
    });
    expect(subscribedWhenRequested).toBe(true);
    await waitFor(() => expect(result.current.loading).toBe(false));

    // 订阅与快照之间的增量:快照已含它们,不能再出现一次。
    emit({ kind: "chunk", delta: "等结果的" });
    emit(snapshot);
    emit({ kind: "chunk", delta: "时候" });
    emit({ kind: "tool_result", toolUseId: "tu-2", toolResult: "ok" });

    expect(drawn(result.current.messages, 42)).toBe(
      "先看测试。[tool_use:tu-1][tool_result:tu-1]再跑一遍。[tool_use:tu-2][tool_result:tu-2]等结果的时候",
    );
    expect(requestSnapshot).toHaveBeenCalledTimes(1);
  });

  it("Given the snapshot has arrived, When the turn is reloaded mid-way and then ends, Then nothing is doubled and the stored transcript takes over", async () => {
    serve([{ id: 42, role: "assistant", blocks: checkpointed }], STREAM);
    const { result } = openSession();
    await waitFor(() => expect(requestSnapshot).toHaveBeenCalled());
    await waitFor(() => expect(result.current.loading).toBe(false));
    emit(snapshot);

    const further = [...checkpointed, text("再跑一遍。"), toolUse("tu-2")];
    serve([{ id: 42, role: "assistant", blocks: further, version: 2 }], STREAM);
    await act(async () => {
      await result.current.reload();
    });
    expect(drawn(result.current.messages, 42)).toBe(
      "先看测试。[tool_use:tu-1][tool_result:tu-1]再跑一遍。[tool_use:tu-2]等结果的",
    );

    const final = [...further, toolResult("tu-2"), text("都过了。")];
    serve([{ id: 42, role: "assistant", blocks: final, version: 3 }], "");
    emit({
      kind: "done",
      message: { id: 42, role: "assistant", blocks: final } as never,
    });
    await waitFor(() =>
      expect(drawn(result.current.messages, 42)).toBe(
        "先看测试。[tool_use:tu-1][tool_result:tu-1]再跑一遍。[tool_use:tu-2][tool_result:tu-2]都过了。",
      ),
    );
    // 收尾之后才到的快照(请求与结束擦肩而过)没有流可落。
    emit(snapshot);
    expect(useChatStreamsStore.getState().streams.size).toBe(0);
  });

  // 打开会话的响应在路上时用户插了话:后端已换到新的一行 43,而那次换行的事件发在订阅之前。
  it("Given the turn has moved on to a new row since the session was loaded, When the snapshot arrives, Then its content goes to the new row and the old row keeps the stored text", async () => {
    serve([{ id: 42, role: "assistant", blocks: checkpointed }], STREAM);
    const { result } = openSession();
    await waitFor(() => expect(requestSnapshot).toHaveBeenCalled());
    await waitFor(() => expect(result.current.loading).toBe(false));

    serve(
      [
        { id: 42, role: "assistant", blocks: checkpointed },
        { id: 50, role: "user", blocks: [text("顺便看下 lint")] },
        { id: 43, role: "assistant", blocks: [], version: 2 },
      ],
      STREAM,
    );
    emit({
      kind: "live_snapshot",
      assistantMessage: { id: 43, role: "assistant", blocks: [] } as never,
      liveSnapshot: { blocks: [], text: "好的," },
    });
    await waitFor(() =>
      expect(result.current.messages.map((m) => m.id)).toEqual([42, 50, 43]),
    );
    emit({ kind: "chunk", delta: "我来看。" });

    expect(drawn(result.current.messages, 42)).toBe(
      "先看测试。[tool_use:tu-1][tool_result:tu-1]",
    );
    expect(drawn(result.current.messages, 43)).toBe("好的,我来看。");
    expect(requestSnapshot).toHaveBeenCalledTimes(1);
  });

  it("Given the request fails, When output keeps coming, Then the session still shows the stored part and the new output", async () => {
    serve([{ id: 42, role: "assistant", blocks: checkpointed }], STREAM);
    requestSnapshot.mockRejectedValue(new Error("boom"));
    const { result } = openSession();
    await waitFor(() => expect(requestSnapshot).toHaveBeenCalled());
    await waitFor(() => expect(result.current.loading).toBe(false));
    emit({ kind: "chunk", delta: "继续" });

    expect(drawn(result.current.messages, 42)).toBe(
      "先看测试。[tool_use:tu-1][tool_result:tu-1]继续",
    );
  });
});

describe("streams this window has watched from the start", () => {
  it("Given a turn sent from here, When its stream opens, Then no snapshot is requested", async () => {
    render(<ChatStreamsHost />);
    act(() => {
      useChatStreamsStore.getState().openStream({
        name: STREAM,
        sessionId: 9,
        assistantMessageId: 42,
        streamStartedAt: 1,
      });
    });
    await waitFor(() => expect(subscribers.get(STREAM)?.size).toBe(1));
    expect(requestSnapshot).not.toHaveBeenCalled();
  });
});
