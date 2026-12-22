/**
 * 供应商表单的「身份」那几行：类型 / 名称 / API Key / Base URL / 供应商键。
 *
 * 与模型清单（`provider-model-rows.tsx`）分开：这几行在新建与编辑两态都在，
 * 而模型清单只在新建时出现——编辑态改模型走的是独立的模型表格。
 */
import * as React from "react";
import { Eye, EyeOff, Globe, KeyRound } from "lucide-react";

import { useUiTranslation as useTranslation } from "../../i18n";
import { cn } from "../../lib/utils";
import { Input } from "../../ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../../ui/select";
import { useTouch } from "../../ui/touch";

import { LlmProviderLogo } from "../ai-brand-logo";
import { type Provider, providerTypeMeta, providerTypeOrder } from "./index";

const fieldErrorId = (labelId: string) => `${labelId}-error`;

/** 字段下方的错误文字。 */
export function FieldError({ id, error }: { id: string; error?: string }) {
  if (!error) return null;
  return (
    <p id={id} role="alert" className="text-2xs text-destructive-text">
      {error}
    </p>
  );
}

/** 有错误时把输入框标成无效，并指向那句错误。 */
export function fieldErrorProps(id: string, error: string | undefined) {
  return error
    ? ({ "aria-invalid": true, "aria-describedby": id } as const)
    : {};
}

export function Field({
  children,
  className,
  error,
  hint,
  icon: Icon,
  label,
  labelId,
}: {
  children: React.ReactNode;
  className?: string;
  /** 这一格的错误，写在它下面；输入框用 fieldErrorProps 关联过来。 */
  error?: string;
  hint?: string;
  icon?: React.ComponentType<{ className?: string; "aria-hidden"?: boolean }>;
  label: string;
  labelId: string;
}) {
  return (
    <div className={cn("flex flex-col gap-1.5", className)}>
      <span
        id={labelId}
        className="flex items-center gap-1.5 text-xs font-medium text-foreground"
      >
        {Icon ? (
          <Icon className="size-3.5 text-muted-foreground" aria-hidden />
        ) : null}
        {label}
      </span>
      {children}
      <FieldError id={fieldErrorId(labelId)} error={error} />
      {hint ? (
        <span className="text-2xs leading-relaxed text-muted-foreground">
          {hint}
        </span>
      ) : null}
    </div>
  );
}

/** 表单里那几个 `aria-labelledby` 的 id，由持有状态的一侧统一分配。 */
export interface ProviderFormLabelIds {
  apiKey: string;
  baseUrl: string;
  name: string;
  providerKey: string;
  type: string;
}

export interface ProviderIdentityFieldsProps {
  labelIds: ProviderFormLabelIds;
  isEdit: boolean;
  provider: Provider | null;
  meta: (typeof providerTypeMeta)[keyof typeof providerTypeMeta] | undefined;
  type: string;
  onTypeChange(type: string): void;
  name: string;
  nameError?: string;
  nameRef?: React.Ref<HTMLInputElement>;
  onNameChange(name: string): void;
  apiKey: string;
  apiKeyError?: string;
  apiKeyRef?: React.Ref<HTMLInputElement>;
  onApiKeyChange(apiKey: string): void;
  showKey: boolean;
  onToggleShowKey(): void;
  baseUrl: string;
  onBaseUrlChange(baseUrl: string): void;
}

/** 密钥框里的「显示 / 隐藏」。触屏档图标不变，透明点按区补到 44×44。 */
export function RevealKeyButton({
  shown,
  onToggle,
}: {
  shown: boolean;
  onToggle: () => void;
}) {
  const { t } = useTranslation();
  const touch = useTouch();
  const Icon = shown ? EyeOff : Eye;
  return (
    <button
      type="button"
      aria-label={
        shown
          ? t("llmProviders.fields.hideApiKey")
          : t("llmProviders.fields.showApiKey")
      }
      className={cn(
        "absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground",
        touch &&
          "before:absolute before:top-1/2 before:left-1/2 before:size-11 before:-translate-1/2",
      )}
      onClick={onToggle}
    >
      <Icon className="size-3.5" aria-hidden="true" />
    </button>
  );
}

