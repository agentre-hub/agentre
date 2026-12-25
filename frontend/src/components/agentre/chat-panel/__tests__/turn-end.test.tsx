/**
 * turn-end.test.tsx — 开跑前就失败的一轮（spec 2026-11-30）在前端的契约。
 *
 * store 与 hook 全是真的：ChatStreamsHost、useChatSession、useAutonomousTurnEvents、
 * useTurnSettledCleanup、useChatActions、useMessageActions。只替身两样：
 *   - Wails 事件总线：和真的一样，没有人订阅的事件直接丢掉、不补发；
 *   - 绑定：LoadChatSession 交回「库」此刻的样子，发送类 RPC 由用例决定何时返回。
 * 同一个 act 里连发的事件之间没有渲染与 effect，正是「前端还没来得及订阅」的那一刻。
 */
import { act, render, screen, waitFor, within } from "@testing-library/react";
import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bus = vi.hoisted(() => ({
  handlers: new Map<string, Set<(ev: unknown) => void>>(),
}));
const appMocks = vi.hoisted(() => ({
  LoadChatSession: vi.fn(),
  LoadChatSessionBlocksByType: vi.fn(),
  SendChatMessage: vi.fn(),
  RegenerateChatMessage: vi.fn(),
  EditChatMessage: vi.fn(),
  CompactChatSession: vi.fn(),
  ListChatAgents: vi.fn(),
  ListChatIndexSessions: vi.fn(),
}));
vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  ...appMocks,
}));
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: (name: string, handler: (ev: unknown) => void) => {
    const set = bus.handlers.get(name) ?? new Set();
    bus.handlers.set(name, set);
    set.add(handler);
    return () => set.delete(handler);
  },
  EventsOff: vi.fn(),
}));

import { useChatSession } from "@/hooks/use-chat-session";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatStreamsStore } from "@/stores/chat-streams-store";
import {
  recentScope,
  useSessionIndexStore,
} from "@/stores/session-index-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { ChatStreamsHost } from "../../chat-streams-host";
import type { ChatPanelNotice } from "../notice";
import { useAutonomousTurnEvents } from "../use-autonomous-turn-events";
import { useChatActions } from "../use-chat-actions";
import { useMessageActions } from "../use-message-actions";
import { useTurnSettledCleanup } from "../use-turn-settled-cleanup";

// ── 后端的替身 ───────────────────────────────────────────────────────────────

const SID = 42;
const REASON = "claude: executable not found";

type Row = {
  id: number;
  sessionId: number;
  role: string;
  seq: number;
  blocks: { type: string; text: string }[];
  errorText: string;
};

function row(id: number, role: string, text = "", errorText = ""): Row {
  return {
    id,
    sessionId: SID,
    role,
    seq: id,
    blocks: text ? [{ type: "text", text }] : [],
    errorText,
  };
}

const db = { rows: [] as Row[], status: "idle", activeStream: "" };

function snapshot() {
  return structuredClone({
    session: {
      id: SID,
      agentId: 7,
      agentName: "Ada",
      title: "t",
      agentStatus: db.status,
      needsAttention: false,
      bgRunning: false,
      lastMessageAt: 1,
      activeStream: db.activeStream,
    },
    messages: db.rows,
  });
}

function listRow() {
  return {
    id: SID,
    agentId: 7,
    title: "t",
    status: db.status,
    needsAttention: false,
    lastMessageAt: 1,
  };
}

// emit 按 Wails 的规矩投递：此刻没有订阅者就丢掉。
function emit(name: string, ev: unknown) {
  for (const handler of [...(bus.handlers.get(name) ?? [])]) {
    handler(structuredClone(ev));
  }
}

function deferred<T>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

