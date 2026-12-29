import * as React from "react";
import { Circle, Plus } from "lucide-react";
import { toast } from "sonner";

import { statusLabelForApp, statusMarkForApp } from "../apps/app-detail";
import { effectiveAppStatus, type AppView } from "../apps/types";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { PluginErrorText } from "../plugins/error-text";
import { PluginIcon } from "../plugins/plugin-icon";
import type { PluginsPort } from "../plugins/types";
import { Button } from "../ui/button";
import {
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
} from "../ui/dialog-shell";
import { StatusMark } from "../ui/status-mark";
import {
  installJobs,
  isActiveInstall,
  useInstallJobs,
  type InstallJob,
  type InstallResult,
} from "./install-jobs";
import { appUpdateAvailable, installedAppsOf } from "./installed-apps";

/** 超过这么久就说一声「比平时久」。 */
const SLOW_MS = 120_000;
/** 设备多久没应答就不再说它「仍在线」。 */
const SEEN_FRESH_MS = 15_000;

function useNow(running: boolean): number {
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    if (!running) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [running]);
  return now;
}

function clock(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(total / 60)}:${String(total % 60).padStart(2, "0")}`;
}

const subjectOf = (job: InstallJob) =>
  job.item.kind === "app" ? "app" : "plugin";

/** 有「下载 → 启动」两步的只有程序应用；插件与网页应用就是一步。 */
const hasStages = (job: InstallJob) =>
  job.item.kind === "app" && job.item.appKind !== "web";

function StepRow({
  mark,
  label,
  time,
  muted,
}: {
  mark: React.ReactNode;
  label: string;
  time?: string;
  muted?: boolean;
}) {
  return (
    <div
      className={cn(
        "flex min-h-7 items-center gap-2.5 text-xs",
        muted ? "text-muted-foreground" : "text-foreground",
      )}
    >
      <span className="flex size-4 shrink-0 items-center justify-center">
        {mark}
      </span>
      <span className="min-w-0 flex-1">{label}</span>
      {time ? (
        // 每秒跳一次的数字不读给屏幕阅读器。
        <span
          aria-hidden="true"
          className="font-mono text-2xs tabular-nums text-muted-foreground"
        >
          {time}
        </span>
      ) : null}
    </div>
  );
}

/** 一次安装走到哪了：做完的打勾，正在做的转圈并走表，没开始的是空心圆。 */
export function InstallProgress({ job }: { job: InstallJob }) {
  const { t } = useUiTranslation();
  const running = job.phase === "downloading" || job.phase === "starting";
  const now = useNow(running);
  const device = job.deviceName ?? "";

  if (job.phase === "failed") {
    return (
      <div role="alert" className="text-xs text-destructive-text">
        <PluginErrorText
          code={job.error?.code}
          raw={job.error?.raw}
          subject={subjectOf(job)}
        />
      </div>
    );
  }
  if (job.phase === "offline") {
    return (
      <div role="status">
        <StepRow
          mark={<StatusMark state="offline" />}
          label={t("market.install.offline", { device })}
        />
      </div>
    );
  }

  const elapsed = clock(now - job.phaseStartedAt);
  const slow = now - job.phaseStartedAt >= SLOW_MS;
  const online =
    job.deviceSeenAt !== undefined && now - job.deviceSeenAt < SEEN_FRESH_MS;
  return (
    <div role="status" className="flex flex-col gap-1">
      {!hasStages(job) ? (
        <StepRow
          mark={<StatusMark state="running" />}
          label={t("market.install.installing")}
          time={elapsed}
        />
      ) : job.phase === "starting" ? (
        <>
          <StepRow
            mark={<StatusMark state="done" />}
            label={t("market.install.downloaded")}
            time={clock(job.downloadMs ?? 0)}
            muted
          />
          <StepRow
            mark={<StatusMark state="running" />}
            label={t("market.install.starting")}
            time={elapsed}
          />
        </>
      ) : (
        <>
          <StepRow
            mark={<StatusMark state="running" />}
            label={t("market.install.downloading")}
            time={elapsed}
          />
          <StepRow
            mark={
              <Circle
                className="size-3.5 text-muted-foreground"
                aria-hidden="true"
              />
            }
            label={t("market.install.start")}
            muted
          />
        </>
      )}
      {slow ? (
        <p className="pl-6.5 text-2xs text-muted-foreground">
          {online && device
            ? t("market.install.slowOnline", { device })
            : t("market.install.slow")}
        </p>
      ) : null}
    </div>
  );
}

/** 安装弹窗的后半程：进度、结果，随时能关。 */
export function InstallDialogProgress({
  job,
  onClose,
  onOpenInstalled,
  onRetry,
}: {
  job: InstallJob;
  onClose: () => void;
  onOpenInstalled: (result: InstallResult) => void;
  onRetry: () => void;
}) {
  const { t } = useUiTranslation();
  const name = job.item.name;
  const active = isActiveInstall(job);

  React.useEffect(() => installJobs.watch(job.id), [job.id]);

  return (
    <>
      <DialogShellHeader
        title={t(
          job.phase === "done"
            ? "market.install.titleDone"
            : job.phase === "failed"
              ? "market.install.titleFailed"
              : "market.install.titleRunning",
          { name },
        )}
        onClose={onClose}
      />
      <DialogShellBody>
        {job.phase === "done" ? (
          <p role="status" className="text-xs text-muted-foreground">
            {job.deviceName
              ? t("market.install.installedTo", { device: job.deviceName })
              : t("market.install.ready")}
          </p>
        ) : (
          <div className="flex flex-col gap-3">
            <div className="rounded-lg bg-field-fill px-3.5 py-2.5">
              <InstallProgress job={job} />
            </div>
            {active && job.phase !== "offline" ? (
              <p className="text-xs text-muted-foreground">
                {t("market.install.keepsGoing")}
              </p>
            ) : null}
          </div>
        )}
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          size="sm"
          variant={active ? "outline" : "ghost"}
          onClick={onClose}
        >
          {job.phase === "done"
            ? t("market.install.finish")
            : t("common.close")}
        </Button>
        {job.phase === "done" ? (
          <Button
            type="button"
            size="sm"
            onClick={() => onOpenInstalled(job.result ?? {})}
          >
            {t("market.actions.open")}
          </Button>
        ) : job.phase === "failed" ? (
          <Button type="button" size="sm" onClick={onRetry}>
            {t("plugins.actions.retry")}
          </Button>
        ) : null}
      </DialogShellFooter>
    </>
  );
}

function sectionTitle(
  job: InstallJob,
  t: (key: string, options?: Record<string, unknown>) => string,
): string {
  const device = job.deviceName;
  const failed = job.phase === "failed";
  if (!device) {
    return t(
      failed
        ? "market.install.sectionFailed"
        : "market.install.sectionInstalling",
    );
  }
  if (job.updating) {
    return t(
      failed
        ? "market.install.sectionUpdateFailed"
        : "market.install.sectionUpdating",
      { device },
    );
  }
  return t(
    failed
      ? "market.install.sectionFailedTo"
      : "market.install.sectionInstallingTo",
    { device },
  );
}

/** 市场详情里，正在装（或刚失败）的那几次。 */
export function InstallJobSections({
  jobs,
  onRetry,
}: {
  jobs: readonly InstallJob[];
  onRetry: (job: InstallJob) => void;
}) {
  const { t } = useUiTranslation();
  return jobs
    .filter((job) => job.phase !== "done")
    .map((job) => (
      <section key={job.id} className="flex flex-col gap-2">
        <h2 className="text-xs font-semibold text-foreground">
          {sectionTitle(job, t)}
        </h2>
        <div className="flex items-center gap-3 rounded-lg bg-field-fill px-4 py-3">
          <div className="min-w-0 flex-1">
            <InstallProgress job={job} />
          </div>
          {job.phase === "failed" ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => onRetry(job)}
            >
              {t("plugins.actions.retry")}
            </Button>
          ) : null}
        </div>
      </section>
    ));
}

/** 市场详情里，应用已经装在哪几台设备上。 */
export function InstalledDevicesSection({
  item,
  apps,
  busy,
  onOpen,
  onUpdate,
  onAddDevice,
}: {
  item: InstallJob["item"];
  apps: readonly AppView[];
  /** 正在装或更新这个应用。 */
  busy: boolean;
  onOpen: (app: AppView) => void;
  onUpdate: (app: AppView) => void;
  /** 还有别的设备可装时才给。 */
  onAddDevice?: () => void;
}) {
  const { t } = useUiTranslation();
  const many = apps.length > 1;
  return (
    <section className="flex flex-col gap-2">
      <h2 className="text-xs font-semibold text-foreground">
        {t("market.install.devices")}
      </h2>
      <div className="flex flex-col rounded-lg bg-field-fill p-1">
        {apps.map((app) => {
          const status = effectiveAppStatus(app);
          const outdated = appUpdateAvailable(item, app);
          const update = many && outdated;
          return (
            <div
              key={app.id}
              className="flex min-h-11 items-center gap-3 px-3 py-1.5 text-xs"
            >
              <span className="min-w-0 flex-1 truncate text-foreground">
                {app.deviceName ?? app.deviceFingerprint}
              </span>
              {app.version ? (
                <span className="font-mono text-2xs text-muted-foreground">
                  v{app.version}
                </span>
              ) : null}
              <span className="inline-flex items-center gap-1.5 text-2xs text-muted-foreground">
                <StatusMark state={statusMarkForApp(status)} />
                {statusLabelForApp(app, t)}
              </span>
              {many || outdated ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-7 text-xs"
                  disabled={update && (busy || status === "offline")}
                  onClick={() => (update ? onUpdate(app) : onOpen(app))}
                >
                  {update
                    ? t("market.actions.update")
                    : t("market.actions.open")}
                </Button>
              ) : null}
            </div>
          );
        })}
        {onAddDevice && !busy ? (
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="min-h-9 justify-start gap-2 px-3 text-xs"
            onClick={onAddDevice}
          >
            <Plus className="size-3.5" aria-hidden="true" />
            {t("market.install.addDevice")}
          </Button>
        ) : null}
      </div>
    </section>
  );
}

/** 应用页要画的「正在装」：设备上已经登记了的由它自己的卡片说。 */
export function useInstallingApps(apps: readonly AppView[]): InstallJob[] {
  const jobs = useInstallJobs();
  return jobs.filter(
    (job) =>
      job.item.kind === "app" &&
      job.phase !== "done" &&
      !installedAppsOf(job.item, apps).some(
        (app) =>
          app.kind === "web" || app.deviceFingerprint === job.deviceFingerprint,
      ),
  );
}

/** 应用页里，装完之前先占一张卡。 */
export function InstallingAppCard({ job }: { job: InstallJob }) {
  const { t } = useUiTranslation();
  const running = job.phase === "downloading" || job.phase === "starting";
  const now = useNow(running);
  return (
    <div
      data-slot="installing-app-card"
      className="flex flex-col gap-3 rounded-lg bg-field-fill p-3.5"
    >
      <div className="flex items-start gap-3">
        <PluginIcon
          name={job.item.name}
          seed={job.item.key}
          icon={job.item.icon}
          size="md"
        />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-xs font-semibold text-foreground">
            {job.item.name}
          </span>
          <span className="mt-0.5 line-clamp-2 block text-2xs leading-relaxed text-muted-foreground">
            {job.item.description}
          </span>
        </span>
      </div>
      <div className="mt-auto flex items-center gap-1.5 pt-1 text-2xs text-muted-foreground">
        <StatusMark
          state={
            running ? "running" : job.phase === "failed" ? "failed" : "offline"
          }
        />
        {job.deviceName ? (
          <>
            <span className="truncate">{job.deviceName}</span>
            <span aria-hidden="true">·</span>
          </>
        ) : null}
        <span>
          {job.phase === "failed"
            ? t("market.install.sectionFailed")
            : job.phase === "offline"
              ? t("apps.status.offline")
              : t(
                  !hasStages(job)
                    ? "market.install.installing"
                    : job.phase === "starting"
                      ? "market.install.starting"
                      : "market.install.downloading",
                )}
        </span>
        {running ? (
          <span aria-hidden="true" className="ml-auto font-mono tabular-nums">
            {clock(now - job.phaseStartedAt)}
          </span>
        ) : job.phase === "failed" ? (
          <span className="ml-auto flex gap-1">
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-7 text-xs"
              onClick={() => installJobs.dismiss(job.id)}
            >
              {t("common.close")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 text-xs"
              onClick={() => installJobs.retry(job.id)}
            >
              {t("plugins.actions.retry")}
            </Button>
          </span>
        ) : null}
      </div>
    </div>
  );
}

export interface InstallNoticesProps {
  /** 通知里点「打开」。 */
  onOpen: (result: InstallResult) => void;
  /**
   * 刷新后接着跟没做完的安装（浏览器宿主用）。`storageKey` 要带账号；桌面端的安装由
   * 本机后端做，不需要。
   */
  resume?: { storageKey: string; port: PluginsPort };
}

/** 宿主在外壳里挂一次：弹窗关了、页面走了之后，安装的结果由它通知。 */
export function InstallNotices({ onOpen, resume }: InstallNoticesProps) {
  const { t } = useUiTranslation();
  const latest = React.useRef({ onOpen, t });
  React.useLayoutEffect(() => {
    latest.current = { onOpen, t };
  });

  React.useEffect(
    () =>
      installJobs.onSettled((job) => {
        if (installJobs.isWatched(job.id)) return;
        const { onOpen: open, t: tr } = latest.current;
        const name = job.item.name;
        const device = job.deviceName;
        if (job.phase === "failed") {
          toast.error(
            job.updating && device
              ? tr("market.install.toastUpdateFailed", { name, device })
              : tr("market.install.toastFailed", { name }),
          );
          return;
        }
        toast.success(
          job.updating && device
            ? tr("market.install.toastUpdated", {
                name,
                device,
                version: job.item.version,
              })
            : device
              ? tr("market.install.toastInstalledTo", { name, device })
              : tr("market.install.toastInstalled", { name }),
          {
            action: {
              label: tr("market.actions.open"),
              onClick: () => open(job.result ?? {}),
            },
          },
        );
        installJobs.dismiss(job.id);
      }),
    [],
  );

  const storageKey = resume?.storageKey;
  const port = resume?.port;
  React.useEffect(() => {
    if (!storageKey || !port) return;
    return installJobs.persist(storageKey, port);
  }, [storageKey, port]);

  return null;
}
