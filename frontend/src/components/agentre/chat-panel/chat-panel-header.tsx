import * as React from "react";
import { GitFork, LoaderCircle, MoreHorizontal, Square } from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  Button,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  SessionHeaderAgentMark,
  SessionHeaderBand,
  type SessionHeaderMetaPart,
  removedMachineLabel,
} from "@agentre-hub/agentre-ui";

import type { ChatSessionDetail } from "@/hooks/use-chat-session";
import { clampSessionTitle } from "@/lib/session-title";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { cn } from "@agentre-hub/agentre-ui";

import { BackgroundTasksChip } from "../background-tasks/background-tasks-chip";
import type { BackgroundTask, SessionProcess } from "../background-tasks/types";
import { DeviceTag } from "../primitives";
import type { AgentColor, AgentStatus } from "../types";
import { statusConfig } from "../types";
import { useAgentIdentity } from "../use-agent-identity";

import { WorkRootCapsule, WorkRootNotice } from "./work-root-capsule";

import type { chat_svc } from "../../../../wailsjs/go/models";

type ChatAgentItem = chat_svc.ChatAgentItem;

type ChatPanelHeaderProps = {
  session: ChatSessionDetail | null;
  newSessionAgent?: ChatAgentItem | null;
  /** 新建未首发态(!sessionId && newSessionAgent)。头部四态之一。*/
  showNewSessionPrompt: boolean;
  title: string;
  status: AgentStatus;
  topline: React.ReactNode;
  agentName: string;
  metaTail: string;
  backgroundTasks: BackgroundTask[];
  processes?: SessionProcess[];
  onOpenProcess?: (process: SessionProcess, port: number) => void;
  onPreviewProcess?: (process: SessionProcess, port: number) => void;
  onKillProcess?: (process: SessionProcess) => void | Promise<void>;
  onProcessesOpenChange?: (open: boolean) => void;
  onClearCompletedTasks: () => void;
  onStopTask?: (task: BackgroundTask) => void | Promise<void>;
  /** 异步 agrctl 卡的停止 = 停掉它托管的子会话(不需要 CLI taskId)。 */
  onStopSession?: (task: BackgroundTask) => void | Promise<void>;
  onLocateTask?: (task: BackgroundTask) => void;
  canStop: boolean;
  /** 已点停止、这一轮还没结束。与输入框提交位的停止键共用同一份。 */
  stopping?: boolean;
  onStop: (sessionId: number) => void;
  onRename: (session: ChatSessionDetail) => void;
  /** 后端支持原生 AI 起标题（generate_title）时才显示菜单项。 */
  canGenerateTitle?: boolean;
  /** 手动触发「重新生成标题」在途，标题右侧显示小旋转图标。 */
  titleRegenerating?: boolean;
  onRegenerateTitle?: (sessionId: number) => void;
  onCopyLaunchCommand: (sessionId: number) => void;
  onDelete: (sessionId: number) => void;
};

/* ── Toolbar / Header ── */
/* 四态同一副外壳：固定两行标题的高度 + 整块垂直居中，所以新建会话首发、
   切 tab、标题长短都不改变它（决策 2/3）。
   单行 meta：breadcrumb · dot+agent · relativeTime · 工作根胶囊 · device；
   状态文案 (RUNNING/WAITING) 由裸 dot 与 agent 名的颜色携带（决策 1）。
   工作目录由工作根胶囊说（它的 title 是当前根的完整路径），不再挂在 DeviceTag 上。
   窄档不折行，改按 @container/header 分档收起：先机器名（DeviceTag 本来
   就有 tooltip 兜底），再项目/分支（标题与侧栏都还说得出它在哪）（决策 4）。 */