// Turn 是后端的一轮：save 落库两行，started / fail / done 按后端的顺序发事件。
function backendTurn(userId: number, text: string, assistantId = userId + 1) {
  const stream = `chat:event:${SID}:${assistantId}`;
  const user = text ? row(userId, "user", text) : null;
  return {
    stream,
    assistantId,
    response: {
      sessionId: SID,
      userMessageId: userId,
      assistantMessageId: assistantId,
      stream,
    },
    save() {
      db.rows = [
        ...db.rows,
        ...(user ? [user] : []),
        row(assistantId, "assistant"),
      ];
      db.status = "running";
      db.activeStream = stream;
    },
    started() {
      emit(`chat:autonomous:${SID}`, {
        kind: "autonomous_started",
        stream,
        userMessages: user ? [user] : [],
        assistantMessage: row(assistantId, "assistant"),
      });
    },
    settle(status: string, errorText = "") {
      db.rows = db.rows.map((r) =>
        r.id === assistantId ? { ...r, errorText } : r,
      );
      db.status = status;
      db.activeStream = "";
    },
    // 这一轮自己的流上的两条。
    failOnOwnStream() {
      emit(stream, {
        kind: "session_status",
        sessionStatus: { agentStatus: "error", needsAttention: false },
      });
      emit(stream, {
        kind: "error",
        error: REASON,
        message: row(assistantId, "assistant", "", REASON),
      });
    },
    // 应用级的那一条；streamed 为 true 时是已经开始流式的一轮（不带行）。
    announceFailure(streamed = false) {
      emit("chat:turn-end", {
        sessionId: SID,
        kind: "error",
        error: REASON,
        stream,
        launchMessageId: assistantId,
        sessionStatus: { agentStatus: "error", needsAttention: false },
        ...(streamed
          ? {}
          : {
              ...(user ? { userMessages: [user] } : {}),
              message: row(assistantId, "assistant", "", REASON),
            }),
      });
    },
    announce(kind: "done" | "aborted") {
      emit("chat:turn-end", {
        sessionId: SID,
        kind,
        stream,
        launchMessageId: assistantId,
        sessionStatus: { agentStatus: "idle", needsAttention: false },
      });
    },
  };
}

function announceRefusal(text = "没存下来的话", error = "会话没有保存成功") {
  emit("chat:turn-end", {
    sessionId: SID,
    kind: "error",
    error,
    userMessages: [row(0, "user", text)],
  });
}

// ── 一个会话视图：真 hook 按 ChatPanel 的接法接起来，转录画成可数的行 ──────────

type ViewHandle = {
  send: (text: string) => Promise<void>;
  submit: (text: string) => void;
  regenerate: (messageId: number) => void;
  confirmRegenerate: () => Promise<void>;
  reload: () => Promise<void>;
};

const view: { current: ViewHandle | null } = { current: null };

function View({
  sessionId,
  name = "view",
}: {
  sessionId: number;
  name?: string;
}) {
  const [sid, setSid] = React.useState(sessionId);
  const { session, messages, setMessages, reload } = useChatSession(sid);
  const openStream = useChatStreamsStore((s) => s.openStream);
  const streaming = useChatStreamsStore((s) => s.streams.has(sid));
  const [notice, setNotice] = React.useState<ChatPanelNotice | null>(null);
  useAutonomousTurnEvents({
    sessionId: sid,
    openStream,
    setMessages,
    setNotice,
  });
  useTurnSettledCleanup({ sessionId: sid, setMessages, reloadSession: reload });
  const actions = useChatActions({
    sessionId: sid,
    session,
    messages,
    setMessages,
    reloadSession: reload,
    openStream,
    followTranscriptBottom: () => {},
    composerRef: { current: null },
    setSendInFlight: () => {},
    setNotice,
    onSessionCreated: setSid,
    streaming,
    activeBackendType: "claudecode",
    canSteer: true,
    isModeSwitchable: false,
    permissionModeValue: "",
    supportsImageInput: true,
    supportsCompactRPC: true,
    newSessionTarget: null,
    execDevice: "",
    engineProfileId: 0,
    providerKey: "",
    modelKey: "",
    reasoningEffort: "",
    recordDraftTarget: () => {},
    editing: false,
    confirmEdit: () => Promise.resolve(),
  });
  const messageActions = useMessageActions({
    sessionId: sid,
    messages,
    setMessages,
    isModeSwitchable: false,
    permissionModeValue: "",
    followTranscriptBottom: () => {},
    openStream,
    setNotice,
  });
  React.useEffect(() => {
    view.current = {
      send: (text) => actions.doSend(sid, 7, { text }),
      submit: actions.handleComposerSubmit,
      regenerate: messageActions.handleRegenerate,
      confirmRegenerate: messageActions.confirmRegenerate,
      reload,
    };
  });
  return (
    <section aria-label={name}>
      <ol>
        {messages.map((m) => (
          <li key={m.id}>
            {`${m.role}#${m.id}:${(m.blocks ?? []).map((b) => b.text).join("")}${m.errorText ? `!${m.errorText}` : ""}`}
          </li>
        ))}
      </ol>
      {streaming ? <p>streaming</p> : null}
      {notice ? <p role="alert">{notice.text}</p> : null}
    </section>
  );
}

