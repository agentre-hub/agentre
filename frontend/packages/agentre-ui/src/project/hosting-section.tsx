/**
 * 项目设置里的「Agentre 托管」一节（规格 2026-12-10「Git 托管」）。
 *
 * 托管 = 仓库放在 agentre-server 上：基线从上游（GitHub / Gitea）拉，合并后推回上游。
 * 这一节只描述「现在是什么状态、要改哪一项」，读写都经 `ProjectHostingPort` 回到宿主
 * —— 桌面端接 Wails，网页端只挂 `load`（`readonly`），于是同一节退成「状态 + 地址」。
 *
 * 三条定死的规矩：
 * 1. 令牌**只写不读**：输入框从不预填，占位是「已设置」，存完立刻清空。
 * 2. 上游只支持 HTTPS，别的协议在这里就挡住，不必等 server 回一句。
 * 3. 失败**就地**说，用户填的东西留在框里：能给人看的事实写在正文，机器原文收进详情。
 */
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { FailureDetail, failureDetailText } from "../transcript/failure-detail";
import { Button } from "../ui/button";
import { Input } from "../ui/input";

import type {
  ProjectHostingAction,
  ProjectHostingMachineView,
  ProjectHostingPort,
  ProjectHostingRemote,
  ProjectHostingSyncFailure,
  ProjectHostingView,
} from "./ports";
import { Section } from "./section";

export interface HostingSectionProps {
  projectId: string;
  port: ProjectHostingPort;
}

/**
 * 存储用量的单位跟着数字算出来，不进 i18n —— 单位是符号不是文案（与桌面端下载进度
 * 那一行同一条口径）。
 */
