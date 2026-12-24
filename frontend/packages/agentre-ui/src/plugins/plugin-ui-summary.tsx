import * as React from "react";
import { Loader2 } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import type {
  PluginManifestUIView,
  PluginTakeoverView,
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
  /** 此刻由别的插件显示的内容；在对应的那一项旁写明是哪个。 */
  shownByOthers?: readonly PluginTakeoverView[];
  /** 让这些内容全部改由本插件显示。 */
  onShowHere?: () => Promise<void>;
}

/** 列出界面插件接管的内容、是否直接发消息、可访问网站、不支持的位置及版本升级提示。 */
export function PluginUISummaryList({
  ui,
  variant,
  shownByOthers,
  onShowHere,
}: PluginUISummaryListProps) {
  const { t } = useUiTranslation();
  const [showing, setShowing] = React.useState(false);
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

  // 装自本机目录的总是优先，点了也不会改由本插件显示。
  const canShowHere =
    onShowHere && shownByOthers?.some((other) => !other.localOnly);

  const showHere = async () => {
    if (!onShowHere || showing) return;
    setShowing(true);
    try {
      await onShowHere();
    } finally {
      setShowing(false);
    }
  };

  const claimItem = (key: string, claim: PluginUIClaimView, text: string) => {
    const label = renderWithCode(text, formatClaimDisplay(claim));
    const holder = shownByOthers?.find((other) =>
      other.claims.some(
        (c) => c.placement === claim.placement && c.name === claim.name,
      ),
    );
    if (!holder) return <li key={key}>{label}</li>;
    return (
      <li key={key} className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className="min-w-0 break-words">{label}</span>
        <span className="min-w-0 break-words text-muted-foreground">
          {t(
            holder.localOnly
              ? "plugins.ui.shownByLocal"
              : "plugins.ui.shownByOther",
            { name: holder.name },
          )}
        </span>
      </li>
    );
  };

  const items: React.ReactNode[] = [];
  for (const claim of claims) {
    if (claim.placement === "tag") {
      items.push(
        claimItem(`tag:${claim.name}`, claim, t(tagKey, { name: CODE_TOKEN })),
      );
    } else if (claim.placement === "fence") {
      items.push(
        claimItem(
          `fence:${claim.name}`,
          claim,
          t(fenceKey, { name: CODE_TOKEN }),
        ),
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
      {canShowHere ? (
        <Button
          type="button"
          size="xs"
          variant="outline"
          className="self-start"
          disabled={showing}
          onClick={() => void showHere()}
        >
          {showing ? (
            <Loader2 className="animate-spin" aria-hidden="true" />
          ) : null}
          {t("plugins.ui.showHere")}
        </Button>
      ) : null}
    </div>
  );
}

export interface PluginTakeoverBoxProps {
  takeovers: readonly PluginTakeoverView[];
  /** 本插件装自这台设备上的目录，改动只在这台设备上生效。 */
  localOnly?: boolean;
}

/** 说明哪些内容会从别的插件改由本插件显示，供安装与更新确认共用。 */
export function PluginTakeoverBox({
  takeovers,
  localOnly,
}: PluginTakeoverBoxProps) {
  const { t } = useUiTranslation();
  if (takeovers.length === 0) return null;

  return (
    <div className="rounded-lg bg-field-fill px-3 py-2.5 text-xs">
      <p className="font-medium text-foreground">
        {t("plugins.takeover.title")}
      </p>
      <ul className="mt-1 list-disc space-y-0.5 pl-4 text-muted-foreground">
        {takeovers.map((from) => (
          <li key={from.syncId} className="break-words">
            {renderWithCode(
              t("plugins.takeover.item", {
                claims: CODE_TOKEN,
                name: from.name,
              }),
              from.claims.map(formatClaimDisplay).join(", "),
            )}
          </li>
        ))}
      </ul>
      <p className="mt-1 leading-relaxed text-muted-foreground">
        {t(
          localOnly
            ? "plugins.takeover.localDescription"
            : "plugins.takeover.description",
        )}
      </p>
    </div>
  );
}
