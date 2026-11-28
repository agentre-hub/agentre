import * as React from "react";
import { GripVertical } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import type { OrgDragHandleBinding, OrgDropState } from "./drag-binding";
import { OrgIndentRails, orgRowPaddingLeft } from "./org-indent";
import type { OrgIndexRow } from "./org-index-model";
import { isOrgSystemAgent, type OrgSelection } from "./types";

/**
 * 索引里的一行 Agent。
 *
 * **一律同级**：下属 Agent 与主管平排，从属关系写在行内那句 `↳ 主管`，缩进只由所在
 * 部门决定（见 org-index-model.ts）。行自己不判定任何东西 —— 落点合不合法、现在瞄
 * 的是不是它，都是宿主算好了递进来的。
 *
 * 形态是**内缩的圆角块**（列表左右各留一段内边距，见宿主容器），不是通栏条：没有
 * 下边框、没有左竖条，选中靠底色 + `aria-current`（与会话索引同一套，规格
 * 2026-08-19「删掉两根左竖条」）。行高压到 ≈28px —— 18px 头像、单行、12px 名字；
 * 描述不进索引，它在详情里。
 */
export type OrgAgentRowProps = {
  row: OrgIndexRow;
  /** 缩进层数（组的 depth）。 */
  indent: number;
  selected: boolean;
  onSelect: (selection: OrgSelection) => void;
  /** 这一行现在是不是一个落点（决定 `data-drop-kind`）。 */
  droppable?: boolean;
  dropState?: OrgDropState;
  /** 整行的落点 ref。宿主不拖拽时不传。 */
  dropRef?: (node: HTMLElement | null) => void;
  /**
   * 拖拽柄。不传就画一个等宽的占位 —— 系统 Agent 不可拖动、以及根本没有拖拽的
   * 宿主，都走这一条：少画一个柄会让这一行的左缘比邻居往左缩，整列参差。
   */
  dragHandle?: OrgDragHandleBinding;
  /** 宿主自带的 Agent 头像。不给就用包内记号：预设 ▸ 图标 ▸ 首字母。 */
  avatar?: React.ReactNode;
  /**
   * 这个 Agent 现在还有缺口（如不能对话）的原因文案，宿主翻译好了递进来。给了就在
   * 名字后画一枚 6px status-waiting 点，并把原因并入选择按钮的可读名；不给则整行
   * 与此前一致（agentre-server 不传）。
   */
  gap?: string;
  /**
   * 行的密度。不传 = 桌面的单行；`"stacked"` = 两行档（手机）：第二行写「机器 · 后端」，
   * 有 `gap` 时第二行改写原因（可见文字，不再只有 aria-label 与 6px 点），无目标时写
   * 「无目标」。点照旧保留；整行命中区 ≥44px，行尾的后端名并入第二行不再重复。
   */
  density?: "default" | "stacked";
  /** 两行档第二行的机器名，宿主解析好递进来（本机 / 设备名）；不给就只写后端名。 */
  machine?: string;
};

