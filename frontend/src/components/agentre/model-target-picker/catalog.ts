import * as React from "react";

import { ListLLMModels } from "../../../../wailsjs/go/app/App";
import { llm_provider_svc } from "../../../../wailsjs/go/models";
import {
  buildPickerCatalog,
  type PickerProvider,
} from "@agentre-hub/agentre-ui";

import { useRefreshSignal } from "../use-refresh-signal";

export type ModelTargetCatalogState = {
  catalog: PickerProvider[];
  loading: boolean;
  error: boolean;
  refresh: () => void;
};

function invalidateGeneration(
  generationRef: React.MutableRefObject<number>,
  generation: number,
) {
  if (generationRef.current === generation) {
    generationRef.current++;
  }
}

/**
 * Desktop data adapter for the shared picker. The picker owns catalog shaping;
 * only its Wails query remains at the host boundary.
 *
 * 本机写完配置（`config:changed`）或同步落地了东西（`sync:applied`）就重读一次：会话开着
 * 的时候在设置里把某个模型的图片输入能力改掉，输入框的提示要跟着变。重读是静默的 ——
 * 消费方按 loading 禁用胶囊，失败的供应商保留屏幕上已有的模型，有内容时不报错。
 */
export function useModelTargetCatalog(
  providers: llm_provider_svc.ProviderItem[],
): ModelTargetCatalogState {
  const [modelsByProvider, setModelsByProvider] = React.useState<
    Map<number, llm_provider_svc.ModelItem[]>
  >(new Map());
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState(false);
  const generationRef = React.useRef(0);
  const refreshSignal = useRefreshSignal();
  // 静默重读要拿屏幕上已有的模型兜住失败的供应商，而读的闭包看不到最新 state。
  const modelsRef = React.useRef(modelsByProvider);

  const read = React.useCallback(
    (silent: boolean) => {
      const generation = ++generationRef.current;
      if (!silent) {
        setLoading(true);
        setError(false);
      }
      void (async () => {
        const next = new Map<number, llm_provider_svc.ModelItem[]>();
        let anyFailed = false;
        let anyOk = false;
        await Promise.all(
          providers.map(async (provider) => {
            try {
              const response = await ListLLMModels(
                new llm_provider_svc.ListModelsRequest({ id: provider.id }),
              );
              next.set(provider.id, response.items ?? []);
              anyOk = true;
            } catch {
              anyFailed = true;
            }
          }),
        );
        if (generationRef.current !== generation) return;
        let committed = next;
        if (silent && anyFailed) {
          committed = new Map(next);
          for (const provider of providers) {
            const previous = modelsRef.current.get(provider.id);
            if (previous && !committed.has(provider.id)) {
              committed.set(provider.id, previous);
            }
          }
        }
        modelsRef.current = committed;
        setModelsByProvider(committed);
        // 静默重读只在屏幕上什么都没有时才报错：一次读失败不该把已经能选的目录判死。
        setError(anyFailed && !anyOk && (!silent || committed.size === 0));
        setLoading(false);
      })();
    },
    [providers],
  );

  const refresh = React.useCallback(() => {
    read(false);
  }, [read]);

  React.useEffect(() => {
    read(false);
    const generation = generationRef.current;
    return () => {
      invalidateGeneration(generationRef, generation);
    };
  }, [read]);

  // 只在信号真的跳了之后重读：挂载时和供应商列表变化时都由上面那次读负责。
  const handledSignalRef = React.useRef(refreshSignal);
  React.useEffect(() => {
    if (handledSignalRef.current === refreshSignal) return;
    handledSignalRef.current = refreshSignal;
    read(true);
  }, [read, refreshSignal]);

  // 身份只随供应商列表 / 模型表变:pill 的状态推导与 composer 底栏都按身份判变化。
  const catalog = React.useMemo(
    () => buildPickerCatalog(providers, modelsByProvider),
    [providers, modelsByProvider],
  );

  return {
    catalog,
    loading,
    error,
    refresh,
  };
}
