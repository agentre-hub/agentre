import { useTranslation } from "react-i18next";

import type { memory_svc } from "../../../../wailsjs/go/models";

const REASON_KEY: Record<string, string> = {
  builtin_summaries: "memoryPage.restricted.builtinSummaries",
  unsupported_backend: "memoryPage.restricted.unsupportedBackend",
};

/** agent 头部下方：生效的引擎配置不带记忆或只能读摘要，及原因。没有限制时不渲染。 */
export function EngineRestriction({
  restriction,
}: {
  restriction: memory_svc.EngineRestriction | null;
}) {
  const { t } = useTranslation();
  const key = restriction ? REASON_KEY[restriction.reason] : undefined;
  if (!restriction || !key) return null;
  return (
    <p className="px-6 pb-2 text-2xs text-muted-foreground">
      {t(key, { engine: restriction.engineName })}
    </p>
  );
}
