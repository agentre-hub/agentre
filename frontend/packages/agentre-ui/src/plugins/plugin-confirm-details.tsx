import { ShieldAlert, TriangleAlert } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { formatPermissionList } from "./format";
import {
  PluginClaimConflictBox,
  PluginUISummaryList,
} from "./plugin-ui-summary";
import type {
  PluginCallbackCapability,
  PluginClaimConflictView,
  PluginManifestUIView,
} from "./types";

export interface PluginConfirmDetailsProps {
  description?: string;
  version?: string;
  commit?: string;
  publisher?: string;
  official?: boolean;
  localOnly?: boolean;
  runsSummary?: string;
  runsSubprocess?: boolean;
  usesAgents?: boolean;
  needsConfig?: string[];
  permissions?: string[];
  domains?: string[];
  callbacks?: PluginCallbackCapability[];
  ui?: PluginManifestUIView;
  conflicts?: readonly PluginClaimConflictView[];
  localConflictOverride?: boolean;
}

/**
 * 安装确认的正文块：市场安装与手动添加（Git / 本地目录）共用同一套风险与权限呈现。
 */
export function PluginConfirmDetails({
  description,
  version,
  commit,
  publisher,
  official,
  localOnly,
  runsSummary,
  runsSubprocess,
  usesAgents,
  needsConfig,
  permissions,
  domains,
  callbacks,
  ui,
  conflicts,
  localConflictOverride,
}: PluginConfirmDetailsProps) {
  const { t } = useUiTranslation();

  const callbackLabels: Record<PluginCallbackCapability, string> = {
    reply: t("plugins.callbacks.reply"),
    approve: t("plugins.callbacks.approve"),
    create: t("plugins.callbacks.create"),
  };

  return (
    <div className="flex flex-col gap-3.5 text-xs">
      {description ? (
        <p className="text-muted-foreground">{description}</p>
      ) : null}

      <dl className="grid grid-cols-[5.5rem_1fr] gap-x-3 gap-y-2">
        {publisher ? (
          <>
            <dt className="text-muted-foreground">
              {t("plugins.confirm.publisher")}
            </dt>
            <dd className="min-w-0 break-words">{publisher}</dd>
          </>
        ) : null}

        {version ? (
          <>
            <dt className="text-muted-foreground">
              {t("plugins.confirm.version")}
            </dt>
            <dd className="font-mono">
              {version}
              {commit ? ` · ${commit.slice(0, 7)}` : ""}
            </dd>
          </>
        ) : null}

        {runsSummary ? (
          <>
            <dt className="text-muted-foreground">
              {t("plugins.confirm.runs")}
            </dt>
            <dd className="break-all font-mono">{runsSummary}</dd>
          </>
        ) : null}

        {needsConfig && needsConfig.length > 0 ? (
          <>
            <dt className="text-muted-foreground">
              {t("plugins.confirm.needsConfig")}
            </dt>
            <dd>{needsConfig.join(", ")}</dd>
          </>
        ) : null}

        {permissions && permissions.length > 0 ? (
          <>
            <dt className="text-muted-foreground">
              {t("plugins.confirm.permissions")}
            </dt>
            <dd>{formatPermissionList(permissions, t)}</dd>
          </>
        ) : null}

        {domains && domains.length > 0 ? (
          <>
            <dt className="text-muted-foreground">
              {t("plugins.confirm.domains")}
            </dt>
            <dd className="break-all font-mono">{domains.join(", ")}</dd>
          </>
        ) : null}

        {localOnly ? (
          <>
            <dt className="text-muted-foreground">
              {t("plugins.confirm.scope")}
            </dt>
            <dd>{t("plugins.localOnly")}</dd>
          </>
        ) : null}
      </dl>

      {ui ? (
        <div className="flex flex-col gap-1 rounded-lg bg-field-fill px-3 py-2.5">
          <span className="font-medium text-foreground">
            {t("plugins.confirm.uiTitle")}
          </span>
          <PluginUISummaryList ui={ui} variant="confirm" />
        </div>
      ) : null}

      {conflicts && conflicts.length > 0 ? (
        <PluginClaimConflictBox
          conflicts={conflicts}
          localOverride={localConflictOverride}
        />
      ) : null}

      {callbacks && callbacks.length > 0 ? (
        <div className="flex flex-col gap-1 rounded-lg bg-field-fill px-3 py-2.5">
          <span className="font-medium text-foreground">
            {t("plugins.confirm.callbacksTitle")}
          </span>
          <ul className="list-disc space-y-0.5 pl-4 text-muted-foreground">
            {callbacks.map((cb) => (
              <li key={cb}>{callbackLabels[cb]}</li>
            ))}
          </ul>
        </div>
      ) : null}

      {official === false ? (
        <div className="flex gap-2.5 rounded-lg bg-status-waiting-bg px-3 py-2.5 text-foreground">
          <TriangleAlert
            className="mt-0.5 size-4 shrink-0 text-status-waiting"
            aria-hidden="true"
          />
          <p>{t("plugins.confirm.unreviewedWarning")}</p>
        </div>
      ) : null}

      {runsSubprocess ? (
        <div className="flex gap-2.5 rounded-lg bg-status-waiting-bg px-3 py-2.5 text-foreground">
          <ShieldAlert
            className="mt-0.5 size-4 shrink-0 text-status-waiting"
            aria-hidden="true"
          />
          <p>{t("plugins.confirm.subprocessWarning")}</p>
        </div>
      ) : null}

      {usesAgents ? (
        <div className="flex gap-2.5 rounded-lg bg-field-fill px-3 py-2.5 text-foreground">
          <ShieldAlert
            className="mt-0.5 size-4 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <p>{t("plugins.confirm.usesAgentsWarning")}</p>
        </div>
      ) : null}
    </div>
  );
}
