// 启动加载页、启动失败页与界面崩溃页共用的画面。它们在主界面之外渲染（主界面还没
// 起来，或者已经崩了），所以只依赖设计 token、共享按钮与 i18n，不碰任何业务 store。

import { useEffect, useState, type ReactNode } from "react";
import { Button, agentreLogoUrl, cn } from "@agentre-hub/agentre-ui";
import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";

import { WindowsWindowControls } from "@/components/agentre/chrome";
import { detectBrowserPlatform } from "@/lib/platform";

/** 某一步持续多久之后才在加载页上写出来；更快的步骤只看到 logo 一闪。 */
export const BOOT_STEP_REVEAL_MS = 1000;

/** 初始化步骤（Go 端 bootstrap.Step）→ 加载页文字与失败页副标题。 */
const STEP_TEXT_KEYS = {
  dataDir: "boot.step.dataDir",
  database: "boot.step.database",
  keychain: "boot.step.keychain",
  migrate: "boot.step.migrate",
  services: "boot.step.services",
} as const;
type KnownStep = keyof typeof STEP_TEXT_KEYS;

const FAILURE_REASON_KEYS = {
  dataDir: "boot.failure.reason.dataDir",
  database: "boot.failure.reason.database",
  keychain: "boot.failure.reason.keychain",
  migrate: "boot.failure.reason.migrate",
  services: "boot.failure.reason.services",
} as const satisfies Record<KnownStep, string>;

function knownStep(step: string): KnownStep | null {
  return Object.hasOwn(STEP_TEXT_KEYS, step) ? (step as KnownStep) : null;
}

/** 整窗外壳：任何空白处都能拖动窗口；Windows 是无边框窗口，补上窗口按钮。 */
function BootFrame({ children }: { children: ReactNode }) {
  const isWindows = detectBrowserPlatform() === "windows";
  return (
    <div className="wails-drag fixed inset-0 flex flex-col bg-chrome text-foreground">
      <div className="flex h-10 shrink-0 justify-end">
        {isWindows ? <WindowsWindowControls /> : null}
      </div>
      <div className="flex min-h-0 flex-1 items-center justify-center overflow-auto px-8 pb-10">
        {children}
      </div>
    </div>
  );
}

export function BootLoadingScreen({ step }: { step: string }) {
  const { t } = useTranslation();
  const [shownStep, setShownStep] = useState<KnownStep | null>(null);

  useEffect(() => {
    setShownStep(null);
    const known = knownStep(step);
    if (!known) return;
    const timer = window.setTimeout(
      () => setShownStep(known),
      BOOT_STEP_REVEAL_MS,
    );
    return () => window.clearTimeout(timer);
  }, [step]);

  return (
    <BootFrame>
      <div
        role="status"
        aria-busy="true"
        aria-label={t("boot.loading")}
        className="flex flex-col items-center gap-4"
      >
        <img src={agentreLogoUrl} alt="" className="size-16" />
        <Loader2
          aria-hidden="true"
          className="size-5 animate-spin text-muted-foreground motion-reduce:animate-none"
        />
        <p className="h-4 text-xs text-muted-foreground">
          {shownStep ? t(STEP_TEXT_KEYS[shownStep]) : null}
        </p>
      </div>
    </BootFrame>
  );
}

export type BootLocation = {
  label: string;
  path: string;
  onOpen: () => void;
  disabled?: boolean;
};

type BootPanelProps = {
  title: string;
  description: string;
  /** 错误原文：可多行，可选中复制。 */
  detail: string;
  /** 版本 · 提交 · 平台 */
  build: string;
  locations: BootLocation[];
  actions: ReactNode;
};

/** 启动失败页与界面崩溃页的同一套布局。 */
export function BootPanel({
  title,
  description,
  detail,
  build,
  locations,
  actions,
}: BootPanelProps) {
  return (
    <BootFrame>
      <div className="wails-no-drag flex w-[600px] max-w-full flex-col gap-5">
        <div role="alert" className="flex items-start gap-3.5">
          <img src={agentreLogoUrl} alt="" className="size-10 shrink-0" />
          <div className="min-w-0">
            <p className="text-base font-semibold">{title}</p>
            <p className="mt-1 text-sm leading-relaxed text-muted-foreground">
              {description}
            </p>
          </div>
        </div>
        <div
          data-selectable-text="true"
          className="max-h-44 overflow-auto rounded-lg bg-code-surface px-3.5 py-3 font-mono text-xs leading-relaxed"
        >
          <div className="whitespace-pre-wrap break-words text-destructive-text">
            {detail}
          </div>
          <div className="mt-2 text-code-muted-foreground">{build}</div>
        </div>
        {locations.length > 0 ? (
          <div className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 text-xs">
            {locations.map((loc) => (
              <BootLocationRow key={loc.label} location={loc} />
            ))}
          </div>
        ) : null}
        <div className="flex justify-end gap-2">{actions}</div>
      </div>
    </BootFrame>
  );
}

function BootLocationRow({ location }: { location: BootLocation }) {
  const { t } = useTranslation();
  return (
    <>
      <span className="text-muted-foreground">{location.label}</span>
      <span
        data-selectable-text="true"
        title={location.path}
        className={cn("truncate font-mono", !location.path && "opacity-0")}
      >
        {location.path}
      </span>
      <Button
        size="xs"
        variant="secondary"
        aria-label={t("boot.location.openLabel", { label: location.label })}
        disabled={location.disabled}
        onClick={location.onOpen}
      >
        {t("boot.location.open")}
      </Button>
    </>
  );
}

export type BootStatusView = {
  phase: string;
  step: string;
  error: string;
  displayName: string;
  version: string;
  commit: string;
  platform: string;
  logsDir: string;
  dataDir: string;
  dataDirExists: boolean;
};

export function buildLine(status: BootStatusView): string {
  return [
    `${status.displayName} ${status.version}`.trim(),
    status.commit,
    status.platform,
  ]
    .filter(Boolean)
    .join(" · ");
}

type BootFailurePageProps = {
  status: BootStatusView;
  onOpenLogs: () => void;
  onOpenData: () => void;
  onRetry: () => void;
  onQuit: () => void;
};

export function BootFailurePage({
  status,
  onOpenLogs,
  onOpenData,
  onRetry,
  onQuit,
}: BootFailurePageProps) {
  const { t } = useTranslation();
  const step = knownStep(status.step);
  return (
    <BootPanel
      title={t("boot.failure.title", { name: status.displayName })}
      description={t(
        step ? FAILURE_REASON_KEYS[step] : "boot.failure.reason.unknown",
      )}
      detail={status.error}
      build={buildLine(status)}
      locations={[
        {
          label: t("boot.location.logs"),
          path: status.logsDir,
          onOpen: onOpenLogs,
        },
        {
          label: t("boot.location.data"),
          path: status.dataDir,
          onOpen: onOpenData,
          disabled: !status.dataDirExists,
        },
      ]}
      actions={
        <>
          <Button size="sm" variant="secondary" onClick={onQuit}>
            {t("boot.failure.quit")}
          </Button>
          <Button size="sm" autoFocus onClick={onRetry}>
            {t("boot.failure.retry")}
          </Button>
        </>
      }
    />
  );
}
