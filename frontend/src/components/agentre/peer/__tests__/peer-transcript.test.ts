import {
  EventAskUserQuestion,
  EventCompactBoundary,
  EventContextWindowUpdated,
  EventExecApprovalRequested,
  EventExecApprovalResolved,
  EventOutputActivity,
  EventPlanUpdated,
  EventPermissionModeChanged,
  EventRetry,
  EventRuntimeStatus,
  EventSteerConsumed,
  EventSubagentDone,
  EventSubagentModel,
  EventSubagentProgress,
  EventSubagentStarted,
  EventTextDelta,
  EventToolPermissionRequest,
  EventUnrecognizedBlock,
  EventUsage,
  type EventKind,
} from "@agentre-hub/agentre-wire";
import { describe, it, expect } from "vitest";
import {
  createPeerTranscript,
  reducePeerEvent,
  reducePeerPullPage,
  type PeerEventFrame,
} from "../peer-transcript";

// conv 是这些用例里那条对话的身份（uuid 字符串）。
const conv = (n: number) =>
  `0198f4c1-a000-7c0d-8b21-${String(n).padStart(12, "0")}`;

const frame = (
  seq: number,
  kind: EventKind,
  extra: Record<string, unknown> = {},
) =>
  ({
    fingerprint: "sha256:peer-desktop",
    conversationId: conv(7),
    seq,
    event: { kind, ...extra },
  }) satisfies PeerEventFrame;