export function ProviderIdentityFields({
  labelIds,
  isEdit,
  provider,
  meta,
  type,
  onTypeChange,
  name,
  nameError,
  nameRef,
  onNameChange,
  apiKey,
  apiKeyError,
  apiKeyRef,
  onApiKeyChange,
  showKey,
  onToggleShowKey,
  baseUrl,
  onBaseUrlChange,
}: ProviderIdentityFieldsProps) {
  const { t } = useTranslation();

  return (
    <>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Field label={t("llmProviders.fields.type")} labelId={labelIds.type}>
          <Select value={type} onValueChange={onTypeChange} disabled={isEdit}>
            <SelectTrigger
              aria-labelledby={labelIds.type}
              className="font-medium"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {providerTypeOrder.map((key) => (
                <SelectItem key={key} value={key}>
                  <LlmProviderLogo
                    providerType={key}
                    className="size-4 rounded-sm"
                  />
                  <span className="flex min-w-0 flex-col">
                    <span className="text-sm font-medium leading-tight">
                      {t(`llmProviders.providerType.${key}.label`)}
                    </span>
                    <span className="font-mono text-2xs text-muted-foreground leading-tight">
                      {providerTypeMeta[key].defaultBaseUrl}
                    </span>
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>

        <Field
          label={t("llmProviders.fields.name")}
          labelId={labelIds.name}
          error={nameError}
        >
          <Input
            ref={nameRef}
            autoFocus
            value={name}
            placeholder={t("llmProviders.fields.namePlaceholder")}
            onChange={(e) => onNameChange(e.currentTarget.value)}
            className="h-9 text-sm"
            aria-labelledby={labelIds.name}
            aria-required="true"
            {...fieldErrorProps(fieldErrorId(labelIds.name), nameError)}
          />
        </Field>
      </div>

      <Field
        label={t("llmProviders.fields.apiKey")}
        labelId={labelIds.apiKey}
        error={apiKeyError}
        hint={
          isEdit
            ? provider?.hasApiKey
              ? t("llmProviders.fields.apiKeyHint")
              : t("llmProviders.fields.apiKeyMissingHint")
            : undefined
        }
        icon={KeyRound}
      >
        <div className="relative">
          <Input
            ref={apiKeyRef}
            type={showKey ? "text" : "password"}
            value={apiKey}
            placeholder={t("llmProviders.fields.apiKeyPlaceholder")}
            onChange={(e) => onApiKeyChange(e.currentTarget.value)}
            className="h-9 pr-9 font-mono text-xs"
            aria-labelledby={labelIds.apiKey}
            {...fieldErrorProps(fieldErrorId(labelIds.apiKey), apiKeyError)}
            autoComplete="off"
          />
          <RevealKeyButton shown={showKey} onToggle={onToggleShowKey} />
        </div>
      </Field>

      <Field
        label={t("llmProviders.fields.baseUrl")}
        labelId={labelIds.baseUrl}
        hint={t("llmProviders.fields.baseUrlHint", {
          url: meta?.defaultBaseUrl ?? "",
        })}
        icon={Globe}
      >
        <Input
          value={baseUrl}
          placeholder={meta?.defaultBaseUrl ?? ""}
          onChange={(e) => onBaseUrlChange(e.currentTarget.value)}
          className="h-9 font-mono text-xs"
          aria-labelledby={labelIds.baseUrl}
        />
      </Field>

      {isEdit ? (
        <Field
          label={t("llmProviders.fields.providerKey")}
          labelId={labelIds.providerKey}
          hint={t("llmProviders.fields.providerKeyHint")}
        >
          <Input
            value={provider?.providerKey ?? ""}
            readOnly
            disabled
            placeholder="—"
            className="h-9 flex-1 font-mono text-xs"
            aria-labelledby={labelIds.providerKey}
          />
        </Field>
      ) : null}
    </>
  );
}
