import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { useChatActions } from "./use-chat-actions";

const getLaunch = vi.hoisted(() => vi.fn());
vi.mock("../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  GetChatLaunchCommand: getLaunch,
}));

type Props = { sessionId: number; streaming: boolean };

function renderActions(initial: Props) {
  const setNotice = vi.fn();
  const hook = renderHook(
    ({ sessionId, streaming }: Props) =>
      useChatActions({
        sessionId,
        session: null,
        messages: [],
        setMessages: vi.fn(),
        reloadSession: vi.fn(() => Promise.resolve()),
        openStream: vi.fn(),
        followTranscriptBottom: vi.fn(),
        composerRef: { current: null },
        setSendInFlight: vi.fn(),
        setNotice,
        streaming,
        canStop: streaming,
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
        recordDraftTarget: vi.fn(),
        editing: false,
        confirmEdit: vi.fn(),
      }),
    { initialProps: initial },
  );
  return { ...hook, setNotice };
}

describe("useChatActions · 复制启动命令", () => {
  beforeEach(() => {
    getLaunch.mockReset();
  });

  it("Given 当前会话正在输出、面板随每段文字重渲染, When 再取复制启动命令的回调, Then 还是同一个函数——它是「会话信息」工具窗数据的依赖，换一次整套工具窗就重画一次", () => {
    const { result, rerender } = renderActions({
      sessionId: 42,
      streaming: true,
    });
    const first = result.current.handleCopyLaunchCommand;

    rerender({ sessionId: 42, streaming: true });
    rerender({ sessionId: 42, streaming: false });

    expect(result.current.handleCopyLaunchCommand).toBe(first);
  });

  it("Given 取启动命令失败, When 复制, Then 在面板上报错（回调稳定后行为不变）", async () => {
    getLaunch.mockRejectedValue(new Error("session gone"));
    const { result, setNotice } = renderActions({
      sessionId: 42,
      streaming: false,
    });

    await act(async () => {
      await result.current.handleCopyLaunchCommand(42);
    });

    expect(getLaunch).toHaveBeenCalledWith({ sessionId: 42 });
    expect(setNotice).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "error" }),
    );
  });
});
