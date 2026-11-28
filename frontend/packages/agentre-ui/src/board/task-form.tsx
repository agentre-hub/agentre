import * as React from "react";
import { ChevronRight, MoreHorizontal, Trash2, X } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { Input } from "../ui/input";
import { Spinner } from "../ui/spinner";
import { Textarea } from "../ui/textarea";

import { TaskExecPills } from "./exec-pills";
import {
  TaskLabelChips,
  TaskProjectPill,
  TaskStagePill,
} from "./task-form-pills";
import { useTaskForm } from "./use-task-form";
import type {
  BoardAgentOption,
  DevicePort,
  EngineProfilePort,
  ModelTargetPort,
} from "./exec-ports";
import type {
  LabelUsageView,
  ScopeProjectNode,
  TaskFormValue,
} from "./query-types";

export interface TaskFormShellProps {
  /** 初值（含从列与范围继承来的默认值）；见 `initialTaskFormValue`。 */
  initial: TaskFormValue;
  projects: ScopeProjectNode[];
  labels: LabelUsageView[];
  agentOptions: BoardAgentOption[];
  /** 机器与模型两颗 pill 的实现留在宿主，只经端口进来。 */
  enginePort?: EngineProfilePort;
  devicePort?: DevicePort;
  modelTargetPort?: ModelTargetPort;
  onSave: (value: TaskFormValue) => Promise<void> | void;
  onClose?: () => void;
  /** 编辑态才给：删除收在头部的更多菜单里。 */
  onDelete?: () => void;
  /** 相对时间的「现在」；不给就取 `Date.now()`。 */
  nowMs?: number;
  /**
   * 整页档（手机）：宿主给一个定高容器（dvh），表单撑满它。头部自带「✕ · 面包屑 · ⋯ 保存」，
   * 没有底部取消 / 保存行；标题与描述 16px 以上；pill 行贴在底部、可折两行、每颗 44px 命中区。
   * 键盘升起时 pill 行跟着容器停在键盘上方，不在这里监听 visualViewport。不传时与从前一致。
   */
  page?: boolean;
  /**
   * 写操作超时（请求发出去了，可能已经建好）时给：错误块换成一行「网络超时，可能已经
   * 建好了」+「刷新看看」，点按调用它——宿主刷新列表、找到就直接打开，找不到再让用户
   * 重新提交。不传时超时与其它失败一样显示原文，与从前一致。
   */
  onTimeoutRefresh?: () => Promise<void> | void;
  /**
   * 头部 ⋯ 菜单的受控开合：宿主的返回键历史层靠它把已开的菜单从外面关掉（传
   * `false`）。不传时自管，与桌面一致。
   */
  moreMenuOpen?: boolean;
  /** ⋯ 菜单每次开、合都会回调。 */
  onMoreMenuOpenChange?: (open: boolean) => void;
  className?: string;
}

/**
 * 新建与编辑**同一个壳**。
 *
 * 主体只有标题与描述，两者都不画输入框边框、靠字号分层级；属性是正文底部的一排
 * pill，不写字段名。头部是面包屑而不是标题 —— 「新建任务」这四个字当标题占掉一整
 * 行，却没说这条任务落在哪。
 *
 * 界面不显示任何快捷键提示。
 */