describe("peer-transcript", () => {
  it("user_message opens a user row with source identity (R21)", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(
      s,
      frame(1, "user_message", {
        text: "帮我看看",
        sourceDevice: "sha256:browser",
        sourceDeviceName: "Chrome",
      }),
    );
    expect(s.messages).toHaveLength(1);
    const m = s.messages[0];
    expect(m.role).toBe("user");
    expect(m.blocks[0]).toMatchObject({ type: "text", text: "帮我看看" });
    expect(m.sourceDeviceName).toBe("Chrome");
  });

  it("text_delta accumulates into the current assistant message", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(s, frame(1, "user_message", { text: "hi" }));
    s = reducePeerEvent(s, frame(2, "text_delta", { text: "Hello" }));
    s = reducePeerEvent(s, frame(3, "text_delta", { text: " world" }));
    expect(s.messages).toHaveLength(2);
    expect(s.messages[1].role).toBe("assistant");
    expect(s.messages[1].blocks[0]).toMatchObject({
      type: "text",
      text: "Hello world",
    });
    expect(s.cursor).toBe(3);
  });

  it("done closes the assistant turn; the next assistant event opens a new row", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(s, frame(1, "user_message", { text: "hi" }));
    s = reducePeerEvent(s, frame(2, "text_delta", { text: "one" }));
    s = reducePeerEvent(s, frame(3, "done"));
    s = reducePeerEvent(s, frame(4, "user_message", { text: "again" }));
    s = reducePeerEvent(s, frame(5, "text_delta", { text: "two" }));
    expect(s.messages).toHaveLength(4);
    expect(s.messages[3].role).toBe("assistant");
    expect(s.messages[3].blocks[0]).toMatchObject({
      type: "text",
      text: "two",
    });
  });

  it("tool_use_start + tool_result pair into one assistant row", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(
      s,
      frame(1, "tool_use_start", { id: "t1", name: "Read" }),
    );
    s = reducePeerEvent(
      s,
      frame(2, "tool_result", { toolCallId: "t1", content: "file content" }),
    );
    expect(s.messages).toHaveLength(1);
    const m = s.messages[0];
    expect(m.blocks[0]).toMatchObject({
      type: "tool_use",
      toolUseId: "t1",
      toolName: "Read",
    });
    expect(m.blocks[1]).toMatchObject({
      type: "tool_result",
      toolUseId: "t1",
      text: "file content",
    });
  });

  it("ask_user_question lights the waiting flag; answered marks the card and clears it", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(
      s,
      frame(1, "ask_user_question", {
        requestId: "req-1",
        questions: [
          { id: "q1", question: "继续?", header: "确认", options: [] },
        ],
      }),
    );
    expect(s.messages[0].blocks[0].askUserQuestion).toMatchObject({
      requestId: "req-1",
    });
    expect(s.waitingForInput).toBe(true);
    s = reducePeerEvent(
      s,
      frame(2, "ask_user_question_answered", {
        requestId: "req-1",
        skipped: false,
      }),
    );
    expect(s.messages[0].blocks[0].askUserQuestion).toMatchObject({
      answered: true,
    });
    expect(s.waitingForInput).toBe(false);
  });

  it("tool_permission_request stays in the transcript; resolved marks that card", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(
      s,
      frame(1, "tool_permission_request", {
        requestId: "p-1",
        toolName: "Bash",
        toolCallId: "t1",
      }),
    );
    expect(s.messages[0].blocks[0].toolPermission).toMatchObject({
      requestId: "p-1",
      toolName: "Bash",
    });
    s = reducePeerEvent(
      s,
      frame(2, "tool_permission_resolved", { requestId: "p-1", allowed: true }),
    );
    expect(s.messages[0].blocks[0].toolPermission).toMatchObject({
      resolved: true,
      allowed: true,
    });
  });

  it("unknown kinds fall back to a notice block instead of being dropped (R8)", () => {
    let s = createPeerTranscript();
    // 真·词表外:比本仓新的对端发来的判别值。从前这里用的是 subagent_started ——
    // 那是词表**内**的 kind,只是当时没写 case,于是这条用例其实在给「遥测帧被
    // JSON 铺进正文」背书。现在遥测有自己的归宿,R8 得拿真的未知值来钉。
    //
    // 块类型从自造的 `raw` 换成共享包的 `notice`,是这次改用共享归约器的直接后果,
    // 而且是**修好一个 bug**:`raw` 不在包的行模型里,它走 default 分支渲染成一行
    // `(debug) unimplemented block type: raw`,压根不读载荷 —— 「不识别的如实呈现」
    // 从前只做到了归约器,渲染层把它藏了。`notice` 原样把 text 画出来。
    s = reducePeerEvent(
      s,
      frame(1, "future_kind_from_a_newer_peer" as EventKind),
    );
    const last = s.messages.at(-1)!;
    expect(last.blocks[0]).toMatchObject({ type: "notice" });
    // 「如实」是 R8 的另一半:落成空块也算丢了内容。
    expect((last.blocks[0] as { text: string }).text).toContain(
      "future_kind_from_a_newer_peer",
    );
  });

  it("reducePeerPullPage overlays the durable seq onto each frame", () => {
    let s = createPeerTranscript();
    s = reducePeerPullPage(s, [
      {
        seq: 1,
        params: {
          conversationId: conv(7),
          event: { kind: "user_message", text: "历史第一句" },
        },
      },
      {
        seq: 2,
        params: {
          conversationId: conv(7),
          event: { kind: "text_delta", text: "回复" },
        },
      },
    ]);
    expect(s.messages).toHaveLength(2);
    expect(s.messages[0]).toMatchObject({ role: "user", seq: 1 });
    expect(s.messages[1]).toMatchObject({ role: "assistant", seq: 2 });
    expect(s.cursor).toBe(2);
  });
});

