import * as React from "react";
import { Check, ShieldAlert, X } from "lucide-react";

import { Button } from "../../ui/button";
import { StatusMark } from "../../ui/status-mark";
import { cn } from "../../lib/utils";
import { useUiTranslation } from "../../i18n";
import {
  ApprovalKeycap,
  useApprovalKeys,
} from "../canonical-tool/tool-permission/approval-keys";
import { CollapsibleCode } from "../collapsible-code";
import type {
  ToolApprovalDecisionDTO,
  TranscriptBlockToolApproval,
} from "../dto";
import { PluginIcon } from "../plugin-icon";
import { useTranscriptPorts } from "../ports-context";
import { TranscriptCard, TranscriptCardBody } from "../transcript-card";
import {
  approvalMarkState,
  CtlApprovalCard,
  parseCtlApprovalInput,
} from "./ctl-approval-card";

// ToolApprovalCard 渲染 agent 内置写工具(org_create_department / org_update_agent /
// ...)的审批卡。视觉对齐 canonical-tool/tool-permission/card.tsx,但走
// 独立组件,按 block.type==="tool_approval" 直接路由(不进 CanonicalToolRouter)。
// toolKey 标识来源工具,供标题/文案与 approved 后处理选择。
//
// status 自身就是 truth:
//   - "pending":渲染入参 pre 块 + 批准/拒绝按钮
//   - "approved"|"denied"|"expired":渲染只读徽标 + result 文本(动态内容原样展示)
// 后端 finalize 已把悬空 pending 落成 expired,前端不按会话活跃度自行推断。
const COLLAPSE_INPUT_MAX_LINES = 6;
const COLLAPSE_INPUT_MAX_CHARS = 240;

function isLongToolInput(formatted: string): boolean {
  if (formatted.length > COLLAPSE_INPUT_MAX_CHARS) return true;
  let lines = 1;
  for (let i = 0; i < formatted.length; i += 1) {
    if (formatted.charCodeAt(i) === 10) {
      lines += 1;
      if (lines > COLLAPSE_INPUT_MAX_LINES) return true;
    }
  }
  return false;
}

function previewToolInput(formatted: string): string {
  const lines = formatted.split("\n");
  const clippedLines = lines.slice(0, COLLAPSE_INPUT_MAX_LINES).join("\n");
  if (clippedLines.length > COLLAPSE_INPUT_MAX_CHARS) {
    return `${clippedLines.slice(0, COLLAPSE_INPUT_MAX_CHARS)}…`;
  }
  return lines.length > COLLAPSE_INPUT_MAX_LINES
    ? `${clippedLines}\n…`
    : clippedLines;
}

type Translate = ReturnType<typeof useUiTranslation>["t"];

function resolvedDecisionLabel(
  decision: string | undefined,
  t: Translate,
): string | null {
  switch (decision) {
    case "once":
      return t("toolApproval.resolvedOnce");
    case "session":
      return t("toolApproval.resolvedSession");
    case "always":
      return t("toolApproval.resolvedAlways");
    case "deny":
      return t("toolApproval.resolvedDeny");
    default:
      return null;
  }
}