export function TaskFormShell({
  initial,
  projects,
  labels,
  agentOptions,
  enginePort,
  devicePort,
  modelTargetPort,
  onSave,
  onClose,
  onDelete,
  nowMs,
  page = false,
  onTimeoutRefresh,
  moreMenuOpen,
  onMoreMenuOpenChange,
  className,
}: TaskFormShellProps) {
  const { t } = useUiTranslation();
  const [innerMoreOpen, setInnerMoreOpen] = React.useState(false);
  const form = useTaskForm(initial, onSave);
  const { value, patch, submitting } = form;
  const project = projects.find((item) => item.id === value.projectId);
  // 宿主喂一个走动的 nowMs 时相对时间跟着跳；不给就锚在表单打开那一刻 —— 渲染期
  // 直接调 Date.now() 是不纯的（同一次渲染两次调用会给出两个答案）。
  const [openedAt] = React.useState(Date.now);
  const resolvedNow = nowMs ?? openedAt;

  const submitButton = (
    <button
      type="submit"
      data-testid="task-form-submit"
      disabled={!form.canSubmit}
      className={cn(
        "inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-primary font-medium text-primary-foreground transition-colors hover:bg-primary/90 focus-visible:focus-outline disabled:cursor-not-allowed disabled:opacity-50",
        page ? "h-11 px-4 text-sm" : "h-8 px-3 text-xs",
      )}
    >
      {submitting ? <Spinner className="size-3" /> : null}
      {value.id ? t("board.form.save") : t("board.form.create")}
    </button>
  );

  const timeoutNotice = form.timedOut && onTimeoutRefresh;
  const errorBlock = form.error ? (
    <p
      data-testid="task-form-error"
      role="alert"
      className={cn(
        "rounded-md bg-destructive-soft px-2.5 py-1.5 text-2xs text-destructive-text",
        timeoutNotice && "flex items-center gap-2",
      )}
    >
      {timeoutNotice ? (
        <>
          <span className="min-w-0 flex-1">{t("board.form.timeout")}</span>
          <button
            type="button"
            onClick={() => void onTimeoutRefresh()}
            className={cn(
              "shrink-0 cursor-pointer rounded-md px-2 font-medium underline-offset-2 hover:underline focus-visible:focus-outline",
              page && "min-h-11",
            )}
          >
            {t("board.form.timeoutRefresh")}
          </button>
        </>
      ) : (
        form.error
      )}
    </p>
  ) : null;

  return (
    <form
      data-testid="task-form"
      onSubmit={(event) => {
        event.preventDefault();
        void form.submit();
      }}
      className={cn("flex min-h-0 flex-col", page && "h-full", className)}
    >
      <header className="flex shrink-0 items-center gap-2 px-4 py-2.5">
        {page && onClose ? (
          <button
            type="button"
            data-testid="task-form-close"
            aria-label={t("board.form.close")}
            onClick={onClose}
            className="-ml-2 inline-flex size-11 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:focus-outline"
          >
            <X className="size-5" aria-hidden="true" />
          </button>
        ) : null}
        <nav
          data-testid="task-form-breadcrumb"
          aria-label={t("board.form.breadcrumb")}
          className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground"
        >
          <span className="truncate">
            {project?.name ?? t("board.scope.unassigned")}
          </span>
          <ChevronRight className="size-3 shrink-0" aria-hidden="true" />
          <span className="shrink-0 font-medium text-foreground">
            {value.id ? `#${value.id}` : t("board.form.newTask")}
          </span>
        </nav>
        <div className="ml-auto flex shrink-0 items-center gap-1">
          {value.updatedAt ? (
            <span
              data-testid="task-form-updated"
              className="text-2xs text-muted-foreground"
            >
              {formatRelativeTime(value.updatedAt, resolvedNow, t)}
            </span>
          ) : null}
          {onDelete ? (
            <DropdownMenu
              open={moreMenuOpen ?? innerMoreOpen}
              onOpenChange={(next) => {
                setInnerMoreOpen(next);
                onMoreMenuOpenChange?.(next);
              }}
            >
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  data-testid="task-form-more"
                  aria-label={t("board.form.more")}
                  className={cn(
                    "cursor-pointer rounded-md p-1 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:focus-outline",
                    page && "inline-flex size-11 items-center justify-center",
                  )}
                >
                  <MoreHorizontal className="size-4" aria-hidden="true" />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem
                  data-testid="task-form-delete"
                  variant="destructive"
                  onSelect={onDelete}
                >
                  <Trash2 className="size-3.5" aria-hidden="true" />
                  {t("board.delete")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          ) : null}
          {onClose && !page ? (
            <button
              type="button"
              data-testid="task-form-close"
              aria-label={t("board.form.close")}
              onClick={onClose}
              className="cursor-pointer rounded-md p-1 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:focus-outline"
            >
              <X className="size-4" aria-hidden="true" />
            </button>
          ) : null}
          {page ? submitButton : null}
        </div>
      </header>

      <div
        data-testid="task-form-body"
        className="flex min-h-0 flex-1 flex-col gap-1 px-4 py-3"
      >
        <Input
          data-testid="task-title"
          value={value.title}
          readOnly={submitting}
          onChange={(event) => patch({ title: event.target.value })}
          placeholder={t("board.form.titlePlaceholder")}
          aria-label={t("board.form.title")}
          variant="inline"
          className="h-auto px-0 py-1 text-base font-semibold"
        />
        <Textarea
          data-testid="task-description"
          value={value.description}
          readOnly={submitting}
          onChange={(event) => patch({ description: event.target.value })}
          placeholder={t("board.form.descriptionPlaceholder")}
          aria-label={t("board.form.description")}
          variant="inline"
          className={cn(
            "min-h-32 flex-1 resize-none px-0",
            page ? "text-base" : "text-sm",
          )}
        />
      </div>

      <div
        data-testid="task-form-pills"
        className={cn(
          "flex shrink-0 flex-wrap items-center gap-1.5 px-4 py-2",
          // 整页档（手机）：每颗视觉 32px、透明 ::before 上下各 6px 撑回 44px 命中区（与
          // 对话首页的筛选 chip 同一套）。宿主端口渲染的机器 / 模型 pill 也是 button，
          // 靠容器统一压；两行之间留 12px，上下两行的命中区不叠。
          page &&
            "min-h-11 gap-x-2 gap-y-3 py-2.5 [&_button:not([data-testid^=task-label-remove])]:relative [&_button:not([data-testid^=task-label-remove])]:h-8 [&_button:not([data-testid^=task-label-remove])]:min-w-8 [&_button:not([data-testid^=task-label-remove])]:before:absolute [&_button:not([data-testid^=task-label-remove])]:before:-inset-x-1 [&_button:not([data-testid^=task-label-remove])]:before:-inset-y-1.5",
        )}
      >
        <TaskStagePill
          stage={value.stage}
          onChange={(stage) => patch({ stage })}
          disabled={submitting}
        />
        <TaskProjectPill
          projectId={value.projectId}
          projects={projects}
          onChange={(projectId) => patch({ projectId })}
          disabled={submitting}
        />
        <TaskLabelChips
          labelIds={value.labelIds}
          labels={labels}
          onChange={(labelIds) => patch({ labelIds })}
          disabled={submitting}
          touch={page}
        />
        {/* 左边说「这条任务是什么」，右边说「谁在哪台机器上用什么模型做它」；
            两组之间靠留白分开，不画竖线。 */}
        <span
          data-testid="task-pill-gap"
          aria-hidden="true"
          className="w-3 shrink-0"
        />
        <TaskExecPills
          agentId={value.assigneeAgentId}
          projectId={value.projectId}
          engineProfileId={value.engineProfileId}
          agentOptions={agentOptions}
          onAgentChange={(assigneeAgentId) =>
            // 换 Agent 后引擎配置与设备要重新解析：留着上一位的选择等于说谎。
            patch({
              assigneeAgentId,
              engineProfileId: null,
              deviceFingerprint: "",
            })
          }
          enginePort={enginePort}
          devicePort={devicePort}
          modelTargetPort={modelTargetPort}
          disabled={submitting}
        />
      </div>

      {page ? (
        errorBlock ? (
          <div className="shrink-0 px-4 pb-2">{errorBlock}</div>
        ) : null
      ) : (
        <footer
          data-testid="task-form-footer"
          className="flex shrink-0 flex-col gap-2 px-4 py-3"
        >
          {/* 错误块在提交按钮**正上方**：摆在表单末尾时，长表单里失败在视野之外。 */}
          {errorBlock}
          <div className="flex items-center justify-end gap-2">
            {onClose ? (
              <button
                type="button"
                data-testid="task-form-cancel"
                onClick={onClose}
                disabled={submitting}
                className="h-8 cursor-pointer rounded-lg px-3 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:focus-outline disabled:cursor-not-allowed disabled:opacity-50"
              >
                {t("board.form.cancel")}
              </button>
            ) : null}
            {submitButton}
          </div>
        </footer>
      )}
    </form>
  );
}
