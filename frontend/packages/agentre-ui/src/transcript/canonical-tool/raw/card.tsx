import type { TFunction } from "i18next";
import * as React from "react";
import {
  ChevronRight,
  Copy,
  LoaderCircle,
  Terminal,
  Wrench,
} from "lucide-react";
import type { TranscriptBlock } from "../../dto";
import {
  CollapsibleCode,
  CollapsibleCodeParams,
  toolInputEntries,
} from "../../collapsible-code";
import {
  TranscriptCard,
  TranscriptCardBody,
  TranscriptCardHeader,
  TranscriptPill,
} from "../../transcript-card";
import { cn } from "../../../lib/utils";
import { copyTextWithToast } from "../../../lib/clipboard-toast";
import { statusConfig, type AgentStatus } from "../../agent-status";
import { summarizeRawTool } from "./summary";
import { useCollapsible } from "../../../hooks/use-collapsible";
import { useTranscriptBooleanState } from "../../transcript-ui-state";
import { isBackgroundRunningBlock } from "../../transcript-rows";
import { useUiTranslation } from "../../../i18n";
import { StatusMark } from "../../../ui/status-mark";

import {
  commandResultOf,
  isFailedCommandResult,
  type CommandResult,
} from "../command-result";
import type { CanonicalCardProps } from "../props";
import { useToolDisplayName } from "../use-tool-display-name";

import { ToolPermissionOverlay } from "./tool-permission-overlay";

