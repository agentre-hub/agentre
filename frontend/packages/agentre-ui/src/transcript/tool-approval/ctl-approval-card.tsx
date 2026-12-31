import * as React from "react";
import { Check, ShieldAlert, X } from "lucide-react";

import { Button } from "../../ui/button";
import { StatusMark, type StatusMarkState } from "../../ui/status-mark";
import { cn } from "../../lib/utils";
import { useUiTranslation } from "../../i18n";
import type { TranscriptBlockToolApproval } from "../dto";
import { useTranscriptPorts } from "../ports-context";
import { TranscriptCard, TranscriptCardBody } from "../transcript-card";

// CtlApprovalCard 渲染 toolKey="ctl" 的「变更清单卡」(spec 2026-09-22 决策 6,
// mockup CtlApprovalCard/ChangeRow)。agrctl 一次写命令对应一张卡:完整命令行
// + 每条变更的操作/类型/名字/字段前后值,密钥字段只写「已更新（值不显示）」,
// 带 --cascade 的删除写明连带删除的子部门/Agent 数。
//
// 与 ToolApprovalCard(旧 JSON 卡)不同:命令行 + 变更清单在任何 status 下都
// 渲染(方便已批准/已拒绝之后回看批的是什么),批准/拒绝按钮或结果文本另外
// 追加在下方——这与 mockup 的布局一致。
//
// ToolInput 的形状对应 Go 端 internal/pkg/transcript/blocks.CtlApprovalInput:
// { command, changes: [{ op, kind, id?, name, fields?: [{field,before?,after?,
// secret?}], cascade?: {departments,agents} }] }。id 在 JSON 里是数字
// (Go 侧 `json:"id,omitempty"`),create 时缺席。

// 写入是 create / update / delete;run / dry_run 是自动化运行卡的两种动作
// (`agrctl run automation [--dry-run]`),它们不改变任何定义,也不在写入词表里。
export type CtlApprovalOp = "create" | "update" | "delete" | "run" | "dry_run";

// Kind 是后端持久化的英文标识(agent/department/project/provider/model/engine/memory/
// app/automation);展示态的本地化文案由 kindLabel() 查表得到,未知取值原样兜底显示。
export type CtlApprovalKind =
  | "agent"
  | "department"
  | "project"
  | "provider"
  | "model"
  | "engine"
  | "memory"
  | "app"
  | "automation"
  | (string & {});

export interface CtlApprovalField {
  field: string;
  before?: string;
  after?: string;
  secret?: boolean;
}

export interface CtlApprovalCascade {
  departments: number;
  agents: number;
}

export interface CtlApprovalChange {
  op: CtlApprovalOp;
  kind: CtlApprovalKind;
  id?: number;
  name: string;
  fields?: CtlApprovalField[];
  cascade?: CtlApprovalCascade;
}

