import * as React from "react";
import { Check, Link2, Plus, TriangleAlert } from "lucide-react";
import { toast } from "sonner";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { SearchInput } from "../ui/search-input";
import { StatusDot } from "../ui/status-dot";
import { StatusMark, type StatusMarkState } from "../ui/status-mark";
import type {
  RelationDispatchedByItem,
  RelationDispatchedItem,
  RelationGroupState,
  RelationLinkedTask,
  RelationSharingItem,
  RelationTaskCandidate,
  RelationsActions,
  RelationsState,
} from "./relations";

export interface RelationsPanelProps {
  port: RelationsActions;
  relations: RelationsState;
}

/**
 * 派发状态到共享状态图标的对照：与子代理卡同一套词表（等待 / 运行中 / 已完成 / 失败 /
 * 已停止）——取消的派发在派发方转录的子代理卡上就是「已停止」。
 */
const DISPATCH_MARK: Record<string, StatusMarkState> = {
  queued: "pending",
  running: "running",
  completed: "done",
  failed: "failed",
  canceled: "stopped",
};

const ROW =
  "flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left text-xs outline-none transition-colors hover:bg-rail-accent focus-visible:focus-outline-inset";

const ROW_DISABLED =
  "flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left text-xs opacity-60 cursor-not-allowed";

/** 将毫秒数格式化为紧凑耗时字符串（< 60s → "12s" | < 60m → "3m 05s" | else → "1h 02m"）。 */
export function formatDuration(ms: number): string {
  const totalSec = Math.floor(ms / 1000);
  if (totalSec < 60) return `${totalSec}s`;
  const totalMin = Math.floor(totalSec / 60);
  if (totalMin < 60) {
    const remSec = totalSec % 60;
    return `${totalMin}m ${remSec.toString().padStart(2, "0")}s`;
  }
  const hours = Math.floor(totalMin / 60);
  const remMin = totalMin % 60;
  return `${hours}h ${remMin.toString().padStart(2, "0")}m`;
}

function durationText(ms: number | undefined): string {
  return ms !== undefined && ms > 0 ? formatDuration(ms) : "";
}

function DispatchMark({ status }: { status: string }) {
  return (
    <span className="mt-0.5 flex shrink-0">
      <StatusMark state={DISPATCH_MARK[status] ?? "unknown"} />
    </span>
  );
}

function GroupHeading({ children }: { children: React.ReactNode }) {
  return (
    <h4 className="px-2 pt-3 pb-1 text-3xs font-semibold tracking-wide text-muted-foreground">
      {children}
    </h4>
  );
}

function GroupFeedback({
  group,
}: {
  group: Pick<
    RelationGroupState<unknown>,
    "loading" | "loaded" | "error" | "retry"
  >;
}) {
  const { t } = useUiTranslation();
  if (group.error) {
    return (
      <div className="flex items-center justify-between gap-2 px-2 py-1.5 text-2xs text-muted-foreground">
        <span>{t("sessionWindows.relations.loadFailed")}</span>
        <Button type="button" variant="ghost" size="xs" onClick={group.retry}>
          {t("sessionWindows.relations.retry")}
        </Button>
      </div>
    );
  }
  if (group.loading && !group.loaded) {
    return (
      <p
        aria-busy="true"
        className="px-2 py-1.5 text-2xs text-muted-foreground"
      >
        {t("sessionWindows.relations.loading")}
      </p>
    );
  }
  return null;
}

/** 派发方式的显示名；不认识的取值（新版本加的方式）原样显示。 */
function methodLabel(t: (key: string) => string, method: string): string {
  switch (method) {
    case "agrctl_send":
      return t("sessionWindows.relations.method.agrctl_send");
    case "agent_call":
      return t("sessionWindows.relations.method.agent_call");
    default:
      return method;
  }
}

function taskDisplayNumber(task: {
  id: string;
  displayNumber?: string;
}): string | undefined {
  return task.displayNumber || undefined;
}

