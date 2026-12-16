import * as React from "react";

import { useUiTranslation } from "../../i18n";
import { SandboxFrame } from "../../sandbox/sandbox-frame";
import type {
  SandboxToolCallRequest,
  SandboxToolCallResult,
} from "../../sandbox/protocol";
import { extractPluginResultText } from "../block-summary";
import type { TranscriptBlockPluginPage } from "../dto";
import { PluginIcon } from "../plugin-icon";
import { useOptionalPortIfProvided } from "../ports-context";

/** 单个插件页面 HTML 字节上限（1 MiB），超出时只显示文字结果。 */
export const MAX_PLUGIN_PAGE_HTML_BYTES = 1024 * 1024;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function byteLength(text: string): number {
  if (typeof TextEncoder !== "undefined") {
    return new TextEncoder().encode(text).length;
  }
  return text.length * 2;
}

/** 把插件结果 JSON 规整为 MCP Apps `ui/notifications/tool-result` / `tools/call` 应答结构。 */
export function normalizePluginPageToolResult(
  resultJson: unknown,
  isError?: boolean,
): SandboxToolCallResult {
  if (resultJson === undefined || resultJson === null) {
    return {
      content: [],
      ...(isError ? { isError: true } : {}),
    };
  }

  let parsed: unknown = resultJson;
  if (typeof resultJson === "string") {
    const trimmed = resultJson.trim();
    if (!trimmed) {
      return {
        content: [],
        ...(isError ? { isError: true } : {}),
      };
    }
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return {
        content: [{ type: "text", text: resultJson }],
        ...(isError ? { isError: true } : {}),
      };
    }
  }

  if (isRecord(parsed)) {
    const effectiveError = Boolean(isError || parsed.isError);
    const meta = isRecord(parsed._meta) ? parsed._meta : undefined;
    if (Array.isArray(parsed.content)) {
      return {
        content: parsed.content,
        ...(parsed.structuredContent !== undefined
          ? { structuredContent: parsed.structuredContent }
          : {}),
        ...(meta !== undefined ? { _meta: meta } : {}),
        ...(effectiveError ? { isError: true } : {}),
      };
    }
    return {
      content: [{ type: "text", text: JSON.stringify(parsed) }],
      structuredContent: parsed,
      ...(meta !== undefined ? { _meta: meta } : {}),
      ...(effectiveError ? { isError: true } : {}),
    };
  }

  return {
    content: [
      {
        type: "text",
        text: typeof parsed === "string" ? parsed : JSON.stringify(parsed),
      },
    ],
    ...(isError ? { isError: true } : {}),
  };
}

export interface PluginPageCardProps {
  page: TranscriptBlockPluginPage;
  sessionId: number;
  /** 配对到的工具入参；缺省时回落到 page.toolInput。 */
  toolInput?: Record<string, unknown>;
  /** 只读会话（归档 / 共享查看）：页面仍可看，但不执行工具调用或填输入框。 */
  readOnly?: boolean;
}

export function PluginPageCard({
  page,
  sessionId,
  toolInput,
  readOnly = false,
}: PluginPageCardProps) {
  const { t } = useUiTranslation();
  const callPluginPage = useOptionalPortIfProvided("callPluginPage");
  const fillComposer = useOptionalPortIfProvided("fillComposer");
  const openExternalURL = useOptionalPortIfProvided("openExternalURL");

  const effectiveToolInput = React.useMemo(
    () => toolInput ?? page.toolInput ?? {},
    [toolInput, page.toolInput],
  );
  const initialToolResult = React.useMemo(
    () =>
      page.resultJson !== undefined
        ? normalizePluginPageToolResult(page.resultJson)
        : undefined,
    [page.resultJson],
  );

  const oversized = React.useMemo(
    () => byteLength(page.html) > MAX_PLUGIN_PAGE_HTML_BYTES,
    [page.html],
  );

  const handleToolCall = React.useCallback(
    async (request: SandboxToolCallRequest): Promise<SandboxToolCallResult> => {
      if (!callPluginPage) {
        throw new Error("Plugin tool calls unavailable");
      }
      const res = await callPluginPage({
        sessionId,
        pluginSyncId: page.pluginSyncId,
        callId: page.callId,
        tool: request.name,
        arguments: request.arguments,
      });
      return normalizePluginPageToolResult(res.resultJson, res.isError);
    },
    [callPluginPage, page.callId, page.pluginSyncId, sessionId],
  );

  const handleMessage = React.useCallback(
    (text: string) => {
      fillComposer?.({
        text,
        source: page.pluginName || undefined,
      });
    },
    [fillComposer, page.pluginName],
  );

  const handleOpenLink = React.useCallback(
    (url: string) => {
      return openExternalURL?.(url, { sessionId });
    },
    [openExternalURL, sessionId],
  );

  const frameTitle = page.tool
    ? `${page.pluginName} · ${page.tool}`
    : page.pluginName;

  return (
    <section
      data-testid="plugin-page-card"
      data-selectable-text="true"
      className="flex w-full max-w-measure flex-col gap-1.5"
    >
      <div className="flex items-center gap-1.5 text-meta text-muted-foreground">
        <PluginIcon icon={page.pluginIcon} name={page.pluginName} size="xs" />
        <span className="font-medium text-foreground">{page.pluginName}</span>
        {page.tool ? (
          <span className="font-mono text-2xs text-muted-foreground">
            {page.tool}
          </span>
        ) : null}
      </div>

      {oversized ? (
        <div className="flex flex-col gap-1.5 rounded-lg bg-field-fill px-3 py-2.5 text-aux">
          <span className="text-muted-foreground">
            {t("pluginPage.oversized")}
          </span>
          <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-words font-mono text-foreground">
            {extractPluginResultText(page.resultJson) ||
              t("pluginPage.emptyResult")}
          </pre>
        </div>
      ) : (
        <SandboxFrame
          html={page.html}
          title={frameTitle}
          domains={page.domains}
          toolInput={effectiveToolInput}
          toolResult={initialToolResult}
          className="rounded-lg bg-field-fill"
          onToolCall={!readOnly && callPluginPage ? handleToolCall : undefined}
          onMessage={!readOnly && fillComposer ? handleMessage : undefined}
          onOpenLink={openExternalURL ? handleOpenLink : undefined}
        />
      )}
    </section>
  );
}
