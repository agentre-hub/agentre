import * as React from "react";
import type {
  CallPluginPageInput,
  CallPluginPageResult,
  FillComposerInput,
  SendCardAnswerInput,
  TranscriptPorts,
} from "@agentre-hub/agentre-ui";

import {
  decodePluginPageResultJson,
  localizePluginPageError,
} from "@/lib/plugin-page-errors";
import { useSessionMetaStore } from "@/stores/session-meta-store";

import {
  DesktopTranscriptPortsContext,
  desktopTranscriptPorts,
} from "../transcript-ports-desktop";
import { CallPluginPage } from "../../../../wailsjs/go/app/App";
import { plugin_svc } from "../../../../wailsjs/go/models";

export interface UseSessionTranscriptPortsOptions {
  basePorts?: TranscriptPorts;
  sessionId: number;
  conversationId: string;
  readOnly: boolean;
  onSendCardAnswer: (input: SendCardAnswerInput) => Promise<void>;
  onFillComposer: (input: FillComposerInput) => void;
}

/**
 * 为单个 ChatPanel 实例装配会话级转录动作端口：
 * - `sendCardAnswer` 走该会话的发送/排队链路，携带 CardAnswer；
 * - `fillComposer` 写入该会话的输入框并带来源提示；
 * - `callPluginPage` 携带会话 conversationId，无客户端超时（等待人工审批无时限），
 *   并在切换会话或卸载后忽略晚到的旧响应，错误统一本地化；
 * - 只读/不可发送会话显式移除上述三个写端口，卡片与页面按只读态呈现。
 *
 * 所有回调走 ref 避免端口对象随渲染抖动，保持转录行级 memo 稳定。
 */
export function useSessionTranscriptPorts({
  basePorts,
  sessionId,
  conversationId,
  readOnly,
  onSendCardAnswer,
  onFillComposer,
}: UseSessionTranscriptPortsOptions): TranscriptPorts {
  const sendRef = React.useRef(onSendCardAnswer);
  const fillRef = React.useRef(onFillComposer);
  const activeSessionRef = React.useRef({ sessionId, conversationId });
  const mountedRef = React.useRef(true);

  React.useLayoutEffect(() => {
    sendRef.current = onSendCardAnswer;
    fillRef.current = onFillComposer;
    activeSessionRef.current = { sessionId, conversationId };
  });

  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const inheritedPorts = React.useContext(DesktopTranscriptPortsContext);
  const effectiveBase = basePorts ?? inheritedPorts ?? desktopTranscriptPorts;

  return React.useMemo<TranscriptPorts>(() => {
    if (readOnly) {
      return {
        ...effectiveBase,
        sendCardAnswer: undefined,
        fillComposer: undefined,
        callPluginPage: undefined,
      };
    }

    return {
      ...effectiveBase,
      sendCardAnswer: (input: SendCardAnswerInput) => sendRef.current(input),
      fillComposer: (input: FillComposerInput) => fillRef.current(input),
      callPluginPage: async (
        input: CallPluginPageInput,
      ): Promise<CallPluginPageResult> => {
        const callSessionId = sessionId;
        const callConvId =
          conversationId ||
          useSessionMetaStore.getState().metas.get(input.sessionId)
            ?.conversationId ||
          "";
        if (!callConvId) {
          throw new Error(
            localizePluginPageError(
              new Error("agentre-plugin:plugin_unavailable"),
            ),
          );
        }
        let res: plugin_svc.CallPluginPageResult;
        try {
          res = await CallPluginPage(
            plugin_svc.CallPluginPageInput.createFrom({
              conversationId: callConvId,
              pluginSyncId: input.pluginSyncId,
              callId: input.callId,
              tool: input.tool,
              arguments: (input.arguments ?? {}) as unknown as number[],
            }),
          );
        } catch (error) {
          throw new Error(localizePluginPageError(error), { cause: error });
        }
        // 切换会话或组件卸载后晚到的旧响应直接忽略，防止跨会话串数据。
        if (
          !mountedRef.current ||
          activeSessionRef.current.sessionId !== callSessionId ||
          (activeSessionRef.current.conversationId &&
            activeSessionRef.current.conversationId !== callConvId)
        ) {
          throw new Error(localizePluginPageError(new Error("stale")));
        }
        return {
          resultJson: decodePluginPageResultJson(res?.resultJson),
          isError: Boolean(res?.isError),
        };
      },
    };
  }, [conversationId, effectiveBase, readOnly, sessionId]);
}