/**
 * 「关联」共享工具窗：本会话关联的看板任务、派发我的、我派发的、同一份代码上在跑的其它会话。
 * 四组自上而下，每组可单独加载与失败重试；空组整组不显示；全空时显示空态并保留
 * 「关联任务」「新建任务」两个按钮。
 */
export function RelationsPanel({ port, relations }: RelationsPanelProps) {
  const { t } = useUiTranslation();
  const { tasks, dispatchedBy, dispatched, sharing, count, reloadGroup } =
    relations;
  const supportsFileOverlap = Boolean(port.supportsFileOverlap);

  // 上一次还没答复：再点一下会多建一个。
  const creatingRef = React.useRef(false);
  const createLinked = React.useCallback(
    async (title: string) => {
      if (creatingRef.current) return false;
      creatingRef.current = true;
      try {
        await port.createLinkedTask(title);
        reloadGroup("tasks");
        return true;
      } catch {
        toast.error(t("sessionWindows.relations.failed"));
        return false;
      } finally {
        creatingRef.current = false;
      }
    },
    [port, reloadGroup, t],
  );

  const onTasksChanged = React.useCallback(
    () => reloadGroup("tasks"),
    [reloadGroup],
  );

  const taskActions = (
    <TaskActions
      port={port}
      onChanged={onTasksChanged}
      onCreate={createLinked}
    />
  );

  const anyError =
    tasks.error || dispatchedBy.error || dispatched.error || sharing.error;
  const anyInitialLoading =
    (tasks.loading && !tasks.loaded) ||
    (dispatchedBy.loading && !dispatchedBy.loaded) ||
    (dispatched.loading && !dispatched.loaded) ||
    (sharing.loading && !sharing.loaded);
  const allInitialLoading = count === 0 && !anyError && anyInitialLoading;

  const showTasksSection =
    tasks.items.length > 0 || tasks.error || (tasks.loading && !tasks.loaded);
  const showDispatchedBySection =
    dispatchedBy.items.length > 0 ||
    dispatchedBy.error ||
    (dispatchedBy.loading && !dispatchedBy.loaded);
  const showDispatchedSection =
    dispatched.items.length > 0 ||
    dispatched.error ||
    (dispatched.loading && !dispatched.loaded);
  const showSharingSection =
    sharing.items.length > 0 ||
    sharing.error ||
    (sharing.loading && !sharing.loaded);

  if (allInitialLoading) {
    return (
      <div className="min-h-0 flex-1 overflow-auto px-2 pb-2">
        <p
          aria-busy="true"
          className="px-2 py-4 text-center text-xs text-muted-foreground"
        >
          {t("sessionWindows.relations.loading")}
        </p>
        {taskActions}
      </div>
    );
  }

  if (count === 0 && !anyError) {
    return (
      <div className="min-h-0 flex-1 overflow-auto px-2 pb-2">
        <p className="px-2 py-4 text-center text-xs text-muted-foreground">
          {t("sessionWindows.relations.empty")}
        </p>
        {taskActions}
      </div>
    );
  }

  return (
    <div className="min-h-0 flex-1 overflow-auto px-2 pb-2">
      {showTasksSection ? (
        <section>
          <GroupHeading>
            {t("sessionWindows.relations.groups.tasks")}
          </GroupHeading>
          {tasks.items.map((issue) => (
            <TaskRow key={issue.id} issue={issue} onOpen={port.openTask} />
          ))}
          <GroupFeedback group={tasks} />
        </section>
      ) : null}
      {taskActions}
      {showDispatchedBySection ? (
        <section>
          <GroupHeading>
            {t("sessionWindows.relations.groups.dispatchedBy")}
          </GroupHeading>
          {dispatchedBy.items.map((item) => (
            <DispatchedByRow
              key={item.dispatchId}
              item={item}
              onOpenSession={port.openSession}
            />
          ))}
          <GroupFeedback group={dispatchedBy} />
        </section>
      ) : null}
      {showDispatchedSection ? (
        <section>
          <GroupHeading>
            {t("sessionWindows.relations.groups.dispatched")}
          </GroupHeading>
          {dispatched.items.map((item) => (
            <DispatchedRow
              key={item.dispatchId}
              item={item}
              onOpenSession={port.openSession}
            />
          ))}
          <GroupFeedback group={dispatched} />
        </section>
      ) : null}
      {showSharingSection ? (
        <section>
          <GroupHeading>
            {t("sessionWindows.relations.groups.sharing")}
          </GroupHeading>
          {sharing.items.map((item) => (
            <SharingRow
              key={item.sessionId}
              item={item}
              supportsFileOverlap={supportsFileOverlap}
              onOpenSession={port.openSession}
            />
          ))}
          <GroupFeedback group={sharing} />
        </section>
      ) : null}
    </div>
  );
}

