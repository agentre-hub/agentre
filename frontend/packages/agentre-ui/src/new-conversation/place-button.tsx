import * as React from "react";
import { ChevronDown } from "lucide-react";

import {
  NewSessionDeviceList,
  useNewSessionDeviceSummary,
  type NewSessionDeviceLineProps,
} from "../composer/new-session-device";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import { BottomSheet } from "../ui/bottom-sheet";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { TouchProvider } from "../ui/touch";

import {
  AgentPickerList,
  ProjectPickerList,
  useProjectName,
  type AgentPickerListProps,
  type ProjectPickerListProps,
} from "./pickers";

type Place = "agent" | "project" | "device";

/**
 * 手机「新建对话」的页头：写明由谁、在哪个项目、哪台设备上做，点开从底部弹出一张面板，
 * 三个页签直接是各自的列表（规格 2026-12-31-new-chat-options）。
 */
export function NewConversationPlaceButton({
  agent,
  project,
  device,
  disabled,
}: {
  agent: AgentPickerListProps;
  project: ProjectPickerListProps;
  device: NewSessionDeviceLineProps;
  /** 正在发出：照常显示，点不开。 */
  disabled?: boolean;
}) {
  const { t } = useUiTranslation();
  const [open, setOpen] = React.useState(false);
  const [place, setPlace] = React.useState<Place>("agent");
  const baseId = React.useId();
  const selected = agent.agents.find((item) => item.id === agent.value);
  const agentName = selected?.name ?? t("newConversation.agent.chipFallback");
  const projectName = useProjectName(project.projects, project.value);
  const summary = useNewSessionDeviceSummary(device.state);
  const deviceName =
    summary.kind === "chosen" || summary.kind === "none" ? summary.label : "";

  const close = () => setOpen(false);
  const places: { id: Place; label: string }[] = [
    { id: "agent", label: t("newConversation.agent.chipFallback") },
    { id: "project", label: t("newConversation.project.chipFallback") },
    { id: "device", label: t("newConversation.device.label") },
  ];

  return (
    <BottomSheet
      open={open}
      onOpenChange={(next) => {
        // 每次都从 Agent 开始，不停在上次看的那一页。
        if (next) setPlace("agent");
        setOpen(next);
      }}
      title={t("newConversation.place.title")}
      // 高度固定：换页签时面板不跳。
      className="h-[70dvh]"
      trigger={
        <button
          type="button"
          disabled={disabled}
          data-testid="new-conversation-place"
          aria-expanded={open}
          aria-label={t("newConversation.place.aria", {
            place: [agentName, projectName, deviceName]
              .filter(Boolean)
              .join(t("newConversation.place.separator")),
          })}
          className="flex h-11 min-w-0 cursor-pointer items-center gap-2.5 rounded-lg pr-2 text-left outline-none focus-visible:focus-outline-inset disabled:cursor-not-allowed"
        >
          <AgentAvatar
            name={agentName}
            color={selected?.color}
            iconKey={selected?.iconKey}
            size="sm"
          />
          <span className="min-w-0">
            <span className="flex items-center gap-1 text-sm font-semibold">
              <span className="truncate">{agentName}</span>
              <ChevronDown
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
            </span>
            <span className="block truncate text-xs text-muted-foreground">
              {projectName}
              {deviceName ? (
                <>
                  {" · "}
                  <span
                    className={cn(
                      summary.kind === "none" && "text-status-waiting-text",
                    )}
                  >
                    {deviceName}
                  </span>
                </>
              ) : null}
            </span>
          </span>
        </button>
      }
    >
      <TouchProvider>
        <SegmentedControl
          value={place}
          onValueChange={(next) => setPlace(next as Place)}
          aria-label={t("newConversation.place.title")}
          className="flex shrink-0 px-3 pb-2"
        >
          {places.map((item) => (
            <SegmentedControlItem
              key={item.id}
              value={item.id}
              id={`${baseId}-${item.id}`}
              aria-controls={`${baseId}-panel`}
              className="flex-1"
            >
              {item.label}
            </SegmentedControlItem>
          ))}
        </SegmentedControl>
        <div
          role="tabpanel"
          id={`${baseId}-panel`}
          aria-labelledby={`${baseId}-${place}`}
          className="flex min-h-0 flex-1 flex-col"
        >
          {place === "agent" ? (
            <AgentPickerList {...agent} onClose={close} />
          ) : place === "project" ? (
            <ProjectPickerList {...project} onClose={close} />
          ) : (
            <div className="min-h-0 flex-1 overflow-y-auto pb-2">
              <NewSessionDeviceList
                {...device}
                isTouch
                hideTitle
                onClose={close}
              />
            </div>
          )}
        </div>
      </TouchProvider>
    </BottomSheet>
  );
}
