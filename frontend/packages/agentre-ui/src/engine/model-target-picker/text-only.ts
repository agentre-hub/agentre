import { modelDisplayName } from "../model-display-name";
import type { PickerProvider } from "./types";

/**
 * 解析当前生效目标对应的「仅文本」模型展示名：
 * - 目标落到标为 `textOnly` 的供应商模型时，返回人读展示名（无展示名时回落 modelId）；
 * - `modelKey` 为空时按该供应商当前默认模型解析；
 * - CLI 自身登录态（`providerKey` 为空）、未知供应商/模型或支持图片的模型均返回 `undefined`。
 */
export function resolveTextOnlyModelName(
  catalog: readonly PickerProvider[],
  target:
    | { providerKey?: string | null; modelKey?: string | null }
    | null
    | undefined,
): string | undefined {
  const providerKey = target?.providerKey ?? "";
  if (!providerKey) return undefined;

  const provider = catalog.find((item) => item.providerKey === providerKey);
  if (!provider) return undefined;

  const modelKey = target?.modelKey ?? "";
  const model = modelKey
    ? provider.models.find((item) => item.modelKey === modelKey)
    : provider.defaultModel;
  if (!model?.textOnly) return undefined;

  return modelDisplayName(model) || undefined;
}
