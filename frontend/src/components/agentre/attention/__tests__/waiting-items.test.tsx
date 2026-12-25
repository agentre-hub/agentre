/**
 * 空白页下方的待处理（规格 2026-12-23-home-redesign「待处理卡片」「桌面端」）：
 * 与状态栏同一口径的等待中对话 + 等我处理的审阅，内容按会话读取，当场提交。
 */
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import "@/i18n";
import { __resetProjectTreeForTesting } from "@/hooks/use-project-tree";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import {
  AnswerToolPermission,
  AnswerUserQuestion,
} from "../../../../../wailsjs/go/app/App";
import { __resetDesktopReviewPortsForTest } from "../../reviews/review-ports-desktop";
import { WaitingItems } from "../waiting-items";

const events = vi.hoisted(() => new Map<string, Set<(p?: unknown) => void>>());
vi.mock("../../../../../wailsjs/runtime/runtime", async (importOriginal) => ({
  ...(await importOriginal<
    typeof import("../../../../../wailsjs/runtime/runtime")
  >()),
  EventsOn: (name: string, cb: (p?: unknown) => void) => {
    const set = events.get(name) ?? new Set();
    events.set(name, set.add(cb));
    return () => set.delete(cb);
  },
}));
vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const call =
    (name: string) =>
    (...args: unknown[]) =>
      (
        window as unknown as {
          go: { app: { App: Record<string, (...a: unknown[]) => unknown> } };
        }
      ).go.app.App[name](...args);
  return {
    ...(await importOriginal<
      typeof import("../../../../../wailsjs/go/app/App")
    >()),
    ListReviews: call("ListReviews"),
    ReviewLookupConversations: call("ReviewLookupConversations"),
  };
});
const emit = (name: string, payload?: unknown) =>
  act(async () => {
    for (const cb of [...(events.get(name) ?? [])]) cb(payload);
  });

const answerPermission = vi.mocked(AnswerToolPermission);
const answerQuestion = vi.mocked(AnswerUserQuestion);

const permission = (requestId: string, command: string) => ({
  toolPermissions: [{ requestId, toolName: "Bash", toolInput: { command } }],
  askUserQuestions: [],
});
const EMPTY = { toolPermissions: [], askUserQuestions: [] };

type Session = { id: number; title: string; [key: string]: unknown };
const session = (id: number, title: string, over = {}): Session => ({
  id,
  title,
  status: "waiting",
  needsAttention: true,
  agentId: 6,
  projectId: 0,
  execDeviceId: 0,
  lastMessageAt: 1_000 * id,
  lastReadAt: 0,
  ...over,
});
const agentsWith = (sessions: Session[]) => ({
  agents: [
    {
      id: 6,
      name: "Reviewer",
      avatarColor: "agent-2",
      chattable: true,
      sessions: [],
      attentionSessions: sessions,
      sessionIds: sessions.map((s) => s.id),
    },
  ],
});

let app: Record<string, ReturnType<typeof vi.fn>>;
let sessions: Session[];

beforeEach(async () => {
  events.clear();
  __resetProjectTreeForTesting();
  __resetDesktopReviewPortsForTest();
  useChatTabsStore.setState({ tabs: [], activeTabId: null });
  useChatAgentsStore.getState().__reset();
  useSessionStatusStore.getState().__reset();
  answerPermission.mockReset().mockResolvedValue({} as never);
  answerQuestion.mockReset().mockResolvedValue({} as never);
  sessions = [session(1, "First")];
  app = {
    ListChatAgents: vi.fn(async () => agentsWith(sessions)),
    ProjectListTree: vi.fn(async () => []),
    RemoteDeviceList: vi.fn(async () => [
      { id: 9, name: "build-server", online: true },
    ]),
    ListReviews: vi.fn(async () => ({ items: [] })),
    ReviewLookupConversations: vi.fn(async () => []),
    PendingSessionWaiters: vi.fn(async () => permission("r1", "ls")),
  };
  (window as unknown as { go: unknown }).go = { app: { App: app } };
});
afterEach(() => {
  vi.useRealTimers();
  delete (window as unknown as { go?: unknown }).go;
});

const onOpenReview = vi.fn();
async function show() {
  await useChatAgentsStore.getState().reload();
  const view = render(<WaitingItems onOpenReview={onOpenReview} />);
  await act(async () => {});
  return view;
}
const status = (id: number, agentStatus: "running" | "waiting" | "idle") =>
  useSessionStatusStore.getState().upsert(id, {
    agentStatus,
    needsAttention: agentStatus === "waiting",
  });
const row = (name: RegExp) => screen.queryByRole("button", { name });

