/**
 * 新建对话页的 Agent / 项目芯片与「最近用过」的桌面端接缝（规格
 * 2026-12-23-home-redesign「新建对话页」）。呈现在共享包；这里接 Agent 列表、项目树、
 * 去配置与新建项目。
 *
 * 芯片用 portal 画进输入框文字上方那一行：弹层与新建项目对话框的按键、提交因此不会冒泡进输入框的
 * 表单，输入框也不用跟着重渲染。
 */
import * as React from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import {
  AgentPickerChip,
  loadRecentCombos,
  ProjectPickerChip,
  RecentComboChips,
} from "@agentre-hub/agentre-ui";

import { useProjectMemberIds } from "@/hooks/use-project-member-ids";
import { useProjectTree } from "@/hooks/use-project-tree";
import { openAgentSetup } from "@/lib/agent-setup-link";
import {
  newConversationAgents,
  newConversationProjects,
  projectKey,
} from "@/lib/new-conversation";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import type { NewSessionSelection } from "@/stores/chat-tabs-store";
import { reloadSidebarSources } from "@/stores/sidebar-reload";

import { ProjectNewDialog } from "../project-new-dialog";

type SelectionProps = {
  /** 0 = 还没选定。 */
  agentId: number;
  projectId: number;
  /** 发送在途：不能再改。 */
  disabled?: boolean;
  onSelect: (selection: NewSessionSelection) => void;
  /** 用户选定了一项（取消不算）：宿主把焦点放回输入框。 */
  onPicked: () => void;
};

function useAgentOptions() {
  const { t } = useTranslation();
  const agents = useChatAgentsStore((s) => s.agents);
  const reason = t("chatPage.notChattable.reasons.noBackend.short");
  return React.useMemo(
    () => newConversationAgents(agents, reason),
    [agents, reason],
  );
}

export function NewSessionPickers({
  agentId,
  projectId,
  chipSlot,
  disabled,
  onSelect,
  onPicked,
}: SelectionProps & {
  /** 输入框里放芯片的那一格；命令模式下它不在。 */
  chipSlot: HTMLElement | null;
}) {
  const navigate = useNavigate();
  const agents = useAgentOptions();
  const agentsLoading = useChatAgentsStore((s) => s.loading);
  const agentsError = useChatAgentsStore((s) => s.error);
  const reloadAgents = useChatAgentsStore((s) => s.reload);
  const { tree, loaded, failed, invalidate } = useProjectTree();
  const projects = React.useMemo(() => newConversationProjects(tree), [tree]);
  const memberIds = useProjectMemberIds(projectId);
  const [creating, setCreating] = React.useState(false);
  // 对话框开着时焦点出不去：建好之后等它关了再放回输入框。
  const createdRef = React.useRef(false);
  React.useEffect(() => {
    if (creating || !createdRef.current) return;
    createdRef.current = false;
    onPicked();
  }, [creating, onPicked]);

  return (
    <>
      {chipSlot
        ? createPortal(
            <>
              <AgentPickerChip
                agents={agents}
                value={agentId > 0 ? String(agentId) : ""}
                memberIds={memberIds ?? undefined}
                state={
                  agents.length > 0
                    ? "ready"
                    : agentsError
                      ? "failed"
                      : agentsLoading
                        ? "loading"
                        : "ready"
                }
                onRetry={() => void reloadAgents()}
                onConfigure={(id) => openAgentSetup(navigate, Number(id))}
                disabled={disabled}
                onPick={(id) => {
                  onSelect({ agentId: Number(id) });
                  onPicked();
                }}
              />
              <ProjectPickerChip
                projects={projects}
                value={projectKey(projectId)}
                state={failed ? "failed" : loaded ? "ready" : "loading"}
                onRetry={invalidate}
                onCreate={() => setCreating(true)}
                disabled={disabled}
                onPick={(id) => {
                  onSelect({ projectId: Number(id || 0) });
                  onPicked();
                }}
              />
            </>,
            chipSlot,
          )
        : null}
      <ProjectNewDialog
        open={creating}
        onOpenChange={setCreating}
        tree={tree}
        onCreated={(created) => {
          invalidate();
          reloadSidebarSources();
          onSelect({ projectId: created });
          createdRef.current = true;
        }}
      />
    </>
  );
}

export function NewSessionRecents({
  agentId,
  projectId,
  disabled,
  onSelect,
  onPicked,
}: SelectionProps) {
  const agents = useAgentOptions();
  const { tree } = useProjectTree();
  const projects = React.useMemo(() => newConversationProjects(tree), [tree]);
  // 打开这一页时读一次：正在写的时候，别处发出的对话不改变眼前这几颗。
  const [recents] = React.useState(loadRecentCombos);
  return (
    <RecentComboChips
      layout="chips"
      combos={recents}
      agents={agents}
      projects={projects}
      selected={{
        agentId: String(agentId),
        projectId: projectKey(projectId),
      }}
      disabled={disabled}
      onPick={(combo) => {
        onSelect({
          agentId: Number(combo.agentId),
          projectId: Number(combo.projectId || 0),
        });
        onPicked();
      }}
    />
  );
}
