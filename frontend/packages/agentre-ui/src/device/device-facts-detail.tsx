// 设备页展开一行：这台设备上报的情况（只读）加上它仅有的两处可编辑项——标签与仅此设备的
// CLI 路径覆盖。写入口全部经 DeviceDetailPorts 进来，宿主没给的那一项就不画控件。
import * as React from "react";
import { Loader2, RotateCw, X } from "lucide-react";

import {
  NATIVE_LOGIN_METHODS,
  NATIVE_LOGIN_STATES,
  type NativeLoginMethod,
  type NativeLoginState,
} from "../engine/dispatch-vocabulary.gen";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { formatRelativeTime } from "../lib/relative-time";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";

import {
  DEVICE_KNOWN_RUNTIMES,
  DEVICE_NATIVE_LOGIN_RUNTIMES,
  deviceRuntimeLabel,
} from "./device-runtimes";
import type {
  DeviceDetailPorts,
  DeviceListItemView,
  DeviceLocalPathDTO,
  DeviceRuntimeFactDTO,
} from "./types";

type Translate = ReturnType<typeof useUiTranslation>["t"];

export function DeviceFactsDetail({
  device,
  now,
  ports = {},
  children,
}: {
  device: DeviceListItemView;
  now: number;
  ports?: DeviceDetailPorts;
  /** 宿主追加在情况下面的内容（例如另一台桌面端的会话列表）。 */
  children?: React.ReactNode;
}) {
  const { t } = useUiTranslation();
  const facts = device.facts ?? null;

  return (
    <div
      data-testid="device-facts-detail"
      className="mt-2 flex flex-col gap-3 rounded-md bg-sheet px-3 py-3"
    >
      <LabelsEditor labels={device.labels} save={ports.saveLabels} />
      {facts ? (
        <>
          <RuntimesSection facts={facts.runtimes ?? []} ports={ports} />
          <EndpointsSection device={device} ports={ports} />
          <ProjectsSection reported={facts.local_paths ?? []} ports={ports} />
          <Section title={t("devices.facts.skillPacks")}>
            <div
              data-testid="device-skill-packs"
              className="flex flex-col gap-1"
            >
              {(facts.skill_packs ?? []).every(
                (s) => (s.pack_ids ?? []).length === 0,
              ) ? (
                <Muted>{t("devices.facts.noSkillPacks")}</Muted>
              ) : (
                (facts.skill_packs ?? [])
                  .filter((s) => (s.pack_ids ?? []).length > 0)
                  .map((s) => (
                    <div key={s.runtime} className="flex gap-2 text-xs">
                      <span className="shrink-0 font-medium">
                        {deviceRuntimeLabel(s.runtime, t)}
                      </span>
                      <span className="min-w-0 text-muted-foreground">
                        {(s.pack_ids ?? []).join(", ")}
                      </span>
                    </div>
                  ))
              )}
            </div>
          </Section>
        </>
      ) : (
        <>
          <Muted>{t("devices.facts.neverReported")}</Muted>
          {/* 没上报过也照样能写这台设备的 CLI 路径覆盖；此时不对「装没装」下结论。 */}
          {ports.cliPaths ? (
            <RuntimesSection facts={null} ports={ports} />
          ) : null}
          {/* 路径由宿主自己持有时（不靠上报），没上报过也照样列出、照样能添。 */}
          {ports.projectPaths?.rows || ports.projectPaths?.projects ? (
            <ProjectsSection reported={[]} ports={ports} />
          ) : null}
        </>
      )}
      {children}
      <ReportFooter
        reportedAt={facts ? (device.reportedAt ?? 0) : 0}
        now={now}
        refresh={ports.refresh}
      />
    </div>
  );
}

function Section({
  title,
  children,
}: {
  title: string;
  children: React.ReactNode;
}) {
  const id = React.useId();
  return (
    <section aria-labelledby={id} className="flex flex-col gap-1.5">
      <h4
        id={id}
        className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground"
      >
        {title}
      </h4>
      {children}
    </section>
  );
}

function Muted({ children }: { children: React.ReactNode }) {
  return <p className="text-xs text-muted-foreground">{children}</p>;
}

