import * as React from "react";

import { useUiTranslation } from "../i18n";
import type {
  PluginClaimConflictView,
  PluginManifestUIView,
  PluginUIClaimView,
} from "./types";

const CODE_TOKEN = "__AGENTRE_CODE__";

function renderWithCode(template: string, code: string): React.ReactNode {
  const idx = template.indexOf(CODE_TOKEN);
  if (idx < 0) return template;
  return (
    <>
      {template.slice(0, idx)}
      <code className="font-mono text-2xs">{code}</code>
      {template.slice(idx + CODE_TOKEN.length)}
    </>
  );
}

function formatDomainHost(origin: string): string {
  return origin.replace(/^https:\/\//i, "");
}

export function formatClaimDisplay(claim: PluginUIClaimView): string {
  return claim.placement === "tag" ? `<${claim.name}>` : claim.name;
}

export interface PluginUISummaryListProps {
  ui: PluginManifestUIView;
  /** `"setup"` 用于插件页「设置」页签；`"confirm"` 用于安装确认弹窗。 */
  variant: "setup" | "confirm";
}

/** 列出界面插件接管的内容、是否直接发消息、可访问网站、不支持的位置及版本升级提示。 */
export function PluginUISummaryList({ ui, variant }: PluginUISummaryListProps) {
  const { t } = useUiTranslation();
  const claims = ui.claims ?? [];
  const unsupported = ui.unsupportedPlacements ?? [];
  const sendsMessage = Boolean(ui.actions?.includes("message"));
  const callsTools = Boolean(ui.actions?.includes("call"));
  const showsRemoteImages = Boolean(ui.actions?.includes("remote-images"));
  const domains = (ui.domains ?? []).map(formatDomainHost);

  const tagKey =
    variant === "confirm" ? "plugins.confirm.uiTag" : "plugins.ui.claimTag";
  const fenceKey =
    variant === "confirm" ? "plugins.confirm.uiFence" : "plugins.ui.claimFence";

  const items: React.ReactNode[] = [];
  for (const claim of claims) {
    if (claim.placement === "tag") {
      items.push(
        <li key={`tag:${claim.name}`}>
          {renderWithCode(t(tagKey, { name: CODE_TOKEN }), `<${claim.name}>`)}
        </li>,
      );
    } else if (claim.placement === "fence") {
      items.push(
        <li key={`fence:${claim.name}`}>
          {renderWithCode(t(fenceKey, { name: CODE_TOKEN }), claim.name)}
        </li>,
      );
    }
  }
  for (const placement of unsupported) {
    items.push(
      <li key={`unsupported:${placement}`}>
        {renderWithCode(
          t("plugins.ui.unsupportedPlacement", { placement: CODE_TOKEN }),
          placement,
        )}
      </li>,
    );
  }
  if (sendsMessage) {
    items.push(<li key="action:message">{t("plugins.ui.sendsMessage")}</li>);
  }
  if (callsTools) {
    items.push(<li key="action:call">{t("plugins.ui.callsTools")}</li>);
  }
  if (showsRemoteImages) {
    items.push(
      <li key="action:remote-images">{t("plugins.ui.showsRemoteImages")}</li>,
    );
  }
  if (domains.length > 0) {
    items.push(
      <li key="domains">
        {renderWithCode(
          t("plugins.ui.accessesDomains", { domains: CODE_TOKEN }),
          domains.join(", "),
        )}
      </li>,
    );
  }

  return (
    <div className="flex flex-col gap-2">
      {!ui.supported ? (
        <p className="text-foreground">{t("plugins.ui.needsUpgrade")}</p>
      ) : null}
      {items.length > 0 ? (
        <ul
          className={
            variant === "confirm"
              ? "list-disc space-y-0.5 pl-4 text-muted-foreground"
              : "flex flex-col gap-2"
          }
        >
          {items}
        </ul>
      ) : null}
    </div>
  );
}

export interface PluginClaimConflictBoxProps {
  conflicts: readonly PluginClaimConflictView[];
  localOverride?: boolean;
}

/** 展示接管内容冲突与将被替换的插件名，供安装、更新与启用确认共用。 */
export function PluginClaimConflictBox({
  conflicts,
  localOverride,
}: PluginClaimConflictBoxProps) {
  const { t } = useUiTranslation();
  if (conflicts.length === 0) return null;

  const names = conflicts.map((c) => c.name).join(" / ");
  const seenClaims = new Set<string>();
  const claimLabels: string[] = [];
  for (const c of conflicts) {
    for (const claim of c.claims) {
      const display = formatClaimDisplay(claim);
      if (seenClaims.has(display)) continue;
      seenClaims.add(display);
      claimLabels.push(display);
    }
  }
  const claimsCode = claimLabels.join(", ");

  return (
    <div className="rounded-lg bg-field-fill px-3 py-2.5 text-xs">
      <p className="font-medium text-foreground">
        {t("plugins.conflict.title", { names })}
      </p>
      <p className="mt-1 leading-relaxed text-muted-foreground">
        {renderWithCode(
          t(
            localOverride
              ? "plugins.conflict.localOverrideDescription"
              : "plugins.conflict.description",
            { names, claims: CODE_TOKEN },
          ),
          claimsCode,
        )}
      </p>
    </div>
  );
}