export function formatStorageSize(bytes: number): string {
  const mb = bytes / (1024 * 1024);
  return mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${mb.toFixed(1)} MB`;
}

/** 上游只收 HTTPS：`git@…` / `http://…` 一律挡在本地，不浪费一次往返。 */
function isHttpsUpstream(value: string): boolean {
  return /^https:\/\/[^\s]+$/i.test(value);
}

const REMOTE_LABEL: Record<ProjectHostingRemote, string> = {
  ok: "projectSettings.hosting.remote.ok",
  conflict: "projectSettings.hosting.remote.conflict",
  missing: "projectSettings.hosting.remote.missing",
};

const REMOTE_TONE: Record<ProjectHostingRemote, string> = {
  ok: "bg-status-running-bg text-status-running-text",
  // 冲突要人看一眼，用「等你」那一档而不是红：它还不是错，只是不能自动改。
  conflict: "bg-status-waiting-bg text-status-waiting-text",
  missing: "bg-button-fill text-muted-foreground",
};

// 键写全而不是拼出来：语言包的「无人引用」守卫认得出它们有读者。
const SYNC_FAILURE: Record<ProjectHostingSyncFailure, string> = {
  diverged: "projectSettings.hosting.syncReason.diverged",
  auth_failed: "projectSettings.hosting.syncReason.authFailed",
  network: "projectSettings.hosting.syncReason.network",
  rejected: "projectSettings.hosting.syncReason.rejected",
  quota_exceeded: "projectSettings.hosting.syncReason.quotaExceeded",
  private_address: "projectSettings.hosting.syncReason.privateAddress",
  base_missing: "projectSettings.hosting.syncReason.baseMissing",
};

const WRITE_FAILURE: Record<ProjectHostingAction["kind"], string> = {
  enable: "projectSettings.hosting.writeFailed.enable",
  pushBase: "projectSettings.hosting.writeFailed.pushBase",
  updateUpstream: "projectSettings.hosting.writeFailed.updateUpstream",
  clearToken: "projectSettings.hosting.writeFailed.clearToken",
  sync: "projectSettings.hosting.writeFailed.sync",
  disable: "projectSettings.hosting.writeFailed.disable",
  deleteRepo: "projectSettings.hosting.writeFailed.deleteRepo",
};

type WriteFailure = { message: string; detail?: string };

/**
 * 刚启用（或刚配置上游）且尚无首次同步结果时，server 正在后台克隆上游仓库。
 * 用有上限的顺序退避轮询刷新状态：拿到首次结果、开始写操作、切换项目或卸载后立刻停止。
 */
const INITIAL_SYNC_POLL_DELAYS_MS = [
  1_000, 1_500, 2_000, 3_000, 5_000, 5_000, 5_000, 5_000, 5_000, 5_000,
] as const;

export function HostingSection({ projectId, port }: HostingSectionProps) {
  const { t } = useUiTranslation();
  const [view, setView] = React.useState<ProjectHostingView | null>(null);
  const [loadState, setLoadState] = React.useState<
    "loading" | "ready" | "failed"
  >("loading");
  // 记住正在写的是哪一种动作：各按钮一起停用，但只有被点的那颗显示「推送中」。
  const [pending, setPending] = React.useState<
    ProjectHostingAction["kind"] | null
  >(null);
  const writing = pending !== null;
  /** 写失败；与下面的 `upstreamError` 分开：那一条是本地校验。 */
  const [error, setError] = React.useState<WriteFailure | null>(null);
  const [signingIn, setSigningIn] = React.useState(false);
  const [upstreamError, setUpstreamError] = React.useState<string | null>(null);
  const [upstream, setUpstream] = React.useState("");
  const [token, setToken] = React.useState("");
  const [confirmDelete, setConfirmDelete] = React.useState(false);
  // 相对时间要一个「现在」。渲染期调 Date.now() 是不纯的，在挂载及每次拿到新状态时刷新。
  const [now, setNow] = React.useState(Date.now);

  const apply = React.useCallback((next: ProjectHostingView) => {
    setNow(Date.now());
    setView(next);
    // 停用后的视图也带着原来的上游：重新启用时原样带回，不把配置清掉。
    setUpstream(
      next.state === "enabled"
        ? next.upstreamUrl
        : next.state === "disabled"
          ? (next.upstreamUrl ?? "")
          : "",
    );
    // 令牌永不回填：换了一份视图就把框清空。
    setToken("");
    setConfirmDelete(false);
  }, []);

  const reload = React.useCallback(() => {
    void (async () => {
      setLoadState("loading");
      try {
        apply(await port.load(projectId));
        setLoadState("ready");
      } catch {
        setView(null);
        setLoadState("failed");
      }
    })();
  }, [apply, port, projectId]);

  React.useEffect(() => {
    reload();
  }, [reload]);

  const runWrite = React.useCallback(
    (action: ProjectHostingAction) => {
      if (!port.write) return;
      setPending(action.kind);
      setError(null);
      setUpstreamError(null);
      void port.write(projectId, action).then(
        (outcome) => {
          setPending(null);
          if (!outcome.ok) {
            setError({
              message: outcome.message.trim() || t(WRITE_FAILURE[action.kind]),
              detail: outcome.detail,
            });
            return;
          }
          apply(outcome.view);
        },
        (e: unknown) => {
          // port 约定是交判别式结果；宿主抛了也不能把这一节锁死在「写」上。
          setPending(null);
          setError({
            message: t(WRITE_FAILURE[action.kind]),
            detail: failureDetailText(e),
          });
        },
      );
    },
    [apply, port, projectId, t],
  );

  const signIn = () => {
    if (!port.signIn) return;
    setSigningIn(true);
    void port.signIn().then(
      (done) => {
        setSigningIn(false);
        if (done) reload();
      },
      () => setSigningIn(false),
    );
  };

  const submitUpstream = (kind: "enable" | "updateUpstream") => {
    const next = upstream.trim();
    if (next && !isHttpsUpstream(next)) {
      setUpstreamError(t("projectSettings.hosting.httpsOnly"));
      return;
    }
    const secret = token.trim();
    runWrite({
      kind,
      upstreamUrl: next,
      ...(secret ? { token: secret } : {}),
    });
  };

  const readonly = port.readonly === true;
  const awaitingInitialSync =
    !readonly &&
    !writing &&
    loadState === "ready" &&
    view?.state === "enabled" &&
    Boolean(view.upstreamUrl) &&
    !view.lastSync;

  React.useEffect(() => {
    if (!awaitingInitialSync) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let attempt = 0;

    const scheduleNext = () => {
      if (cancelled || attempt >= INITIAL_SYNC_POLL_DELAYS_MS.length) {
        return;
      }
      const delay = INITIAL_SYNC_POLL_DELAYS_MS[attempt++];
      timer = setTimeout(() => {
        timer = null;
        void port.load(projectId).then(
          (fresh) => {
            if (cancelled) return;
            setNow(Date.now());
            if (fresh.state !== "enabled") {
              apply(fresh);
              return;
            }
            // 仅刷新视图状态，不覆盖用户正在输入框里编辑的上游地址或令牌。
            setView(fresh);
            if (!fresh.upstreamUrl || fresh.lastSync) {
              return;
            }
            scheduleNext();
          },
          () => {
            // 后台轮询遇到瞬时错误不打断当前已启用面板，按退避继续直到上限。
            if (!cancelled) {
              scheduleNext();
            }
          },
        );
      }, delay);
    };

    scheduleNext();

    return () => {
      cancelled = true;
      if (timer !== null) {
        clearTimeout(timer);
      }
    };
  }, [apply, awaitingInitialSync, port, projectId]);

  const sync = view?.state === "enabled" ? view.lastSync : undefined;
  const syncText = !sync
    ? t("projectSettings.hosting.never")
    : sync.ok
      ? t("projectSettings.hosting.syncOk", {
          time: formatRelativeTime(sync.at, now, t),
        })
      : sync.code && Object.hasOwn(SYNC_FAILURE, sync.code)
        ? t("projectSettings.hosting.syncFailReason", {
            time: formatRelativeTime(sync.at, now, t),
            reason: t(SYNC_FAILURE[sync.code as ProjectHostingSyncFailure]),
          })
        : t("projectSettings.hosting.syncFail", {
            time: formatRelativeTime(sync.at, now, t),
          });

  // 删除仓库要单独确认；启用中与停用后（仓库还在）共用同一组按钮。
  const deleteControls = (repo: { repoUrl: string; upstreamUrl?: string }) =>
    confirmDelete ? (
      <div className="flex w-full flex-col gap-2 rounded-md bg-secondary/50 px-2.5 py-2">
        <div data-testid="hosting-delete-confirm-text" className="text-xs">
          <p className="font-medium break-all">
            {t("projectSettings.hosting.deleteConfirm", {
              repo: repo.repoUrl.replace(/^https?:\/\//i, ""),
            })}
          </p>
          <p className="mt-0.5 text-muted-foreground">
            {t("projectSettings.hosting.deleteConsequence")}{" "}
            {repo.upstreamUrl
              ? t("projectSettings.hosting.deleteKeepsUpstream")
              : t("projectSettings.hosting.deleteKeepsLocal")}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button
            data-testid="hosting-delete-confirm"
            variant="destructive"
            size="xs"
            disabled={writing}
            onClick={() => runWrite({ kind: "deleteRepo" })}
          >
            {t("common.delete")}
          </Button>
          <Button
            data-testid="hosting-delete-cancel"
            variant="outline"
            size="xs"
            onClick={() => setConfirmDelete(false)}
          >
            {t("common.cancel")}
          </Button>
        </div>
      </div>
    ) : (
      <Button
        data-testid="hosting-delete"
        variant="ghost"
        size="xs"
        className="text-destructive-text"
        onClick={() => setConfirmDelete(true)}
      >
        {t("projectSettings.hosting.deleteRepo")}
      </Button>
    );

  const body = () => {
    if (loadState === "loading") {
      return (
        <p
          data-testid="hosting-loading"
          className="pb-1 text-xs text-muted-foreground"
        >
          {t("common.loading")}
        </p>
      );
    }
    if (loadState === "failed" || !view) {
      return (
        <p
          data-testid="hosting-failed"
          className="flex items-center gap-2 pb-1 text-xs text-muted-foreground"
        >
          <span className="flex-1">
            {t("projectSettings.hosting.loadFailed")}
          </span>
          <Button variant="outline" size="xs" onClick={reload}>
            {t("common.retry")}
          </Button>
        </p>
      );
    }
    if (view.state === "signedOut") {
      return (
        <p
          data-testid="hosting-need-login"
          className="flex items-center gap-2 pb-1 text-xs text-muted-foreground"
        >
          <span className="flex-1">
            {t("projectSettings.hosting.needLogin")}
          </span>
          {port.signIn ? (
            <Button
              data-testid="hosting-sign-in"
              variant="outline"
              size="xs"
              disabled={signingIn}
              onClick={signIn}
            >
              {t("projectSettings.hosting.signIn")}
            </Button>
          ) : null}
        </p>
      );
    }

    const repo = <RepoAddress url={view.repoUrl} />;

    // 网页端只能看：状态与地址之外一个入口都不画。
    if (readonly) {
      return (
        <div className="space-y-1.5 pb-1 text-xs">
          <p data-testid="hosting-state" className="text-muted-foreground">
            {view.state === "enabled"
              ? t("projectSettings.hosting.state.enabled")
              : t("projectSettings.hosting.state.disabled")}
          </p>
          {repo}
          {view.state === "enabled" && view.basePush ? (
            <p
              data-testid="hosting-base-push-empty"
              className="text-2xs text-muted-foreground"
            >
              {t("projectSettings.hosting.basePush.empty")}
            </p>
          ) : null}
        </div>
      );
    }

    if (view.state === "disabled") {
      return (
        <>
          <div className="grid grid-cols-[6.5rem_1fr] items-center gap-x-3 gap-y-2.5 pb-1 text-xs">
            <span className="text-muted-foreground">
              {t("projectSettings.hosting.upstream")}
            </span>
            <Input
              data-testid="hosting-upstream"
              aria-label={t("projectSettings.hosting.upstream")}
              value={upstream}
              onChange={(event) => {
                setUpstream(event.target.value);
                // 动手改就收掉本地校验：留着它等于说「这个新值也不行」。
                setUpstreamError(null);
              }}
              placeholder={t("projectSettings.hosting.upstreamPlaceholder")}
              className="h-8 font-mono text-2xs"
            />
            <span className="text-muted-foreground">
              {t("projectSettings.hosting.token")}
            </span>
            <Input
              data-testid="hosting-token"
              type="password"
              aria-label={t("projectSettings.hosting.token")}
              value={token}
              onChange={(event) => setToken(event.target.value)}
              // 停用前已设置过令牌：照样只说「已设置」，不填就原样保留。
              placeholder={
                view.tokenSet
                  ? t("projectSettings.hosting.tokenSet")
                  : t("projectSettings.hosting.tokenPlaceholder")
              }
              className="h-8 font-mono text-2xs"
            />
          </div>
          <Feedback error={error} upstreamError={upstreamError} />
          <div className="flex flex-wrap items-center gap-2 pb-1">
            <Button
              data-testid="hosting-enable"
              size="xs"
              disabled={writing}
              onClick={() => submitUpstream("enable")}
            >
              {t("projectSettings.hosting.enable")}
            </Button>
            {view.repoExists ? deleteControls(view) : null}
          </div>
        </>
      );
    }

    return (
      <>
        <div className="grid grid-cols-[6.5rem_1fr] items-center gap-x-3 gap-y-2.5 pb-1 text-xs">
          <span className="text-muted-foreground">
            {t("projectSettings.hosting.repo")}
          </span>
          {repo}
          <span className="text-muted-foreground">
            {t("projectSettings.hosting.upstream")}
          </span>
          <div className="flex min-w-0 items-center gap-2">
            <Input
              data-testid="hosting-upstream"
              aria-label={t("projectSettings.hosting.upstream")}
              value={upstream}
              onChange={(event) => {
                setUpstream(event.target.value);
                setUpstreamError(null);
              }}
              placeholder={t("projectSettings.hosting.upstreamPlaceholder")}
              className="h-8 min-w-0 flex-1 font-mono text-2xs"
            />
            <Button
              data-testid="hosting-save"
              variant="outline"
              size="xs"
              disabled={writing}
              onClick={() => submitUpstream("updateUpstream")}
            >
              {t("common.save")}
            </Button>
          </div>
          <span className="text-muted-foreground">
            {t("projectSettings.hosting.token")}
          </span>
          <div className="flex min-w-0 items-center gap-2">
            <Input
              data-testid="hosting-token"
              type="password"
              aria-label={t("projectSettings.hosting.token")}
              value={token}
              onChange={(event) => setToken(event.target.value)}
              // 已设置时只说「已设置」，值本身从不回读。
              placeholder={
                view.tokenSet
                  ? t("projectSettings.hosting.tokenSet")
                  : t("projectSettings.hosting.tokenPlaceholder")
              }
              className="h-8 min-w-0 flex-1 font-mono text-2xs"
            />
            {view.tokenSet ? (
              <Button
                data-testid="hosting-token-remove"
                variant="outline"
                size="xs"
                disabled={writing}
                onClick={() => runWrite({ kind: "clearToken" })}
              >
                {t("projectSettings.hosting.tokenRemove")}
              </Button>
            ) : null}
          </div>
          <span className="text-muted-foreground">
            {t("projectSettings.hosting.lastSync")}
          </span>
          <div className="flex min-w-0 items-center gap-2">
            <div
              data-testid="hosting-last-sync"
              className={cn(
                "min-w-0 flex-1 text-2xs",
                sync && !sync.ok
                  ? "text-destructive-text"
                  : "text-muted-foreground",
              )}
            >
              {syncText}
              {sync && !sync.ok ? <FailureDetail detail={sync.reason} /> : null}
            </div>
            <Button
              data-testid="hosting-sync-now"
              variant="outline"
              size="xs"
              disabled={writing}
              onClick={() => runWrite({ kind: "sync" })}
            >
              {t("projectSettings.hosting.syncNow")}
            </Button>
          </div>
          {view.usage ? (
            <>
              <span className="text-muted-foreground">
                {t("projectSettings.hosting.storage")}
              </span>
              <span
                data-testid="hosting-usage"
                className="text-2xs text-muted-foreground"
              >
                {t("projectSettings.hosting.usage", {
                  used: formatStorageSize(view.usage.bytes),
                  quota: formatStorageSize(view.usage.quotaBytes),
                })}
              </span>
            </>
          ) : null}
        </div>
        {view.basePush ? (
          <div className="mt-2 space-y-1 pb-1">
            <div className="flex items-center gap-2">
              <span
                data-testid="hosting-base-push-empty"
                className="min-w-0 flex-1 text-2xs text-muted-foreground"
              >
                {t("projectSettings.hosting.basePush.empty")}
              </span>
              <Button
                data-testid="hosting-push-base"
                variant="outline"
                size="xs"
                disabled={writing}
                onClick={() => runWrite({ kind: "pushBase" })}
              >
                {pending === "pushBase"
                  ? t("projectSettings.hosting.basePush.pushing")
                  : t("projectSettings.hosting.basePush.push")}
              </Button>
            </div>
            {view.basePush.problems && view.basePush.problems.length > 0 ? (
              <ul
                data-testid="hosting-base-push-problems"
                className="space-y-0.5 text-2xs text-muted-foreground"
              >
                {view.basePush.problems.map((p, idx) => (
                  <li
                    key={`${p.machine}-${p.code}-${idx}`}
                    className="space-y-0.5"
                  >
                    <span>
                      {p.machine}:{" "}
                      {t(`projectSettings.hosting.basePush.problem.${p.code}`)}
                    </span>
                    <FailureDetail detail={p.detail} />
                  </li>
                ))}
              </ul>
            ) : null}
          </div>
        ) : null}
        {view.machines && view.machines.length > 0 ? (
          <div className="mt-2 space-y-1 pb-1">
            <p className="text-2xs text-muted-foreground">
              {t("projectSettings.hosting.machines")}
            </p>
            <ul className="space-y-0.5">
              {view.machines.map((machine) => (
                <HostingMachineRow key={machine.id} machine={machine} />
              ))}
            </ul>
          </div>
        ) : null}
        <Feedback error={error} upstreamError={upstreamError} />
        <div className="flex flex-wrap items-center gap-2 pb-1">
          <Button
            data-testid="hosting-disable"
            variant="outline"
            size="xs"
            disabled={writing}
            onClick={() => runWrite({ kind: "disable" })}
          >
            {t("projectSettings.hosting.disable")}
          </Button>
          {deleteControls(view)}
        </div>
      </>
    );
  };

  return (
    <Section id="hosting" title={t("projectSettings.hosting.title")}>
      {body()}
    </Section>
  );
}

/** 仓库地址是**可选中文本**，不做复制按钮：选中就能复制，少一颗按钮少一条状态。 */
function RepoAddress({ url }: { url: string }) {
  return (
    <span
      data-testid="hosting-repo"
      data-selectable-text="true"
      className="min-w-0 truncate rounded-md bg-field-fill px-2.5 py-1.5 font-mono text-2xs select-all"
    >
      {url}
    </span>
  );
}

function HostingMachineRow({
  machine,
}: {
  machine: ProjectHostingMachineView;
}) {
  const { t } = useUiTranslation();
  const remote = machine.remote;
  return (
    <li
      data-testid={`hosting-remote-${machine.id}`}
      className="rounded-md bg-secondary/50 px-2.5 py-1.5 text-xs"
    >
      <div className="flex items-center gap-2">
        <span
          aria-hidden="true"
          className={cn(
            "size-1.5 shrink-0 rounded-full",
            machine.online === false
              ? "bg-muted-foreground/40"
              : "bg-status-running",
          )}
        />
        <span className="min-w-0 flex-1 truncate">{machine.name}</span>
        {remote ? (
          <span
            className={cn(
              "shrink-0 rounded-sm px-1.5 py-0.5 text-2xs",
              REMOTE_TONE[remote],
            )}
          >
            {t(REMOTE_LABEL[remote])}
          </span>
        ) : null}
      </div>
      {remote === "conflict" ? (
        <p
          data-selectable-text="true"
          className="mt-1 text-2xs break-all text-muted-foreground"
        >
          {machine.remoteUrl
            ? t("projectSettings.hosting.conflictAt", {
                url: machine.remoteUrl,
              })
            : t("projectSettings.hosting.conflictUnknown")}{" "}
          {t("projectSettings.hosting.conflictFix")}
        </p>
      ) : null}
    </li>
  );
}

/**
 * 两条失败各归各位：本地那条（上游不是 HTTPS）紧贴输入框，写失败那条在本节底部 ——
 * 一个写动作失败可能压根与某一格无关（配额、仓库不可达），塞进输入框下面会指错地方。
 */
function Feedback({
  error,
  upstreamError,
}: {
  error: WriteFailure | null;
  upstreamError: string | null;
}) {
  return (
    <>
      {upstreamError ? (
        <p
          data-testid="hosting-upstream-error"
          className="pb-1 text-2xs text-destructive-text"
        >
          {upstreamError}
        </p>
      ) : null}
      {error ? (
        <div
          data-testid="hosting-error"
          className="pb-1 text-2xs text-destructive-text"
        >
          <p data-selectable-text="true">{error.message}</p>
          <FailureDetail detail={error.detail} />
        </div>
      ) : null}
    </>
  );
}