function LabelsEditor({
  labels,
  save,
}: {
  labels: string[];
  save?: (labels: string[]) => Promise<void>;
}) {
  const { t } = useUiTranslation();
  const [draft, setDraft] = React.useState("");
  const [failed, setFailed] = React.useState(false);

  const write = (next: string[]) => {
    if (!save) return;
    setFailed(false);
    save(next).catch(() => setFailed(true));
  };

  const add = () => {
    const label = draft.trim();
    if (!label || labels.includes(label)) {
      setDraft("");
      return;
    }
    setDraft("");
    write([...labels, label]);
  };

  return (
    <Section title={t("devices.facts.labels")}>
      <div className="flex flex-wrap items-center gap-1.5">
        {labels.length === 0 && !save ? (
          <Muted>{t("devices.facts.noLabels")}</Muted>
        ) : null}
        {labels.map((label) => (
          <span
            key={label}
            className="inline-flex items-center gap-1 rounded-sm bg-button-fill px-1.5 py-0.5 text-2xs"
          >
            {label}
            {save ? (
              <button
                type="button"
                aria-label={t("devices.facts.removeLabel", { label })}
                className="text-muted-foreground hover:text-foreground focus-visible:focus-outline"
                onClick={() => write(labels.filter((l) => l !== label))}
              >
                <X className="size-3" aria-hidden="true" />
              </button>
            ) : null}
          </span>
        ))}
        {save ? (
          <Input
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                add();
              }
            }}
            placeholder={t("devices.facts.addLabel")}
            aria-label={t("devices.facts.addLabel")}
            className="h-6 w-32 px-2 text-2xs"
          />
        ) : null}
      </div>
      {failed ? (
        <p role="alert" className="text-2xs text-destructive-text">
          {t("devices.facts.labelsSaveFailed")}
        </p>
      ) : null}
    </Section>
  );
}

function RuntimesSection({
  facts,
  ports,
}: {
  /** null = 没上报过：只列已知运行时的 CLI 路径覆盖，不写「没找到」。 */
  facts: DeviceRuntimeFactDTO[] | null;
  ports: DeviceDetailPorts;
}) {
  const { t } = useUiTranslation();
  const byRuntime = new Map((facts ?? []).map((f) => [f.runtime, f] as const));
  const runtimes: string[] = [...DEVICE_KNOWN_RUNTIMES];
  for (const f of facts ?? []) {
    if (!runtimes.includes(f.runtime)) runtimes.push(f.runtime);
  }
  return (
    <Section title={t("devices.facts.runtimes")}>
      <div className="flex flex-col gap-1.5">
        {runtimes.map((runtime) => (
          <RuntimeLine
            key={runtime}
            runtime={runtime}
            fact={byRuntime.get(runtime)}
            reported={facts !== null}
            cliPaths={ports.cliPaths}
          />
        ))}
      </div>
    </Section>
  );
}

function includes<T extends string>(
  values: readonly T[],
  value: string | undefined,
): value is T {
  return (values as readonly (string | undefined)[]).includes(value);
}

// 登录方式与状态的取值由 Go 生成。下面两个函数都没有 default：词表多出一个值而这里没写，
// 类型检查会报错。
function loginMethodText(method: NativeLoginMethod, t: Translate): string {
  switch (method) {
    case "claudeAccount":
      return t("devices.facts.login.method.claudeAccount");
    case "chatgpt":
      return t("devices.facts.login.method.chatgpt");
    case "apiKey":
      return t("devices.facts.login.method.apiKey");
  }
}

function loginStateText(
  state: NativeLoginState,
  method: string | undefined,
  t: Translate,
): string {
  switch (state) {
    case "loggedIn":
      return includes(NATIVE_LOGIN_METHODS, method)
        ? t("devices.facts.login.loggedInVia", {
            method: loginMethodText(method, t),
          })
        : t("devices.facts.login.loggedIn");
    case "loggedOut":
      return t("devices.facts.login.loggedOut");
    case "unknown":
      return t("devices.facts.login.unknown");
  }
}