function rowsOf(name = "view"): string[] {
  return within(screen.getByRole("region", { name }))
    .queryAllByRole("listitem")
    .map((li) => li.textContent ?? "");
}

const status = () =>
  useSessionStatusStore.getState().statuses.get(SID)?.agentStatus;
const doneTick = () =>
  useSessionStatusStore.getState().statuses.get(SID)?.doneTick ?? 0;
const streaming = () => useChatStreamsStore.getState().streams.has(SID);

const unsavedTurn = () =>
  useSessionStatusStore.getState().statuses.get(SID)?.unsavedTurn ?? null;

// 从此刻起状态经历过的取值：列表重取会把一闪而过的错误状态盖回来，只看终值看不到它。
function recordStatuses(): Set<string | undefined> {
  const seen = new Set<string | undefined>();
  const stop = useSessionStatusStore.subscribe(() => seen.add(status()));
  cleanups.push(stop);
  return seen;
}
const cleanups: (() => void)[] = [];
afterEach(() => cleanups.splice(0).forEach((stop) => stop()));

async function flush() {
  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
}

async function mount(...views: React.ReactElement[]) {
  const out = render(
    <>
      {views}
      <ChatStreamsHost />
    </>,
  );
  await flush();
  return out;
}

function freezeReloads() {
  // 之后的重取永远不回来：画面只能靠事件。
  appMocks.LoadChatSession.mockImplementation(() => new Promise(() => {}));
}

const FAILED = ["user#10:跑一下", `assistant#11:!${REASON}`];

const initialStreams = useChatStreamsStore.getState();

beforeEach(() => {
  bus.handlers.clear();
  useChatStreamsStore.setState(initialStreams, true);
  useSessionStatusStore.getState().__reset();
  useSessionMetaStore.getState().__reset();
  useChatAgentsStore.getState().__reset();
  useSessionIndexStore.getState().__reset();
  db.rows = [];
  db.status = "idle";
  db.activeStream = "";
  for (const mock of Object.values(appMocks)) mock.mockReset();
  appMocks.LoadChatSession.mockImplementation(async () => snapshot());
  appMocks.LoadChatSessionBlocksByType.mockResolvedValue({ messages: [] });
  appMocks.ListChatAgents.mockImplementation(async () => ({
    agents: [{ id: 7, name: "Ada", sessions: [listRow()] }],
  }));
  appMocks.ListChatIndexSessions.mockImplementation(async () => ({
    sessions: [listRow()],
    total: 1,
    hasMore: false,
  }));
});