export function OrgAgentRow({
  row,
  indent,
  selected,
  onSelect,
  droppable,
  dropState,
  dropRef,
  dragHandle,
  avatar,
  gap,
  density,
  machine,
}: OrgAgentRowProps) {
  const { t } = useUiTranslation();
  // 解构而不是留着 `dragHandle.` 前缀：把它的 ref 挂到 ref= 上会让整个绑定对象被
  // react-hooks/refs 视作 ref，之后连 attributes 都读不得（宿主那侧踩过同一条）。
  const {
    ref: handleRef,
    attributes: handleAttributes,
    listeners: handleListeners,
    onKeyDown: onHandleKeyDown,
  } = dragHandle ?? {};
  const agent = row.agent;
  // 引擎配置口径（宿主给了 engine 键）：行尾只写生效的配置名，解析不到就不写。
  const engineMode = agent.engine !== undefined;
  // 旧口径下行尾只画两种事实之一：宿主明说「一档执行目标都没有」，或者宿主喂了后端名。
  // 两者都没有就什么都不画 —— 「没喂」不是「没有」（见 types.ts 的 noExecTarget）。
  const noTarget = !engineMode && agent.noExecTarget === true;
  const tail = engineMode
    ? agent.engine?.name
    : noTarget
      ? t("org.index.noExecTarget")
      : agent.backend?.name;
  const stacked = density === "stacked";
  // 两行档的第二行：原因 > 引擎配置名 | 无目标 > 「机器 · 后端」。远端没解析出名字时不写机器。
  let second: string | undefined;
  let secondIsProblem = false;
  if (stacked) {
    if (gap) {
      second = gap;
      secondIsProblem = true;
    } else if (engineMode) {
      second = agent.engine?.name;
    } else if (noTarget) {
      second = t("org.index.noExecTarget");
      secondIsProblem = true;
    } else if (agent.backend) {
      second = machine
        ? t("org.index.machineBackend", {
            machine,
            backend: agent.backend.name,
          })
        : agent.backend.name;
    }
  }

  return (
    <div
      ref={dropRef}
      data-testid={`org-row-${agent.id}`}
      data-slot="org-index-row"
      data-agent-id={agent.id}
      // 下属与主管一律同级：缩进只由所在部门决定，从属关系写在行内。
      data-indent={indent}
      style={{ paddingLeft: orgRowPaddingLeft(indent) }}
      data-drop-kind={droppable ? "agent" : undefined}
      data-drop-state={dropState}
      aria-current={selected ? "true" : undefined}
      className={cn(
        // relative 是给缩进导引线的定位基准 —— 线在内容左边的空槽里，不压到字。
        "relative flex items-center gap-[7px] rounded-md py-[5px] pr-2 text-xs transition-colors",
        // hover 只发给未选中的行：同时挂两个底色时 `hover:` 那个级联上必胜，鼠标
        // 一停选中面就整块被顶掉（与 session-row 同一条）。
        !selected && "hover:bg-field-fill-hover",
        // 这一列在外框（chrome）上，外框上的选中项一律是「抬起」一档 raised，与
        // 会话行同一套（session-row.tsx）。非色相线索是名字字重与 aria-current。
        selected && "bg-raised",
        dropState === "valid" && "ring-2 ring-primary/60",
        dropState === "invalid" && "ring-2 ring-destructive",
      )}
    >
      <OrgIndentRails depth={indent} />
      {dragHandle ? (
        <button
          type="button"
          ref={handleRef}
          data-testid={`org-row-handle-${agent.id}`}
          aria-label={t("org.index.drag.agentHandle", { name: agent.name })}
          {...(handleAttributes ?? {})}
          {...(handleListeners ?? {})}
          onKeyDown={onHandleKeyDown}
          className="shrink-0 cursor-grab touch-none select-none rounded-sm text-muted-foreground hover:text-foreground focus-visible:focus-outline"
        >
          <GripVertical className="size-3.5" aria-hidden="true" />
        </button>
      ) : (
        <span className="size-3.5 shrink-0" aria-hidden="true" />
      )}
      <button
        type="button"
        data-testid={`org-row-select-${agent.id}`}
        aria-label={
          gap
            ? t("org.index.gapName", { name: agent.name, reason: gap })
            : undefined
        }
        onClick={() => onSelect({ kind: "agent", id: agent.id })}
        className={cn(
          "flex min-w-0 flex-1 items-center gap-[7px] text-left",
          stacked && "min-h-11",
        )}
      >
        {avatar ?? (
          <AgentAvatar
            name={agent.name}
            color={agent.avatarColor}
            iconKey={agent.avatarIcon}
            avatarDataUrl={agent.avatarDataUrl}
            size="xs"
            className="size-4.5 shrink-0 rounded-[4.5px] text-2xs"
          />
        )}
        <span className="flex min-w-0 flex-1 flex-col">
          <span
            className={cn(
              "truncate",
              selected && "font-medium text-primary-text",
            )}
          >
            {agent.name}
          </span>
          {second && (
            <span
              data-testid={`org-row-second-${agent.id}`}
              className={cn(
                "truncate text-2xs",
                secondIsProblem
                  ? "text-destructive-text"
                  : "text-muted-foreground",
              )}
            >
              {second}
            </span>
          )}
        </span>
        {gap && (
          <span
            aria-hidden="true"
            data-gap-dot
            className="inline-block size-1.5 shrink-0 rounded-full bg-status-waiting"
          />
        )}
        {row.reportsToName && (
          <span
            data-slot="org-row-reports-to"
            className="shrink-0 font-mono text-2xs text-muted-foreground"
          >
            {t("org.index.reportsToInline", { name: row.reportsToName })}
          </span>
        )}
        {isOrgSystemAgent(agent) && (
          <span
            data-slot="org-row-system-badge"
            className="shrink-0 rounded-sm bg-primary-soft px-1.5 text-2xs font-semibold text-primary-text"
          >
            {t("org.index.systemBadge")}
          </span>
        )}
        {tail && !stacked && (
          <span
            data-testid={`org-row-tail-${agent.id}`}
            className={cn(
              "shrink-0 text-2xs",
              noTarget ? "text-destructive-text" : "text-muted-foreground",
            )}
          >
            {tail}
          </span>
        )}
      </button>
    </div>
  );
}
