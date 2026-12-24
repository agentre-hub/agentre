import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";

import type { RecentCombo } from "./recents";
import {
  visibleRecentCombos,
  type NewConversationAgent,
  type NewConversationProject,
} from "./selection";

export function RecentComboChips(props: {
  combos: readonly RecentCombo[];
  agents: readonly NewConversationAgent[];
  projects: readonly NewConversationProject[];
  selected: { agentId: string; projectId: string };
  onPick(combo: RecentCombo): void;
  layout: "chips" | "rows";
  disabled?: boolean;
}) {
  const { t } = useUiTranslation();
  const combos = visibleRecentCombos(
    props.combos,
    props.agents,
    props.projects,
  );
  if (combos.length === 0) return null;

  const agentById = new Map(
    props.agents.map((agent) => [agent.id, agent] as const),
  );
  const projectName = (projectId: string) =>
    projectId === ""
      ? t("newConversation.project.none")
      : (props.projects.find((project) => project.id === projectId)?.name ??
        t("newConversation.project.chipFallback"));

  if (props.layout === "rows") {
    return (
      <div className="flex flex-col">
        <h2 className="px-3 pb-1 text-xs font-normal text-muted-foreground">
          {t("newConversation.recents.heading")}
        </h2>
        <div className="flex flex-col gap-1">
          {combos.map((combo) => {
            const agent = agentById.get(combo.agentId);
            if (!agent) return null;
            const selected =
              combo.agentId === props.selected.agentId &&
              combo.projectId === props.selected.projectId;
            return (
              <button
                key={`${combo.agentId}\u0000${combo.projectId}`}
                type="button"
                aria-pressed={selected}
                disabled={props.disabled}
                onClick={() => props.onPick(combo)}
                className={cn(
                  "flex min-h-13 w-full cursor-pointer items-center gap-3 rounded-xl px-3 text-left text-sm outline-none transition-colors focus-visible:focus-outline-inset disabled:cursor-not-allowed disabled:opacity-50",
                  selected && "bg-field-fill",
                )}
              >
                <AgentAvatar
                  name={agent.name}
                  color={agent.color}
                  iconKey={agent.iconKey}
                  size="sm"
                />
                <span className="min-w-0 flex-1 truncate">{agent.name}</span>
                <span className="shrink-0 text-xs text-muted-foreground">
                  {projectName(combo.projectId)}
                </span>
              </button>
            );
          })}
        </div>
      </div>
    );
  }

  return (
    <div className="flex flex-wrap justify-center gap-1.5">
      {combos.map((combo) => {
        const agent = agentById.get(combo.agentId);
        if (!agent) return null;
        const selected =
          combo.agentId === props.selected.agentId &&
          combo.projectId === props.selected.projectId;
        return (
          <button
            key={`${combo.agentId}\u0000${combo.projectId}`}
            type="button"
            aria-pressed={selected}
            disabled={props.disabled}
            onClick={() => props.onPick(combo)}
            className={cn(
              "inline-flex h-8 shrink-0 cursor-pointer items-center gap-1.5 rounded-full pr-3 pl-1.5 text-xs outline-none transition-colors focus-visible:focus-outline disabled:cursor-not-allowed disabled:opacity-50",
              selected
                ? "bg-primary-soft text-primary-text"
                : "bg-button-fill hover:bg-button-fill-hover",
            )}
          >
            <AgentAvatar
              name={agent.name}
              color={agent.color}
              iconKey={agent.iconKey}
              size="xs"
              className="size-5"
            />
            {t("newConversation.recents.item", {
              agent: agent.name,
              project: projectName(combo.projectId),
            })}
          </button>
        );
      })}
    </div>
  );
}