function ChatPanelHeader({
  session,
  newSessionAgent,
  showNewSessionPrompt,
  title,
  status,
  topline,
  agentName,
  metaTail,
  backgroundTasks,
  processes,
  onOpenProcess,
  onPreviewProcess,
  onKillProcess,
  onProcessesOpenChange,
  onClearCompletedTasks,
  onStopTask,
  onStopSession,
  onLocateTask,
  canStop,
  stopping = false,
  onStop,
  onRename,
  canGenerateTitle = false,
  titleRegenerating = false,
  onRegenerateTitle,
  onCopyLaunchCommand,
  onDelete,
}: ChatPanelHeaderProps) {
  const { t } = useTranslation();
  // 会话 meta 只有名字与颜色；图标 key 与上传图片在 chat-agents-store 里
  // （规格 2026-11-02 决策 17）。新建未首发态用即将使用的那个 Agent 的 id。
  const identity = useAgentIdentity(session?.agentId ?? newSessionAgent?.id);
  // 工作根胶囊的外层：它下方的跟随 / 移除提示对齐到这里。
  const workRootRef = React.useRef<HTMLSpanElement>(null);
  const workRootCwd = session?.cwd ?? "";
  /* meta 行的各段。只有拿得出来的才进来，分隔符由顶带夹在真的存在的两段之间。 */
  const metaParts: SessionHeaderMetaPart[] = [];
  if (topline) {
    metaParts.push({
      key: "topline",
      testId: "chat-header-topline",
      // 窄档后收：项目/分支在标题与侧栏都还说得出（决策 4）。
      hideAt: "@max-[420px]/header:hidden",
      node: (
        <span className="inline-flex min-w-0 items-center text-primary-text">
          {topline}
        </span>
      ),
    });
  }
  /* 分支对话的来源（spec 2026-12-04「新对话的来源标识」）：紧跟会话编号那段。
     头部窄了这一段的「分叉自」与来源标题一起收起（640px，与其它段同一套 hideAt
     规则），只留图标；更宽但这一行被别的段占满时同样只留图标（见下）；整段的原生 tooltip 写全「分叉自 <标题>」。来源还在时点它去
     那条对话（已开着就切过去，否则新开一条 tab，分支自己的 tab 留着）；来源已被
     删除时只是文本，标题是它删除那一刻的（后端给出）。 */
  if (session && session.forkedFromSessionId > 0) {
    const forkOriginTitle = t("chatPanel.header.forkedFromTitle", {
      title: session.forkedFromTitle,
    });
    const forkOriginContent = (
      // 只有一行高、放不下就换行：图标是第一项，永远留在第一行；「分叉自」放不下时整个
      // 换到看不见的第二行。标题基准宽 0、有多少占多少，跟着「分叉自」走，自己先收成
      // 省略号。按容器宽度判断不了「被别的段占满」，所以交给换行。
      <span className="flex h-[1lh] min-w-0 flex-wrap content-start items-center gap-x-1 overflow-hidden">
        {/* 占满一行的高度：只有 12px 高的话，窄档第二行会露出一截。 */}
        <GitFork className="h-[1lh] w-3 shrink-0" aria-hidden="true" />
        <span className="@max-[640px]/header:hidden shrink-0">
          {t("chatPanel.header.forkedFrom")}
        </span>
        <span className="@max-[640px]/header:hidden min-w-0 grow basis-0 truncate text-foreground">
          {session.forkedFromTitle}
        </span>
      </span>
    );
    metaParts.push({
      key: "fork-origin",
      testId: "chat-header-fork-origin",
      // 这一段是整行里唯一可以变窄的：宽了就由来源标题先收成省略号，图标与
      // 「分叉自」不跟着挤，其余各段也不被压低（压低会让不缩小的时间 / 名字
      // 画到邻居身上）。
      shrink: true,
      // 分隔符 + 间距 + 图标。
      minWidth: "min-w-6.5",
      node: session.forkedFromDeleted ? (
        <span
          role="note"
          className="inline-flex min-w-0 items-center"
          title={forkOriginTitle}
          aria-label={forkOriginTitle}
        >
          {forkOriginContent}
        </span>
      ) : (
        <button
          type="button"
          className="inline-flex min-w-0 cursor-pointer items-center rounded hover:text-foreground"
          title={forkOriginTitle}
          aria-label={forkOriginTitle}
          onClick={() =>
            useChatTabsStore
              .getState()
              .openSessionInNewTab(session.forkedFromSessionId)
          }
        >
          {forkOriginContent}
        </button>
      ),
    });
  }
  /* 身份缩成 meta 行里的一枚小头像（顶带不再有 32px 方块，那副样子和转录里每条消息
     一模一样）；状态点挂在它右下角，空闲维持「没有记号」。 */
  const identityColor =
    (identity?.color as AgentColor) ||
    (session?.agentColor as AgentColor) ||
    (showNewSessionPrompt
      ? (newSessionAgent?.avatarColor as AgentColor)
      : undefined) ||
    "agent-1";
  if (agentName) {
    metaParts.push({
      key: "agent",
      node: (
        <span className="inline-flex shrink-0 items-center gap-1.5">
          <SessionHeaderAgentMark
            // 完整身份在 store 里时以它为准；不在时回落 meta 的名字与颜色。
            name={identity?.name || agentName}
            color={identityColor}
            iconKey={identity?.avatarIcon}
            avatarDataUrl={identity?.avatarDataUrl}
            status={status}
            badgeTestId="chat-header-status-badge"
          />
          <span className={cn(statusConfig[status].textClassName)}>
            {agentName}
          </span>
        </span>
      ),
    });
  }
  if (metaTail) {
    metaParts.push({
      key: "tail",
      node: <span className="shrink-0">{metaTail}</span>,
    });
  }
  /* 工作根胶囊（spec「标题栏工作根胶囊」）：会话没有工作目录时不显示。 */
  if (session && workRootCwd) {
    metaParts.push({
      key: "work-root",
      testId: "chat-header-work-root",
      node: (
        <WorkRootCapsule
          ref={workRootRef}
          sessionId={session.id}
          cwd={workRootCwd}
        />
      ),
    });
  }
  /* 机器 chip 守卫（R15/R20）：远端会话今天就显示；
     能派发到多台设备的 Agent（execTargetCount > 1），本机会话也总是
     显示——本机走 DeviceTag 的 deviceId === "" 分支。只能派发到一台
     设备时，本机会话不显示。 */
  if (session && (session.deviceID || session.execTargetCount > 1)) {
    /* 设备已移除（spec 2026-11-30）：不写离线。 */
    const removed = session.deviceRemoved
      ? removedMachineLabel(session.deviceName, session.deviceID)
      : null;
    metaParts.push({
      key: "device",
      testId: "chat-header-device",
      // 最先收：机器名在 DeviceTag 的 tooltip 与设备页里都还在。
      hideAt: "@max-[560px]/header:hidden",
      node: (
        <DeviceTag
          deviceId={session.deviceID}
          deviceName={removed?.text ?? (session.deviceName || session.deviceID)}
          online={session.online ?? true}
          removed={removed !== null}
          title={removed?.title}
        />
      ),
    });
  }

  return (
    /* 外层只为给工作根提示一个定位容器：提示就地画在顶带下方、盖在转录之上。 */
    <div className="relative shrink-0">
      <SessionHeaderBand
        testId="chat-header"
        metaTestId="chat-header-meta"
        className="px-5"
        title={clampSessionTitle(title)}
        onTitleDoubleClick={session ? () => onRename(session) : undefined}
        titleTrailing={
          titleRegenerating ? (
            <LoaderCircle
              data-testid="chat-header-title-regenerating"
              className="size-3.5 animate-spin text-muted-foreground"
              aria-hidden="true"
            />
          ) : null
        }
        meta={metaParts}
        actions={
          /* role="toolbar" 只包这一组控件；标题与 meta 是内容，不在其中（决策 9 之外
           的可及性修正：工具栏语义此前罩住了标题文本）。 */
          <div
            role="toolbar"
            aria-label={t("chatPanel.toolbar.aria")}
            className="flex shrink-0 items-center gap-3"
          >
            {session ? (
              /* 后台任务胶囊：有后台任务时显示，点击展开弹层 */
              <BackgroundTasksChip
                tasks={backgroundTasks}
                processes={processes}
                onOpenProcess={onOpenProcess}
                onPreviewProcess={onPreviewProcess}
                onKillProcess={onKillProcess}
                onOpenChange={onProcessesOpenChange}
                onClearCompleted={onClearCompletedTasks}
                onStopTask={onStopTask}
                onStopSession={onStopSession}
                onLocateTask={onLocateTask}
              />
            ) : null}
            {/* 停止按需渲染（决策 8）：停不下来的时候不摆一个空转的禁用控件。 */}
            {session && canStop ? (
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                onClick={() => onStop(session.id)}
                disabled={stopping}
                aria-label={t("chatPanel.toolbar.stop")}
                title={t("chatPanel.toolbar.stopActiveTitle")}
                className="hover:bg-destructive/15 hover:text-destructive-text dark:hover:bg-destructive/20"
              >
                {stopping ? (
                  <LoaderCircle
                    data-icon="only"
                    className="size-3.5 animate-spin"
                    aria-hidden="true"
                  />
                ) : (
                  <Square
                    data-icon="only"
                    className="size-3.5 fill-current"
                    aria-hidden="true"
                  />
                )}
              </Button>
            ) : null}
            {/* 更多操作：改名 / 复制启动命令 / 删除三项都要一条真的会话，
            新建未首发与加载中因此不摆这颗。 */}
            {session ? (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("common.moreActions")}
                    title={t("common.moreActions")}
                  >
                    <MoreHorizontal data-icon="only" aria-hidden="true" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <DropdownMenuItem onClick={() => onRename(session)}>
                    {t("chatPanel.actions.rename")}
                  </DropdownMenuItem>
                  {canGenerateTitle && onRegenerateTitle ? (
                    <DropdownMenuItem
                      disabled={titleRegenerating}
                      onClick={() => onRegenerateTitle(session.id)}
                    >
                      {t("chatPanel.actions.regenerateTitle")}
                    </DropdownMenuItem>
                  ) : null}
                  {(session.backendType === "claudecode" ||
                    session.backendType === "codex" ||
                    session.backendType === "piagent") && (
                    <DropdownMenuItem
                      onClick={() => onCopyLaunchCommand(session.id)}
                    >
                      {t("chatPanel.launchCommand.copy")}
                    </DropdownMenuItem>
                  )}
                  <DropdownMenuItem
                    className="text-destructive-text focus:text-destructive-text"
                    onClick={() => onDelete(session.id)}
                  >
                    {t("common.delete")}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            ) : null}
          </div>
        }
      />
      {session && workRootCwd ? (
        <WorkRootNotice sessionId={session.id} anchorRef={workRootRef} />
      ) : null}
    </div>
  );
}

export { ChatPanelHeader };
export type { ChatPanelHeaderProps };