export interface CtlApprovalInput {
  command: string;
  changes: CtlApprovalChange[];
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isCtlApprovalField(value: unknown): value is CtlApprovalField {
  if (!isPlainObject(value)) return false;
  if (typeof value.field !== "string") return false;
  if (value.before !== undefined && typeof value.before !== "string")
    return false;
  if (value.after !== undefined && typeof value.after !== "string")
    return false;
  if (value.secret !== undefined && typeof value.secret !== "boolean")
    return false;
  return true;
}

function isCtlApprovalCascade(value: unknown): value is CtlApprovalCascade {
  return (
    isPlainObject(value) &&
    typeof value.departments === "number" &&
    typeof value.agents === "number"
  );
}

function isCtlApprovalChange(value: unknown): value is CtlApprovalChange {
  if (!isPlainObject(value)) return false;
  if (
    value.op !== "create" &&
    value.op !== "update" &&
    value.op !== "delete" &&
    value.op !== "run" &&
    value.op !== "dry_run"
  )
    return false;
  if (typeof value.kind !== "string") return false;
  if (typeof value.name !== "string") return false;
  if (value.id !== undefined && typeof value.id !== "number") return false;
  if (value.fields !== undefined) {
    if (!Array.isArray(value.fields) || !value.fields.every(isCtlApprovalField))
      return false;
  }
  if (value.cascade !== undefined && !isCtlApprovalCascade(value.cascade))
    return false;
  return true;
}

// parseCtlApprovalInput 校验并还原 CtlApprovalInput;拿到损坏、或形状不是这份载荷
// 的输入时返回 null,调用方(ToolApprovalCard 路由)据此兜底回纯 JSON 卡——不让一条
// 读不懂的审批卡变成白屏。
export function parseCtlApprovalInput(
  toolInput: Record<string, unknown> | undefined,
): CtlApprovalInput | null {
  if (!isPlainObject(toolInput)) return null;
  if (typeof toolInput.command !== "string") return null;
  if (!Array.isArray(toolInput.changes)) return null;
  if (!toolInput.changes.every(isCtlApprovalChange)) return null;
  return {
    command: toolInput.command,
    changes: toolInput.changes,
  };
}

// isCtlAutomationRun 判断一份变更清单是否全部为自动化运行动作（run / dry_run）。
// 空清单、非数组或含任意写入 / 畸形项时一律返回 false，保持既有「配置变更 / 修改配置」
// 兜底文案；会话内卡片头、桌面端外部审批弹窗标题与系统通知共用这一处判定。
export function isCtlAutomationRun(
  changes: ReadonlyArray<CtlApprovalChange> | null | undefined,
): boolean {
  if (!Array.isArray(changes) || changes.length === 0) return false;
  return changes.every(
    (change) =>
      isCtlApprovalChange(change) &&
      (change.op === "run" || change.op === "dry_run"),
  );
}

// 已决审批的 status 字符串 → 状态标记。pending 由调用方先行排除;
// 除 approved / expired 外的已决状态(denied 及未知值)一律按拒绝显示。
export function approvalMarkState(status: string): StatusMarkState {
  if (status === "approved") return "approved";
  if (status === "expired") return "expired";
  return "denied";
}

// 写入的动作各有一个状态图标;运行卡没有对应的图标,用文字徽标(见 OpBadge)。
const writeOpMarkState = {
  create: "created",
  update: "updated",
  delete: "deleted",
} as const satisfies Record<"create" | "update" | "delete", StatusMarkState>;

// OpBadge 是运行卡的 op 徽标:「运行 / 试运行」不在写入的 create / update / delete 词表里,
// 也不该借修改 / 删除的图标让人以为在改配置——它要自己的本地化文字。
function OpBadge({ op }: { op: "run" | "dry_run" }) {
  const { t } = useUiTranslation();
  return (
    <span
      className={cn(
        "rounded-sm px-1.5 py-0.5 text-aux font-medium",
        op === "run"
          ? "bg-primary/10 text-primary-text"
          : "bg-muted text-muted-foreground",
      )}
    >
      {op === "run" ? t("ctlApproval.op.run") : t("ctlApproval.op.dry_run")}
    </span>
  );
}

function useCtlApprovalLabels() {
  const { t } = useUiTranslation();

  const kindLabel = React.useCallback(
    (kind: CtlApprovalKind): string => {
      switch (kind) {
        case "agent":
          return t("ctlApproval.kind.agent");
        case "department":
          return t("ctlApproval.kind.department");
        case "project":
          return t("ctlApproval.kind.project");
        case "provider":
          return t("ctlApproval.kind.provider");
        case "model":
          return t("ctlApproval.kind.model");
        case "engine":
          return t("ctlApproval.kind.engine");
        case "memory":
          return t("ctlApproval.kind.memory");
        case "app":
          return t("ctlApproval.kind.app");
        case "automation":
          return t("ctlApproval.kind.automation");
        default:
          return kind;
      }
    },
    [t],
  );

  // fieldLabel 是字段名的本地化标签。表里没有的字段(供应商的 baseURL、API key 之类)原样
  // 显示 ctl 契约里的名字——这里只收两端都要读的文案,不猜其它资源的意思。
  const fieldLabel = React.useCallback(
    (field: string): string => {
      switch (field) {
        case "name":
          return t("ctlApproval.field.name");
        case "enabled":
          return t("ctlApproval.field.enabled");
        case "executionDevice":
          return t("ctlApproval.field.executionDevice");
        case "scheduleEnabled":
          return t("ctlApproval.field.scheduleEnabled");
        case "cron":
          return t("ctlApproval.field.cron");
        case "timezone":
          return t("ctlApproval.field.timezone");
        case "sourceEnabled":
          return t("ctlApproval.field.sourceEnabled");
        case "interpreter":
          return t("ctlApproval.field.interpreter");
        case "interpreterPath":
          return t("ctlApproval.field.interpreterPath");
        case "script":
          return t("ctlApproval.field.script");
        case "env":
          return t("ctlApproval.field.env");
        case "projectId":
          return t("ctlApproval.field.projectId");
        case "agentId":
          return t("ctlApproval.field.agentId");
        case "engineId":
          return t("ctlApproval.field.engineId");
        case "device":
          return t("ctlApproval.field.device");
        case "providerId":
          return t("ctlApproval.field.providerId");
        case "modelId":
          return t("ctlApproval.field.modelId");
        case "permissionMode":
          return t("ctlApproval.field.permissionMode");
        case "prompt":
          return t("ctlApproval.field.prompt");
        default:
          return field;
      }
    },
    [t],
  );

  return { kindLabel, fieldLabel };
}

// FieldValue 渲染一个字段的展示值。脚本与多行提示词是批准的人真正要看的东西:换行原样留着
// (whitespace-pre-wrap)、限高滚动,而不是挤成一行或被截掉;单行值仍然行内显示。
function FieldValue({
  field,
  value,
  struck,
}: {
  field: string;
  value: string;
  struck?: boolean;
}) {
  const multiline = value.includes("\n");
  return (
    <span
      data-testid={struck ? `ctl-field-before-${field}` : `ctl-field-${field}`}
      className={cn(
        "font-mono",
        multiline
          ? "block max-h-48 w-full overflow-auto whitespace-pre-wrap break-words rounded-sm bg-muted px-1.5 py-1"
          : "inline",
        struck && "text-muted-foreground line-through",
      )}
    >
      {value}
    </span>
  );
}

// ChangeRow 渲染一条变更:操作徽标 + 类型 + 名字,展开的字段前后值,以及
// 级联删除的连带数量。密钥字段(secret===true)永远不渲染 before/after,
// 无论后端是否误把值带进来——前端多一层防线,不只信 Hard invariant 1。
function ChangeRow({ change }: { change: CtlApprovalChange }) {
  const { t } = useUiTranslation();
  const { kindLabel, fieldLabel } = useCtlApprovalLabels();

  return (
    <li className="flex flex-col gap-1 py-2 first:pt-0 last:pb-0">
      <div className="flex items-center gap-2">
        {change.op === "run" || change.op === "dry_run" ? (
          <OpBadge op={change.op} />
        ) : (
          <StatusMark state={writeOpMarkState[change.op]} />
        )}
        <span className="text-aux text-muted-foreground">
          {kindLabel(change.kind)}
        </span>
        <span className="font-mono text-sm font-medium">{change.name}</span>
      </div>
      {change.fields && change.fields.length > 0 && (
        <ul className="ml-1 flex flex-col gap-0.5 pl-3 font-mono text-aux">
          {change.fields.map((field) => (
            <li key={field.field} className="flex flex-wrap gap-x-1.5">
              <span className="text-muted-foreground">
                {fieldLabel(field.field)}:
              </span>
              {field.secret ? (
                <span className="italic text-muted-foreground">
                  {t("ctlApproval.secretUpdated")}
                </span>
              ) : (
                <>
                  {field.before !== undefined && (
                    <>
                      <FieldValue
                        field={field.field}
                        value={field.before}
                        struck
                      />
                      <span className="text-muted-foreground">→</span>
                    </>
                  )}
                  {field.after !== undefined && (
                    <FieldValue field={field.field} value={field.after} />
                  )}
                </>
              )}
            </li>
          ))}
        </ul>
      )}
      {change.cascade && (
        <p className="ml-1 pl-3 text-aux text-muted-foreground">
          {t("ctlApproval.cascade", {
            departments: change.cascade.departments,
            agents: change.cascade.agents,
          })}
        </p>
      )}
    </li>
  );
}

export interface CtlChangeListProps {
  changes: CtlApprovalChange[];
}

// CtlChangeList 是命令行之外的纯展示部分——只吃 changes,不碰会话/审批状态。
// 桌面端全局审批弹窗(外部调用,后续任务)与这张会话内卡片共用同一份渲染,
// 差的只是外壳(TranscriptCard vs. DialogShell)。
export function CtlChangeList({ changes }: CtlChangeListProps) {
  return (
    <ul className="flex flex-col gap-2">
      {changes.map((change) => (
        <ChangeRow
          key={change.kind + change.id + change.name}
          change={change}
        />
      ))}
    </ul>
  );
}

export interface CtlApprovalCardProps {
  approval: TranscriptBlockToolApproval;
  sessionId: number;
  input: CtlApprovalInput;
}

export function CtlApprovalCard({
  approval,
  sessionId,
  input,
}: CtlApprovalCardProps) {
  const { t } = useUiTranslation();
  const ports = useTranscriptPorts();
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);