// Given 一轮里夹着遥测帧（usage 每次 API call 一条、上下文窗口、运行状态）；
// When 归约；Then 它们不进正文 —— 一条都不该变成 raw 块铺在回答里。
//
// 从前这里全部落 default 分支 JSON.stringify 成 raw：28 个 kind 里有 16 个没写
// case，Peer Tab 的远端转录因此被遥测刷满。服务端那份归约器早就把这一档划成
// 「记而不显」，桌面端这一份没跟上。
describe("peer-transcript 遥测帧", () => {
  const noise: EventKind[] = [
    EventUsage,
    EventContextWindowUpdated,
    EventRuntimeStatus,
    EventPermissionModeChanged,
    EventOutputActivity,
    EventSteerConsumed,
    EventRetry,
    EventSubagentStarted,
    EventSubagentProgress,
    EventSubagentDone,
    EventSubagentModel,
  ];

  it("遥测帧一条都不进正文", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(s, frame(1, EventTextDelta, { text: "我看一下。" }));
    noise.forEach((kind, i) => {
      s = reducePeerEvent(
        s,
        frame(i + 2, kind, { usage: { promptTokens: 1 } }),
      );
    });
    s = reducePeerEvent(s, frame(99, EventTextDelta, { text: "看完了。" }));

    expect(s.messages).toHaveLength(1);
    expect(s.messages[0].blocks).toEqual([
      { type: "text", text: "我看一下。看完了。" },
    ]);
  });

  // Given 对端送来一条它自己也读不懂的转录块；When 归约；Then 仍如实落 raw（R8）
  // —— 「不进正文」说的是遥测，不是「凡是没写 case 的都吞掉」。
  it("认不出的块仍如实呈现", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(
      s,
      frame(1, EventUnrecognizedBlock, {
        blockType: "future_block",
        data: { keep: true },
      }),
    );

    expect(s.messages).toHaveLength(1);
    // 同上:落点从自造的 `raw` 换成包认得的 `notice`,载荷这才真的画得出来。
    expect(s.messages[0].blocks[0]).toMatchObject({ type: "notice" });
    expect((s.messages[0].blocks[0] as { text: string }).text).toContain(
      "future_block",
    );
    expect(s.messages[0].blocks[0].raw).toMatchObject({
      blockType: "future_block",
      data: { keep: true },
    });
  });
});

// Given 从前一律落 raw(渲染成一行 debug 文字、载荷不可见)的那几种块;When 改用共享
// 归约器;Then Peer Tab 开始产出包认得的块类型。这是本次改动的可观察结果。
//
// 「包认得」不等于每一种都画一张卡:不带 canonical.actions 的 plan 块按 transcript-rows
// 的既有规则只喂 TaskProgressBar、不进转录行(与 agentre-server 同一行为)。真的渲染出来
// 那一段由 peer-panel.test.tsx 钉(compact 分隔线 + notice 载荷)。
describe("peer-transcript 改用共享归约器后新出现的块", () => {
  const landings: [EventKind, Record<string, unknown>, string][] = [
    [
      EventPlanUpdated,
      { text: "先读路由表", steps: [{ step: "读", status: "pending" }] },
      "plan",
    ],
    [
      EventCompactBoundary,
      { preTokens: 120000, trigger: "auto", at: 3 },
      "compact_boundary",
    ],
    [
      EventExecApprovalRequested,
      { id: "e1", commandText: "ls -al" },
      "exec_approval",
    ],
  ];

  it.each(landings)("%s 落成 %s 块", (kind, payload, blockType) => {
    let s = createPeerTranscript();
    s = reducePeerEvent(s, frame(1, kind, payload));

    expect(s.messages).toHaveLength(1);
    expect(s.messages[0].blocks.map((b) => b.type)).toEqual([blockType]);
  });

  it("exec 审批的决议回填原卡,不新增一个块", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(
      s,
      frame(1, EventExecApprovalRequested, { id: "e1", commandText: "ls" }),
    );
    s = reducePeerEvent(
      s,
      frame(2, EventExecApprovalResolved, {
        id: "e1",
        status: "resolved",
        decision: "allow-once",
      }),
    );

    expect(s.messages[0].blocks).toHaveLength(1);
    expect(s.messages[0].blocks[0].execApproval).toMatchObject({
      id: "e1",
      status: "resolved",
      decision: "allow-once",
    });
  });

  it("error 落消息级 errorText,不再往正文里塞一个块", () => {
    // 从前这里追加一个 raw 块 + errorText 两处各记一遍。包在末行渲染 ErrorCard。
    let s = createPeerTranscript();
    s = reducePeerEvent(s, frame(1, EventTextDelta, { text: "好的。" }));
    s = reducePeerEvent(s, frame(2, "error", { message: "connection reset" }));

    expect(s.messages[0].errorText).toBe("connection reset");
    expect(s.messages[0].blocks.map((b) => b.type)).toEqual(["text"]);
  });
});

