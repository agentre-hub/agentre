import { modelDisplayName } from "./model-display-name";
import type { PickerProvider } from "./model-target-picker";
import type { FailureNotice } from "./engine-profiles-shared";

const FLASH_DISPLAY_LIMIT = 80;

export type ResolvedModelTarget = {
  providerName: string;
  providerType: string;
  // modelLabel 生效模型的展示名（没填展示名回落模型 ID；失效且找不到时是原始 key）。
  modelLabel: string;
  mode: "native" | "provider-default" | "fixed" | "invalid";
};

export function resolveModelTarget(
  providerKey: string,
  modelKey: string,
  catalog: PickerProvider[],
): ResolvedModelTarget {
  if (providerKey.trim() === "") {
    return {
      providerName: "",
      providerType: "",
      modelLabel: "",
      mode: "native",
    };
  }
  const provider = catalog.find((item) => item.providerKey === providerKey);
  if (!provider || !provider.enabled) {
    return {
      providerName: provider?.name ?? providerKey,
      providerType: provider?.type ?? "",
      modelLabel: modelKey,
      mode: "invalid",
    };
  }
  if (modelKey.trim() === "") {
    return provider.defaultModel?.enabled
      ? {
          providerName: provider.name,
          providerType: provider.type,
          modelLabel: modelDisplayName(provider.defaultModel),
          mode: "provider-default",
        }
      : {
          providerName: provider.name,
          providerType: provider.type,
          modelLabel: "",
          mode: "invalid",
        };
  }
  const model = provider.models.find((item) => item.modelKey === modelKey);
  return model?.enabled
    ? {
        providerName: provider.name,
        providerType: provider.type,
        modelLabel: modelDisplayName(model),
        mode: "fixed",
      }
    : {
        providerName: provider.name,
        providerType: provider.type,
        modelLabel: model ? modelDisplayName(model) : modelKey,
        mode: "invalid",
      };
}

export function truncateFlashText(text: string): {
  display: string;
  full: string;
  truncated: boolean;
} {
  const full = text;
  const normalized = text.replace(/[\r\n\t]+/g, " ").replace(/ {2,}/g, " ");
  if (normalized.length <= FLASH_DISPLAY_LIMIT) {
    return { display: normalized, full, truncated: false };
  }
  return {
    display: normalized.slice(0, FLASH_DISPLAY_LIMIT) + "…",
    full,
    truncated: true,
  };
}

/**
 * 把一个 catch 到的未知值说成一句给用户看的话。
 *
 * `translate` 由调用方从 `useUiTranslation()` 传进来，包内不许自己造一个读死某种
 * 语言的 `t`：兜底文案要跟着宿主当前语言走。
 */
export function messageFromError(
  err: unknown,
  translate: (key: string) => string,
): string {
  if (err instanceof Error) return err.message;
  if (typeof err === "string") return err;
  try {
    return JSON.stringify(err);
  } catch {
    return translate("common.unknownError");
  }
}

/**
 * 把一个 catch 到的未知值说成「事实句 + 折叠详情」：正文是调用方给的那句本地化
 * 事实，机器原话只进 `detail`。
 */
export function failureNotice(
  text: string,
  err: unknown,
  translate: (key: string) => string,
): FailureNotice {
  return { text, detail: messageFromError(err, translate) };
}