  const isPending = approval.status === "pending";
  const isApproved = approval.status === "approved";
  const isAutomationRun = isCtlAutomationRun(input.changes);

  const answer = async (decision: "once" | "deny") => {
    if (!approval.requestId || submitting) return;
    setError(null);
    setSubmitting(true);
    try {
      // 同一个端口,和其他审批卡走的是同一套唤醒机制,按 requestId 路由;
      // 接到哪个后端(桌面端 chat_svc / server 端 relay)由宿主决定。
      await ports.answerToolApproval({
        sessionId,
        requestId: approval.requestId,
        decision,
      });
    } catch {
      setError(t("toolApproval.submitFailed"));
      setSubmitting(false);
    }
  };

  return (
    <TranscriptCard
      data-testid="ctl-approval-card"
      data-selectable-text="true"
      className={cn(
        "text-card-foreground",
        !isPending && !isApproved
          ? "bg-destructive-soft"
          : "bg-status-waiting-bg",
      )}
    >
      <div className="flex items-center gap-2 px-3.5 py-2.5">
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
        <span className="font-medium">
          {isAutomationRun ? t("ctlApproval.runTitle") : t("ctlApproval.title")}
        </span>
        {isPending && (
          <span className="text-aux text-muted-foreground">
            {t("ctlApproval.needsApproval")}
          </span>
        )}
        {!isPending && (
          <StatusMark
            state={approvalMarkState(approval.status)}
            className="ml-auto"
          />
        )}
      </div>

      <TranscriptCardBody className="flex flex-col gap-2">
        <code className="w-fit max-w-full break-all rounded-sm bg-muted px-1.5 py-0.5 font-mono text-aux text-muted-foreground">
          {input.command}
        </code>
        <CtlChangeList changes={input.changes} />
      </TranscriptCardBody>

      {isPending ? (
        <TranscriptCardBody className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={submitting} onClick={() => answer("once")}>
            <Check className="mr-1 h-3.5 w-3.5" />
            {t("toolApproval.approve")}
          </Button>
          <Button
            size="sm"
            variant="outline"
            disabled={submitting}
            onClick={() => answer("deny")}
          >
            <X className="mr-1 h-3.5 w-3.5" />
            {t("toolApproval.deny")}
          </Button>
          {error && (
            <span className="text-aux text-destructive-text">{error}</span>
          )}
        </TranscriptCardBody>
      ) : approval.result ? (
        <TranscriptCardBody className="text-aux text-muted-foreground">
          {approval.result}
        </TranscriptCardBody>
      ) : null}
    </TranscriptCard>
  );
}