function TaskRow({
  issue,
  onOpen,
}: {
  issue: RelationLinkedTask;
  onOpen: (taskId: string) => void;
}) {
  const { t } = useUiTranslation();
  const num = taskDisplayNumber(issue);
  return (
    <button
      type="button"
      className={ROW}
      title={
        num
          ? t("sessionWindows.relations.openTask", { id: num })
          : t("sessionWindows.relations.openTaskWithoutNumber")
      }
      onClick={() => onOpen(issue.id)}
    >
      {num ? (
        <span className="shrink-0 font-mono text-primary-text">#{num}</span>
      ) : null}
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="truncate text-foreground">{issue.title}</span>
        <span className="truncate text-2xs text-muted-foreground">
          {t(`board.stages.${issue.stage}`)}
          {(issue.otherSessionCount ?? 0) > 0
            ? ` · ${t("sessionWindows.relations.otherSessions", { count: issue.otherSessionCount })}`
            : ""}
        </span>
      </span>
    </button>
  );
}

function DispatchedByRow({
  item,
  onOpenSession,
}: {
  item: RelationDispatchedByItem;
  onOpenSession: (sessionId: string) => void;
}) {
  const { t } = useUiTranslation();
  const [now] = React.useState(() => Date.now());
  const unsaved = item.savedToAccount === false || !item.sessionId;
  const notSavedLabel = t("sessionWindows.relations.notSaved");
  const metaParts = [
    item.agentName,
    methodLabel(t, item.method),
    durationText(item.durationMs),
    item.createdAt > 0 ? formatRelativeTime(item.createdAt, now, t) : "",
    unsaved && item.title ? notSavedLabel : "",
  ].filter(Boolean);

  return (
    <button
      type="button"
      disabled={unsaved}
      aria-disabled={unsaved ? "true" : undefined}
      className={unsaved ? ROW_DISABLED : ROW}
      onClick={
        unsaved ? undefined : () => onOpenSession(item.sessionId as string)
      }
    >
      {item.status ? <DispatchMark status={item.status} /> : null}
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="truncate text-foreground">
          {item.title || (unsaved ? notSavedLabel : "")}
        </span>
        {metaParts.length > 0 ? (
          <span className="truncate text-2xs text-muted-foreground">
            {metaParts.join(" · ")}
          </span>
        ) : null}
      </span>
    </button>
  );
}

