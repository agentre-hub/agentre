// 「新建审阅」对话框：复用 DialogShell + 看板任务表单的 pill 样式 + 分支下拉。
import { AlertCircle, ChevronDown } from "lucide-react";
import * as React from "react";

import { TASK_PILL_CLASS, TaskProjectPill } from "../board/task-form-pills";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Alert, AlertDescription } from "../ui/alert";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { Input } from "../ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { Textarea } from "../ui/textarea";

import { HostChip, PersonAvatar } from "./bits";
import { ReviewTaskPill } from "./task-picker";
import type {
  Person,
  ReviewAgent,
  ReviewPorts,
  ReviewProject,
  ReviewTaskOption,
} from "./types";

export interface NewReviewDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  ports: ReviewPorts;
  defaultProjectId?: string;
  defaultSource?: string;
  defaultTaskId?: string;
  originSessionId?: string;
  onCreated: (id: string) => void;
}

export function NewReviewDialog({
  open,
  onOpenChange,
  ports,
  defaultProjectId,
  defaultSource,
  defaultTaskId,
  originSessionId,
  onCreated,
}: NewReviewDialogProps) {
  const { t } = useUiTranslation();
  const [projects, setProjects] = React.useState<ReviewProject[]>([]);
  const [agents, setAgents] = React.useState<ReviewAgent[]>([]);
  const [projectId, setProjectId] = React.useState<string | null>(null);
  const [source, setSource] = React.useState("");
  const [base, setBase] = React.useState("");
  const [title, setTitle] = React.useState("");
  const [description, setDescription] = React.useState("");
  const [reviewer, setReviewer] = React.useState<Person>({ kind: "me" });
  const [tasks, setTasks] = React.useState<ReviewTaskOption[]>([]);
  const [taskId, setTaskId] = React.useState<string | null>(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const inFlightRef = React.useRef(false);

  React.useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setError(null);
    setBusy(false);
    inFlightRef.current = false;

    ports.projects().then(
      (ps) => {
        if (cancelled) return;
        setProjects(ps);
        const p = ps.find((x) => x.id === defaultProjectId) ?? ps[0];
        setProjectId(p?.id ?? null);
        setBase(p?.defaultBase ?? "");
        const initialSource =
          defaultSource && p?.branches.includes(defaultSource)
            ? defaultSource
            : (p?.branches.find(
                (b) => b !== p.defaultBase && b.includes("/"),
              ) ??
              p?.branches.find((b) => b !== p.defaultBase) ??
              "");
        setSource(initialSource);
      },
      (e: unknown) => {
        if (!cancelled) setError(e instanceof Error ? e.message : String(e));
      },
    );
    void ports.agents().then(
      (list) => {
        if (!cancelled) setAgents(list);
      },
      () => {},
    );
    void ports.tasks().then(
      (list) => {
        if (!cancelled) setTasks(list);
      },
      () => {},
    );
    setTitle("");
    setDescription("");
    setReviewer({ kind: "me" });
    setTaskId(defaultTaskId ?? null);

    return () => {
      cancelled = true;
    };
  }, [open, ports, defaultProjectId, defaultSource, defaultTaskId]);

  const project = projects.find((p) => p.id === projectId);
  const canCreate =
    !!project &&
    !!source &&
    !!base &&
    source !== base &&
    title.trim() !== "" &&
    !busy;

  // TaskProjectPill 接收数值 id，这里用 1-based 下标桥接 string sync id，避免复制组件。
  const projectNodes = React.useMemo(
    () =>
      projects.map((p, idx) => ({
        id: idx + 1,
        name: p.name,
        depth: 0,
        color: p.color,
        icon: p.icon,
      })),
    [projects],
  );
  const selectedProjectIdx = projectId
    ? projects.findIndex((p) => p.id === projectId) + 1 || null
    : null;

  const handleCreate = () => {
    if (!project || !canCreate || inFlightRef.current) return;
    inFlightRef.current = true;
    setBusy(true);
    setError(null);
    ports
      .create({
        projectId: project.id,
        source,
        base,
        title: title.trim(),
        description,
        reviewer,
        taskId: taskId ?? undefined,
        originSessionId,
      })
      .then(
        (id) => {
          inFlightRef.current = false;
          setBusy(false);
          onOpenChange(false);
          onCreated(id);
        },
        (e: unknown) => {
          inFlightRef.current = false;
          setBusy(false);
          setError(e instanceof Error ? e.message : String(e));
        },
      );
  };

  return (
    <DialogShell open={open} onOpenChange={onOpenChange} size="md">
      <DialogShellHeader
        title={t("review.newDialog.title")}
        onClose={() => onOpenChange(false)}
      />
      <DialogShellBody className="space-y-4">
        {error ? (
          <Alert variant="destructive" data-testid="new-review-error">
            <AlertCircle aria-hidden="true" />
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        ) : null}
        <div className="flex flex-wrap items-center gap-2">
          <TaskProjectPill
            projectId={selectedProjectIdx}
            projects={projectNodes}
            onChange={(idx) => {
              const p = idx != null ? projects[idx - 1] : undefined;
              setProjectId(p?.id ?? null);
              setBase(p?.defaultBase ?? "");
              setSource("");
              setTaskId(null);
            }}
          />
          <ReviewerPill
            value={reviewer}
            agents={agents}
            onChange={setReviewer}
          />
          <ReviewTaskPill
            tasks={tasks}
            projectId={projectId}
            value={taskId}
            onChange={(id) => {
              setTaskId(id);
              const tk = tasks.find((x) => x.id === id);
              if (tk && title.trim() === "") setTitle(tk.title);
            }}
          />
        </div>
        <div className="grid grid-cols-2 gap-3">
          <BranchField
            label={t("review.newDialog.source")}
            value={source}
            branches={project?.branches.filter((b) => b !== base) ?? []}
            onChange={setSource}
            testId="new-review-source"
          />
          <BranchField
            label={t("review.newDialog.base")}
            value={base}
            branches={project?.branches.filter((b) => b !== source) ?? []}
            onChange={setBase}
            testId="new-review-base"
          />
        </div>
        <div>
          <p className="text-xs font-medium text-foreground">
            {t("review.newDialog.titleField")}
          </p>
          <Input
            data-testid="new-review-title"
            aria-label={t("review.newDialog.titleField")}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder={t("review.newDialog.titlePlaceholder")}
            className="mt-1"
          />
        </div>
        <div>
          <p className="text-xs font-medium text-foreground">
            {t("review.newDialog.description")}
          </p>
          <Textarea
            data-testid="new-review-description"
            aria-label={t("review.newDialog.description")}
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            rows={4}
            className="mt-1 resize-none"
          />
        </div>
      </DialogShellBody>
      <DialogShellFooter
        left={project ? <HostChip host={project.host} /> : null}
      >
        <DialogShellSubmit
          data-testid="new-review-create"
          busy={busy}
          disabled={!canCreate}
          onClick={handleCreate}
        >
          {t("review.newDialog.create")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}

function BranchField({
  label,
  value,
  branches,
  onChange,
  testId,
}: {
  label: string;
  value: string;
  branches: string[];
  onChange: (v: string) => void;
  testId: string;
}) {
  const { t } = useUiTranslation();
  return (
    <div className="min-w-0">
      <p className="text-xs font-medium text-foreground">{label}</p>
      <Select value={value} onValueChange={onChange}>
        <SelectTrigger
          data-testid={testId}
          aria-label={label}
          className="mt-1 cursor-pointer font-mono text-xs"
        >
          <SelectValue placeholder={t("review.newDialog.pickBranch")} />
        </SelectTrigger>
        <SelectContent>
          {branches.map((b) => (
            <SelectItem key={b} value={b} className="font-mono text-xs">
              {b}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}

/** 审阅人：我 / 某个 Agent。 */
function ReviewerPill({
  value,
  agents,
  onChange,
}: {
  value: Person;
  agents: ReviewAgent[];
  onChange: (p: Person) => void;
}) {
  const { t } = useUiTranslation();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          data-testid="new-review-reviewer"
          className={cn(TASK_PILL_CLASS)}
        >
          <span className="text-muted-foreground">
            {t("review.newDialog.reviewer")}
          </span>
          <PersonAvatar person={value} />
          <span className="truncate">
            {value.kind === "me"
              ? t("review.newDialog.reviewerMe")
              : value.name}
          </span>
          <ChevronDown
            className="size-3 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start">
        <DropdownMenuItem onSelect={() => onChange({ kind: "me" })}>
          <PersonAvatar person={{ kind: "me" }} />
          {t("review.newDialog.reviewerMe")}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        {agents.map((a) => (
          <DropdownMenuItem
            key={a.id}
            data-testid={`new-review-reviewer-${a.id}`}
            onSelect={() => onChange(a)}
          >
            <PersonAvatar person={a} />
            {a.name}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
