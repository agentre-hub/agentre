// 「新建审阅」对话框：复用 DialogShell + 看板任务表单的 pill 样式 + 可选代码分支（「不带代码」收起基线）
// + 交付说明（支持拖放/粘贴附件）+ 附件上传（复用 AttachmentPortsContext）。
// 打开时只拉轻量项目列表，选中单个项目后再按需拉取该项目的分支与宿主信息；宿主不可用时仍可创建无代码审阅。
import { AlertCircle, ChevronDown, CloudOff, Paperclip } from "lucide-react";
import * as React from "react";

import { TASK_PILL_CLASS, TaskProjectPill } from "../board/task-form-pills";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Alert, AlertDescription } from "../ui/alert";
import { Button } from "../ui/button";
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
import { Spinner } from "../ui/spinner";
import { Textarea } from "../ui/textarea";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";

import {
  AttachmentList,
  AttachmentPortsContext,
  MAX_ATTACHMENT_BYTES,
  isImageAttachment,
  uploadFailureReason,
} from "./attachments";
import { HostChip, PersonAvatar, notifyDelivery, useHostLabel } from "./bits";
import { FailureText, useDescribeFailure } from "./failure";
import { ReviewTaskPill } from "./task-picker";
import type {
  Attachment,
  HostUnavailableReason,
  Person,
  ReviewAgent,
  ReviewFailure,
  ReviewHost,
  ReviewPorts,
  ReviewProject,
  ReviewTaskOption,
} from "./types";

const NO_CODE = "__none__";

export interface NewReviewDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  ports: ReviewPorts;
  defaultProjectId?: string;
  defaultSource?: string;
  defaultTaskId?: string;
  defaultNoCode?: boolean;
  originSessionId?: string;
  onCreated: (id: string) => void;
}

type BranchState =
  | { status: "idle" }
  | { status: "loading" }
  | {
      status: "ok";
      branches: string[];
      defaultBase: string;
      host: ReviewHost;
      hosted: boolean;
    }
  | {
      status: "error";
      reason?: HostUnavailableReason;
      host?: ReviewHost;
      detail?: string;
      /** 请求本身没成（不是宿主说不可用）。 */
      failure?: ReviewFailure;
    };