describe("别处发起、落库之后就失败的一轮", () => {
  it("Given 打开着的会话 When 这一轮在前端订阅上它的流之前就失败 Then 提问与原因各画一次、流收口、状态为出错，不靠重取", async () => {
    await mount(<View key="v" sessionId={SID} />);
    freezeReloads();
    const turn = backendTurn(10, "跑一下");

    act(() => {
      turn.save();
      turn.started();
      turn.settle("error", REASON);
      turn.failOnOwnStream(); // 还没有人订阅，丢了
      turn.announceFailure();
    });
    await flush();

    expect(rowsOf()).toEqual(FAILED);
    expect(streaming()).toBe(false);
    expect(status()).toBe("error");
    expect(doneTick()).toBe(1);
  });

  it("Given 已经订阅上这一轮的流 When 它自己的终态与应用级终态先后到达、应用级的又来一遍 Then 只收口一次、只重取一次", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const turn = backendTurn(10, "跑一下");
    act(() => {
      turn.save();
      turn.started();
    });
    await flush();
    expect(rowsOf()).toEqual(["user#10:跑一下", "assistant#11:"]);
    expect(status()).toBe("running");
    const loads = appMocks.LoadChatSession.mock.calls.length;

    turn.settle("error", REASON);
    act(() => turn.failOnOwnStream());
    await flush();
    act(() => turn.announceFailure());
    await flush();
    act(() => turn.announceFailure());
    await flush();

    expect(rowsOf()).toEqual(FAILED);
    expect(streaming()).toBe(false);
    expect(status()).toBe("error");
    expect(doneTick()).toBe(1);
    expect(appMocks.LoadChatSession).toHaveBeenCalledTimes(loads + 1);
  });

  it("Given 应用级终态先到 When 这一轮自己的终态随后到达 Then 仍然只收口一次", async () => {
    await mount(<View key="v" sessionId={SID} />);
    freezeReloads();
    const turn = backendTurn(10, "跑一下");
    act(() => {
      turn.save();
      turn.started();
    });
    await flush();

    act(() => {
      turn.settle("error", REASON);
      turn.announceFailure();
      turn.failOnOwnStream();
    });
    await flush();

    expect(rowsOf()).toEqual(FAILED);
    expect(status()).toBe("error");
    expect(streaming()).toBe(false);
    expect(doneTick()).toBe(1);
  });

  it("Given 起轮与失败之间重取过一次、它带着「正在跑」的旧快照在失败之后才回来 Then 不会又变回在跑", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const turn = backendTurn(10, "跑一下");
    act(() => {
      turn.save();
      turn.started();
    });
    await flush();
    const stale = deferred<unknown>();
    const running = snapshot();
    appMocks.LoadChatSession.mockImplementationOnce(() => stale.promise);
    act(() => void view.current!.reload());

    act(() => {
      turn.settle("error", REASON);
      turn.announceFailure();
    });
    stale.resolve(running);
    await flush();

    await waitFor(() => expect(rowsOf()).toEqual(FAILED));
    expect(streaming()).toBe(false);
    expect(status()).toBe("error");
  });

  it("Given 失败之后的重取仍报着那条流名（后端收尾还差一步） Then 不再接上一条不会有终态的流", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const turn = backendTurn(10, "跑一下");
    act(() => {
      turn.save();
      turn.started();
      turn.settle("error", REASON);
      db.activeStream = turn.stream;
      turn.announceFailure();
    });
    await flush();

    expect(rowsOf()).toEqual(FAILED);
    expect(streaming()).toBe(false);
    expect(status()).toBe("error");
  });

  it("Given 同一条会话开着两个视图 Then 两边各画一次，共用的状态只收口一次", async () => {
    await mount(
      <View key="a" sessionId={SID} name="a" />,
      <View key="b" sessionId={SID} name="b" />,
    );
    freezeReloads();
    const turn = backendTurn(10, "跑一下");

    act(() => {
      turn.save();
      turn.started();
      turn.settle("error", REASON);
      turn.announceFailure();
    });
    await flush();

    expect(rowsOf("a")).toEqual(FAILED);
    expect(rowsOf("b")).toEqual(FAILED);
    expect(doneTick()).toBe(1);
    expect(status()).toBe("error");
  });

  it("Given 用户在开始输出之前停止 Then 流收口、状态回到空闲，行上没有错误", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const turn = backendTurn(10, "停下");
    act(() => {
      turn.save();
      turn.started();
      turn.settle("idle");
      turn.announce("aborted");
    });
    await flush();
    act(() => turn.announce("aborted"));
    await flush();

    expect(doneTick()).toBe(1);
    expect(rowsOf()).toEqual(["user#10:停下", "assistant#11:"]);
    expect(streaming()).toBe(false);
    expect(status()).toBe("idle");
    expect(
      useSessionStatusStore.getState().statuses.get(SID)?.lastDoneEvent?.kind,
    ).toBe("aborted");
  });
});

