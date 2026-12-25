import * as React from "react";
import type {
  CallPluginPageInput,
  CallPluginPageResult,
  FillComposerInput,
  SendSurfaceReplyInput,
  SurfaceRepliesPort,
  TranscriptPorts,
} from "@agentre-hub/agentre-ui";

import { createScopedSurfacesPort } from "@/lib/desktop-surfaces";
import {
  decodePluginPageResultJson,
  localizePluginPageError,
} from "@/lib/plugin-page-errors";
import { queuedSurfaceReplies } from "@/stores/queued-messages-store";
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
  /** 会话不能写的原因（已本地化）；能写时不给。 */
  readOnlyReason?: string;
  /** 会话能写，只是此刻不能发消息的原因（已本地化）。 */
  cannotSendReason?: string;
  onSendSurfaceReply: (input: SendSurfaceReplyInput) => Promise<void>;
  onFillComposer: (input: FillComposerInput) => void;
}

/**
 * 为单个 ChatPanel 实例装配会话级转录动作端口：
 * - `surfaceReplies` 走该会话的发送/排队链路；此刻不能发送时带上原因，并拒绝发送；
 * - `fillComposer` 写入该会话的输入框并带来源提示；
 * - `callPluginPage` 携带会话 conversationId，无客户端超时（等待人工审批无时限），
 *   并在切换会话或卸载后忽略晚到的旧响应，错误统一本地化；
 * - 不能写的会话显式移除后两个写端口，页面按只读态呈现。
 *
 * 所有回调走 ref 避免端口对象随渲染抖动，保持转录行级 memo 稳定。
 */
export function useSessionTranscriptPorts({
  basePorts,
  sessionId,
  conversationId,
  readOnlyReason,
  cannotSendReason,
  onSendSurfaceReply,
  onFillComposer,
}: UseSessionTranscriptPortsOptions): TranscriptPorts {
  const sendRef = React.useRef(onSendSurfaceReply);
  const fillRef = React.useRef(onFillComposer);
  const activeSessionRef = React.useRef({ sessionId, conversationId });
  const mountedRef = React.useRef(true);

  React.useLayoutEffect(() => {
    sendRef.current = onSendSurfaceReply;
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

  const scopedSurfaces = React.useMemo(
    () =>
      effectiveBase.surfaces
        ? createScopedSurfacesPort(effectiveBase.surfaces, { conversationId })
        : null,
    [conversationId, effectiveBase.surfaces],
  );
  React.useEffect(() => {
    if (!scopedSurfaces) return;
    return () => scopedSurfaces.dispose();
  }, [scopedSurfaces, sessionId]);

  const unavailableReason = readOnlyReason ?? cannotSendReason;
  const surfaceReplies = React.useMemo<SurfaceRepliesPort>(
    () => ({
      unavailableReason,
      send: async (input) => {
        if (unavailableReason) throw new Error(unavailableReason);
        await sendRef.current(input);
      },
      queued: queuedSurfaceReplies,
    }),
    [unavailableReason],
  );
  const readOnly = Boolean(readOnlyReason);

  return React.useMemo<TranscriptPorts>(() => {
    const surfaces = scopedSurfaces?.port ?? effectiveBase.surfaces;
    if (readOnly) {
      return {
        ...effectiveBase,
        surfaces,
        surfaceReplies,
        fillComposer: undefined,
        callPluginPage: undefined,
      };
    }

    return {
      ...effectiveBase,
      surfaces,
      surfaceReplies,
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
  }, [
    conversationId,
    effectiveBase,
    readOnly,
    scopedSurfaces,
    sessionId,
    surfaceReplies,
  ]);
}