/** 没有状态、或状态不认识时按未知显示。 */
function loginText(fact: DeviceRuntimeFactDTO, t: Translate): string {
  const state = includes(NATIVE_LOGIN_STATES, fact.native_login)
    ? fact.native_login
    : "unknown";
  return loginStateText(state, fact.native_login_method, t);
}

function RuntimeLine({
  runtime,
  fact,
  reported,
  cliPaths,
}: {
  runtime: string;
  fact?: DeviceRuntimeFactDTO;
  reported: boolean;
  cliPaths?: DeviceDetailPorts["cliPaths"];
}) {
  const { t } = useUiTranslation();
  const label = deviceRuntimeLabel(runtime, t);
  const found = fact?.found === true;
  return (
    <div
      data-testid={`device-runtime-${runtime}`}
      className="flex flex-col gap-1"
    >
      <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5 text-xs">
        <span className="w-24 shrink-0 font-medium">{label}</span>
        {found ? (
          <>
            {fact?.version ? (
              <span className="font-mono text-2xs">{fact.version}</span>
            ) : null}
            {fact?.path ? (
              <span className="min-w-0 truncate font-mono text-2xs text-muted-foreground">
                {fact.path}
              </span>
            ) : null}
            {fact?.below_minimum ? (
              <span className="text-2xs text-status-waiting-text">
                {t("devices.facts.belowMinimum", {
                  version: fact.minimum_version ?? "",
                })}
              </span>
            ) : null}
            {DEVICE_NATIVE_LOGIN_RUNTIMES.includes(runtime) && fact ? (
              <span
                className={cn(
                  "text-2xs",
                  fact.native_login === "loggedOut"
                    ? "text-status-waiting-text"
                    : "text-muted-foreground",
                )}
              >
                {loginText(fact, t)}
              </span>
            ) : null}
          </>
        ) : reported ? (
          <span className="text-2xs text-muted-foreground">
            {t("devices.facts.notFound")}
          </span>
        ) : null}
      </div>
      {cliPaths ? (
        <CLIPathField runtime={runtime} label={label} cliPaths={cliPaths} />
      ) : null}
    </div>
  );
}

function CLIPathField({
  runtime,
  label,
  cliPaths,
}: {
  runtime: string;
  label: string;
  cliPaths: NonNullable<DeviceDetailPorts["cliPaths"]>;
}) {
  const { t } = useUiTranslation();
  const [value, setValue] = React.useState("");
  const saved = React.useRef("");
  const [failed, setFailed] = React.useState(false);
  // 宿主可能每次渲染都递来新的端口闭包；读存着的覆盖只在这一行出现（与换运行时）时做
  // 一次，否则会把用户正在敲的内容盖回存着的值。
  const getRef = React.useRef(cliPaths.get);
  React.useEffect(() => {
    getRef.current = cliPaths.get;
  });

  React.useEffect(() => {
    let cancelled = false;
    getRef.current(runtime).then(
      (path) => {
        if (cancelled) return;
        saved.current = path ?? "";
        setValue(path ?? "");
      },
      () => {},
    );
    return () => {
      cancelled = true;
    };
  }, [runtime]);

  const commit = () => {
    const next = value.trim();
    if (next === saved.current) return;
    setFailed(false);
    cliPaths.set(runtime, next).then(
      () => {
        saved.current = next;
      },
      () => setFailed(true),
    );
  };

  return (
    <div className="flex flex-col gap-0.5 pl-26">
      <Input
        value={value}
        onChange={(e) => setValue(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            commit();
          }
        }}
        placeholder={t("devices.facts.cliPathPlaceholder")}
        aria-label={t("devices.facts.cliPathAria", { runtime: label })}
        className="h-7 font-mono text-2xs"
      />
      {failed ? (
        <p role="alert" className="text-2xs text-destructive-text">
          {t("devices.facts.cliPathSaveFailed")}
        </p>
      ) : null}
    </div>
  );
}

/**
 * 项目路径一节：上报的路径与宿主自己持有的路径按项目合并（同一项目以宿主那份为准），
 * 宿主给了可配的项目时末尾是「添加项目路径」——挑一个还没路径的项目，就地出现一行空的
 * 路径框，失焦写入。
 */
