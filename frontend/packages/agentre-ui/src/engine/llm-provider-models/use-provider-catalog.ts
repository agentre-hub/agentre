// 供应商面板的读路径：供应商清单 / 当前选中项的模型表 / 两级引用计数，以及
// 它们各自的加载与失败态。四个副作用都在这里，写路径（use-provider-actions）
// 只通过 refreshProviders / refreshModels 回到这条读路径上来。
import * as React from "react";
import { useUiTranslation as useTranslation } from "../../i18n";

import { llm_provider_svc } from "../port-bridge";
import type { EngineSettingsBridge } from "../port-bridge";
import type { FlashState } from "../engine-profiles-shared";

import { type Model, type Provider, type ReferenceCounts } from ".";
import { messageFromError } from "../engine-profiles-utils";
import { useTouch } from "../../ui/touch";

export type ProviderCatalogBridge = Pick<
  EngineSettingsBridge,
  | "ListLLMModels"
  | "ListLLMProviders"
  | "LLMModelRefCounts"
  | "LLMProviderRefCounts"
>;

type ControlledSelection = {
  selectedId: number | null;
  onSelect: (id: number | null) => void;
};

export function useProviderCatalog(args: {
  bridge: ProviderCatalogBridge;
  setFlash: (flash: FlashState) => void;
  // 受控选中（逐层档）：宿主持有选中项，目录加载后不自动选第一个；
  // 选中项不在清单里时上报 null，由宿主决定回到哪一页。
  controlled?: ControlledSelection;
}) {
  const { setFlash } = args;
  const {
    ListLLMModels,
    ListLLMProviders,
    LLMModelRefCounts,
    LLMProviderRefCounts,
  } = args.bridge;
  const { t } = useTranslation();
  const [providers, setProviders] = React.useState<Provider[]>([]);
  const [providersLoading, setProvidersLoading] = React.useState(true);
  // 最近一次读清单是否失败：失败时 providers 为空但并非「没有」，面板据此不画空态。
  const [providersLoadFailed, setProvidersLoadFailed] = React.useState(false);
  const providersRef = React.useRef(providers);
  React.useEffect(() => {
    providersRef.current = providers;
  });
  // 读失败的新呈现（原位说明、条幅不带原文）只在触屏档；桌面保持空态 + 带原文的条幅。
  const touch = useTouch();
  const touchRef = React.useRef(touch);
  React.useEffect(() => {
    touchRef.current = touch;
  });
  const controlled = args.controlled;
  const controlledRef = React.useRef(controlled);
  React.useEffect(() => {
    controlledRef.current = controlled;
  });
  const [innerSelectedId, setInnerSelectedId] = React.useState<number | null>(
    null,
  );
  const selectedId = controlled ? controlled.selectedId : innerSelectedId;
  const setSelectedId = React.useCallback((id: number | null) => {
    if (controlledRef.current) controlledRef.current.onSelect(id);
    else setInnerSelectedId(id);
  }, []);
  const [models, setModels] = React.useState<Model[]>([]);
  const [modelsLoading, setModelsLoading] = React.useState(false);
  const [modelsError, setModelsError] = React.useState<string | null>(null);
  const [providerRefCounts, setProviderRefCounts] =
    React.useState<ReferenceCounts | null>(null);
  const [modelRefCounts, setModelRefCounts] = React.useState<
    Map<string, ReferenceCounts>
  >(new Map());
  // 行内「已通过」是会话内瞬时态：后端不持久化测试结果，刷新即消失。

  const selectedProvider = providers.find((p) => p.id === selectedId) ?? null;

  const refreshProviders = React.useCallback(async () => {
    try {
      const items = (await ListLLMProviders()).items ?? [];
      setProviders(items);
      setProvidersLoadFailed(false);
      if (reportVanishedSelection(controlledRef.current, items)) return;
      setInnerSelectedId((prev) =>
        prev !== null && items.some((p) => p.id === prev)
          ? prev
          : items.length > 0
            ? items[0].id
            : null,
      );
    } catch (err) {
      setProvidersLoadFailed(true);
      if (!touchRef.current) {
        setFlash({
          kind: "err",
          text: t("llmProviders.flash.loadFailed", {
            message: messageFromError(err, t),
          }),
        });
      } else if (providersRef.current.length > 0) {
        // 清单是空的就只靠面板里的原位说明；还有旧清单时才补一条条幅。两处都只说本地化
        // 的人话，不把「request timed out after …」之类的原文贴给用户。
        setFlash({
          kind: "err",
          text: t("llmProviders.loadFailed.title"),
        });
      }
    }
  }, [ListLLMProviders, setFlash, t]);

  const refreshModels = React.useCallback(async () => {
    if (selectedId === null) return;
    try {
      const resp = await ListLLMModels(
        new llm_provider_svc.ListModelsRequest({ id: selectedId }),
      );
      setModels(resp.items ?? []);
      setModelsError(null);
    } catch (err) {
      setModelsError(messageFromError(err, t));
    }
  }, [ListLLMModels, selectedId, t]);

  React.useEffect(() => {
    let mounted = true;
    void (async () => {
      try {
        const items = (await ListLLMProviders()).items ?? [];
        if (!mounted) return;
        setProviders(items);
        setProvidersLoadFailed(false);
        if (!reportVanishedSelection(controlledRef.current, items)) {
          setInnerSelectedId(items.length > 0 ? items[0].id : null);
        }
      } catch (err) {
        if (!mounted) return;
        setProvidersLoadFailed(true);
        // 触屏档首次读取时清单必为空：只靠面板里的原位说明。桌面照旧贴原文条幅。
        if (!touchRef.current) {
          setFlash({
            kind: "err",
            text: t("llmProviders.flash.loadFailed", {
              message: messageFromError(err, t),
            }),
          });
        }
      } finally {
        if (mounted) setProvidersLoading(false);
      }
    })();
    return () => {
      mounted = false;
    };
  }, [ListLLMProviders, setFlash, t]);

  React.useEffect(() => {
    if (selectedId === null) {
      setModels([]);
      setModelsLoading(false);
      setModelsError(null);
      return;
    }
    let cancelled = false;
    setModelsLoading(true);
    setModelsError(null);
    void (async () => {
      try {
        const resp = await ListLLMModels(
          new llm_provider_svc.ListModelsRequest({ id: selectedId }),
        );
        if (!cancelled) setModels(resp.items ?? []);
      } catch (err) {
        if (!cancelled) setModelsError(messageFromError(err, t));
      } finally {
        if (!cancelled) setModelsLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [ListLLMModels, selectedId, t]);

  // 元信息行的「被引用」计数：切换供应商时按 providerKey 拉取，失败降级为 0。
  React.useEffect(() => {
    if (!selectedProvider) {
      setProviderRefCounts(null);
      return;
    }
    const providerKey = selectedProvider.providerKey;
    let cancelled = false;
    setProviderRefCounts(null);
    void (async () => {
      try {
        const resp = await LLMProviderRefCounts(
          new llm_provider_svc.ProviderRefCountsRequest({ providerKey }),
        );
        if (!cancelled) {
          setProviderRefCounts(
            resp.counts ?? { engineProfiles: 0, sessions: 0, routes: 0 },
          );
        }
      } catch {
        if (!cancelled) {
          setProviderRefCounts({ engineProfiles: 0, sessions: 0, routes: 0 });
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [LLMProviderRefCounts, selectedProvider]);

  // 模型表「引用」列：按 modelKey 逐条拉取引用计数。新目录先清掉旧计数；单条
  // 失败保持 unknown，绝不能把「未确认」降级成 0 后开放批量删除。
  React.useEffect(() => {
    const keys = models.map((m) => m.modelKey);
    setModelRefCounts(new Map());
    if (keys.length === 0) return;
    let cancelled = false;
    void (async () => {
      const entries = await Promise.all(
        keys.map(async (key): Promise<[string, ReferenceCounts] | null> => {
          try {
            const resp = await LLMModelRefCounts(
              new llm_provider_svc.ModelRefCountsRequest({ modelKey: key }),
            );
            return [
              key,
              resp.counts ?? { engineProfiles: 0, sessions: 0, routes: 0 },
            ];
          } catch {
            return null;
          }
        }),
      );
      if (!cancelled) {
        setModelRefCounts(
          new Map(
            entries.filter(
              (entry): entry is [string, ReferenceCounts] => entry !== null,
            ),
          ),
        );
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [LLMModelRefCounts, models]);
  return {
    providers,
    providersLoading,
    // 只有触屏档按「读失败」画原位说明；桌面照旧画空态。
    providersLoadFailed: touch && providersLoadFailed,
    selectedId,
    setSelectedId,
    selectedProvider,
    models,
    modelsLoading,
    modelsError,
    providerRefCounts,
    modelRefCounts,
    refreshProviders,
    refreshModels,
  };
}

/**
 * 受控档里取回一份清单之后：宿主选中的那一项不在清单里了就上报 null（回到哪一页由
 * 宿主定），受控档从不自己挑一个。返回是否受控 —— 非受控档由调用方自己选。
 */
function reportVanishedSelection(
  controlled: ControlledSelection | undefined,
  items: readonly { id: number }[],
): boolean {
  if (!controlled) return false;
  if (
    controlled.selectedId !== null &&
    !items.some((p) => p.id === controlled.selectedId)
  ) {
    controlled.onSelect(null);
  }
  return true;
}