function DispatchedRow({
  item,
  onOpenSession,
}: {
  item: RelationDispatchedItem;
  onOpenSession: (sessionId: string) => void;
}) {
  const { t } = useUiTranslation();
  const [expanded, setExpanded] = React.useState(false);
  const replyId = React.useId();
  const isolated = Boolean(item.isolated);
  const unsaved =
    !isolated && (item.savedToAccount === false || !item.sessionId);
  const notSavedLabel = t("sessionWindows.relations.notSaved");

  const onClick = isolated
    ? () => setExpanded((v) => !v)
    : unsaved
      ? undefined
      : () => onOpenSession(item.sessionId as string);

  const metaParts = [
    item.agentName,
    methodLabel(t, item.method),
    isolated ? t("sessionWindows.relations.isolated") : "",
    durationText(item.durationMs),
    unsaved && item.title ? notSavedLabel : "",
  ].filter(Boolean);

  return (
    <div>
      <button
        type="button"
        disabled={unsaved}
        aria-disabled={unsaved ? "true" : undefined}
        className={unsaved ? ROW_DISABLED : ROW}
        aria-expanded={isolated ? expanded : undefined}
        aria-controls={isolated && expanded ? replyId : undefined}
        onClick={onClick}
      >
        <DispatchMark status={item.status} />
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span className="truncate text-foreground">
            {item.title || (unsaved ? notSavedLabel : "")}
          </span>
          {metaParts.length > 0 ? (
            <span className="truncate text-2xs text-muted-foreground">
              {metaParts.join(" · ")}
            </span>
          ) : null}
        </span>
      </button>
      {isolated && expanded ? (
        <div
          id={replyId}
          className="mx-2 mb-1 rounded-md bg-muted px-2 py-1.5 text-2xs text-muted-foreground select-text"
        >
          <div className="mb-0.5 font-semibold">
            {t("sessionWindows.relations.lastReply")}
          </div>
          <p className="break-words whitespace-pre-wrap">
            {item.lastReply || t("sessionWindows.relations.noReply")}
          </p>
        </div>
      ) : null}
    </div>
  );
}

function SharingRow({
  item,
  supportsFileOverlap,
  onOpenSession,
}: {
  item: RelationSharingItem;
  supportsFileOverlap: boolean;
  onOpenSession: (sessionId: string) => void;
}) {
  const { t } = useUiTranslation();
  const overlapCount = item.overlapCount ?? 0;
  const alerting = supportsFileOverlap && overlapCount > 0;
  const unsaved = item.savedToAccount === false || !item.sessionId;
  const notSavedLabel = t("sessionWindows.relations.notSaved");

  const metaParts = [
    item.agentName,
    item.rootName,
    unsaved && item.title ? notSavedLabel : "",
  ].filter(Boolean);

  return (
    <button
      type="button"
      disabled={unsaved}
      aria-disabled={unsaved ? "true" : undefined}
      className={cn(
        unsaved ? ROW_DISABLED : ROW,
        alerting && "bg-status-waiting-bg hover:bg-status-waiting-bg",
      )}
      data-alert={alerting ? "true" : undefined}
      onClick={unsaved ? undefined : () => onOpenSession(item.sessionId)}
    >
      <span className="mt-1 flex shrink-0">
        <StatusDot
          status={item.status === "waiting" ? "waiting" : "running"}
          size="xs"
        />
      </span>
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="truncate text-foreground">
          {item.title || (unsaved ? notSavedLabel : "")}
        </span>
        {metaParts.length > 0 ? (
          <span className="truncate text-2xs text-muted-foreground">
            {metaParts.join(" · ")}
          </span>
        ) : null}
        {alerting ? (
          <span className="flex items-center gap-1 text-2xs text-status-waiting-text">
            <TriangleAlert className="size-3 shrink-0" aria-hidden="true" />
            <span className="truncate">
              {overlapCount > 1
                ? t("sessionWindows.relations.overlapMany", {
                    file: item.overlapFirst ?? "",
                    count: overlapCount,
                  })
                : t("sessionWindows.relations.overlapOne", {
                    file: item.overlapFirst ?? "",
                  })}
            </span>
          </span>
        ) : null}
      </span>
    </button>
  );
}

type TaskActionsProps = {
  port: RelationsActions;
  onChanged: () => void;
  /** 新建并关联；title 为空 = 用会话标题。成功交回 true。 */
  onCreate: (title: string) => Promise<boolean>;
};

/** 组下方的「关联任务」（搜索弹层）与「新建任务」两个按钮。 */
function TaskActions({ port, onChanged, onCreate }: TaskActionsProps) {
  const { t } = useUiTranslation();
  return (
    <div className="flex flex-wrap gap-1.5 px-2 py-2">
      <TaskPicker port={port} onChanged={onChanged} onCreate={onCreate} />
      <Button
        type="button"
        variant="outline"
        size="sm"
        onClick={() => void onCreate("")}
      >
        <Plus aria-hidden="true" />
        {t("sessionWindows.relations.newTask")}
      </Button>
    </div>
  );
}

