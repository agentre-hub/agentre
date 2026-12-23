import * as React from "react";

import {
  GetBackendCapabilities,
  GetSessionCapabilities,
} from "@/../wailsjs/go/app/App";

import {
  toCapabilities,
  type Capabilities,
  type CapabilityResponse,
} from "./types";

// useCapabilities 是 session / backend 两条能力查询的共同实现：只有 RPC 与「什么
// 时候该拉」这两件事不同，响应整形与失败兜底完全一致。
//
// 业务用法（两个具名 hook 各自把它接到自己的 RPC 上）：
//   const { caps } = useSessionCapabilities(sessionId);
//   const { caps } = useBackendCapabilities(newSessionAgent?.backendType);
function useCapabilities(
  key: string | number | null | undefined,
  load: () => Promise<CapabilityResponse>,
  errorLabel: string,
  turnRunning = false,
) {
  const [caps, setCaps] = React.useState<Capabilities | null>(null);
  const latest = React.useRef<Capabilities | null>(null);
  const loadRef = React.useRef(load);
  // 每问一次加一：换了会话、又问了一次之后，先前那次的答复作废。
  const generation = React.useRef(0);
  React.useEffect(() => {
    loadRef.current = load;
  });

  // keep = 问不到时留着上一份（同一条会话重问）；换了 key 的第一次问不到就是没有。
  const ask = React.useCallback(
    async (keep: boolean): Promise<Capabilities | null> => {
      const mine = ++generation.current;
      let next: Capabilities | null;
      try {
        next = toCapabilities(await loadRef.current(), latest.current);
      } catch (e: unknown) {
        if (generation.current === mine) {
          console.error(`[capability] ${errorLabel}`, e);
        }
        next = keep ? latest.current : null;
      }
      if (generation.current === mine) {
        latest.current = next;
        setCaps(next);
      }
      return next;
    },
    [errorLabel],
  );

  const discardAnswers = React.useCallback(() => {
    generation.current++;
  }, []);
  React.useEffect(() => {
    latest.current = null;
    if (!key) {
      setCaps(null);
      return;
    }
    void ask(false);
    return discardAnswers;
  }, [key, ask, discardAnswers]);

  const wasRunning = React.useRef(turnRunning);
  React.useEffect(() => {
    const started = turnRunning && !wasRunning.current;
    wasRunning.current = turnRunning;
    if (key && started) void ask(true);
  }, [key, turnRunning, ask]);

  const reload = React.useCallback(() => ask(true), [ask]);
  return { caps, reload };
}

// useSessionCapabilities 拉 chat session 对应 runtime 的能力矩阵 + permission
// mode metadata。sessionId 改变时重新拉;<=0 时返回 null(没选会话)。
//
// 送达方式随会话此刻的情形变(claudecode 要等 CLI 起来才知道版本),所以一轮开始时重问一次;
// 要当场拿到最新的(刚发出一条消息)调 reload,问不到时它交回上一份。
export function useSessionCapabilities(
  sessionId: number | undefined | null,
  turnRunning = false,
) {
  const key = sessionId && sessionId > 0 ? sessionId : null;
  return useCapabilities(
    key,
    () => GetSessionCapabilities({ sessionId } as never),
    "load failed",
    turnRunning,
  );
}

// useBackendCapabilities 按 backend type 拉 runtime 能力矩阵 + permission mode
// metadata。给「新对话还没建 session」场景用 — 已有 session 走
// useSessionCapabilities,语义一致(响应形状复用)。
export function useBackendCapabilities(backendType: string | undefined | null) {
  return useCapabilities(
    backendType || null,
    () => GetBackendCapabilities({ backendType } as never),
    "backend caps load failed",
  );
}