function ProjectsSection({
  reported,
  ports,
}: {
  reported: readonly DeviceLocalPathDTO[];
  ports: DeviceDetailPorts;
}) {
  const { t } = useUiTranslation();
  const projectPaths = ports.projectPaths;
  const held = projectPaths?.rows ?? [];
  const heldIds = new Set(held.map((p) => p.project_sync_id));
  const rows = [
    ...held,
    ...reported.filter((p) => !heldIds.has(p.project_sync_id)),
  ];
  const withPath = new Set(rows.map((p) => p.project_sync_id));
  // 刚从「添加项目路径」里挑出来、还没写进去的那个项目；写成后它出现在 rows 里。
  const [adding, setAdding] = React.useState<string | null>(null);
  const pending = adding !== null && !withPath.has(adding) ? adding : null;
  const addable = (projectPaths?.projects ?? []).filter(
    (p) => !withPath.has(p.syncId) && p.syncId !== pending,
  );
  const nameOf = (syncId: string) =>
    ports.projectName?.(syncId) ??
    projectPaths?.projects?.find((p) => p.syncId === syncId)?.name;

  return (
    <Section title={t("devices.facts.projects")}>
      <div data-testid="device-projects" className="flex flex-col gap-1">
        {rows.length === 0 && pending === null ? (
          <Muted>{t("devices.facts.noProjects")}</Muted>
        ) : null}
        {rows.map((p) => (
          <ProjectPathLine
            key={`${p.project_sync_id}:${p.path}`}
            projectSyncId={p.project_sync_id}
            path={p.path}
            name={nameOf(p.project_sync_id)}
            projectPaths={projectPaths}
          />
        ))}
        {pending !== null ? (
          <ProjectPathLine
            key={`pending:${pending}`}
            projectSyncId={pending}
            path=""
            name={nameOf(pending)}
            projectPaths={projectPaths}
            autoFocus
          />
        ) : null}
        {projectPaths?.projects && addable.length > 0 ? (
          <Select value="" onValueChange={(syncId) => setAdding(syncId)}>
            <SelectTrigger
              aria-label={t("devices.facts.addProjectPath")}
              className="h-7 w-fit text-2xs"
            >
              <SelectValue placeholder={t("devices.facts.addProjectPath")} />
            </SelectTrigger>
            <SelectContent>
              {addable.map((p) => (
                <SelectItem key={p.syncId} value={p.syncId}>
                  {p.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        ) : null}
      </div>
    </Section>
  );
}

/**
 * 项目路径的一行：认得出的项目写名字；宿主给了写入口时路径是输入框，失焦或回车保存，
 * 没变不写，失败就地说明并留着用户敲的值。
 */
function ProjectPathLine({
  projectSyncId,
  path,
  name,
  projectPaths,
  autoFocus,
}: {
  projectSyncId: string;
  path: string;
  name?: string;
  projectPaths?: DeviceDetailPorts["projectPaths"];
  /** 刚从「添加项目路径」挑出来的那一行：直接把光标放进去。 */
  autoFocus?: boolean;
}) {
  const { t } = useUiTranslation();
  const [value, setValue] = React.useState(path);
  const saved = React.useRef(path);
  const [failed, setFailed] = React.useState(false);
  const editable = projectPaths !== undefined && name !== undefined;

  const commit = () => {
    if (!projectPaths) return;
    const next = value.trim();
    if (next === saved.current) return;
    setFailed(false);
    projectPaths.set(projectSyncId, next).then(
      () => {
        saved.current = next;
      },
      () => setFailed(true),
    );
  };

  return (
    <div className="flex flex-col gap-0.5">
      <div className="flex min-w-0 items-baseline gap-2 text-xs">
        {name ? <span className="shrink-0 font-medium">{name}</span> : null}
        {editable ? (
          <Input
            value={value}
            onChange={(e) => setValue(e.target.value)}
            onBlur={commit}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                commit();
              }
            }}
            aria-label={t("devices.facts.projectPathAria", { project: name })}
            autoFocus={autoFocus}
            className="h-7 min-w-0 flex-1 font-mono text-2xs"
          />
        ) : (
          <span className="min-w-0 truncate font-mono text-2xs text-muted-foreground">
            {path}
          </span>
        )}
      </div>
      {failed ? (
        <p role="alert" className="text-2xs text-destructive-text">
          {t("devices.facts.projectPathSaveFailed")}
        </p>
      ) : null}
    </div>
  );
}

function EndpointsSection({
  device,
  ports,
}: {
  device: DeviceListItemView;
  ports: DeviceDetailPorts;
}) {
  const { t } = useUiTranslation();
  const acp = device.facts?.acp_engines ?? [];
  const service = device.facts?.service_engines ?? [];
  const nameOf = (id: string) =>
    ports.engineName?.(id) ?? t("devices.facts.unknownEngine");
  return (
    <Section title={t("devices.facts.endpoints")}>
      <div data-testid="device-endpoints" className="flex flex-col gap-1">
        {acp.length === 0 && service.length === 0 ? (
          <Muted>{t("devices.facts.noEndpoints")}</Muted>
        ) : null}
        {acp.map((e) => (
          <div
            key={`acp:${e.engine_sync_id}`}
            className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-xs"
          >
            <span className="font-medium">{nameOf(e.engine_sync_id)}</span>
            <span
              className={cn(
                "text-2xs",
                e.resolvable
                  ? "text-muted-foreground"
                  : "text-status-waiting-text",
              )}
            >
              {e.resolvable
                ? t("devices.facts.acpResolvable")
                : t("devices.facts.acpUnresolvable")}
            </span>
          </div>
        ))}
        {service.map((e) => (
          <div
            key={`svc:${e.engine_sync_id}`}
            className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-xs"
          >
            <span className="font-medium">{nameOf(e.engine_sync_id)}</span>
            <span className="text-2xs text-muted-foreground">
              {deviceRuntimeLabel(e.runtime, t)}
            </span>
            <span
              className={cn(
                "text-2xs",
                e.credential_present || e.credential_optional
                  ? "text-muted-foreground"
                  : "text-status-waiting-text",
              )}
            >
              {e.credential_present
                ? t("devices.facts.credentialPresent")
                : e.credential_optional
                  ? t("devices.facts.credentialOptional")
                  : t("devices.facts.credentialMissing")}
            </span>
            <span className="text-2xs text-muted-foreground">
              {e.last_connection === "succeeded"
                ? t("devices.facts.connection.succeeded")
                : e.last_connection === "failed"
                  ? t("devices.facts.connection.failed")
                  : t("devices.facts.connection.never")}
            </span>
          </div>
        ))}
      </div>
    </Section>
  );
}

function ReportFooter({
  reportedAt,
  now,
  refresh,
}: {
  reportedAt: number;
  now: number;
  refresh?: () => Promise<void>;
}) {
  const { t } = useUiTranslation();
  const [busy, setBusy] = React.useState(false);
  const [failed, setFailed] = React.useState(false);
  const onRefresh = () => {
    if (!refresh || busy) return;
    setBusy(true);
    setFailed(false);
    refresh()
      .catch(() => setFailed(true))
      .finally(() => setBusy(false));
  };
  if (reportedAt <= 0 && !refresh) return null;
  return (
    <div className="flex items-center gap-2 text-2xs text-muted-foreground">
      {reportedAt > 0 ? (
        <span>
          {t("devices.facts.reportedAt", {
            time: formatRelativeTime(reportedAt, now, t),
          })}
        </span>
      ) : null}
      {failed ? (
        <span role="alert" className="text-destructive-text">
          {t("devices.facts.refreshFailed")}
        </span>
      ) : null}
      {refresh ? (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="ml-auto"
          disabled={busy}
          onClick={onRefresh}
        >
          {busy ? (
            <Loader2 className="animate-spin" aria-hidden="true" />
          ) : (
            <RotateCw aria-hidden="true" />
          )}
          {t("devices.facts.refresh")}
        </Button>
      ) : null}
    </div>
  );
}