export const ToolApprovalCard: React.FC<{
  approval: TranscriptBlockToolApproval;
  sessionId: number;
}> = ({ approval, sessionId }) => {
  const { t } = useUiTranslation();
  const ports = useTranscriptPorts();
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [inputExpanded, setInputExpanded] = React.useState(false);

  const isPending = approval.status === "pending";
  const isApproved = approval.status === "approved";
  const offers = approval.offers ?? [];
  const hasSessionOffer = offers.includes("session");
  const hasAlwaysOffer = offers.includes("always");
  const hasMultiOffer = hasSessionOffer || hasAlwaysOffer;
  const isPluginApproval = Boolean(
    approval.pluginName ||
    approval.pluginSyncId ||
    approval.toolKey === "plugin",
  );

  const answer = async (allow: boolean, decision?: ToolApprovalDecisionDTO) => {
    if (!approval.requestId || submitting) return;
    setError(null);
    setSubmitting(true);
    try {
      // 所有内置写工具与插件审批统一走同一个端口,按 requestId 路由唤醒;
      // 接到哪个后端(桌面端 chat_svc / server 端 relay)由宿主决定。
      await ports.answerToolApproval(
        decision
          ? { sessionId, requestId: approval.requestId, allow, decision }
          : { sessionId, requestId: approval.requestId, allow },
      );
    } catch {
      // 应答失败:切回可重试态并把错误文案露出来(对齐 tool-permission 卡的内联 error
      // 呈现,不用 toast)。决议落库与唤醒挂起 MCP 调用由后端保证。
      setError(t("toolApproval.submitFailed"));
      setSubmitting(false);
    }
  };

  // 插件审批与工具授权卡同一套按键;agent 内置写工具的审批保持只点按钮。
  const { allowRef, cardProps } = useApprovalKeys({
    pending: isPending && isPluginApproval,
    busy: submitting,
    onAllow: () => void answer(true, hasMultiOffer ? "once" : undefined),
    onDeny: () => void answer(false, hasMultiOffer ? "deny" : undefined),
  });

  // toolKey="ctl" 分派给方案 B「变更清单卡」(spec 2026-09-22 决策 6)。
  // 解析不出合法 CtlApprovalInput(损坏、或载荷不是这个形状)时穿透到下面的
  // 纯 JSON 卡渲染——照样看得见内容,不炸不空白。
  const ctlInput =
    approval.toolKey === "ctl"
      ? parseCtlApprovalInput(approval.toolInput)
      : null;
  if (ctlInput) {
    return (
      <CtlApprovalCard
        approval={approval}
        sessionId={sessionId}
        input={ctlInput}
      />
    );
  }

  const inputJson = approval.toolInput
    ? JSON.stringify(approval.toolInput, null, 2)
    : "";
  const collapsibleLongInput =
    (hasMultiOffer || isPluginApproval) && isLongToolInput(inputJson);
  const visibleInputJson =
    collapsibleLongInput && !inputExpanded
      ? previewToolInput(inputJson)
      : inputJson;
  const decisionLabel = !isPending
    ? resolvedDecisionLabel(approval.decision, t)
    : null;

  return (
    <TranscriptCard
      data-testid="tool-approval-card"
      data-selectable-text="true"
      {...cardProps}
      className={cn(
        "text-card-foreground",
        !isPending && !isApproved
          ? "bg-destructive-soft"
          : "bg-status-waiting-bg",
      )}
    >
      {/* 静态标题行,非交互(该卡没有折叠/展开),不套 TranscriptCardHeader —— 那是
      个 <button>,套上会制造"可点击"的假象。仅手动把内边距对齐到 px-3.5 py-2.5,
      与其它卡片头视觉对齐。 */}
      <div className="flex flex-wrap items-center gap-2 px-3.5 py-2.5">
        {isPluginApproval ? (
          <>
            <PluginIcon
              icon={approval.pluginIcon}
              name={approval.pluginName}
              size="sm"
            />
            {approval.pluginName ? (
              <span data-copyable-control-text="true" className="font-medium">
                {approval.pluginName}
              </span>
            ) : null}
            <span
              data-copyable-control-text="true"
              className="font-mono text-aux text-muted-foreground"
            >
              {approval.toolName}
            </span>
          </>
        ) : (
          <>
            <ShieldAlert
              className={cn(
                "h-4 w-4 shrink-0",
                isPending
                  ? "text-status-waiting"
                  : isApproved
                    ? "text-status-running"
                    : "text-destructive",
              )}
            />
            <span data-copyable-control-text="true" className="font-medium">
              {t(`toolApproval.tools.${approval.toolName}`, {
                defaultValue: approval.toolName,
              })}
            </span>
            <span className="text-aux text-muted-foreground">
              {t("toolApproval.title")}
            </span>
          </>
        )}
        <span
          role="status"
          aria-live="polite"
          className={
            isPending
              ? "sr-only"
              : "ml-auto flex items-center gap-1.5 text-2xs text-muted-foreground"
          }
        >
          {!isPending ? (
            <>
              {decisionLabel ? <span>{decisionLabel}</span> : null}
              {approval.answeredBy ? (
                <span>
                  {t("toolApproval.answeredBy", { by: approval.answeredBy })}
                </span>
              ) : null}
              <StatusMark state={approvalMarkState(approval.status)} />
            </>
          ) : null}
        </span>
      </div>

      {isPending && inputJson && (
        <TranscriptCardBody className="flex flex-col gap-1.5">
          <CollapsibleCode
            value={visibleInputJson}
            showCopy={!collapsibleLongInput || inputExpanded}
            surface="muted"
            bodyClassName="rounded-sm px-2.5 py-2"
          />
          {collapsibleLongInput ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="w-fit px-1.5 text-2xs text-muted-foreground"
              aria-expanded={inputExpanded}
              onClick={() => setInputExpanded((prev) => !prev)}
            >
              {inputExpanded
                ? t("toolApproval.collapseInput")
                : t("toolApproval.expandInput")}
            </Button>
          ) : null}
        </TranscriptCardBody>
      )}

      {isPending ? (
        <TranscriptCardBody className="flex flex-wrap items-center gap-2">
          {hasMultiOffer ? (
            <>
              {offers.includes("once") || offers.length === 0 ? (
                <Button
                  ref={allowRef}
                  size="sm"
                  disabled={submitting}
                  onClick={() => answer(true, "once")}
                >
                  <Check className="mr-1 h-3.5 w-3.5" />
                  {t("canonical.toolPermission.allowOnce")}
                  {isPluginApproval ? (
                    <ApprovalKeycap primary>↵</ApprovalKeycap>
                  ) : null}
                </Button>
              ) : null}
              {hasSessionOffer ? (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={submitting}
                  onClick={() => answer(true, "session")}
                >
                  {t("canonical.toolPermission.allowSession")}
                </Button>
              ) : null}
              {hasAlwaysOffer ? (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={submitting}
                  onClick={() => answer(true, "always")}
                >
                  {t("toolApproval.allowAlways")}
                </Button>
              ) : null}
              <Button
                size="sm"
                variant="ghost"
                className="text-destructive-text"
                disabled={submitting}
                onClick={() => answer(false, "deny")}
              >
                <X className="mr-1 h-3.5 w-3.5" />
                {t("toolApproval.deny")}
                {isPluginApproval ? <ApprovalKeycap>Esc</ApprovalKeycap> : null}
              </Button>
            </>
          ) : (
            <>
              <Button
                ref={allowRef}
                size="sm"
                disabled={submitting}
                onClick={() => answer(true)}
              >
                <Check className="mr-1 h-3.5 w-3.5" />
                {isPluginApproval ? (
                  <>
                    {t("canonical.toolPermission.allowOnce")}
                    <ApprovalKeycap primary>↵</ApprovalKeycap>
                  </>
                ) : (
                  t("toolApproval.approve")
                )}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-destructive-text"
                disabled={submitting}
                onClick={() => answer(false)}
              >
                <X className="mr-1 h-3.5 w-3.5" />
                {t("toolApproval.deny")}
                {isPluginApproval ? <ApprovalKeycap>Esc</ApprovalKeycap> : null}
              </Button>
            </>
          )}
          {error && (
            <span role="alert" className="text-aux text-destructive-text">
              {error}
            </span>
          )}
        </TranscriptCardBody>
      ) : approval.result ? (
        <TranscriptCardBody className="text-aux text-muted-foreground">
          {approval.result}
        </TranscriptCardBody>
      ) : null}
    </TranscriptCard>
  );
};
