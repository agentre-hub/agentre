/**
 * 供应商新建/编辑表单的全部状态与提交逻辑。
 *
 * 与 `provider-form-dialog.tsx` 的分工：那份只负责把这些值摆进对话框，本文件
 * 负责「表单此刻是什么、按下去会发生什么」——重置、拉取模型清单、校验、提交。
 *
 * `PreviewLLMModels` 与 `t` 由调用方传进来而不是在这里各取一次：那两支自己也是
 * hook，在这里再调一次会改变宿主组件的 hook 数量与顺序。
 */
import * as React from "react";

import { useUiTranslation as useTranslation } from "../../i18n";
import { llm_provider_svc } from "../port-bridge";
import { useEngineSettingsBridge } from "../port-bridge";
import { type Provider, isProviderType, providerTypeMeta } from "./index";
import { discoverFailure } from "./discover-failure";
import type { FailureNotice, FlashState } from "../engine-profiles-shared";
import { failureNotice, messageFromError } from "../engine-profiles-utils";

export type ProviderFormMode =
  | { kind: "create" }
  | { kind: "edit"; provider: Provider };

export type ProviderFormValues = {
  apiKey: string;
  baseUrl: string;
  defaultModelId: string;
  models: Array<{
    contextWindow: number;
    /** 留空时会用的长度，只做占位，不提交。 */
    catalogContextWindow?: number;
    maxOutput: number;
    modelId: string;
    name: string;
    textOnly?: boolean;
  }>;
  name: string;
  type: string;
};

type PreviewLLMModelsFn = ReturnType<
  typeof useEngineSettingsBridge
>["PreviewLLMModels"];
type LookupLLMModelFn = ReturnType<
  typeof useEngineSettingsBridge
>["LookupLLMModel"];
type TranslateFn = ReturnType<typeof useTranslation>["t"];

export interface UseProviderFormArgs {
  mode: ProviderFormMode | null;
  onSubmit: (
    mode: ProviderFormMode,
    values: ProviderFormValues,
  ) => Promise<void>;
  PreviewLLMModels: PreviewLLMModelsFn;
  LookupLLMModel: LookupLLMModelFn;
  t: TranslateFn;
}