describe("一轮的终态与别的流", () => {
  it("Given 插话换过收尾的消息、而分段事件漏掉了 When 终态指着新的那一行 Then 按流名认出是同一轮，流照样收口", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const turn = backendTurn(10, "跑一下");
    act(() => {
      turn.save();
      turn.started();
    });
    await flush();

    act(() => {
      turn.settle("idle");
      emit("chat:turn-end", {
        sessionId: SID,
        kind: "done",
        stream: turn.stream,
        launchMessageId: 13,
        sessionStatus: { agentStatus: "idle", needsAttention: false },
      });
    });
    await flush();

    expect(streaming()).toBe(false);
    expect(status()).toBe("idle");
    expect(doneTick()).toBe(1);
  });

  it("Given 一轮已经结束 When 它派遣的后台 subagent 又有活动 Then 照样重开那条消息的流，活动收尾不动会话状态", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const turn = backendTurn(10, "派个活");
    act(() => {
      turn.save();
      turn.started();
      turn.settle("idle");
      turn.announce("done");
    });
    await flush();

    act(() =>
      emit(`chat:autonomous:${SID}`, {
        kind: "subagent_activity_started",
        stream: turn.stream,
        launchMessageId: 11,
      }),
    );
    expect(streaming()).toBe(true);
    expect(status()).toBe("idle");

    act(() =>
      emit(`chat:autonomous:${SID}`, {
        kind: "autonomous_finished",
        launchMessageId: 11,
      }),
    );
    await flush();
    expect(streaming()).toBe(false);
    expect(status()).toBe("idle");
  });
});

describe("上一轮的失败与更新的一轮", () => {
  it("Given 新的一轮已经在跑 When 上一轮的失败才到 Then 原因只落在上一轮的行上，会话仍在跑", async () => {
    await mount(<View key="v" sessionId={SID} />);
    freezeReloads();
    const older = backendTurn(10, "跑一下");
    const newer = backendTurn(20, "再跑");
    act(() => {
      older.save();
      older.started();
      newer.save();
      newer.started();
    });
    await flush();

    const seen = recordStatuses();
    act(() => older.announceFailure(true));
    await flush();

    expect([...seen]).not.toContain("error");
    expect(rowsOf()).toEqual([...FAILED, "user#20:再跑", "assistant#21:"]);
    expect(status()).toBe("running");
    expect(useChatStreamsStore.getState().streams.get(SID)?.has(21)).toBe(true);
  });

  it("Given 更新的一轮已经正常结束 When 上一轮的失败才到 Then 会话仍是空闲", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const older = backendTurn(10, "跑一下");
    const newer = backendTurn(20, "再跑");
    act(() => {
      newer.save();
      newer.started();
      newer.settle("idle");
      newer.announce("done");
    });
    await flush();
    freezeReloads();

    const seen = recordStatuses();
    act(() => older.announceFailure());
    await flush();

    expect([...seen]).not.toContain("error");
    expect(status()).toBe("idle");
  });
});

