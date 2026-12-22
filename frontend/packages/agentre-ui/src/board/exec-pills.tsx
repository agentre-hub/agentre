import { Bot } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";

import { useTaskPillClass } from "./task-form-pills";
import type {
  BoardAgentOption,
  DevicePort,
  EngineProfilePort,
  ModelTargetPort,
} from "./exec-ports";

export interface TaskExecPillsProps {
  agentId: number | null;
  projectId: number | null;
  engineProfileId: number | null;
  agentOptions: BoardAgentOption[];
  onAgentChange: (agentId: number | null) => void;
  enginePort?: EngineProfilePort;
  devicePort?: DevicePort;
  modelTargetPort?: ModelTargetPort;
  disabled?: boolean;
}

/** 未选 Agent 时那几颗禁用 pill：形状照旧在，只是按不动。 */
function DisabledPill({ testId, label }: { testId: string; label: string }) {
  const pillClass = useTaskPillClass();
  return (
    <button type="button" data-testid={testId} disabled className={pillClass}>
      <span className="truncate text-muted-foreground">{label}</span>
    </button>
  );
}

/**
 * 「谁在哪台机器上用什么模型做它」。
 *
 * 三者有**由接口本身决定的依赖顺序**：设备要 `(agentId, projectId)` 才算得出
 * 候选，模型要用生效引擎的 backendType 过兼容判据。所以未选 Agent 时后两颗是禁用态，
 * 端口**根本不被调用** —— 让宿主拿着 `agentId: null` 去解析一遍再自己发现解不出来，
 * 等于把这条顺序在两端各写一遍。
 */
export function TaskExecPills({
  agentId,
  projectId,
  engineProfileId,
  agentOptions,
  onAgentChange,
  enginePort,
  devicePort,
  modelTargetPort,
  disabled,
}: TaskExecPillsProps) {
  const { t } = useUiTranslation();
  const agent = agentOptions.find((option) => option.id === agentId);
  const pillClass = useTaskPillClass();
  const context = {
    className: pillClass,
    agentId: agentId ?? 0,
    projectId,
    disabled,
  };

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <button
            type="button"
            data-testid="task-pill-agent"
            disabled={disabled}
            className={pillClass}
          >
            {agent ? (
              <AgentAvatar
                name={agent.name}
                color={agent.color}
                iconKey={agent.avatarIcon}
                avatarDataUrl={agent.avatarDataUrl}
                size="xs"
                className="size-3.5 shrink-0"
              />
            ) : (
              <Bot
                className="size-3 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
            )}
            <span className={cn("truncate", !agent && "text-muted-foreground")}>
              {agent?.name ?? t("board.form.noAgent")}
            </span>
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="max-h-64 overflow-y-auto">
          <DropdownMenuItem
            data-testid="task-agent-none"
            onSelect={() => onAgentChange(null)}
          >
            {t("board.form.noAgent")}
          </DropdownMenuItem>
          {agentOptions.map((option) => (
            <DropdownMenuItem
              key={option.id}
              data-testid={`task-agent-${option.id}`}
              onSelect={() => onAgentChange(option.id)}
            >
              <AgentAvatar
                name={option.name}
                color={option.color}
                iconKey={option.avatarIcon}
                avatarDataUrl={option.avatarDataUrl}
                size="xs"
                className="size-4 shrink-0"
              />
              {option.name}
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
      {agentId && enginePort ? (
        enginePort({ ...context, agentId })
      ) : (
        <DisabledPill testId="engine-pill" label={t("board.form.engine")} />
      )}
      {agentId && devicePort ? (
        devicePort({ ...context, agentId, engineProfileId })
      ) : (
        <DisabledPill testId="device-pill" label={t("board.form.device")} />
      )}
      {agentId && modelTargetPort ? (
        modelTargetPort({ ...context, agentId, engineProfileId })
      ) : (
        <DisabledPill testId="model-pill" label={t("board.form.model")} />
      )}
    </>
  );
}