// Given 对端要我批一次工具 / 回答一个问题;When 归约;Then 那张卡**留在转录里**。
// 「答错人」由 Peer Panel 自己那份动作端口兜住(peer-ports.ts:答复走 peer 绑定,
// 按对话身份寻址),不靠把卡摘出转录。
// 提问卡 / 授权卡留在转录里,由共享包的那两张卡渲染(与本机对话同一张)。它们带着
// canonical —— 没有它 CanonicalToolRouter 会回落成普通工具卡,动作端口永远调不到。
describe("peer-transcript 交互卡留在转录里", () => {
  it("提问卡是转录里的一块,带 canonical", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(
      s,
      frame(1, EventAskUserQuestion, {
        requestId: "q1",
        questions: [{ question: "继续?", header: "确认", options: [] }],
      }),
    );

    expect(s.messages).toHaveLength(1);
    expect(s.messages[0].blocks.map((b) => b.type)).toEqual([
      "ask_user_question",
    ]);
    expect(s.messages[0].blocks[0].canonical).toMatchObject({
      kind: "user.ask",
    });
  });

  it("授权卡排在同一轮正文之后,带着工具输入", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(s, frame(1, EventTextDelta, { text: "我跑一下。" }));
    s = reducePeerEvent(
      s,
      frame(2, EventToolPermissionRequest, {
        requestId: "p1",
        toolName: "Bash",
        input: { command: "ls" },
      }),
    );

    expect(s.messages).toHaveLength(1);
    expect(s.messages[0].blocks.map((b) => b.type)).toEqual([
      "text",
      "tool_permission_request",
    ]);
    expect(s.messages[0].blocks[1].toolPermission).toMatchObject({
      requestId: "p1",
      toolName: "Bash",
      toolInput: { command: "ls" },
    });
  });
});

/**
 * 一轮的 meta（模型 · 耗时 · 首字 · 速率）。
 *
 * Peer Tab 的转录与 agentre-server 的控制台走同一个共享投影器，所以这一侧一行
 * 归约代码都不用写 —— 缺的一直是**数据**：对端桌面端从前发的是一个空的 `Done{}`，
 * 而那四个数就在它刚落库的那条 assistant 消息上（`chat_svc` 的 `publishPeerTurnDone`
 * 与历史回放用的 `transcript.ProjectMessages` 现在都填）。这条用例守的是「送到了就画得出来」。
 */
describe("peer-transcript 的一轮 meta", () => {
  it("done 带着本轮统计时落到这一轮的助手消息上", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(s, frame(1, "user_message", { text: "hi" }));
    s = reducePeerEvent(s, frame(2, "text_delta", { text: "好的" }));
    s = reducePeerEvent(
      s,
      frame(3, "done", {
        model: "claude-sonnet-4-6",
        durationMs: 9640,
        firstTokenMs: 8010,
        tokensPerSec: 14.2,
      }),
    );

    const assistant = s.messages[1];
    expect(assistant.model).toBe("claude-sonnet-4-6");
    expect(assistant.durationMs).toBe(9640);
    expect(assistant.firstTokenMs).toBe(8010);
    expect(assistant.tokensPerSec).toBeCloseTo(14.2);
  });

  /** runtime 自己 emit 的 Done 四格全空；空的不该把已经填好的抹掉。 */
  it("空 done 不覆盖已经填好的统计", () => {
    let s = createPeerTranscript();
    s = reducePeerEvent(s, frame(1, "text_delta", { text: "好的" }));
    s = reducePeerEvent(s, frame(2, "done", { durationMs: 9640 }));
    s = reducePeerEvent(s, frame(3, "done", { durationMs: 0 }));

    expect(s.messages[0].durationMs).toBe(9640);
  });
});