describe("桌面端自己发起、响应晚于结果的一轮", () => {
  it("Given 已有会话 When 失败先于 Send 的响应到达 Then 提问与原因各画一次，不会停在运行中", async () => {
    await mount(<View key="v" sessionId={SID} />);
    freezeReloads();
    const turn = backendTurn(10, "跑一下");
    const resp = deferred<unknown>();
    appMocks.SendChatMessage.mockReturnValue(resp.promise);
    act(() => void view.current!.send("跑一下"));

    act(() => {
      turn.save();
      turn.settle("error", REASON);
      turn.failOnOwnStream();
      turn.announceFailure();
    });
    await flush();
    expect(rowsOf()).toEqual(FAILED);

    resp.resolve(turn.response);
    await flush();

    expect(rowsOf()).toEqual(FAILED);
    expect(streaming()).toBe(false);
    expect(status()).toBe("error");
  });

  it("Given 新会话首发（还没有会话 id 可订阅）When 失败先于响应到达 Then 同样各画一次、状态为出错", async () => {
    await mount(<View key="v" sessionId={0} />);
    const turn = backendTurn(10, "跑一下");
    const resp = deferred<unknown>();
    appMocks.SendChatMessage.mockReturnValue(resp.promise);
    act(() => void view.current!.send("跑一下"));

    act(() => {
      turn.save();
      turn.settle("error", REASON);
      turn.failOnOwnStream();
      turn.announceFailure();
    });
    await flush();
    resp.resolve(turn.response);
    await flush();

    await waitFor(() => expect(rowsOf()).toEqual(FAILED));
    expect(streaming()).toBe(false);
    expect(status()).toBe("error");
  });

  it("Given 一轮在响应之前就正常结束 Then 也不会停在运行中", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const turn = backendTurn(10, "跑一下");
    const resp = deferred<unknown>();
    appMocks.SendChatMessage.mockReturnValue(resp.promise);
    act(() => void view.current!.send("跑一下"));

    act(() => {
      turn.save();
      turn.settle("idle");
      turn.announce("done");
    });
    resp.resolve(turn.response);
    await flush();

    expect(rowsOf()).toEqual(["user#10:跑一下", "assistant#11:"]);
    expect(streaming()).toBe(false);
    expect(status()).toBe("idle");
  });

  it("Given 响应先到、失败在订阅之后才来 Then 照旧各画一次", async () => {
    await mount(<View key="v" sessionId={SID} />);
    freezeReloads();
    const turn = backendTurn(10, "跑一下");
    turn.save();
    appMocks.SendChatMessage.mockResolvedValue(turn.response);
    await act(() => view.current!.send("跑一下"));
    expect(status()).toBe("running");

    act(() => {
      turn.settle("error", REASON);
      turn.failOnOwnStream();
      turn.announceFailure();
    });
    await flush();

    expect(rowsOf()).toEqual(FAILED);
    expect(status()).toBe("error");
    expect(doneTick()).toBe(1);
  });

  it("Given 重新生成 When 失败先于响应到达 Then 被替换的旧回答消失，新的提问与原因各一次", async () => {
    db.rows = [row(1, "user", "跑一下"), row(2, "assistant", "旧回答")];
    await mount(<View key="v" sessionId={SID} />);
    freezeReloads();
    const turn = backendTurn(10, "跑一下");
    const resp = deferred<unknown>();
    appMocks.RegenerateChatMessage.mockReturnValue(resp.promise);
    act(() => view.current!.regenerate(2));
    act(() => void view.current!.confirmRegenerate());

    act(() => {
      db.rows = [];
      turn.save();
      turn.settle("error", REASON);
      turn.failOnOwnStream();
      turn.announceFailure();
    });
    resp.resolve(turn.response);
    await flush();

    expect(rowsOf()).toEqual(FAILED);
    expect(streaming()).toBe(false);
    expect(status()).toBe("error");
  });

  it("Given 压缩 When 失败先于响应到达 Then 只有带原因的那一行，不会停在运行中", async () => {
    await mount(<View key="v" sessionId={SID} />);
    freezeReloads();
    const turn = backendTurn(10, "");
    const resp = deferred<unknown>();
    appMocks.CompactChatSession.mockReturnValue(resp.promise);
    act(() => view.current!.submit("/compact"));

    act(() => {
      turn.save();
      turn.settle("error", REASON);
      turn.failOnOwnStream();
      turn.announceFailure();
    });
    resp.resolve(turn.response);
    await flush();

    expect(rowsOf()).toEqual([`assistant#11:!${REASON}`]);
    expect(streaming()).toBe(false);
    expect(status()).toBe("error");
  });
});

