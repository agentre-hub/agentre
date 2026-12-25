import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";

vi.mock("../../../../../wailsjs/go/app/App", () => ({
  PeerAttach: vi.fn(),
  PeerPull: vi.fn(),
  PeerSteer: vi.fn(),
  PeerChangeSteerMode: vi.fn(),
  PeerClaimQueued: vi.fn(),
  PeerMessageQueue: vi.fn().mockResolvedValue(null),
  PeerCapabilities: vi.fn(),
  PeerRun: vi.fn(),
  PeerSubmitAnswer: vi.fn(),
  PeerSubmitToolPermission: vi.fn(),
  PeerDetach: vi.fn().mockResolvedValue(undefined),
  // 转录里的文件链接「系统打开」走桌面端那份端口。
  OpenPath: vi.fn(),
  RemoteDeviceFingerprint: vi.fn().mockResolvedValue("sha256:me"),
  // 输入框的 @ 菜单要一份设备清单(device-list-store)。
  RemoteDeviceList: vi.fn().mockResolvedValue([]),
  ServerListDevices: vi.fn().mockRejectedValue(new Error("not logged in")),
}));

const sonnerMocks = vi.hoisted(() => ({ toastError: vi.fn() }));
vi.mock("sonner", async (importOriginal) => {
  const actual = await importOriginal<typeof import("sonner")>();
  return {
    ...actual,
    toast: Object.assign(actual.toast, { error: sonnerMocks.toastError }),
  };
});

vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn(() => vi.fn()),
  EventsOff: vi.fn(),
  OnFileDrop: vi.fn(),
  OnFileDropOff: vi.fn(),
}));

import {
  OpenPath,
  PeerAttach,
  PeerClaimQueued,
  PeerCapabilities,
  PeerChangeSteerMode,
  PeerPull,
  PeerRun,
  PeerSteer,
  PeerSubmitAnswer,
  PeerSubmitToolPermission,
  PeerDetach,
} from "../../../../../wailsjs/go/app/App";
import { PeerPanel } from "../peer-panel";
import {
  peerKeyOf,
  usePeerSessionsStore,
} from "../../../../stores/peer-session-store";
import { queueEntry, showQueue } from "@/__tests__/helpers/message-queue";
import {
  queuedIdsOf,
  useMessageQueueStore,
} from "@/stores/message-queue-store";
import { toCapabilities } from "../../capability/types";
import {
  createPeerTranscript,
  reducePeerEvent,
  type PeerTranscriptState,
} from "../peer-transcript";

// conv 是这些用例里那条对话的身份（uuid 字符串）——Peer Tab 按它寻址。
const conv = (n: number) =>
  `0198f4c1-a000-7c0d-8b21-${String(n).padStart(12, "0")}`;

const mockPerm = PeerSubmitToolPermission as unknown as ReturnType<
  typeof vi.fn
>;
const mockAnswer = PeerSubmitAnswer as unknown as ReturnType<typeof vi.fn>;
const mockAttach = PeerAttach as unknown as ReturnType<typeof vi.fn>;
const mockPull = PeerPull as unknown as ReturnType<typeof vi.fn>;
const mockDetach = PeerDetach as unknown as ReturnType<typeof vi.fn>;
const mockRun = PeerRun as unknown as ReturnType<typeof vi.fn>;
const mockSteer = PeerSteer as unknown as ReturnType<typeof vi.fn>;
const mockChange = PeerChangeSteerMode as unknown as ReturnType<typeof vi.fn>;
const mockClaim = PeerClaimQueued as unknown as ReturnType<typeof vi.fn>;

// 对端那条会话跑在 Claude 上时答的能力。
const claude = {
  capabilities: ["image_input", "steer", "cancel_steer"],
  delivery: {
    modes: ["insert", "after_turn", "now"],
    nowKeepsCommands: true,
    withdrawInserted: true,
    receipts: true,
    imagesMidTurn: true,
  },
};

