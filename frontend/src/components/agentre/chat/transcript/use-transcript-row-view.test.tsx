import * as React from "react";
import { render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  TranscriptRenderContext,
  type TranscriptRenderContextValue,
} from "@agentre-hub/agentre-ui";

import { useTranscriptRowView } from "./use-transcript-row-view";

// ChatPanel 每个流式 flush 都重渲,并给转录递一批 inline 回调(新身份、同语义)。
// 行视图经 TranscriptRenderContext 读这批回调;context 值一换身份,所有挂着的行都
// 跟着重渲 —— 而实际该重渲的只有 live 行。这里用一个与真实行同样消费 context 的
// memo 行替身数渲染次数,并经它调回调,验证稳定代理转给的是最新传入的那个。

type Callbacks = {
  onEdit?: (id: number) => void;
  onContinue?: (id: number) => void;
  onRetryTurn?: (id: number) => void;
  onRerun?: (id: number) => void;
  onFork?: (id: number) => void;
  onStopSubagent?: (toolUseId: string) => void;
  canFork?: (id: number) => boolean;
};

function setup() {
  const seen: { renders: number; ctx: TranscriptRenderContextValue | null } = {
    renders: 0,
    ctx: null,
  };
  const Row = React.memo(function Row() {
    const ctx = React.useContext(TranscriptRenderContext);
    seen.renders += 1;
    seen.ctx = ctx;
    return null;
  });
  function Host(props: Callbacks) {
    const { renderCtx } = useTranscriptRowView({
      agentName: "Agent",
      agentColor: "agent-1",
      sessionId: 1,
      lastAssistantId: null,
      streaming: true,
      liveCompacting: false,
      reconnecting: false,
      fallbackModel: "",
      ...props,
    });
    return (
      <TranscriptRenderContext.Provider value={renderCtx}>
        <Row />
      </TranscriptRenderContext.Provider>
    );
  }
  return { seen, Host };
}

function allCallbacks(calls: string[], tag: string): Callbacks {
  return {
    onEdit: (id) => calls.push(`${tag}:edit:${id}`),
    onContinue: (id) => calls.push(`${tag}:continue:${id}`),
    onRetryTurn: (id) => calls.push(`${tag}:retry:${id}`),
    onRerun: (id) => calls.push(`${tag}:rerun:${id}`),
    onFork: (id) => calls.push(`${tag}:fork:${id}`),
    onStopSubagent: (toolUseId) => calls.push(`${tag}:stop:${toolUseId}`),
  };
}

describe("useTranscriptRowView · renderCtx 身份", () => {
  it("Given the host re-renders with new-but-equivalent inline callbacks, When rows read the render context, Then no row re-renders and every action reaches the latest callback", () => {
    const calls: string[] = [];
    const { seen, Host } = setup();
    const { rerender } = render(<Host {...allCallbacks(calls, "first")} />);
    expect(seen.renders).toBe(1);

    rerender(<Host {...allCallbacks(calls, "second")} />);
    rerender(<Host {...allCallbacks(calls, "latest")} />);

    expect(seen.renders).toBe(1);
    const ctx = seen.ctx!;
    ctx.onEdit?.(1);
    ctx.onContinue?.(2);
    ctx.onRetryTurn?.(3);
    ctx.onRerun?.(4);
    ctx.onFork?.(5);
    void ctx.onStopSubagent?.("toolu-6");
    expect(calls).toEqual([
      "latest:edit:1",
      "latest:continue:2",
      "latest:retry:3",
      "latest:rerun:4",
      "latest:fork:5",
      "latest:stop:toolu-6",
    ]);
  });

  it("Given a callback goes from present to absent, When the host re-renders, Then rows re-render and the action is no longer offered", () => {
    const calls: string[] = [];
    const { seen, Host } = setup();
    const { rerender } = render(<Host {...allCallbacks(calls, "a")} />);
    expect(seen.ctx?.onEdit).toBeTypeOf("function");

    rerender(<Host {...allCallbacks(calls, "b")} onEdit={undefined} />);

    expect(seen.renders).toBe(2);
    expect(seen.ctx?.onEdit).toBeUndefined();
    expect(seen.ctx?.onFork).toBeTypeOf("function");
  });

  it("Given canFork changes identity (its answer may have changed), When the host re-renders, Then rows re-render with the new predicate", () => {
    const { seen, Host } = setup();
    const before = vi.fn(() => false);
    const after = vi.fn(() => true);
    const { rerender } = render(<Host canFork={before} />);

    rerender(<Host canFork={after} />);

    expect(seen.renders).toBe(2);
    expect(seen.ctx?.canFork?.(1)).toBe(true);
  });
});
