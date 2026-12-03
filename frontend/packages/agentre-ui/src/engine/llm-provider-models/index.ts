import { llm_provider_svc } from "../port-bridge";

export type Provider = llm_provider_svc.ProviderItem;
export type Model = llm_provider_svc.ModelItem;
export type ModelInfo = llm_provider_svc.ModelInfo;
export type ReferenceCounts = llm_provider_svc.ReferenceCounts;

export type ProviderType =
  | "anthropic"
  | "openai-chat"
  | "openai-response"
  | "gemini";

export type ProviderTypeMeta = {
  badge: string;
  defaultBaseUrl: string;
};

export const providerTypeMeta: Record<ProviderType, ProviderTypeMeta> = {
  anthropic: {
    badge: "A",
    defaultBaseUrl: "https://api.anthropic.com",
  },
  "openai-chat": {
    // 两个 openai 变体首字母都是 O，用 OC/OR 区分。
    badge: "OC",
    defaultBaseUrl: "https://api.openai.com/v1",
  },
  "openai-response": {
    badge: "OR",
    defaultBaseUrl: "https://api.openai.com/v1",
  },
  // base URL 填根地址，网关自己拼 /v1beta/...；只有 antigravity 后端能绑定它。
  gemini: {
    badge: "G",
    defaultBaseUrl: "https://generativelanguage.googleapis.com",
  },
};

export const providerTypeOrder: ProviderType[] = [
  "anthropic",
  "openai-response",
  "openai-chat",
  "gemini",
];

export function isProviderType(value: string): value is ProviderType {
  return value in providerTypeMeta;
}

export function totalReferences(
  counts: ReferenceCounts | null | undefined,
): number {
  if (!counts) return 0;
  return counts.engineProfiles + counts.sessions + counts.routes;
}

export type ModelDeleteability = { kind: "ok" } | { kind: "default" };

// 唯一的「可否删除」判定来源：只有默认模型不可删——那是 Provider 自身的不变量
// （删了它，该 Provider 下所有 provider-default 目标都解析不出模型）。被引用不再
// 阻止删除，引用数只作为删除前的知情材料；引用数没加载出来同样不阻止删除。
// 模型表行内标注与批量删除确认分组共用。
export function modelDeleteability(
  model: Model,
  defaultModelKey: string,
): ModelDeleteability {
  if (model.modelKey === defaultModelKey) return { kind: "default" };
  return { kind: "ok" };
}

export function endpointFor(provider: Provider): string {
  const providerType = provider.type as ProviderType;
  const meta =
    providerType in providerTypeMeta
      ? providerTypeMeta[providerType]
      : undefined;
  return provider.baseUrl || meta?.defaultBaseUrl || "—";
}