function makeTempAttId(): string {
  return `att-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
}

function readAsDataUrl(file: File): Promise<string> {
  return new Promise((resolve) => {
    const reader = new FileReader();
    reader.onload = () =>
      resolve(typeof reader.result === "string" ? reader.result : "");
    reader.onerror = () => resolve("");
    reader.readAsDataURL(file);
  });
}

export function NewReviewDialog({
  open,
  onOpenChange,
  ports,
  defaultProjectId,
  defaultSource,
  defaultTaskId,
  defaultNoCode,
  originSessionId,
  onCreated,
}: NewReviewDialogProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const hostLabel = useHostLabel();
  const [projects, setProjects] = React.useState<ReviewProject[]>([]);
  const [agents, setAgents] = React.useState<ReviewAgent[]>([]);
  const [projectId, setProjectId] = React.useState<string | null>(null);
  const [branchState, setBranchState] = React.useState<BranchState>({
    status: "idle",
  });
  const [branchRetryNonce, setBranchRetryNonce] = React.useState(0);
  const [source, setSource] = React.useState(NO_CODE);
  const [base, setBase] = React.useState("");
  const [title, setTitle] = React.useState("");
  const [description, setDescription] = React.useState("");
  const [descDragging, setDescDragging] = React.useState(false);
  const [deliverables, setDeliverables] = React.useState<Attachment[]>([]);
  const [deliverableError, setDeliverableError] = React.useState<string | null>(
    null,
  );
  const [reviewer, setReviewer] = React.useState<Person>({ kind: "me" });
  const [tasks, setTasks] = React.useState<ReviewTaskOption[]>([]);
  const [taskId, setTaskId] = React.useState<string | null>(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ReviewFailure | null>(null);
  const describeFailure = useDescribeFailure(ports);
  // 打开与切项目时的加载只该跟着端口和项目走，换语言不该把填到一半的表单重置。
  const describeFailureRef = React.useRef(describeFailure);
  React.useEffect(() => {
    describeFailureRef.current = describeFailure;
  });
  const inFlightRef = React.useRef(false);
  const branchReqRef = React.useRef(0);
  const initialProjectRef = React.useRef<string | null>(null);
  const fileInputRef = React.useRef<HTMLInputElement>(null);
  const failedFilesRef = React.useRef<Map<string, File>>(new Map());
  const mountedRef = React.useRef(true);

  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  React.useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setError(null);
    setBusy(false);
    inFlightRef.current = false;
    setProjectId(null);
    setBranchState({ status: "idle" });
    setSource(NO_CODE);
    setBase("");
    setTitle("");
    setDescription("");
    setDescDragging(false);
    setDeliverables([]);
    setDeliverableError(null);
    failedFilesRef.current.clear();
    setReviewer({ kind: "me" });
    setTaskId(defaultTaskId ?? null);

    ports.projects().then(
      (ps) => {
        if (cancelled) return;
        setProjects(ps);
        const p = ps.find((x) => x.id === defaultProjectId) ?? ps[0];
        const nextId = p?.id ?? null;
        initialProjectRef.current = nextId;
        setProjectId(nextId);
      },
      (e: unknown) => {
        if (!cancelled) setError(describeFailureRef.current(e, "projects"));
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
        if (cancelled) return;
        setTasks(list);
        if (defaultTaskId) {
          const tk = list.find((x) => x.id === defaultTaskId);
          if (tk) setTitle((prev) => (prev.trim() === "" ? tk.title : prev));
        }
      },
      () => {},
    );

    return () => {
      cancelled = true;
    };
  }, [open, ports, defaultProjectId, defaultSource, defaultTaskId]);

  // 仅在选中单个项目后拉取该项目的分支；切换项目时递增请求序号，丢弃迟到的旧响应。
  React.useEffect(() => {
    if (!open || !projectId) return;
    const reqId = ++branchReqRef.current;
    setBranchState({ status: "loading" });
    setBase("");
    setSource(NO_CODE);

    ports.branches(projectId).then(
      (res) => {
        if (reqId !== branchReqRef.current) return;
        if (!res.ok) {
          setBranchState({
            status: "error",
            reason: res.reason,
            host: res.host,
            detail: res.detail,
          });
          setSource(NO_CODE);
          return;
        }
        setBranchState({
          status: "ok",
          branches: res.branches,
          defaultBase: res.defaultBase,
          host: res.host,
          hosted: res.hosted,
        });
        setBase(res.defaultBase);
        const isInitial = projectId === initialProjectRef.current;
        if (isInitial && defaultNoCode) {
          setSource(NO_CODE);
        } else {
          const initialSource =
            isInitial && defaultSource && res.branches.includes(defaultSource)
              ? defaultSource
              : (res.branches.find(
                  (b) => b !== res.defaultBase && b.includes("/"),
                ) ??
                res.branches.find((b) => b !== res.defaultBase) ??
                NO_CODE);
          setSource(initialSource);
        }
      },
      (e: unknown) => {
        if (reqId !== branchReqRef.current) return;
        setBranchState({
          status: "error",
          failure: describeFailureRef.current(e, "branches"),
        });
        setSource(NO_CODE);
      },
    );
  }, [open, ports, projectId, branchRetryNonce, defaultSource, defaultNoCode]);

  const uploadSingleFile = React.useCallback(
    async (file: File, tempId: string) => {
      if (!ports.uploadAttachment) {
        const isImg = isImageAttachment({
          name: file.name,
          mime: file.type || "application/octet-stream",
        });
        const url = isImg ? await readAsDataUrl(file) : undefined;
        if (!mountedRef.current) return;
        setDeliverables((prev) =>
          prev.map((a) =>
            a.id === tempId ? { ...a, url, unavailable: undefined } : a,
          ),
        );
        return;
      }

      try {
        const uploaded = await ports.uploadAttachment(file, (progress) => {
          if (!mountedRef.current) return;
          setDeliverables((prev) =>
            prev.map((a) =>
              a.id === tempId
                ? {
                    ...a,
                    unavailable: { reason: "uploading", progress },
                  }
                : a,
            ),
          );
        });
        if (!mountedRef.current) return;
        failedFilesRef.current.delete(tempId);
        setDeliverables((prev) =>
          prev.map((a) => (a.id === tempId ? uploaded : a)),
        );
      } catch (err: unknown) {
        if (!mountedRef.current) return;
        failedFilesRef.current.set(tempId, file);
        const reason = uploadFailureReason(err);
        setDeliverables((prev) =>
          prev.map((a) =>
            a.id === tempId ? { ...a, unavailable: { reason } } : a,
          ),
        );
      }
    },
    [ports],
  );

  const addDeliverableFiles = React.useCallback(
    (raw: File[]) => {
      if (raw.length === 0) return;
      const rejected: string[] = [];
      const accepted: { file: File; placeholder: Attachment }[] = [];
      for (const file of raw) {
        if (file.size > MAX_ATTACHMENT_BYTES) {
          rejected.push(file.name);
          continue;
        }
        const tempId = makeTempAttId();
        accepted.push({
          file,
          placeholder: {
            id: tempId,
            name: file.name,
            size: file.size,
            mime: file.type || "application/octet-stream",
            unavailable: ports.uploadAttachment
              ? { reason: "uploading", progress: 0 }
              : undefined,
          },
        });
      }
      if (rejected.length > 0) {
        setDeliverableError(
          t("review.deliverable.tooLarge", {
            names: rejected.join(t("review.nameSeparator")),
          }),
        );
      } else {
        setDeliverableError(null);
      }
      if (accepted.length > 0) {
        setDeliverables((prev) => [
          ...prev,
          ...accepted.map((x) => x.placeholder),
        ]);
        for (const { file, placeholder } of accepted) {
          void uploadSingleFile(file, placeholder.id);
        }
      }
    },
    [ports.uploadAttachment, t, uploadSingleFile],
  );

  const retryDeliverable = React.useCallback(
    (att: Attachment) => {
      const file = failedFilesRef.current.get(att.id);
      if (!file) return;
      setDeliverables((prev) =>
        prev.map((a) =>
          a.id === att.id
            ? { ...a, unavailable: { reason: "uploading", progress: 0 } }
            : a,
        ),
      );
      void uploadSingleFile(file, att.id);
    },
    [uploadSingleFile],
  );

  const project = projects.find((p) => p.id === projectId);
  const branches = branchState.status === "ok" ? branchState.branches : [];
  const host =
    branchState.status === "ok"
      ? branchState.host
      : branchState.status === "error"
        ? branchState.host
        : undefined;

  const hasCode =
    branchState.status === "ok" &&
    source !== "" &&
    source !== NO_CODE &&
    base !== "" &&
    source !== base;
  const wantCode = source !== "" && source !== NO_CODE;
  const readyDeliverables = deliverables.filter((a) => !a.unavailable);
  const hasUploadingOrFailed = deliverables.some((a) => Boolean(a.unavailable));
  const hasNote = description.trim() !== "";
  const hasDeliverables = readyDeliverables.length > 0;
  const hasAnyContent = hasCode || hasNote || hasDeliverables;
  const hasTitle = title.trim() !== "";

  const canCreate =
    !!project &&
    hasTitle &&
    hasAnyContent &&
    (!wantCode || hasCode) &&
    !hasUploadingOrFailed &&
    !busy;

  const missingHint = !hasAnyContent
    ? t("review.newDialog.missingContent")
    : !hasTitle
      ? t("review.newDialog.missingTitle")
      : null;

  // TaskProjectPill 接收数值 id，这里用 1-based 下标桥接 string sync id，避免复制组件。
  const projectNodes = React.useMemo(
    () =>
      projects.map((p, idx) => ({
        id: idx + 1,
        name: p.name,
        depth: p.depth ?? 0,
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
        code: hasCode ? { source, base } : undefined,
        title: title.trim(),
        description,
        deliverables:
          readyDeliverables.length > 0 ? readyDeliverables : undefined,
        reviewer,
        taskId: taskId ?? undefined,
        originSessionId,
      })
      .then(
        (res) => {
          inFlightRef.current = false;
          setBusy(false);
          const id = typeof res === "string" ? res : res.id;
          if (typeof res !== "string") {
            notifyDelivery(res.delivery, t);
          }
          onOpenChange(false);
          onCreated(id);
        },
        (e: unknown) => {
          inFlightRef.current = false;
          setBusy(false);
          setError(describeFailure(e, "create"));
        },
      );
  };

  const branchFailure: ReviewFailure | null =
    branchState.status === "error"
      ? (branchState.failure ?? {
          message: t(
            `review.hostUnavailable.${branchState.reason ?? "hosting"}`,
            {
              name: branchState.host
                ? hostLabel(branchState.host)
                : t("review.host.device"),
            },
          ),
          detail: branchState.detail,
        })
      : null;

  const attachmentPorts = React.useMemo(
    () => ({
      uploadAttachment: ports.uploadAttachment,
      attachmentUrl: ports.attachmentUrl,
      downloadAttachment: ports.downloadAttachment,
    }),
    [ports.uploadAttachment, ports.attachmentUrl, ports.downloadAttachment],
  );

  return (
    <AttachmentPortsContext.Provider value={attachmentPorts}>
      <DialogShell
        open={open}
        onOpenChange={onOpenChange}
        size="md"
        busy={busy}
        // 只传了附件也算有草稿；没有附件时交给弹窗按打没打过字判断（标题可能是自动带入的）。
        dirty={deliverables.length > 0 || undefined}
      >
        <DialogShellHeader
          title={t("review.newDialog.title")}
          onClose={() => onOpenChange(false)}
        />
        <DialogShellBody className="flex flex-col gap-3.5">
          {error ? (
            <Alert variant="destructive" data-testid="new-review-error">
              <AlertCircle aria-hidden="true" />
              <AlertDescription>
                <FailureText failure={error} />
              </AlertDescription>
            </Alert>
          ) : null}
          <div
            className={cn(
              "flex flex-wrap items-center gap-1.5",
              // 胶囊 28px 高：换行后两行的点按区不能叠在一起。
              isTouch && "gap-x-2 gap-y-4 py-2",
            )}
          >
            <TaskProjectPill
              projects={projectNodes}
              projectId={selectedProjectIdx}
              onChange={(idx) => {
                const p = idx != null ? projects[idx - 1] : undefined;
                setProjectId(p?.id ?? null);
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

          {branchState.status === "loading" ? (
            <div
              data-testid="new-review-branches-loading"
              className="flex items-center gap-2 rounded-lg bg-field-fill px-3 py-2.5 text-xs text-muted-foreground"
            >
              <Spinner className="size-3.5" aria-hidden="true" />
              <span>{t("review.newDialog.loadingBranches")}</span>
            </div>
          ) : branchFailure ? (
            <Alert data-testid="new-review-branches-error">
              <CloudOff aria-hidden="true" />
              <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
                <FailureText failure={branchFailure} />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="new-review-branches-retry"
                  className="h-7 shrink-0 cursor-pointer text-2xs"
                  onClick={() => setBranchRetryNonce((n) => n + 1)}
                >
                  {t("review.retry")}
                </Button>
              </AlertDescription>
            </Alert>
          ) : (
            <div
              className={cn(
                "grid gap-3",
                wantCode ? "grid-cols-2" : "grid-cols-1",
              )}
            >
              <div className="min-w-0">
                <p className="text-xs font-medium text-foreground">
                  {t("review.newDialog.source")}
                </p>
                <Select
                  value={source || NO_CODE}
                  onValueChange={(v) => setSource(v)}
                >
                  <SelectTrigger
                    data-testid="new-review-source"
                    aria-label={t("review.newDialog.source")}
                    className="mt-1 cursor-pointer font-mono text-xs"
                  >
                    <SelectValue
                      placeholder={t("review.newDialog.pickBranch")}
                    />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem
                      value={NO_CODE}
                      data-testid="new-review-source-none"
                      className="text-xs text-muted-foreground"
                    >
                      {t("review.newDialog.noCode")}
                    </SelectItem>
                    {branches
                      .filter((b) => b !== base)
                      .map((b) => (
                        <SelectItem
                          key={b}
                          value={b}
                          className="font-mono text-xs"
                        >
                          {b}
                        </SelectItem>
                      ))}
                  </SelectContent>
                </Select>
              </div>
              {wantCode ? (
                <BranchField
                  label={t("review.newDialog.base")}
                  value={base}
                  branches={branches.filter((b) => b !== source)}
                  onChange={setBase}
                  testId="new-review-base"
                />
              ) : null}
            </div>
          )}

          <div>
            <p className="text-xs font-medium text-foreground">
              {t("review.newDialog.titleField")}
            </p>
            <Input
              autoFocus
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
            <div
              className={cn(
                "relative mt-1 rounded-md",
                descDragging && "ring-2 ring-primary/40",
              )}
              onDragOver={(e) => {
                e.preventDefault();
                e.stopPropagation();
                if (!descDragging) setDescDragging(true);
              }}
              onDragLeave={(e) => {
                if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                  setDescDragging(false);
                }
              }}
              onDrop={(e) => {
                e.preventDefault();
                e.stopPropagation();
                setDescDragging(false);
                const files = Array.from(e.dataTransfer?.files ?? []);
                if (files.length > 0) addDeliverableFiles(files);
              }}
            >
              <Textarea
                data-testid="new-review-description"
                aria-label={t("review.newDialog.description")}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder={t("review.newDialog.descriptionPlaceholder")}
                onPaste={(e) => {
                  const dt = e.clipboardData;
                  if (!dt) return;
                  const files: File[] = [];
                  if (dt.files && dt.files.length > 0) {
                    for (const f of Array.from(dt.files)) files.push(f);
                  } else if (dt.items) {
                    for (const item of Array.from(dt.items)) {
                      if (item.kind === "file") {
                        const f = item.getAsFile();
                        if (f) files.push(f);
                      }
                    }
                  }
                  if (files.length > 0) {
                    e.preventDefault();
                    addDeliverableFiles(files);
                  }
                }}
                rows={3}
                className="min-h-[76px] resize-none text-xs leading-relaxed md:text-xs"
              />
              {descDragging ? (
                <div className="pointer-events-none absolute inset-0 flex items-center justify-center rounded-md bg-primary/8 text-xs font-medium text-primary-text">
                  {t("review.deliverable.dropHint")}
                </div>
              ) : null}
            </div>
          </div>

          <div>
            <div className="flex items-center justify-between">
              <p className="text-xs font-medium text-foreground">
                {t("review.newDialog.attachments")}
              </p>
              <input
                ref={fileInputRef}
                type="file"
                multiple
                data-testid="new-review-deliverable-input"
                className="hidden"
                onChange={(e) => {
                  const list = Array.from(e.target.files ?? []);
                  e.target.value = "";
                  if (list.length > 0) addDeliverableFiles(list);
                }}
              />
              <Button
                type="button"
                variant="outline"
                size="xs"
                data-testid="new-review-add-deliverable"
                onClick={() => fileInputRef.current?.click()}
                className="cursor-pointer gap-1"
              >
                <Paperclip className="size-3" aria-hidden="true" />
                {t("review.newDialog.addAttachment")}
              </Button>
            </div>
            {deliverables.length > 0 ? (
              <AttachmentList
                compact
                attachments={deliverables}
                onRemove={(id) => {
                  failedFilesRef.current.delete(id);
                  setDeliverables((prev) => prev.filter((a) => a.id !== id));
                }}
                onRetry={retryDeliverable}
                className={isTouch ? "mt-3" : "mt-2"}
              />
            ) : null}
            {deliverableError ? (
              <p
                data-testid="new-review-deliverable-error"
                role="alert"
                className="mt-1.5 text-2xs text-destructive-text"
              >
                {deliverableError}
              </p>
            ) : null}
          </div>
        </DialogShellBody>
        <DialogShellFooter
          left={
            <div className="flex min-w-0 items-center gap-2">
              {hasCode && host ? <HostChip host={host} /> : null}
              {missingHint ? (
                <span
                  data-testid="new-review-missing-hint"
                  className="truncate text-2xs text-muted-foreground"
                >
                  {missingHint}
                </span>
              ) : null}
            </div>
          }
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
    </AttachmentPortsContext.Provider>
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
  const isTouch = useTouch();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          data-testid="new-review-reviewer"
          className={cn(
            isTouch && TOUCH_HIT_AREA,
            TASK_PILL_CLASS,
            "max-w-[12rem]",
          )}
        >
          <PersonAvatar person={value} className="size-3.5 text-[9px]" />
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
      <DropdownMenuContent align="start" className="min-w-[160px]">
        <DropdownMenuItem
          onClick={() => onChange({ kind: "me" })}
          className="cursor-pointer gap-2 text-xs"
        >
          <PersonAvatar person={{ kind: "me" }} className="size-4 text-3xs" />
          <span>{t("review.newDialog.reviewerMe")}</span>
        </DropdownMenuItem>
        {agents.length > 0 ? <DropdownMenuSeparator /> : null}
        {agents.map((a) => (
          <DropdownMenuItem
            key={a.id}
            onClick={() => onChange(a)}
            className="cursor-pointer gap-2 text-xs"
          >
            <PersonAvatar person={a} className="size-4 text-3xs" />
            <span className="truncate">{a.name}</span>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
