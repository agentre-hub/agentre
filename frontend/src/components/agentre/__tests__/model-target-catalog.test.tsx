/**
 * model-target-catalog.test.tsx — 桌面端模型目录适配（`useModelTargetCatalog`）。
 *
 * 覆盖：第一次读与供应商列表变化时照旧进入加载态、全部失败才报错；本机写完配置
 * （`config:changed`）后静默重读 —— 不进入加载态、失败的供应商保留屏幕上已有的模型、
 * 有内容时不报错；迟到的旧答案被丢掉。
 */

import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  ListLLMModels: vi.fn(),
}));

vi.mock("../../../../wailsjs/go/app/App", () => appMocks);

const eventHandlers = new Map<string, Set<(payload: unknown) => void>>();

vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: (name: string, cb: (payload: unknown) => void) => {
    const set =
      eventHandlers.get(name) ?? new Set<(payload: unknown) => void>();
    set.add(cb);
    eventHandlers.set(name, set);
    return () => {
      set.delete(cb);
    };
  },
}));

import { llm_provider_svc } from "../../../../wailsjs/go/models";
import {
  useModelTargetCatalog,
  type ModelTargetCatalogState,
} from "../model-target-picker/catalog";

function emit(name: string) {
  for (const cb of [...(eventHandlers.get(name) ?? [])]) cb(undefined);
}

function provider(id: number): llm_provider_svc.ProviderItem {
  return {
    id,
    type: "openai-chat",
    providerKey: `p${id}`,
    name: `P${id}`,
    baseUrl: "",
    maskedApiKey: "",
    hasApiKey: true,
    enabled: true,
    defaultModelKey: "",
    modelCount: 1,
    createtime: 0,
    updatetime: 0,
  };
}