describe("没有打开的会话", () => {
  it("Given 列表里有它但没有视图 When 一轮落库后失败 Then 列表状态变为出错；起轮时发出的旧列表请求晚回来也不会改回运行中", async () => {
    await mount();
    db.status = "running";
    await act(async () => {
      await useChatAgentsStore.getState().reload();
      await useSessionIndexStore.getState().loadFirstPage(recentScope());
    });
    expect(status()).toBe("running");
    const stale = deferred<unknown>();
    const oldPage = { sessions: [listRow()], total: 1, hasMore: false };
    appMocks.ListChatIndexSessions.mockImplementationOnce(() => stale.promise);
    act(() => void useSessionIndexStore.getState().reloadLoaded());

    const turn = backendTurn(10, "跑一下");
    act(() => {
      turn.settle("error", REASON);
      turn.announceFailure();
    });
    expect(status()).toBe("error");

    stale.resolve(oldPage);
    await flush();
    await flush();
    expect(status()).toBe("error");
  });

  it("Given 列表还不知道这条会话（别处刚建的）When 它的第一轮失败 Then 列表重取，会话带着出错状态出现", async () => {
    await mount();
    const turn = backendTurn(10, "跑一下");
    act(() => {
      turn.settle("error", REASON);
      turn.announceFailure();
    });
    await flush();

    expect(useChatAgentsStore.getState().agents[0]?.sessions?.[0]?.id).toBe(
      SID,
    );
    expect(status()).toBe("error");
  });
});

describe("没能开跑、什么都没保存的一轮", () => {
  it("Given 空闲的会话 When 别处发起的一轮没能开跑 Then 状态为出错，转录没有多出行；之后的列表与会话快照（仍是空闲）不会把它抹掉", async () => {
    db.rows = [row(1, "user", "早先"), row(2, "assistant", "回答")];
    await mount(<View key="v" sessionId={SID} />);

    act(() => announceRefusal());
    await flush();
    expect(status()).toBe("error");

    await act(async () => {
      await useChatAgentsStore.getState().reload();
      await useSessionIndexStore.getState().loadFirstPage(recentScope());
      await view.current!.reload();
    });

    expect(status()).toBe("error");
    expect(rowsOf()).toEqual(["user#1:早先", "assistant#2:回答"]);
  });

  it("Given 会话正在跑另一轮 When 迟到的没能开跑的通知才到 Then 会话仍在跑", async () => {
    await mount(<View key="v" sessionId={SID} />);
    const turn = backendTurn(10, "跑一下");
    act(() => {
      turn.save();
      turn.started();
    });
    await flush();

    act(() => announceRefusal());
    expect(unsavedTurn()).toBeNull(); // 列表重取回来之前就没有，不是被它抹掉的
    await flush();

    expect(status()).toBe("running");
  });

  it("Given 会话在等用户处理（计划待定） When 别处发起的一轮没能开跑 Then 记下失败，但不盖掉等待", async () => {
    db.status = "waiting";
    await mount(<View key="v" sessionId={SID} />);

    act(() => announceRefusal());
    await flush();

    expect(status()).toBe("waiting");
    expect(unsavedTurn()?.text).toBe("没存下来的话");
  });

  it("Given 没能开跑的一轮还显示着 When 新的一轮正常跑完 Then 会话是空闲，之后的快照也是", async () => {
    await mount(<View key="v" sessionId={SID} />);
    act(() => announceRefusal());
    await flush();
    const turn = backendTurn(10, "再来");
    act(() => {
      turn.save();
      turn.started();
    });
    await flush();
    expect(status()).toBe("running");
    expect(unsavedTurn()).toBeNull();

    act(() => {
      turn.settle("idle");
      turn.announce("done");
    });
    await flush();
    await act(() => view.current!.reload());

    expect(status()).toBe("idle");
  });

  it("Given 没有视图的会话上新的一轮只看得到终态 Then 那条未保存的失败同样作废", async () => {
    await mount();
    act(() => announceRefusal());
    expect(status()).toBe("error");

    act(() => backendTurn(10, "再来").announce("done"));
    await flush();
    await act(() => useChatAgentsStore.getState().reload());

    expect(status()).toBe("idle");
  });
});