// readySession 造一条「已接入」的 Peer Tab 会话,lifecycleState 由用例点名 ——
// 它正是「这条会话此刻在不在跑」,也正是发送走 run 还是 steer 的判据。
function readySession(
  lifecycleState: string,
  transcript: PeerTranscriptState = createPeerTranscript(),
) {
  const key = peerKeyOf("sha256:peer-desktop", conv(7));
  usePeerSessionsStore.setState({
    sessions: {
      [key]: {
        key,
        fingerprint: "sha256:peer-desktop",
        conversationId: conv(7),
        title: "t",
        deviceName: "MacBook Pro",
        status: "ready",
        lifecycleState,
        backendType: "claudecode",
        caps: toCapabilities(claude, null),
        highWater: 0,
        sending: false,
        transcript,
      },
    },
  });
  return key;
}

// 转录一律由**真的帧**归约出来 —— 面板画什么取决于归约器给的块,手写一份块等于
// 绕开被测的那条路。
function transcriptOf(
  events: Array<{ kind: string } & Record<string, unknown>>,
): PeerTranscriptState {
  let transcript = createPeerTranscript();
  events.forEach((event, i) => {
    transcript = reducePeerEvent(transcript, {
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      seq: i + 1,
      event,
    } as never);
  });
  return transcript;
}

const withAsk = () =>
  transcriptOf([
    { kind: "text_delta", text: "need a decision" },
    {
      kind: "ask_user_question",
      requestId: "q-1",
      questions: [
        {
          question: "Which database?",
          header: "DB",
          options: [
            { label: "MySQL", description: "the one prod runs" },
            { label: "Postgres", description: "the other one" },
          ],
        },
      ],
    },
  ]);

const withPermission = () =>
  transcriptOf([
    { kind: "text_delta", text: "let me look" },
    {
      kind: "tool_permission_request",
      requestId: "p-1",
      toolName: "Bash",
      input: { command: "ls -la /srv" },
    },
  ]);

const withReply = () =>
  transcriptOf([{ kind: "text_delta", text: "done with the task" }]);

// MemoryRouter:面板把共享卡的动作端口改接到对端,其余端口沿用桌面端那一份 ——
// 而那一份里「点 @提及去哪」要 navigate。
function renderPanel() {
  return render(
    <MemoryRouter>
      <PeerPanel
        fingerprint="sha256:peer-desktop"
        conversationId={conv(7)}
        title="t"
        deviceName="MacBook Pro"
        active
        onClose={() => {}}
      />
    </MemoryRouter>,
  );
}

// send 走生产路径:在输入框里打字,再按发送键。
//
// 打完字要等发送键**真的可按**再按:ProseMirror 的 view 在 effect 里挂,草稿空不空
// 又是 React 侧的状态(空草稿时发送键 disabled)。机器忙的时候这两跳都会落在 type
// 之后 —— 按在一颗还禁用着的键上什么也不会发生,用例会以「没调到绑定」的面目失败,
// 而缺陷根本不在被测代码里。
//
// delay: null 关掉逐键之间的排队:整条转录 + 输入框渲染一次本来就不便宜,并发跑
// 时逐键 await 能把一个用例拖过默认超时(拖过之后它还没打完的键会溅到下一个用例上)。
async function send(text: string) {
  const editor = await screen.findByRole("textbox");
  await userEvent.click(editor);
  await userEvent.type(editor, text, { delay: null });
  const sendButton = screen.getByRole("button", { name: "Send" });
  await waitFor(() => expect(sendButton).toBeEnabled(), { timeout: 5000 });
  await userEvent.click(sendButton);
}

// 这几条要渲染整块面板再走一遍输入框,忙机器上默认 5s 不够 —— 超时会以「没调到
// 绑定」的面目出现,和真缺陷长得一模一样。
const SEND_CASE_TIMEOUT = 20000;

beforeEach(() => {
  vi.clearAllMocks();
  (PeerCapabilities as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
    claude,
  );
  usePeerSessionsStore.setState({ sessions: {} });
  useMessageQueueStore.getState().__reset();
});