function model(
  modelKey: string,
  textOnly: boolean,
): llm_provider_svc.ModelItem {
  return {
    id: 1,
    providerId: 1,
    providerKey: "p1",
    modelKey,
    modelId: modelKey,
    name: modelKey,
    contextWindow: 128000,
    catalogContextWindow: 0,
    maxOutput: 8192,
    enabled: true,
    isDefault: false,
    textOnly,
    createtime: 0,
    updatetime: 0,
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (cause: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

/** 每一次渲染都留一份状态，用来断言「静默重读期间 loading 从没变成 true」。 */
function useCatalog(
  providers: llm_provider_svc.ProviderItem[],
  renders: ModelTargetCatalogState[],
) {
  const state = useModelTargetCatalog(providers);
  renders.push(state);
  return state;
}

// 供应商列表按渲染身份判变化（消费方也是 memo 过的），测试里给一份稳定的列表。
const ONE_PROVIDER = [provider(1)];

function textOnlyOf(state: ModelTargetCatalogState, index = 0) {
  return state.catalog[0]?.models[index]?.textOnly;
}

beforeEach(() => {
  vi.clearAllMocks();
  eventHandlers.clear();
});

describe("useModelTargetCatalog", () => {
  it("Given models are loaded, When config:changed fires and the model is no longer text-only, Then the catalog shows it and loading never became true", async () => {
    appMocks.ListLLMModels.mockResolvedValue({ items: [model("m", true)] });
    const renders: ModelTargetCatalogState[] = [];
    const { result } = renderHook(() => useCatalog(ONE_PROVIDER, renders));
    await waitFor(() => expect(textOnlyOf(result.current)).toBe(true));

    appMocks.ListLLMModels.mockResolvedValue({ items: [model("m", false)] });
    renders.length = 0;
    act(() => emit("config:changed"));

    await waitFor(() => expect(textOnlyOf(result.current)).toBe(false));
    expect(renders.map((state) => state.loading)).not.toContain(true);
    expect(result.current.error).toBe(false);
  });

  it("Given models are loaded, When a silent re-read fails, Then the models on screen stay and no error is raised", async () => {
    appMocks.ListLLMModels.mockResolvedValue({ items: [model("m", true)] });
    const renders: ModelTargetCatalogState[] = [];
    const { result } = renderHook(() => useCatalog(ONE_PROVIDER, renders));
    await waitFor(() => expect(textOnlyOf(result.current)).toBe(true));
    const loadedCatalog = result.current.catalog;

    appMocks.ListLLMModels.mockRejectedValue(new Error("boom"));
    act(() => emit("config:changed"));

    await waitFor(() => expect(result.current.catalog).not.toBe(loadedCatalog));
    expect(textOnlyOf(result.current)).toBe(true);
    expect(result.current.error).toBe(false);
    expect(result.current.loading).toBe(false);
  });

  it("Given the first read is still in flight, When a silent re-read lands first, Then loading ends false and the stale answer is dropped", async () => {
    const first = deferred<{ items: llm_provider_svc.ModelItem[] }>();
    appMocks.ListLLMModels.mockReturnValueOnce(first.promise);
    const renders: ModelTargetCatalogState[] = [];
    const { result } = renderHook(() => useCatalog(ONE_PROVIDER, renders));
    await waitFor(() => expect(result.current.loading).toBe(true));

    appMocks.ListLLMModels.mockResolvedValue({ items: [model("m", false)] });
    act(() => emit("config:changed"));
    await waitFor(() => expect(textOnlyOf(result.current)).toBe(false));
    expect(result.current.loading).toBe(false);

    await act(async () => {
      first.resolve({ items: [model("m", true)] });
      await first.promise;
    });
    expect(textOnlyOf(result.current)).toBe(false);
    expect(result.current.error).toBe(false);
  });

  it("Given the first read is still in flight, When the silent re-read fails, Then loading ends false and the error is raised", async () => {
    const first = deferred<{ items: llm_provider_svc.ModelItem[] }>();
    appMocks.ListLLMModels.mockReturnValueOnce(first.promise);
    const renders: ModelTargetCatalogState[] = [];
    const { result } = renderHook(() => useCatalog(ONE_PROVIDER, renders));
    await waitFor(() => expect(result.current.loading).toBe(true));

    appMocks.ListLLMModels.mockRejectedValue(new Error("boom"));
    act(() => emit("config:changed"));

    await waitFor(() => expect(result.current.loading).toBe(false));
    expect(result.current.error).toBe(true);
  });

  it("Given the catalog is loaded, When the provider list changes, Then loading is raised as before", async () => {
    appMocks.ListLLMModels.mockResolvedValue({ items: [model("m", false)] });
    const renders: ModelTargetCatalogState[] = [];
    const { result, rerender } = renderHook(
      ({ providers }: { providers: llm_provider_svc.ProviderItem[] }) =>
        useCatalog(providers, renders),
      { initialProps: { providers: [provider(1)] } },
    );
    await waitFor(() => expect(result.current.loading).toBe(false));
    await waitFor(() => expect(textOnlyOf(result.current)).toBe(false));

    const pending = deferred<{ items: llm_provider_svc.ModelItem[] }>();
    appMocks.ListLLMModels.mockReturnValue(pending.promise);
    rerender({ providers: [provider(1), provider(2)] });

    await waitFor(() => expect(result.current.loading).toBe(true));
  });

  it("Given the catalog is loaded, When it re-renders without a refresh signal, Then the catalog keeps its identity", async () => {
    appMocks.ListLLMModels.mockResolvedValue({ items: [model("m", false)] });
    const providers = [provider(1)];
    const renders: ModelTargetCatalogState[] = [];
    const { result, rerender } = renderHook(() =>
      useCatalog(providers, renders),
    );
    await waitFor(() => expect(textOnlyOf(result.current)).toBe(false));
    const loadedCatalog = result.current.catalog;

    rerender();

    expect(result.current.catalog).toBe(loadedCatalog);
    expect(appMocks.ListLLMModels).toHaveBeenCalledTimes(1);
  });
});
