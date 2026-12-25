import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { useChatStreamsStore } from "@/stores/chat-streams-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import { useTurnSettledCleanup } from "../use-turn-settled-cleanup";

// 侧栏整体刷新要把每个打开过的项目组各查一遍。后台子代理一小时能收尾几百次,而它不改
// 会话的顺序与状态,后台任务数另有 chat:background-work 推送 —— 不该由它触发整体刷新。

const SESSION = 7;

function openStream(assistantMessageId: number, background: boolean) {
  useChatStreamsStore.getState().openStream({
    name: `chat:event:${SESSION}:${assistantMessageId}`,
    sessionId: SESSION,
    assistantMessageId,
    streamStartedAt: 1,
    background,
  });
}

function finishStream(assistantMessageId: number) {
  useChatStreamsStore
    .getState()
    .finishStream(SESSION, assistantMessageId, { kind: "done" });
}

function setup() {
  const reloadSession = vi.fn(() => Promise.resolve());
  const onSidebarShouldReload = vi.fn();
  renderHook(() =>
    useTurnSettledCleanup({
      sessionId: SESSION,
      setMessages: vi.fn(),
      reloadSession,
      onSidebarShouldReload,
    }),
  );
  return { reloadSession, onSidebarShouldReload };
}

describe("useTurnSettledCleanup", () => {
  beforeEach(() => {
    useSessionStatusStore.getState().__reset();
    useChatStreamsStore.setState({ streams: new Map(), endedTurns: new Map() });
  });

  it("Given background subagent activity, When it finishes, Then the session reloads and the sidebar does not", () => {
    const { reloadSession, onSidebarShouldReload } = setup();

    act(() => {
      openStream(70, true);
      finishStream(70);
    });

    expect(reloadSession).toHaveBeenCalledTimes(1);
    expect(onSidebarShouldReload).not.toHaveBeenCalled();
  });

  it("Given a user turn, When it finishes, Then both the session and the sidebar reload", () => {
    const { reloadSession, onSidebarShouldReload } = setup();

    act(() => {
      openStream(71, false);
      finishStream(71);
    });

    expect(reloadSession).toHaveBeenCalledTimes(1);
    expect(onSidebarShouldReload).toHaveBeenCalledTimes(1);
  });

  it("Given a turn and background activity finishing in the same render, When the activity is last, Then the sidebar still reloads", () => {
    const { onSidebarShouldReload } = setup();

    act(() => {
      openStream(72, false);
      openStream(70, true);
      finishStream(72);
      finishStream(70);
    });

    expect(onSidebarShouldReload).toHaveBeenCalledTimes(1);
  });
});