describe("待处理", () => {
  it("Given two waiting conversations and a running one, When shown, Then only the waiting ones are listed, latest first, and Allow submits the request on screen", async () => {
    const user = userEvent.setup();
    sessions = [
      session(1, "First"),
      session(2, "Second"),
      session(3, "Busy", { status: "running", needsAttention: false }),
    ];
    app.PendingSessionWaiters.mockImplementation(async (id: number) =>
      permission(`r${id}`, `cmd-${id}`),
    );
    await show();
    expect(await screen.findByText("cmd-2")).toBeInTheDocument();
    expect(screen.getByRole("heading")).toHaveTextContent("Needs you2");
    expect(row(/First/)).toBeInTheDocument();
    expect(row(/Busy/)).toBeNull();
    expect(app.PendingSessionWaiters).not.toHaveBeenCalledWith(3);

    await user.click(screen.getByRole("button", { name: "Allow" }));
    expect(answerPermission).toHaveBeenCalledTimes(1);
    expect(answerPermission.mock.lastCall as unknown[]).toEqual([
      {
        sessionId: 2,
        requestId: "r2",
        allow: true,
        alwaysAllowSession: false,
      },
    ]);
    expect(await screen.findByText("Allowed")).toBeInTheDocument();
    expect(await screen.findByText("cmd-1")).toBeInTheDocument();
    expect(screen.getByRole("heading")).toHaveTextContent("Needs you1");
  });

  it("Given a single-choice question, When an option is picked, Then the answer goes to that request", async () => {
    const user = userEvent.setup();
    app.PendingSessionWaiters.mockResolvedValue({
      toolPermissions: [],
      askUserQuestions: [
        {
          requestId: "q1",
          questions: [
            {
              question: "Which one?",
              header: "Pick",
              multiSelect: false,
              options: [{ label: "A" }, { label: "B" }],
            },
          ],
        },
      ],
    });
    await show();
    await user.click(await screen.findByRole("button", { name: "B" }));
    expect(answerQuestion).toHaveBeenCalledTimes(1);
    expect((answerQuestion.mock.lastCall as unknown[])[0]).toMatchObject({
      sessionId: 1,
      requestId: "q1",
      answers: [{ questionIndex: 0, labels: ["B"] }],
    });
  });

  it("Given the request was withdrawn, When Allow is pressed, Then it says it was handled elsewhere and nothing is resent", async () => {
    const user = userEvent.setup();
    answerPermission.mockRejectedValue(
      new Error("claudecode: no waiting request for requestID r1"),
    );
    await show();
    await user.click(await screen.findByRole("button", { name: "Allow" }));
    expect(await screen.findByText("Handled elsewhere")).toBeInTheDocument();
    expect(answerPermission).toHaveBeenCalledTimes(1);
  });

  it("Given submitting fails, When the error arrives, Then the card stays with the reason and nothing is resent by itself", async () => {
    const user = userEvent.setup();
    answerPermission.mockRejectedValue(new Error("socket closed"));
    await show();
    await user.click(await screen.findByRole("button", { name: "Allow" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /Didn't go through.*socket closed/,
    );
    expect(screen.getByText("ls")).toBeInTheDocument();
    expect(answerPermission).toHaveBeenCalledTimes(1);
  });

  it("Given an answered request, When the list is still empty before the status moves on, Then the conversation is not reported as something new", async () => {
    const user = userEvent.setup();
    await show();
    await screen.findByText("ls");
    app.PendingSessionWaiters.mockResolvedValue(EMPTY);
    await user.click(screen.getByRole("button", { name: "Allow" }));
    expect(await screen.findByText("Allowed")).toBeInTheDocument();
    await act(async () =>
      useChatAgentsStore.setState((s) => ({ agents: [...s.agents] })),
    );
    expect(screen.queryByText(/handled in the conversation/)).toBeNull();
    expect(screen.getByText("Allowed")).toBeInTheDocument();

    // 接着跑、又停在一件不在清单里的事上：这回是新的事。
    await act(async () => {
      status(1, "running");
      status(1, "waiting");
    });
    expect(
      await screen.findByText("Needs to be handled in the conversation"),
    ).toBeInTheDocument();
  });

  it("Given an answered request, When the conversation keeps waiting well after, Then the statuses are re-read and it is listed again", async () => {
    await show();
    await screen.findByText("ls");
    app.PendingSessionWaiters.mockResolvedValue(EMPTY);
    vi.useFakeTimers();
    await act(async () => {
      screen.getByRole("button", { name: "Allow" }).click();
    });
    expect(screen.getByText("Allowed")).toBeInTheDocument();
    const lists = app.ListChatAgents.mock.calls.length;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
    });
    expect(app.ListChatAgents.mock.calls.length).toBeGreaterThan(lists);
    expect(
      screen.getByText("Needs to be handled in the conversation"),
    ).toBeInTheDocument();
  });

  it("Given an empty list while still waiting, When shown, Then it says to handle it in the conversation", async () => {
    app.PendingSessionWaiters.mockResolvedValue(EMPTY);
    await show();
    expect(
      await screen.findByText("Needs to be handled in the conversation"),
    ).toBeInTheDocument();
  });

  it("Given reading fails, When Retry is pressed, Then it is read again", async () => {
    const user = userEvent.setup();
    app.PendingSessionWaiters.mockRejectedValueOnce(new Error("offline"));
    await show();
    await screen.findByText("Couldn't load what needs your action");
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("ls")).toBeInTheDocument();
  });

  it("Given a conversation on an offline device, When shown, Then it is listed as offline, not counted and not read, until the device is back", async () => {
    sessions = [session(1, "First", { execDeviceId: 9 })];
    app.RemoteDeviceList.mockResolvedValue([
      { id: 9, name: "build-server", online: false },
    ]);
    await show();
    await screen.findByText("build-server must be online to answer");
    expect(screen.getByRole("heading")).toHaveTextContent(/^Needs you$/);
    expect(app.PendingSessionWaiters).not.toHaveBeenCalled();

    app.RemoteDeviceList.mockResolvedValue([
      { id: 9, name: "build-server", online: true },
    ]);
    await emit("remote.device.state", { id: 9, online: true });
    expect(await screen.findByText("ls")).toBeInTheDocument();
    expect(screen.getByText("Reviewer · build-server")).toBeInTheDocument();
  });

  it("Given a device drops, When the list still calls it online for its grace period, Then the pushed state wins and the card becomes offline", async () => {
    sessions = [session(1, "First", { execDeviceId: 9 })];
    await show();
    await screen.findByText("ls");
    await emit("remote.device.state", { id: 9, online: false });
    expect(
      screen.getByText("build-server must be online to answer"),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Allow" })).toBeNull();
    // 清单随后又变过一次，照样按 5 分钟窗口说在线。
    await emit("remote.devices.changed");
    expect(
      screen.getByText("build-server must be online to answer"),
    ).toBeInTheDocument();
  });

  it("Given a second request was answered while the first one's re-check is still out, When that re-check lands, Then the conversation is not reported as something new", async () => {
    await show();
    await screen.findByText("ls");
    app.PendingSessionWaiters.mockResolvedValue(EMPTY);
    vi.useFakeTimers();
    await act(async () => {
      screen.getByRole("button", { name: "Allow" }).click();
    });
    let finish: (v: unknown) => void = () => {};
    app.ListChatAgents.mockImplementationOnce(
      () => new Promise((resolve) => (finish = resolve)),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000);
    });
    app.PendingSessionWaiters.mockResolvedValue(permission("r2", "pwd"));
    await act(async () => {
      useChatAgentsStore.setState((s) => ({ agents: [...s.agents] }));
    });
    expect(screen.getByText("pwd")).toBeInTheDocument();
    app.PendingSessionWaiters.mockResolvedValue(EMPTY);
    await act(async () => {
      screen.getByRole("button", { name: "Allow" }).click();
    });
    expect(screen.getByText("Allowed")).toBeInTheDocument();
    await act(async () => finish(agentsWith(sessions)));
    expect(screen.queryByText(/handled in the conversation/)).toBeNull();
    expect(screen.getByText("Allowed")).toBeInTheDocument();
  });

  it("Given a newer request is already on screen, When the older read finally answers, Then it does not replace it", async () => {
    let late: (v: unknown) => void = () => {};
    app.PendingSessionWaiters.mockImplementationOnce(
      () => new Promise((resolve) => (late = resolve)),
    );
    await show();
    app.PendingSessionWaiters.mockResolvedValue(permission("r2", "newer"));
    await act(async () => {
      status(1, "running");
      status(1, "waiting");
    });
    expect(await screen.findByText("newer")).toBeInTheDocument();
    await act(async () => late(permission("r1", "older")));
    expect(screen.getByText("newer")).toBeInTheDocument();
    expect(screen.queryByText("older")).toBeNull();
  });

  it("Given the conversation resumes elsewhere, When its status leaves waiting, Then it leaves the list", async () => {
    await show();
    await screen.findByText("ls");
    act(() => status(1, "running"));
    await waitFor(() => expect(screen.queryByText("ls")).toBeNull());
    expect(screen.queryByTestId("attention-queue")).toBeNull();
  });

  it("Given a review that needs me, When it is opened, Then its page is shown with the round and unresolved count", async () => {
    const user = userEvent.setup();
    sessions = [];
    const base = {
      shortId: "x",
      projectId: 0,
      hasCode: false,
      originKind: "user",
      reviewers: [{ kind: "user" }],
      status: "pending",
      round: 2,
      unresolvedCount: 3,
      updatetime: 5_000,
    };
    app.ListReviews.mockResolvedValue({
      items: [
        { ...base, id: 1, syncId: "rev-1", title: "Mine", needsMe: true },
        { ...base, id: 2, syncId: "rev-2", title: "Other", needsMe: false },
      ],
    });
    await show();
    const queue = await screen.findByTestId("attention-queue");
    expect(queue).toHaveTextContent("Mine");
    expect(queue).not.toHaveTextContent("Other");
    expect(queue).toHaveTextContent("Round 2 · 3 unresolved");
    await user.click(
      within(queue).getByRole("button", { name: "Open review" }),
    );
    expect(onOpenReview).toHaveBeenCalledWith("rev-1");
  });
});
