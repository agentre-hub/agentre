// frontend/src/components/agentre/peer/peer-ports.ts
//
// Peer Tab 自己那份转录动作端口。
//
// 转录里的提问卡 / 授权卡是共享包的（与本机对话同一张），按下去调的是
// `TranscriptPorts`。App 顶层注入的那一份把答复交给**本机**会话的 Wails 绑定 ——
// 拿它去答另一台机器上的对话是答错人。所以 Peer Tab 在自己这棵子树上换一份：
//
//   - 回答提问 / 工具授权：走 peer 绑定，按 (fingerprint, conversationId) 寻址。卡片
//     递过来的 sessionId 不参与寻址（见 PEER_CARD_SESSION_ID）。
//   - 其余三种答复（内置写工具审批 / exec 审批 / 计划动作）peer 绑定没有对应的口：
//     如实 reject，卡片走自己的失败态，而不是悄悄发给本机后端。
//   - 其余外壳能力（外链、打开路径、@提及去向 …）沿用桌面端那一份，与换端口之前
//     Peer Tab 从 App 顶层拿到的完全相同。

import * as React from "react";
import type {
  CallPluginPageInput,
  CallPluginPageResult,
  FillComposerInput,
  TranscriptPorts,
} from "@agentre-hub/agentre-ui";

import { loadScopedCardDraft, saveScopedCardDraft } from "@/lib/card-drafts";
import {
  decodePluginPageResultJson,
  localizePluginPageError,
} from "@/lib/plugin-page-errors";

import { CallPluginPage } from "../../../../wailsjs/go/app/App";
import { plugin_svc } from "../../../../wailsjs/go/models";
import { usePeerSessionsStore } from "../../../stores/peer-session-store";
import { useDesktopTranscriptPorts } from "../transcript-ports-desktop";

/**
 * Peer Tab 递给转录的会话号。
 *
 * 它**不是**任何一条会话的身份：本机没有这条会话（归约出来的消息上那一格恒为 0），
 * 对端那条对话的身份是 conversationId，由上面的端口闭包持有。共享包的提问卡 /
 * 授权卡把「sessionId 为假」读作「没有可答的会话」并直接不提交，这个非零的占位只是
 * 告诉它们「有，去调端口」。取负数，是为了它永远撞不上本机 chat_sessions 的主键。
 */
export const PEER_CARD_SESSION_ID = -1;

/** 一次答复的收场里，面板要在提示条上如实说出来的那两种。 */
export type PeerReplyOutcome =
  /** 对端说这条请求已经被别处处理了。答复本身算送达。 */
  | { kind: "alreadyHandled" }
  /** 没送到。error 是机器原话。 */
  | { kind: "failed"; error: string };

type PeerReplyResult = { alreadyHandled: boolean } | { error: string };

export function usePeerTranscriptPorts({
  fingerprint,
  conversationId,
  onOutcome,
  onFillComposer,
}: {
  fingerprint: string;
  conversationId: string;
  onOutcome: (outcome: PeerReplyOutcome) => void;
  onFillComposer?: (input: FillComposerInput) => void;
}): TranscriptPorts {
  const desktop = useDesktopTranscriptPorts();
  // 端口对象的同一性是转录行级 memo 不被击穿的前提，回调因此走 ref。
  const onOutcomeRef = React.useRef(onOutcome);
  const onFillComposerRef = React.useRef(onFillComposer);
  const activeKeyRef = React.useRef({ fingerprint, conversationId });
  const mountedRef = React.useRef(true);
  React.useEffect(() => {
    onOutcomeRef.current = onOutcome;
    onFillComposerRef.current = onFillComposer;
    activeKeyRef.current = { fingerprint, conversationId };
  }, [conversationId, fingerprint, onFillComposer, onOutcome]);
  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  return React.useMemo<TranscriptPorts>(() => {
    // store 的提交口把失败折成 { error } 交回而不是 reject；卡片的失败态（不锁卡、
    // 回滚乐观更新）只认 reject，在这里还原。
    const settle = (res: PeerReplyResult) => {
      if ("error" in res) {
        onOutcomeRef.current({ kind: "failed", error: res.error });
        throw new Error(res.error);
      }
      if (res.alreadyHandled) onOutcomeRef.current({ kind: "alreadyHandled" });
    };
    const unsupported = () =>
      Promise.reject(
        new Error("this reply is not available for a remote desktop session"),
      );

    return {
      ...desktop,

      async answerUserQuestion(input) {
        settle(
          await usePeerSessionsStore.getState().submitAnswer({
            fingerprint,
            conversationId,
            requestId: input.requestId,
            answers: input.answers ?? [],
            skipped: !!input.skipped,
          }),
        );
      },

      async answerToolPermission(input) {
        settle(
          await usePeerSessionsStore.getState().submitToolPermission({
            fingerprint,
            conversationId,
            requestId: input.requestId,
            allow: input.allow,
            alwaysAllowSession: !!input.alwaysAllowSession,
          }),
        );
      },

      answerToolApproval: unsupported,
      resolveExecApproval: unsupported,
      resolvePlanAction: unsupported,
      // 对端 PeerRun/PeerSteer 暂不携带 CardAnswer，显式不挂以防误发无结构回话。
      sendCardAnswer: undefined,
      fillComposer: (input) => onFillComposerRef.current?.(input),
      // Peer Tab 共用占位 PEER_CARD_SESSION_ID，按对端 conversationId 隔离本机草稿。
      loadCardDraft: (key) => loadScopedCardDraft(conversationId, key),
      saveCardDraft: (key, values) =>
        saveScopedCardDraft(conversationId, key, values),
      // 转发给会话所在对端设备校验并走同一套工具闸门，不设客户端超时。
      callPluginPage: async (
        input: CallPluginPageInput,
      ): Promise<CallPluginPageResult> => {
        const callFP = fingerprint;
        const callConvId = conversationId;
        let res: plugin_svc.CallPluginPageResult;
        try {
          res = await CallPluginPage(
            plugin_svc.CallPluginPageInput.createFrom({
              conversationId: callConvId,
              pluginSyncId: input.pluginSyncId,
              callId: input.callId,
              tool: input.tool,
              arguments: (input.arguments ?? {}) as unknown as number[],
              deviceFingerprint: callFP,
            }),
          );
        } catch (error) {
          throw new Error(localizePluginPageError(error), { cause: error });
        }
        if (
          !mountedRef.current ||
          activeKeyRef.current.fingerprint !== callFP ||
          activeKeyRef.current.conversationId !== callConvId
        ) {
          throw new Error(localizePluginPageError(new Error("stale")));
        }
        return {
          resultJson: decodePluginPageResultJson(res?.resultJson),
          isError: Boolean(res?.isError),
        };
      },
    };
  }, [desktop, fingerprint, conversationId]);
}
