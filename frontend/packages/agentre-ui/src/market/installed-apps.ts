import { decodeProgramAppId } from "../apps/program-app-id";
import { isMarketManagedApp, type AppView } from "../apps/types";
import type { MarketCatalogItemView } from "../plugins/types";

/** 网页应用删过再装时，设备在清单 id 后面接 `~2`、`~3`… 作为新的同步 id。 */
const WEB_APP_REVISION = /~\d+$/;

/** 这个市场应用已经装在哪里：程序应用每台设备一条，网页应用随账号同步、至多一条。 */
export function installedAppsOf(
  item: MarketCatalogItemView,
  apps: readonly AppView[],
): AppView[] {
  if (item.kind !== "app") return [];
  if (item.appKind === "web") {
    return apps.filter(
      (app) =>
        app.kind === "web" && app.id.replace(WEB_APP_REVISION, "") === item.key,
    );
  }
  return apps.filter(
    (app) =>
      app.kind === "program" &&
      isMarketManagedApp(app) &&
      (decodeProgramAppId(app.id)?.rawAppId ?? app.id) === item.key,
  );
}

function versionParts(version: string): number[] | null {
  const core = version.trim().replace(/^v/i, "").split(/[-+]/, 1)[0];
  return /^\d+(\.\d+)*$/.test(core) ? core.split(".").map(Number) : null;
}

/** 市场上的版本是不是比装着的新；任一方没写版本时不算。 */
export function appUpdateAvailable(
  item: MarketCatalogItemView,
  app: AppView,
): boolean {
  const next = versionParts(item.version);
  const current = versionParts(app.version ?? "");
  if (!next || !current) return false;
  for (let i = 0; i < Math.max(next.length, current.length); i += 1) {
    const diff = (next[i] ?? 0) - (current[i] ?? 0);
    if (diff !== 0) return diff > 0;
  }
  return false;
}