/**
 * 「关联任务」弹层：搜索可关联任务，已关联的打勾，点击切换关联 / 取消关联；
 * 列表末尾「新建任务『搜索词』」。
 */
function TaskPicker({ port, onChanged, onCreate }: TaskActionsProps) {
  const { t } = useUiTranslation();
  const [open, setOpen] = React.useState(false);
  const [keyword, setKeyword] = React.useState("");
  const [items, setItems] = React.useState<RelationTaskCandidate[]>([]);
  const seqRef = React.useRef(0);
  const portRef = React.useRef(port);
  React.useEffect(() => {
    portRef.current = port;
  }, [port]);

  React.useEffect(() => {
    if (!open) return;
    seqRef.current += 1;
    const seq = seqRef.current;
    Promise.resolve()
      .then(() => portRef.current.searchTasks(keyword))
      .then(
        (rows) => {
          if (seqRef.current === seq) setItems(rows ?? []);
        },
        () => {
          if (seqRef.current === seq) setItems([]);
        },
      );
  }, [open, keyword]);

  const toggle = async (c: RelationTaskCandidate) => {
    try {
      if (c.linked) await port.unlinkTask(c.id);
      else await port.linkTask(c.id);
    } catch {
      toast.error(t("sessionWindows.relations.failed"));
      return;
    }
    setItems((prev) =>
      prev.map((x) => (x.id === c.id ? { ...x, linked: !c.linked } : x)),
    );
    onChanged();
  };

  const term = keyword.trim();
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setKeyword("");
      }}
    >
      <PopoverTrigger asChild>
        <Button type="button" variant="outline" size="sm">
          <Link2 aria-hidden="true" />
          {t("sessionWindows.relations.linkTask")}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="flex w-72 flex-col gap-1 p-2">
        <SearchInput
          variant="bare"
          size="xs"
          value={keyword}
          onChange={setKeyword}
          placeholder={t("sessionWindows.relations.searchTasks")}
          aria-label={t("sessionWindows.relations.searchTasks")}
        />
        <div
          role="listbox"
          aria-label={t("sessionWindows.relations.linkTask")}
          className="flex max-h-60 flex-col overflow-auto"
        >
          {items.map((c) => {
            const num = taskDisplayNumber(c);
            return (
              <button
                key={c.id}
                type="button"
                role="option"
                aria-selected={c.linked}
                className={ROW}
                onClick={() => void toggle(c)}
              >
                <span className="flex size-3.5 shrink-0 items-center justify-center">
                  {c.linked ? (
                    <Check
                      className="size-3.5 text-primary-text"
                      aria-hidden="true"
                      data-testid="task-linked-check"
                    />
                  ) : null}
                </span>
                {num ? (
                  <span className="shrink-0 font-mono text-primary-text">
                    #{num}
                  </span>
                ) : null}
                <span className="min-w-0 flex-1 truncate text-foreground">
                  {c.title}
                </span>
                <span className="shrink-0 text-2xs text-muted-foreground">
                  {t(`board.stages.${c.stage}`)}
                </span>
              </button>
            );
          })}
        </div>
        {items.length === 0 ? (
          <p className="px-2 py-1 text-2xs text-muted-foreground">
            {t("sessionWindows.relations.noMatch")}
          </p>
        ) : null}
        {term !== "" ? (
          <button
            type="button"
            className={ROW}
            onClick={() => {
              void onCreate(term).then((ok) => {
                if (ok) setOpen(false);
              });
            }}
          >
            <Plus className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="truncate">
              {t("sessionWindows.relations.createNamed", { term })}
            </span>
          </button>
        ) : null}
      </PopoverContent>
    </Popover>
  );
}
