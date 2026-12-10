import * as React from "react";

import type { CliModelCatalog } from "@agentre-hub/agentre-ui";

import { ListLLMProviders } from "../../../../wailsjs/go/app/App";
import type {
  engine_profile_svc,
  llm_provider_svc,
} from "../../../../wailsjs/go/models";

import { listEngineProfileCLIModels } from "../cli-models-port";
import { useModelTargetCatalog } from "../model-target-picker/catalog";

/**
 * 卡下沿「模型」一行要的目录（规格 2026-12-10「成员详情『执行』栏」）：生效配置绑供应商时读
 * 该供应商（外加不适用的旧覆盖所指的那家，只为写出它的名字）的模型；走 CLI 登录时读这份
 * 配置的 CLI 模型目录。目录按本机查，与引擎配置编辑框同一口径。
 */
export function useMemberModelCatalog(
  profile: engine_profile_svc.EngineProfileItem | null,
  staleProviderKey: string,
) {
  const providerKey = profile?.llmProviderKey ?? "";
  const cliProfileId = profile && !providerKey ? profile.id : 0;

  const [allProviders, setAllProviders] = React.useState<
    llm_provider_svc.ProviderItem[]
  >([]);
  const needProviders = providerKey !== "" || staleProviderKey !== "";
  React.useEffect(() => {
    if (!needProviders) return;
    let live = true;
    ListLLMProviders()
      .then((res) => {
        if (live) setAllProviders(res?.items ?? []);
      })
      .catch(() => {
        // 读不到供应商清单：弹层按空目录画，主行回落到原始 key。
      });
    return () => {
      live = false;
    };
  }, [needProviders]);

  const providers = React.useMemo(
    () =>
      allProviders.filter(
        (p) =>
          p.providerKey !== "" &&
          (p.providerKey === providerKey || p.providerKey === staleProviderKey),
      ),
    [allProviders, providerKey, staleProviderKey],
  );
  const providerCatalog = useModelTargetCatalog(providers);

  const [cli, setCli] = React.useState<{
    catalog?: CliModelCatalog;
    loading: boolean;
  }>({ loading: false });
  const cliSeq = React.useRef(0);
  const loadCli = React.useCallback(
    async (refresh: boolean) => {
      const seq = ++cliSeq.current;
      if (!cliProfileId) {
        setCli({ loading: false });
        return;
      }
      setCli((s) => ({ ...s, loading: true }));
      try {
        const catalog = await listEngineProfileCLIModels({
          engineProfileId: cliProfileId,
          refresh,
        });
        if (seq === cliSeq.current) setCli({ catalog, loading: false });
      } catch (err) {
        if (seq === cliSeq.current)
          setCli({
            catalog: { models: [], error: String(err) },
            loading: false,
          });
      }
    },
    [cliProfileId],
  );
  React.useEffect(() => {
    void loadCli(false);
  }, [loadCli]);

  return {
    catalog: providerCatalog.catalog,
    catalogLoading: providerCatalog.loading,
    catalogError: providerCatalog.error,
    cliCatalog: cli.catalog,
    cliCatalogLoading: cli.loading,
    refreshCliModels: () => void loadCli(true),
  };
}