describe("PeerPanel", () => {
  it("attaches on mount and detaches on unmount (close-detaches only)", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
      lifecycleState: "idle",
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
      oldestSeq: 0,
    });
    const { unmount } = renderPanel();
    await waitFor(() => {
      expect(PeerAttach).toHaveBeenCalledWith(
        expect.objectContaining({
          fingerprint: "sha256:peer-desktop",
          conversationId: conv(7),
        }),
      );
    });
    unmount();
    expect(mockDetach).toHaveBeenCalledWith("sha256:peer-desktop", conv(7));
  });

  // ── 未决提问 / 授权:与本机对话同一张卡,提交的是用户真实的选择 ─────────────
  //
  // 此前面板自绘一条决策条:「回答」提交的是 skipped:true + 空答案,选项根本不可见;
  // 授权条不显示工具输入,也没有「本会话始终允许」。

  it("Given 对端有未决提问, When 选了选项再提交, Then 提交的是用户选的答案", async () => {
    mockAnswer.mockResolvedValue({ alreadyHandled: false });
    readySession("running", withAsk());
    renderPanel();

    expect(await screen.findByTestId("user-ask-card")).toBeTruthy();
    // 题目与全部选项可见。
    expect(screen.getByText("Which database?")).toBeTruthy();
    expect(screen.getByText("MySQL")).toBeTruthy();
    await userEvent.click(screen.getByText("Postgres"));
    await userEvent.click(screen.getByRole("button", { name: "Submit Reply" }));

    await waitFor(() => expect(mockAnswer).toHaveBeenCalledTimes(1));
    const sent = mockAnswer.mock.calls[0][0];
    expect(sent).toMatchObject({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      requestId: "q-1",
    });
    expect(sent.skipped).toBeFalsy();
    expect(sent.answers).toEqual([
      expect.objectContaining({ questionIndex: 0, labels: ["Postgres"] }),
    ]);
  });

  it("Given 对端有未决提问, When 点「跳过」, Then 提交 skipped 而不带答案", async () => {
    mockAnswer.mockResolvedValue({ alreadyHandled: false });
    readySession("running", withAsk());
    renderPanel();

    await userEvent.click(await screen.findByRole("button", { name: "Skip" }));

    await waitFor(() => expect(mockAnswer).toHaveBeenCalledTimes(1));
    expect(mockAnswer.mock.calls[0][0]).toMatchObject({
      requestId: "q-1",
      skipped: true,
      answers: [],
    });
  });

  it("Given 提交答复被对端拒绝, Then 卡不锁、选择还在, 提示条说本地化事实句且原话只在折叠详情里, 可关闭", async () => {
    mockAnswer.mockRejectedValue(new Error("relay: upstream timed out"));
    readySession("running", withAsk());
    renderPanel();

    await userEvent.click(await screen.findByText("Postgres"));
    await userEvent.click(screen.getByRole("button", { name: "Submit Reply" }));

    const notice = await screen.findByTestId("peer-notice");
    expect(notice.textContent).toContain("didn't reach");
    expect(notice.getAttribute("data-kind")).toBe("error");
    // 原话是证据:只在默认折叠的详情里。
    const raw = within(notice).getByText("relay: upstream timed out");
    expect(raw.closest("details")).not.toBeNull();
    expect(raw.closest("details")!.hasAttribute("open")).toBe(false);
    // 卡没被锁死:还能再提交一次。
    const submit = screen.getByRole("button", { name: "Submit Reply" });
    expect(submit).toBeEnabled();
    await userEvent.click(submit);
    await waitFor(() => expect(mockAnswer).toHaveBeenCalledTimes(2));

    await userEvent.click(
      within(screen.getByTestId("peer-notice")).getByRole("button", {
        name: "Close",
      }),
    );
    expect(screen.queryByTestId("peer-notice")).toBeNull();
  });

  it("Given 对端说那条提问已经不在等了, Then 提示条按「已被处理」说(中性底), 不当成没送到", async () => {
    mockAnswer.mockRejectedValue(
      new Error("claudecode: no waiting request for requestID q-1"),
    );
    readySession("running", withAsk());
    renderPanel();

    await userEvent.click(await screen.findByRole("button", { name: "Skip" }));

    const notice = await screen.findByTestId("peer-notice");
    expect(notice.getAttribute("data-kind")).toBe("info");
    expect(notice.textContent).toContain("already handled");
    expect(notice.textContent).not.toContain("no waiting request");
  });

  it("Given 对端有未决授权, Then 显示工具输入, 「本会话始终允许」提交 alwaysAllowSession", async () => {
    mockPerm.mockResolvedValue({ alreadyHandled: false });
    readySession("running", withPermission());
    renderPanel();

    const card = await screen.findByTestId("tool-permission-card");
    // 工具输入的可读摘要:要运行的那条命令看得见。
    expect(within(card).getAllByText("ls -la /srv").length).toBeGreaterThan(0);
    expect(within(card).getByRole("button", { name: /^Allow/ })).toBeTruthy();
    expect(
      within(card).getByRole("button", { name: /Deny|Reject/ }),
    ).toBeTruthy();
    await userEvent.click(
      within(card).getByRole("button", { name: /Always Allow This Session/ }),
    );

    await waitFor(() => expect(mockPerm).toHaveBeenCalledTimes(1));
    expect(mockPerm.mock.calls[0][0]).toMatchObject({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      requestId: "p-1",
      allow: true,
      alwaysAllowSession: true,
    });
  });

  it("Given 授权已被别处处理, When 提交, Then 提示条用中性底说「已被处理」", async () => {
    mockPerm.mockResolvedValue({ alreadyHandled: true });
    readySession("running", withPermission());
    renderPanel();

    const card = await screen.findByTestId("tool-permission-card");
    await userEvent.click(within(card).getByRole("button", { name: /^Allow/ }));

    expect(mockPerm).toHaveBeenCalledWith(
      expect.objectContaining({
        fingerprint: "sha256:peer-desktop",
        conversationId: conv(7),
        requestId: "p-1",
        allow: true,
      }),
    );
    const notice = await screen.findByTestId("peer-notice");
    expect(notice.textContent).toContain("already handled");
    // 「已被处理」不是待办也不是警告。
    expect(notice.getAttribute("data-kind")).toBe("info");
  });

  it("renders a resolved permission as handled instead of buttons", async () => {
    let transcript = withPermission();
    transcript = reducePeerEvent(transcript, {
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      seq: 3,
      event: {
        kind: "tool_permission_resolved",
        requestId: "p-1",
        allowed: true,
      },
    });
    readySession("idle", transcript);
    renderPanel();

    const card = await screen.findByTestId("tool-permission-card");
    expect(within(card).getByRole("img", { name: "Allowed" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Allow/ })).toBeNull();
  });

  // ── 生成中指示:只在对端那一轮真的在跑时出现 ─────────────────────────────────
  //
  // 此前判据是「已接入且不在等我」—— 对端闲着的时候它恒为真,转录末尾常驻三点。

  it("Given 对端那一轮已经结束, Then 转录末尾没有生成中指示", async () => {
    readySession("idle", withReply());
    renderPanel();

    expect(await screen.findByText("done with the task")).toBeTruthy();
    expect(screen.queryByLabelText("Generating")).toBeNull();
  });

  it("Given 对端那一轮正在跑, Then 转录末尾有生成中指示", async () => {
    readySession("running", withReply());
    renderPanel();

    expect(await screen.findByLabelText("Generating")).toBeTruthy();
  });

  // ── 接入失败页 ─────────────────────────────────────────────────────────────

  it("Given 接入失败, Then 有「重试」重新接入, 原始错误只在折叠详情里", async () => {
    const key = readySession("idle");
    usePeerSessionsStore.setState((state) => ({
      sessions: {
        [key]: {
          ...state.sessions[key],
          status: "error",
          error: "dial tcp 10.0.0.2:7456: connection refused",
        },
      },
    }));
    mockAttach.mockResolvedValue({ latestSeq: 0, lifecycleState: "idle" });
    mockPull.mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
      oldestSeq: 0,
    });
    renderPanel();

    const raw = screen.getByText("dial tcp 10.0.0.2:7456: connection refused");
    expect(raw.closest("details")).not.toBeNull();
    expect(raw.closest("details")!.hasAttribute("open")).toBe(false);
    expect(mockAttach).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Retry" }));

    await waitFor(() => expect(mockAttach).toHaveBeenCalledTimes(1));
    await waitFor(() =>
      expect(usePeerSessionsStore.getState().sessions[key]?.status).toBe(
        "ready",
      ),
    );
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  // Given 归约器现在产出 plan / notice 这些 Peer Tab 从前一律落 raw 的块;When 面板把它们
  // 喂给 ChatTranscript;Then 转录**真的画得出来**。此前那些块渲染成一行
  // `(debug) unimplemented block type: raw`,载荷不可见 —— 光看归约结果看不出这件事,
  // 所以这条断言落在渲染出来的文字上。
  // 对端桌面上的会话,文件在那台机器上:本机打不开时原因就是「在远端」,
  // 不能说成「被移动或删除」。
  it("Given the peer's transcript links a file this machine doesn't have, When it is opened with the system app, Then the toast says it may be on a remote machine", async () => {
    (OpenPath as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      unavailable: "not-found",
    });
    readySession(
      "idle",
      transcriptOf([
        { kind: "text_delta", text: "see [main.go](/srv/app/main.go)" },
      ]),
    );

    renderPanel();
    await userEvent.click(
      await screen.findByRole("link", { name: /main\.go/ }),
    );

    await waitFor(() => expect(sonnerMocks.toastError).toHaveBeenCalled());
    expect(sonnerMocks.toastError).toHaveBeenCalledWith(
      "This file isn't on this machine",
      expect.objectContaining({ description: "It may be on a remote machine" }),
    );
  });

  it("renders the block kinds the peer tab previously downgraded to raw", async () => {
    const key = peerKeyOf("sha256:peer-desktop", conv(7));
    let transcript = createPeerTranscript();
    transcript = reducePeerEvent(transcript, {
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      seq: 1,
      event: { kind: "compact_boundary", preTokens: 120000, trigger: "auto" },
    });
    transcript = reducePeerEvent(transcript, {
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      seq: 2,
      event: { kind: "kind_from_a_newer_peer", detail: "payload-kept" },
    } as never);
    usePeerSessionsStore.setState({
      sessions: {
        [key]: {
          key,
          fingerprint: "sha256:peer-desktop",
          conversationId: conv(7),
          title: "t",
          deviceName: "MacBook Pro",
          status: "ready",
          lifecycleState: "idle",
          backendType: "",
          caps: null,
          highWater: 0,
          sending: false,
          transcript,
        },
      },
    });

    renderPanel();

    // 压缩边界从前是 raw,现在走包的 CompactBoundaryDivider。
    expect(
      await screen.findByLabelText("Context compaction boundary"),
    ).toBeTruthy();
    // 未知帧的载荷要**看得见**,这正是 raw 那条路藏起来的东西。
    expect(screen.getByTestId("transcript-notice").textContent).toContain(
      "payload-kept",
    );
  });

  // ── 发送:空闲会话也要发得出去 ─────────────────────────────────────────────
  //
  // 面板此前无条件只调 steer,而 steer 只能给**正在进行的轮次**插话:对着一条闲着
  // 的会话怎么发都是 `agentruntime: no active turn for session`,界面却只说一句
  // 「发送失败,请重试」—— 重试一百次也不会变。用户不该关心这条会话此刻在不在跑。

  it(
    "会话空闲时发送:在同一条对话上起新一轮(run),不走插话",
    async () => {
      mockRun.mockResolvedValue({ conversationId: conv(7) });
      readySession("idle");
      renderPanel();

      await send("空闲时也要发得出去");

      await waitFor(() => {
        expect(mockRun).toHaveBeenCalledWith(
          expect.objectContaining({
            fingerprint: "sha256:peer-desktop",
            conversationId: conv(7),
            text: "空闲时也要发得出去",
          }),
        );
      });
      expect(mockSteer).not.toHaveBeenCalled();
    },
    SEND_CASE_TIMEOUT,
  );

  it(
    "会话正在跑时发送:文字连图片按引擎默认的方式插进这一轮,进入排队条",
    async () => {
      mockSteer.mockResolvedValue({
        queuedId: "q-1",
        mode: "insert",
        state: "waiting_step",
        cancellable: true,
        canSendNow: true,
      });
      readySession("running");
      const { container } = renderPanel();

      await screen.findByRole("textbox");
      await userEvent.upload(
        container.querySelector<HTMLInputElement>('input[type="file"]')!,
        new File([new Uint8Array([1, 2, 3])], "shot.png", {
          type: "image/png",
        }),
      );
      await send("插一句");

      const bar = await screen.findByRole("region", {
        name: "Queued messages",
      });
      expect(within(bar).getByText("插一句")).toBeTruthy();
      expect(within(bar).getByLabelText("1 image")).toBeTruthy();
      expect(mockSteer).toHaveBeenCalledWith({
        fingerprint: "sha256:peer-desktop",
        conversationId: conv(7),
        queuedId: expect.any(String),
        text: "插一句",
        images: [{ name: "shot.png", dataUrl: expect.any(String) }],
      });
      expect(mockRun).not.toHaveBeenCalled();
    },
    SEND_CASE_TIMEOUT,
  );

  it(
    "发送失败时说出对端给的真实原因,并保留草稿",
    async () => {
      mockRun.mockRejectedValue(
        new Error("relay: Agentre App is not running on the target desktop"),
      );
      readySession("idle");
      renderPanel();

      await send("发不出去");

      const notice = await screen.findByTestId("peer-notice");
      expect(notice.textContent).toContain(
        "Agentre is not running on that computer",
      );
      // 「请重试」是句废话:这条失败重试多少次都一样。
      expect(notice.textContent).not.toContain("please retry");
      // 草稿不能跟着丢。
      expect(screen.getByRole("textbox")).toHaveTextContent("发不出去");
    },
    SEND_CASE_TIMEOUT,
  );

  it(
    "对端说不出原因时,界面照样给出一句事实,而不是「请重试」",
    async () => {
      mockRun.mockRejectedValue(new Error(""));
      readySession("idle");
      renderPanel();

      await send("发不出去");

      const notice = await screen.findByTestId("peer-notice");
      expect(notice.textContent).not.toContain("please retry");
      expect(notice.textContent!.trim().length).toBeGreaterThan(0);
    },
    SEND_CASE_TIMEOUT,
  );

  it(
    "Given 发出去时那一轮刚好正常结束, Then 照常起新一轮,排队条不留它",
    async () => {
      mockSteer.mockRejectedValue(
        new Error("No in-flight conversation to enqueue into"),
      );
      mockRun.mockResolvedValue({ conversationId: conv(7) });
      readySession("running");
      renderPanel();

      await send("插一句");

      await waitFor(() =>
        expect(mockRun).toHaveBeenCalledWith(
          expect.objectContaining({ text: "插一句" }),
        ),
      );
      expect(
        screen.queryByRole("region", { name: "Queued messages" }),
      ).toBeNull();
      expect(screen.queryByTestId("peer-notice")).toBeNull();
    },
    SEND_CASE_TIMEOUT,
  );

  it(
    "Given 插话被对端拒绝, Then 说出原因,文字接在输入框里",
    async () => {
      mockSteer.mockRejectedValue(
        new Error("relay: Agentre App is not running on the target desktop"),
      );
      readySession("running");
      renderPanel();

      await send("插一句");

      expect((await screen.findByTestId("peer-notice")).textContent).toContain(
        "Agentre is not running on that computer",
      );
      expect(screen.getByRole("textbox")).toHaveTextContent("插一句");
      expect(
        screen.queryByRole("region", { name: "Queued messages" }),
      ).toBeNull();
    },
    SEND_CASE_TIMEOUT,
  );

  it(
    "Given 插话的应答丢了(20502), Then 不放回输入框、不另起一轮,也不露出错误码",
    async () => {
      mockSteer.mockRejectedValue(
        new Error("agentre-code:20502 websocket closed"),
      );
      readySession("running");
      renderPanel();

      await send("插一句");

      await waitFor(() => expect(mockSteer).toHaveBeenCalledTimes(1));
      const bar = await screen.findByRole("region", {
        name: "Queued messages",
      });
      expect(within(bar).getByText("插一句")).toBeTruthy();
      expect(screen.getByRole("textbox")).toHaveTextContent(/^$/);
      expect(mockRun).not.toHaveBeenCalled();
      expect(screen.queryByTestId("peer-notice")).toBeNull();
      expect(document.body).not.toHaveTextContent("agentre-code");
    },
    SEND_CASE_TIMEOUT,
  );

  it("Given 对端的引擎不收图片, Then 输入框没有添加图片的入口", async () => {
    const key = readySession("running");
    usePeerSessionsStore.setState((state) => ({
      sessions: {
        [key]: {
          ...state.sessions[key],
          caps: toCapabilities({ ...claude, capabilities: ["steer"] }, null),
        },
      },
    }));
    const { container } = renderPanel();
    await screen.findByRole("textbox");
    expect(container.querySelector('input[type="file"]')).toBeNull();
  });

  // ── 排队条:与本机会话同一套动作 ───────────────────────────────────────────

  describe("排队条", () => {
    const address = {
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
    };
    const queueUp = (...texts: string[]) => {
      const key = readySession("running");
      showQueue(key, {
        queued: texts.map((text, i) => queueEntry(`q-${i + 1}`, { text })),
      });
      return key;
    };
    const claimed = (id: string, text: string) => ({
      messages: [{ id, text, images: [] }],
    });
    const button = (name: string | RegExp) =>
      screen.findByRole("button", { name });

    it("Given 执行端那台设备上打的字, Then 标出来自它;本机发的不标", async () => {
      const key = readySession("running");
      showQueue(key, {
        queued: [
          queueEntry("q-1", { text: "from that desk" }),
          queueEntry("q-2", {
            text: "from here",
            source: { device: "sha256:me", name: "Me" },
          }),
        ],
      });
      renderPanel();

      expect(await screen.findByText("From MacBook Pro")).toBeTruthy();
      expect(screen.queryByText("From Me")).toBeNull();
    });

    it("Given 一条排着的插话, When 点送达方式再点立即, Then 两次都带着它的编号问对端", async () => {
      queueUp("对一下间距");
      mockChange.mockResolvedValue({ queuedId: "q-1" });
      renderPanel();

      await userEvent.click(await button(/^Inserted after the current step/));
      expect(mockChange).toHaveBeenLastCalledWith({
        ...address,
        queuedId: "q-1",
        mode: "after_turn",
      });
      await userEvent.click(await button("Insert now"));
      expect(mockChange).toHaveBeenLastCalledWith({
        ...address,
        queuedId: "q-1",
        mode: "now",
      });
    });

    it("Given 一条排着的插话, When 撤回, Then 领到的文字回到输入框", async () => {
      queueUp("对一下间距");
      mockClaim.mockResolvedValue(claimed("q-1", "对一下间距"));
      renderPanel();

      await userEvent.click(await button("Move back to input"));

      expect(mockClaim).toHaveBeenCalledWith({
        ...address,
        claimId: expect.any(String),
        scope: "queued",
        ids: ["q-1"],
      });
      await waitFor(() =>
        expect(screen.getByRole("textbox")).toHaveTextContent("对一下间距"),
      );
      expect(
        screen.queryByRole("region", { name: "Queued messages" }),
      ).toBeNull();
    });

    it("Given 撤回时已被别处处理(17054), Then 不报错,也不把文字放回输入框", async () => {
      queueUp("对一下间距");
      mockClaim.mockRejectedValue(new Error("agentre-code:17054 gone"));
      renderPanel();

      await userEvent.click(await button("Move back to input"));

      await waitFor(() => expect(mockClaim).toHaveBeenCalledTimes(1));
      expect(screen.queryByTestId("peer-notice")).toBeNull();
      expect(screen.getByRole("textbox")).toHaveTextContent(/^$/);
    });

    it("Given 撤回的应答丢了(20502), Then 用同一个编号重试,说出来且不露错误码", async () => {
      queueUp("对一下间距");
      mockClaim.mockRejectedValue(
        new Error("agentre-code:20502 upstream timed out"),
      );
      renderPanel();

      await userEvent.click(await button("Move back to input"));

      const notice = await screen.findByTestId("peer-notice");
      expect(notice.textContent).toContain("Failed to cancel queued message");
      expect(document.body).not.toHaveTextContent("agentre-code");
      expect(mockClaim).toHaveBeenCalledTimes(2);
      expect(mockClaim.mock.calls[1][0]).toEqual(mockClaim.mock.calls[0][0]);
      expect(await button("Move back to input")).toBeEnabled();
    });

    it("Given 撤回的应答丢了、那一条又在别处删掉, When 对端的队列到了, Then 自己再要一次,那一行离开", async () => {
      const key = queueUp("对一下间距");
      mockClaim.mockRejectedValue(new Error("agentre-code:20502 timed out"));
      renderPanel();
      await userEvent.click(await button("Move back to input"));
      await screen.findByTestId("peer-notice");
      expect(screen.getByText("对一下间距")).toBeTruthy();

      mockClaim.mockResolvedValue({ messages: [] });
      act(() => showQueue(key));

      await waitFor(() => expect(screen.queryByText("对一下间距")).toBeNull());
      expect(mockClaim).toHaveBeenCalledTimes(3);
      expect(mockClaim.mock.calls[2][0]).toEqual(mockClaim.mock.calls[0][0]);
      expect(screen.getByRole("textbox")).toHaveTextContent(/^$/);
    });

    it("Given 排着两条, When 删除一条再清空, Then 都按领取丢弃", async () => {
      const key = queueUp("one", "two");
      // 丢弃不交回内容,那一条随对端的下一份快照离开。
      mockClaim.mockImplementation(async ({ ids }) => {
        showQueue(key, {
          queued: ids ? [queueEntry("q-2", { text: "two" })] : [],
        });
        return { messages: [] };
      });
      renderPanel();

      await userEvent.click(
        (
          await screen.findAllByRole("button", {
            name: "Delete this queued message",
          })
        )[0],
      );
      await waitFor(() => expect(screen.queryByText("one")).toBeNull());
      await userEvent.click(await button("Clear queued messages"));
      await waitFor(() => expect(screen.queryByText("two")).toBeNull());
      expect(mockClaim.mock.calls.map(([req]) => req)).toEqual([
        expect.objectContaining({ ids: ["q-1"], discard: true }),
        expect.objectContaining({ scope: "queued", discard: true }),
      ]);
      expect(screen.getByRole("textbox")).toHaveTextContent(/^$/);
    });

    it("Given 有没送达的, When 恢复为草稿, Then 在对端领走后回到输入框", async () => {
      const key = readySession("idle");
      showQueue(key, {
        undelivered: [
          queueEntry("q-1", { text: "one" }),
          queueEntry("q-2", { text: "two" }),
        ],
      });
      mockClaim.mockResolvedValue({
        messages: [
          { id: "q-1", text: "one", images: [] },
          { id: "q-2", text: "two", images: [] },
        ],
      });
      renderPanel();

      await userEvent.click(await button("Restore as draft"));

      await waitFor(() =>
        expect(screen.getByRole("textbox")).toHaveTextContent(/one.*two/),
      );
      expect(mockClaim).toHaveBeenCalledWith(
        expect.objectContaining({
          ...address,
          scope: "undelivered",
          ids: ["q-1", "q-2"],
        }),
      );
      expect(queuedIdsOf(key)).toEqual([]);
    });
  });
});
