import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../../../wailsjs/go/app/App", () => ({
  LoadChatSession: vi.fn(),
  LoadChatMessageBlocks: vi.fn(),
  LoadChatSessionBlocksByType: vi.fn(),
}));

import {
  LoadChatMessageBlocks,
  LoadChatSession,
  LoadChatSessionBlocksByType,
} from "../../../wailsjs/go/app/App";
import { useChatStreamsStore } from "@/stores/chat-streams-store";
import { useSessionConnStore } from "@/stores/session-conn-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import { useChatSession } from "../use-chat-session";

const loadChatSession = LoadChatSession as ReturnType<typeof vi.fn>;
const loadMessageBlocks = LoadChatMessageBlocks as ReturnType<typeof vi.fn>;
const loadBlocksByType = LoadChatSessionBlocksByType as ReturnType<
  typeof vi.fn
>;

// 标签一直开着,每一轮的正文(大头是工具结果)都留在手上,长会话只涨不降。用户贴着底部看
// 最新内容时,窗口外的旧正文要退回「只留派生视图用的块」,往上翻时再取。

const SESSION = 7;
const WINDOW = 30; // 与 chat_svc.TranscriptBlockWindow 相同
const RELEASE_LIMIT = 60;

// 后端:id 与 seq、版本都相同,每轮追加一条带大块工具结果的回复。
let total = 0;

function row(id: number, blocks: unknown[], blocksLoaded: boolean) {
  return {
    id,
    sessionId: SESSION,
    role: "assistant",
    seq: id,
    version: id,
    createtime: id,
    blocks,
    blocksLoaded,
  };
}

function fullBody(id: number) {
  return [
    { type: "text", text: `turn ${id}` },
    { type: "tool_use", toolUseId: `t${id}`, toolName: "Read" },
    { type: "tool_result", toolUseId: `t${id}`, text: `output ${id}` },
  ];
}

const ids = () => Array.from({ length: total }, (_, i) => i + 1);

function serve() {
  loadChatSession.mockImplementation(
    async ({ sinceVersion = 0 }: { sinceVersion?: number }) => ({
      session: {
        id: SESSION,
        agentId: 1,
        agentName: "Eng",
        title: "x",
        agentStatus: "idle",
        lastMessageAt: 0,
        createtime: 0,
      },
      version: total,
      messageIds: ids(),
      messages: ids()
        .filter((id) => id > sinceVersion)
        .map((id) =>
          id > total - WINDOW
            ? row(id, fullBody(id), true)
            : row(id, [], false),
        ),
    }),
  );
  loadBlocksByType.mockImplementation(async ({ types, sinceVersion = 0 }) => ({
    messages: ids()
      .filter((id) => id > sinceVersion)
      .map((id) =>
        row(
          id,
          fullBody(id).filter((b) => types.includes(b.type)),
          false,
        ),
      ),
  }));
  loadMessageBlocks.mockImplementation(async ({ beforeSeq }) => ({
    messages: ids()
      .filter((id) => id < beforeSeq)
      .slice(-WINDOW)
      .map((id) => row(id, fullBody(id), true)),
  }));
}

async function open(mayReleaseHistory?: () => boolean) {
  const view = renderHook(() => useChatSession(SESSION, { mayReleaseHistory }));
  await waitFor(() => expect(view.result.current.messages).toHaveLength(total));
  return view.result;
}

type Hook = Awaited<ReturnType<typeof open>>;

async function runTurns(hook: Hook, count: number) {
  for (let i = 0; i < count; i++) {
    total += 1;
    await act(async () => {
      await hook.current.reload();
    });
  }
}

const loadedIds = (hook: Hook) =>
  hook.current.messages
    .filter((m) => m.blocksLoaded !== false)
    .map((m) => m.id);

// 转录从第一条正文就绪的消息画到末尾,所以就绪的必须是连续的后缀。
function expectLoadedSuffix(hook: Hook) {
  const loaded = loadedIds(hook);
  expect(loaded).toEqual(ids().slice(-loaded.length));
}

describe("useChatSession history release", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useChatStreamsStore.setState({ streams: new Map(), endedTurns: new Map() });
    useSessionStatusStore.getState().__reset();
    useSessionMetaStore.getState().__reset();
    useSessionConnStore.getState().__reset();
    total = 10;
    serve();
  });

  it("Given the reader follows the latest reply, When turns keep landing, Then the held bodies stay bounded", async () => {
    const hook = await open(() => true);

    let peak = 0;
    for (let i = 0; i < 200; i++) {
      await runTurns(hook, 1);
      peak = Math.max(peak, loadedIds(hook).length);
      expectLoadedSuffix(hook);
    }

    expect(peak).toBeLessThanOrEqual(RELEASE_LIMIT);
    expect(hook.current.messages).toHaveLength(210);
    expect(hook.current.hasEarlierBlocks).toBe(true);
  });

  it("Given released history, When compared with reopening the tab, Then both hold the same messages", async () => {
    const hook = await open(() => true);
    await runTurns(hook, RELEASE_LIMIT + 1 - total);
    expect(loadedIds(hook)).toHaveLength(WINDOW);

    const reopened = await open();

    expect(hook.current.messages).toEqual(reopened.current.messages);
  });

  it("Given the reader is looking at older messages, When turns keep landing, Then nothing is released", async () => {
    const hook = await open(() => false);

    await runTurns(hook, 100);

    expect(loadedIds(hook)).toHaveLength(110);
  });

  it("Given released history, When the reader scrolls up, Then the previous page comes back in full", async () => {
    const hook = await open(() => true);
    await runTurns(hook, RELEASE_LIMIT + 1 - total);

    await act(async () => {
      await hook.current.loadEarlierBlocks();
    });

    expect(loadedIds(hook)).toHaveLength(WINDOW * 2);
    expectLoadedSuffix(hook);
    expect(hook.current.messages[5].blocks).toEqual(fullBody(6));
  });

  it("Given an earlier page is on its way, When a turn lands, Then releasing waits so the transcript has no hole", async () => {
    total = 100;
    const hook = await open(() => true);
    await act(async () => {
      await hook.current.loadEarlierBlocks();
    });
    expect(loadedIds(hook)).toHaveLength(RELEASE_LIMIT);
    let respond = () => {};
    const page = {
      messages: ids()
        .slice(10, 40)
        .map((id) => row(id, fullBody(id), true)),
    };
    loadMessageBlocks.mockImplementationOnce(
      () => new Promise((resolve) => (respond = () => resolve(page))),
    );
    let earlier: Promise<void> = Promise.resolve();
    act(() => {
      earlier = hook.current.loadEarlierBlocks();
    });

    await runTurns(hook, 1);
    await act(async () => {
      respond();
      await earlier;
    });

    expectLoadedSuffix(hook);
    expect(loadedIds(hook)).toHaveLength(91);
  });
});