// RawToolCard 是不进 canonical 集合的工具(Bash/Read/Glob/MCP 等)的兜底卡。
// 视觉等价于旧 ToolInvocationCard:折叠/展开 + 状态 pill + 参数表 + 错误染色 +
// command_execution 结果解析,但识别都走 input shape (input.command 存在 ⇒
// shell-shape),**不复活 name 硬集合** —— 那是 backend-specific 知识泄漏。
export const RawToolCard: React.FC<CanonicalCardProps> = ({
  toolBlock,
  resultBlock,
  cwd,
  sessionId,
  uiStateKey,
}) => {
  const { t } = useUiTranslation();
  const [expanded, setExpanded] = useTranscriptBooleanState(uiStateKey, false);
  const { mounted, onTransitionEnd } = useCollapsible(expanded);

  const toolName = toolBlock.toolName ?? "tool";
  const input = toolBlock.toolInput as Record<string, unknown> | undefined;
  const bgSubagent = (toolBlock as TranscriptBlock).subagent;
  // The 「后台运行」 pill is a "running in background right now" indicator. A
  // run_in_background Bash gets its tool_result (launch ACK) immediately, so we
  // can't key off hasResult — drive it off the background subagent's status,
  // with the same rule as the activity group's background count.
  const bgRunning = isBackgroundRunningBlock(toolBlock as TranscriptBlock);
  const bgTaskId = bgSubagent?.taskId ?? undefined;
  const isShellShape = typeof input?.command === "string";
  const shownName = useToolDisplayName(toolName);
  const toolLabel = isShellShape ? "Bash" : shownName;
  const ToolIcon = isShellShape ? Terminal : Wrench;

  const summary = React.useMemo(
    () => summarizeRawTool(toolName, input, { cwd }),
    [toolName, input, cwd],
  );

  const commandResult = React.useMemo(
    () => commandResultOf(resultBlock),
    [resultBlock],
  );
  const commandFailed = isFailedCommandResult(commandResult);

  const hasResult = !!resultBlock;
  const isError = !!resultBlock?.isError || commandFailed;
  const status: AgentStatus = isError
    ? "error"
    : hasResult
      ? "running"
      : "waiting";
  const pillConfig = statusConfig[status];

  // 成功不挂标记；失败有退出码时红三角后跟 exit N。
  const exitLabel =
    isError && typeof commandResult?.exitCode === "number"
      ? t("activity.row.exit", { code: commandResult.exitCode })
      : null;

  const perm = (toolBlock as TranscriptBlock).toolPermission;
  const showOverlay = perm && !perm.resolved;
  const allowedBadge = perm?.resolved && perm.allowed;

  const params = React.useMemo(() => toolInputEntries(input), [input]);
  const resultMeta = commandResult
    ? formatCommandMeta(commandResult, t)
    : hasResult
      ? null
      : t("canonical.raw.waitingResult");

  async function copyParams() {
    await copyTextWithToast(input ? JSON.stringify(input, null, 2) : "", {
      errorTitle: t("common.copyFailed"),
      successTitle: t("common.copied"),
    });
  }

  return (
    <TranscriptCard
      data-testid="raw-tool-card"
      aria-label={t("canonical.raw.aria", { tool: shownName })}
      tone={isError ? "error" : "default"}
      className="font-mono text-aux"
    >
      <TranscriptCardHeader
        onClick={() => setExpanded((v) => !v)}
        aria-expanded={expanded}
      >
        <ChevronRight
          className={cn(
            "size-3 shrink-0 text-muted-foreground transition-transform",
            expanded && "rotate-90",
          )}
          aria-hidden="true"
        />
        <ToolIcon
          className="size-3.5 shrink-0 text-primary-text"
          aria-hidden="true"
        />
        <span className="shrink-0 font-semibold text-primary-text">
          {toolLabel}
        </span>
        {summary && (
          <>
            <span className="text-muted-foreground">·</span>
            <span className="min-w-0 truncate text-muted-foreground">
              {summary}
            </span>
          </>
        )}
        <span className="min-w-0 flex-1" />
        {bgRunning && (
          <TranscriptPill
            data-testid="bg-running-pill"
            className="rounded-full"
          >
            <LoaderCircle
              className="size-2.5 animate-spin"
              aria-hidden="true"
            />
            {t("canonical.raw.backgroundRunning")}
            {bgTaskId && (
              <>
                <span className="opacity-50">·</span>
                <span className="font-mono">{bgTaskId}</span>
              </>
            )}
          </TranscriptPill>
        )}
        {allowedBadge && (
          // 徽标就是盾牌图标本身；本会话始终允许时后跟灰字「本会话」。
          <span
            title={t("canonical.raw.approvedTitle")}
            className="inline-flex shrink-0 items-center gap-1 text-meta text-muted-foreground"
          >
            <StatusMark state="allowed" />
            {perm?.alwaysAllow && <span>{t("statusScope.thisSession")}</span>}
          </span>
        )}
        {!hasResult && !isError && <StatusMark state="running" />}
        {isError && (
          <span className="inline-flex shrink-0 items-center gap-1 text-meta text-destructive-text">
            <StatusMark state="failed" />
            {exitLabel}
          </span>
        )}
      </TranscriptCardHeader>
      <div
        aria-hidden={!expanded}
        onTransitionEnd={onTransitionEnd}
        className="grid transition-[grid-template-rows] duration-200 ease-out motion-reduce:transition-none"
        style={{ gridTemplateRows: expanded ? "1fr" : "0fr" }}
      >
        <div className="min-h-0 overflow-hidden">
          {mounted ? (
            <TranscriptCardBody
              data-selectable-text="true"
              className="flex flex-col gap-3"
            >
              <Section
                label={t("canonical.raw.sections.params")}
                meta={
                  params.length > 0
                    ? t("canonical.code.paramCount", { count: params.length })
                    : undefined
                }
                actions={
                  params.length > 0 ? (
                    <button
                      type="button"
                      onClick={() => void copyParams()}
                      className="inline-flex items-center gap-1 rounded bg-button-fill px-1.5 py-0.5 font-sans text-meta text-muted-foreground transition-colors hover:bg-button-fill-hover"
                    >
                      <Copy className="size-3" aria-hidden="true" />
                      {t("canonical.code.copyAll")}
                    </button>
                  ) : undefined
                }
              >
                {params.length === 0 ? (
                  <div className="text-muted-foreground">
                    {t("canonical.raw.emptyParams")}
                  </div>
                ) : (
                  <CollapsibleCodeParams
                    entries={params}
                    testIdPrefix={
                      uiStateKey ? `${uiStateKey}:param` : undefined
                    }
                  />
                )}
              </Section>
              <Section
                label={t("canonical.raw.sections.result")}
                meta={
                  resultMeta ? (
                    <span
                      className={
                        !hasResult ? pillConfig.textClassName : undefined
                      }
                    >
                      {resultMeta}
                    </span>
                  ) : null
                }
              >
                <div className="flex flex-col gap-1">
                  {commandResult ? (
                    commandResult.output ? (
                      <CollapsibleCode
                        value={commandResult.output}
                        surface={isError ? "destructive" : "muted"}
                        bodyClassName="rounded-sm px-2.5 py-2"
                      />
                    ) : (
                      <div className="rounded-sm bg-muted/40 px-2.5 py-2 text-muted-foreground">
                        {t("canonical.raw.emptyOutput")}
                      </div>
                    )
                  ) : hasResult ? (
                    resultBlock?.text ? (
                      <CollapsibleCode
                        value={resultBlock.text}
                        surface={isError ? "destructive" : "muted"}
                        bodyClassName="rounded-sm px-2.5 py-2"
                      />
                    ) : (
                      <div className="rounded-sm bg-muted/40 px-2.5 py-2 text-muted-foreground">
                        {t("canonical.raw.emptyResult")}
                      </div>
                    )
                  ) : (
                    <div className="rounded-sm bg-muted/40 px-2.5 py-2 text-muted-foreground">
                      {"—"}
                    </div>
                  )}
                </div>
              </Section>
            </TranscriptCardBody>
          ) : null}
        </div>
      </div>
      {showOverlay && perm && (
        <ToolPermissionOverlay
          payload={{ requestId: perm.requestId, toolName: perm.toolName }}
          sessionId={sessionId}
        />
      )}
    </TranscriptCard>
  );
};

function Section({
  children,
  label,
  meta,
  actions,
}: {
  children: React.ReactNode;
  label: string;
  meta?: React.ReactNode;
  actions?: React.ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-center gap-2">
        <span className="font-sans text-meta font-semibold text-muted-foreground">
          {label}
        </span>
        {meta ? (
          <span className="font-mono text-meta text-muted-foreground">
            {meta}
          </span>
        ) : null}
        <span className="min-w-0 flex-1" />
        {actions}
      </div>
      {children}
    </div>
  );
}

function formatCommandMeta(result: CommandResult, t: TFunction): string {
  const parts: string[] = [];
  if (typeof result.exitCode === "number")
    parts.push(t("activity.row.exit", { code: result.exitCode }));
  if (result.status) parts.push(result.status);
  return parts.join(" · ");
}