export function useProviderForm({
  mode,
  onSubmit,
  PreviewLLMModels,
  LookupLLMModel,
  t,
}: UseProviderFormArgs) {
  const open = mode !== null;
  const isEdit = mode?.kind === "edit";
  const provider = isEdit && mode.kind === "edit" ? mode.provider : null;

  const typeLabelId = React.useId();
  const nameLabelId = React.useId();
  const apiKeyLabelId = React.useId();
  const baseUrlLabelId = React.useId();
  const providerKeyLabelId = React.useId();

  const [type, setType] = React.useState<string>("anthropic");
  const [name, setName] = React.useState("");
  const [apiKey, setApiKey] = React.useState("");
  const [baseUrl, setBaseUrl] = React.useState("");
  const [models, setModels] = React.useState<ProviderFormValues["models"]>([]);
  const [defaultModelId, setDefaultModelId] = React.useState("");
  const [showKey, setShowKey] = React.useState(false);
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<FailureNotice | null>(null);
  // 漏填的必填项各自写在那一格下面；补上了就收回。
  const [missing, setMissing] = React.useState({ name: false, apiKey: false });
  const nameRef = React.useRef<HTMLInputElement>(null);
  const apiKeyRef = React.useRef<HTMLInputElement>(null);
  const [flash, setFlash] = React.useState<FlashState>(null);
  const [fetching, setFetching] = React.useState(false);
  const [fetchedOnce, setFetchedOnce] = React.useState(false);
  const fetchSeqRef = React.useRef(0);

  // 任何让在途拉取失真的变化（换类型、改凭证/地址、关窗/重置）都作废旧请求并解除 loading，
  // 防止旧响应或旧报错晚到后写回当前表单。
  const invalidateFetch = React.useCallback(() => {
    fetchSeqRef.current += 1;
    setFetching(false);
  }, []);

  const handleTypeChange = React.useCallback(
    (next: React.SetStateAction<string>) => {
      invalidateFetch();
      setType(next);
    },
    [invalidateFetch],
  );

  const handleApiKeyChange = React.useCallback(
    (next: React.SetStateAction<string>) => {
      invalidateFetch();
      setApiKey(next);
    },
    [invalidateFetch],
  );

  const handleBaseUrlChange = React.useCallback(
    (next: React.SetStateAction<string>) => {
      invalidateFetch();
      setBaseUrl(next);
    },
    [invalidateFetch],
  );

  // 重置为 mode 对应的初始值
  React.useEffect(() => {
    invalidateFetch();
    if (!open) return;
    if (mode?.kind === "edit" && mode.provider) {
      setType(mode.provider.type);
      setName(mode.provider.name);
      setApiKey(mode.provider.maskedApiKey ?? "");
      setBaseUrl(mode.provider.baseUrl);
      setModels([]);
      setDefaultModelId("");
    } else {
      setType("anthropic");
      setName("");
      setApiKey("");
      setBaseUrl("");
      setModels([]);
      setDefaultModelId("");
    }
    setShowKey(false);
    setError(null);
    setMissing({ name: false, apiKey: false });
    setFlash(null);
    setFetchedOnce(false);
    return () => {
      fetchSeqRef.current += 1;
    };
  }, [invalidateFetch, mode, open]);

  const meta = isProviderType(type)
    ? providerTypeMeta[type as keyof typeof providerTypeMeta]
    : undefined;

  const maskedApiKey = provider?.maskedApiKey ?? "";
  const trimmedApiKey = apiKey.trim();
  const effectiveApiKey = isEdit
    ? trimmedApiKey === maskedApiKey.trim()
      ? ""
      : trimmedApiKey
    : trimmedApiKey;

  const fetchModels = React.useCallback(async () => {
    const seq = ++fetchSeqRef.current;
    setFetching(true);
    setError(null);
    try {
      const resp = await PreviewLLMModels(
        new llm_provider_svc.PreviewModelsRequest({
          id: isEdit ? (provider?.id ?? 0) : 0,
          type,
          apiKey: effectiveApiKey,
          baseUrl: baseUrl.trim(),
        }),
      );
      if (seq !== fetchSeqRef.current) return;
      const list = (resp.items ?? []).map((m) => ({
        modelId: m.id,
        name: "",
        contextWindow: 0,
        catalogContextWindow: m.contextWindow,
        maxOutput: m.maxOutput,
        textOnly: Boolean(m.textOnly),
      }));
      setModels(list);
      setFetchedOnce(true);
      // 只有一个候选模型时预选默认；多模型时由用户明确确认
      setDefaultModelId((prev) =>
        list.length === 1
          ? list[0].modelId
          : prev && list.some((m) => m.modelId === prev)
            ? prev
            : "",
      );
    } catch (err) {
      if (seq !== fetchSeqRef.current) return;
      const failure = discoverFailure(err, t);
      setError(
        failureNotice(
          t(`llmProviders.discover.error.${failure.kind}`, {
            code: failure.code,
          }),
          err,
          t,
        ),
      );
    } finally {
      if (seq === fetchSeqRef.current) setFetching(false);
    }
    // PreviewLLMModels 由 useEngineSettingsBridge 给出，在组件生命周期内身份常驻；
    // 列进依赖会与本 hook 既有的 provider?.id 细粒度依赖一起触发
    // preserve-manual-memoization。
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 见上
  }, [baseUrl, effectiveApiKey, isEdit, provider?.id, type]);

  const addModel = React.useCallback(() => {
    setModels((prev) => [
      ...prev,
      {
        modelId: "",
        name: "",
        contextWindow: 0,
        maxOutput: 0,
        textOnly: false,
      },
    ]);
  }, []);

  const removeModel = React.useCallback(
    (index: number) => {
      setModels((prev) => {
        const removed = prev[index];
        const next = prev.filter((_, i) => i !== index);
        if (removed && removed.modelId === defaultModelId) {
          setDefaultModelId("");
        }
        return next;
      });
    },
    [defaultModelId],
  );

  const updateModel = React.useCallback(
    (index: number, patch: Partial<ProviderFormValues["models"][number]>) => {
      setModels((prev) =>
        prev.map((row, i) => (i === index ? { ...row, ...patch } : row)),
      );
    },
    [],
  );

  // 手动填的模型 ID 离开输入框时查一次长度，填进这一行的占位；期间改了 ID 就丢弃结果。
  const lookupContextWindow = async (index: number) => {
    const modelId = models[index]?.modelId.trim();
    if (!modelId || models[index].catalogContextWindow !== undefined) return;
    try {
      const resp = await LookupLLMModel(
        new llm_provider_svc.LookupModelRequest({ id: modelId }),
      );
      setModels((prev) =>
        prev.map((row, i) =>
          i === index && row.modelId.trim() === modelId
            ? { ...row, catalogContextWindow: resp.contextWindow }
            : row,
        ),
      );
    } catch {
      // 只是没有占位，不挡创建。
    }
  };

  const submit = React.useCallback(
    async (event: React.FormEvent<HTMLFormElement>) => {
      event.preventDefault();
      if (!mode) return;
      setError(null);
      setFlash(null);
      const nextMissing = {
        name: !name.trim(),
        apiKey: !isEdit && !apiKey.trim(),
      };
      setMissing(nextMissing);
      if (nextMissing.name || nextMissing.apiKey) {
        (nextMissing.name ? nameRef : apiKeyRef).current?.focus();
        return;
      }
      const normalized = models.map((m) => ({
        ...m,
        modelId: m.modelId.trim(),
        name: m.name.trim(),
      }));
      if (normalized.some((m) => !m.modelId)) {
        setError({ text: t("llmProviders.validation.modelIdRequired") });
        return;
      }
      const seen = new Set<string>();
      for (const m of normalized) {
        if (seen.has(m.modelId)) {
          setError({
            text: t("llmProviders.validation.duplicateModelId", {
              modelId: m.modelId,
            }),
          });
          return;
        }
        seen.add(m.modelId);
      }
      if (normalized.length > 0 && !defaultModelId) {
        setError({ text: t("llmProviders.validation.defaultRequired") });
        return;
      }
      setSubmitting(true);
      try {
        await onSubmit(mode, {
          type,
          name,
          apiKey: effectiveApiKey,
          baseUrl,
          models: normalized,
          defaultModelId,
        });
      } catch (err) {
        setFlash({ kind: "err", text: messageFromError(err, t) });
      } finally {
        setSubmitting(false);
      }
    },
    [
      apiKey,
      baseUrl,
      defaultModelId,
      effectiveApiKey,
      isEdit,
      mode,
      models,
      name,
      onSubmit,
      t,
      type,
    ],
  );

  return {
    open,
    isEdit,
    provider,
    labelIds: {
      apiKey: apiKeyLabelId,
      baseUrl: baseUrlLabelId,
      name: nameLabelId,
      providerKey: providerKeyLabelId,
      type: typeLabelId,
    },
    type,
    setType: handleTypeChange,
    name,
    nameRef,
    nameError:
      missing.name && !name.trim()
        ? t("llmProviders.validation.nameRequired")
        : undefined,
    setName,
    apiKey,
    apiKeyRef,
    apiKeyError:
      missing.apiKey && !apiKey.trim()
        ? t("llmProviders.validation.apiKeyRequired")
        : undefined,
    setApiKey: handleApiKeyChange,
    baseUrl,
    setBaseUrl: handleBaseUrlChange,
    models,
    defaultModelId,
    setDefaultModelId,
    showKey,
    setShowKey,
    submitting,
    error,
    flash,
    fetching,
    fetchedOnce,
    meta,
    fetchModels,
    addModel,
    removeModel,
    updateModel,
    lookupContextWindow,
    submit,
  };
}