// 对端把同一段内容发两次:先是逐片段的预览帧,落库之后再来一份持久帧。
describe("peer-transcript:预览帧", () => {
  const preview = (kind: EventKind, extra: Record<string, unknown> = {}) =>
    ({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      seq: 0,
      preview: true,
      event: { kind, ...extra },
    }) satisfies PeerEventFrame;
  const reduce = (frames: PeerEventFrame[], from = createPeerTranscript()) =>
    frames.reduce(reducePeerEvent, from);
  const texts = (s: ReturnType<typeof createPeerTranscript>) =>
    s.messages.map((m) => [m.role, m.blocks.map((b) => b.text ?? b.type)]);

  it("Given 一轮的预览帧与随后的持久帧, When 都到了, Then 每段正文、每条用户消息只出现一次", () => {
    const s = reduce([
      preview("user_message", { text: "hi" }),
      frame(1, "user_message", { text: "hi" }),
      preview("text_delta", { text: "Hel" }),
      preview("text_delta", { text: "lo" }),
      frame(2, "text_delta", { text: "Hello" }),
      preview("steer_consumed", { queuedIds: ["q-1"] }),
      frame(3, "done"),
      frame(4, "user_message", { text: "also this" }),
      preview("text_delta", { text: "Sure" }),
      frame(5, "text_delta", { text: "Sure" }),
      frame(6, "done"),
    ]);
    expect(texts(s)).toEqual([
      ["user", ["hi"]],
      ["assistant", ["Hello"]],
      ["user", ["also this"]],
      ["assistant", ["Sure"]],
    ]);
  });

  it("Given 持久帧还没到, Then 逐片段的正文先画出来,接在这一轮后面", () => {
    const s = reduce([
      frame(1, "user_message", { text: "hi" }),
      frame(2, "tool_use_start", { id: "t1", name: "Read" }),
      frame(3, "tool_result", { toolCallId: "t1", content: "ok" }),
      preview("text_delta", { text: "Hel" }),
      preview("text_delta", { text: "lo" }),
    ]);
    expect(s.messages).toHaveLength(2);
    expect(s.messages[1].blocks.map((b) => b.type)).toEqual([
      "tool_use",
      "tool_result",
      "text",
    ]);
    expect(s.messages[1].blocks[2].text).toBe("Hello");
  });

  it("Given 预览流里正在跑的工具与等着我的卡, Then 立刻画出来,持久帧到了也只有一张", () => {
    let s = reduce([
      frame(1, "user_message", { text: "hi" }),
      preview("tool_use_start", { id: "t1", name: "Bash" }),
      preview("tool_permission_request", {
        requestId: "p-1",
        toolName: "Bash",
        input: { command: "ls" },
      }),
    ]);
    const cards = () =>
      s.messages
        .flatMap((m) => m.blocks)
        .filter((b) => b.canonical?.kind === "tool.permission");
    expect(s.waitingForInput).toBe(true);
    expect(cards()).toHaveLength(1);

    s = reduce(
      [
        frame(2, "tool_use_start", { id: "t1", name: "Bash" }),
        frame(3, "tool_permission_request", {
          requestId: "p-1",
          toolName: "Bash",
          input: { command: "ls" },
        }),
        // 预览与持久帧是两路,预览晚到时原卡已经在了。
        preview("tool_use_start", { id: "t1", name: "Bash" }),
        preview("tool_permission_request", {
          requestId: "p-1",
          toolName: "Bash",
          input: { command: "ls" },
        }),
      ],
      s,
    );
    expect(cards()).toHaveLength(1);
    expect(
      s.messages
        .flatMap((m) => m.blocks)
        .filter((b) => b.type === "tool_use" && b.toolUseId === "t1"),
    ).toHaveLength(1);
  });

  it("Given 前面已经有几条消息, When 预览逐段到达又被持久帧换掉, Then 没被改到的消息保持同一个引用", () => {
    let s = reduce([
      frame(1, "user_message", { text: "one" }),
      frame(2, "text_delta", { text: "first" }),
      frame(3, "done"),
      frame(4, "user_message", { text: "two" }),
    ]);
    const before = s.messages.slice(0, 3);
    const same = () =>
      expect(before.map((m, i) => s.messages[i] === m)).toEqual([
        true,
        true,
        true,
      ]);
    s = reduce([preview("text_delta", { text: "se" })], s);
    same();
    s = reduce([preview("text_delta", { text: "cond" })], s);
    same();
    s = reduce([frame(5, "text_delta", { text: "second" })], s);
    same();
    expect(s.messages[3].blocks[0].text).toBe("second");
  });
});
