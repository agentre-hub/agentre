import * as React from "react";
import { useUiTranslation as useTranslation } from "../../i18n";
import { Info, Loader2, Plus } from "lucide-react";

import { Button } from "../../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
} from "../../ui/dialog-shell";
import { Input } from "../../ui/input";
import { Switch } from "../../ui/switch";

import { useEngineSettingsBridge } from "../port-bridge";
import { llm_provider_svc } from "../port-bridge";
import { type Provider } from "./index";
import { FieldError, fieldErrorProps } from "./provider-form-fields";
import { messageFromError } from "../engine-profiles-utils";
import { contextWindowPlaceholder } from "./context-window-placeholder";

function Field({
  children,
  label,
}: {
  children: React.ReactNode;
  label: string;
}) {
  return (
    <label className="flex flex-col gap-1.5">
      <span className="text-xs font-medium text-foreground">{label}</span>
      {children}
    </label>
  );
}

export function AddModelDialog({
  provider,
  onClose,
  onImported,
}: {
  provider: Provider | null;
  onClose: () => void;
  onImported: (resp: llm_provider_svc.ImportModelsResponse) => void;
}) {
  const { ImportLLMModels, LookupLLMModel } = useEngineSettingsBridge();
  const { t } = useTranslation();
  const open = provider !== null;
  const [modelId, setModelId] = React.useState("");
  const [name, setName] = React.useState("");
  const [contextWindow, setContextWindow] = React.useState<number>(0);
  // 留空时会用的长度(只做占位)以及它说的是哪个模型 ID。
  const [catalogWindow, setCatalogWindow] = React.useState({
    id: "",
    tokens: 0,
  });
  const [maxOutput, setMaxOutput] = React.useState<number>(0);
  const [textOnly, setTextOnly] = React.useState(false);
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [idMissing, setIdMissing] = React.useState(false);
  const idRef = React.useRef<HTMLInputElement>(null);
  const idErrorId = React.useId();
  const [catalogFilledId, setCatalogFilledId] = React.useState("");
  const lastFilledIdRef = React.useRef("");
  const lookupSeqRef = React.useRef(0);

  React.useEffect(() => {
    lookupSeqRef.current += 1;
    if (!open) return;
    setModelId("");
    setName("");
    setContextWindow(0);
    setCatalogWindow({ id: "", tokens: 0 });
    setMaxOutput(0);
    setTextOnly(false);
    setError(null);
    setIdMissing(false);
    setCatalogFilledId("");
    lastFilledIdRef.current = "";
    return () => {
      lookupSeqRef.current += 1;
    };
  }, [open, provider?.id]);

  // 内置目录命中时自动回填最大输出与图片输入；同一 id 只回填一次，后续改动不被覆盖。
  // 上下文窗口不回填：留空就是跟随模型资料，查到的长度只做占位。
  const handleModelIdBlur = React.useCallback(async () => {
    const id = modelId.trim();
    if (!id || id === lastFilledIdRef.current) return;
    const seq = ++lookupSeqRef.current;
    try {
      const resp = await LookupLLMModel(
        new llm_provider_svc.LookupModelRequest({ id }),
      );
      // 查询在途时若用户改了 modelId、关闭/重开了弹窗或发起了新查询，丢弃过期结果。
      if (seq !== lookupSeqRef.current) return;
      setCatalogWindow({ id, tokens: resp.contextWindow });
      lastFilledIdRef.current = id;
      if (!resp.known) return;
      setMaxOutput(resp.maxOutput >= 0 ? resp.maxOutput : 0);
      setTextOnly(Boolean(resp.textOnly));
      // 自动改写用户看得见的字段，必须当场说明来源，否则就是静默覆盖。
      setCatalogFilledId(id);
    } catch {
      // 目录查询失败不阻塞手动添加：保留用户已填写的值。
    }
  }, [LookupLLMModel, modelId]);

  const catalogMatched =
    catalogFilledId !== "" && catalogFilledId === modelId.trim();

  const submit = React.useCallback(
    async (event: React.FormEvent<HTMLFormElement>) => {
      event.preventDefault();
      if (!provider) return;
      if (!modelId.trim()) {
        setIdMissing(true);
        idRef.current?.focus();
        return;
      }
      setSubmitting(true);
      setError(null);
      try {
        const resp = await ImportLLMModels(
          new llm_provider_svc.ImportModelsRequest({
            providerId: provider.id,
            models: [
              new llm_provider_svc.ModelInput({
                modelId: modelId.trim(),
                name: name.trim(),
                contextWindow: contextWindow >= 0 ? contextWindow : 0,
                maxOutput: maxOutput >= 0 ? maxOutput : 0,
                textOnly,
              }),
            ],
          }),
        );
        onImported(resp);
        onClose();
      } catch (err) {
        setError(messageFromError(err, t));
      } finally {
        setSubmitting(false);
      }
    },
    [
      ImportLLMModels,
      contextWindow,
      maxOutput,
      modelId,
      name,
      onClose,
      onImported,
      provider,
      t,
      textOnly,
    ],
  );

  const idError =
    idMissing && !modelId.trim()
      ? t("llmProviders.validation.modelIdRequired")
      : undefined;

  return (
    <DialogShell
      open={open}
      onOpenChange={(next) => {
        if (!next && !submitting) onClose();
      }}
      className="sm:max-w-[440px]"
      busy={submitting}
      dirty={textOnly || undefined}
      onSubmit={submit}
    >
      <DialogShellHeader
        title={t("llmProviders.addModel.title", { name: provider?.name ?? "" })}
        subtitle={t("llmProviders.addModel.description")}
        onClose={onClose}
        busy={submitting}
      />

      <DialogShellBody className="space-y-4">
        <Field label={t("llmProviders.modelEdit.modelId")}>
          <Input
            ref={idRef}
            autoFocus
            value={modelId}
            placeholder={t("llmProviders.fields.modelIdPlaceholder")}
            onChange={(e) => {
              lookupSeqRef.current += 1;
              setModelId(e.currentTarget.value);
            }}
            onBlur={() => void handleModelIdBlur()}
            className="h-9 font-mono text-xs"
            aria-label={t("llmProviders.modelEdit.modelId")}
            aria-required="true"
            {...fieldErrorProps(idErrorId, idError)}
          />
          <FieldError id={idErrorId} error={idError} />
        </Field>
        {catalogMatched ? (
          <p className="flex items-start gap-2 rounded-md bg-field-fill px-3 py-2.5 text-2xs leading-relaxed text-muted-foreground">
            <Info className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
            {t("llmProviders.addModel.catalogMatched")}
          </p>
        ) : null}
        <Field label={t("llmProviders.modelEdit.name")}>
          <Input
            value={name}
            placeholder={t("llmProviders.modelEdit.namePlaceholder")}
            onChange={(e) => setName(e.currentTarget.value)}
            className="h-9 text-sm"
            aria-label={t("llmProviders.modelEdit.name")}
          />
        </Field>
        <div className="grid grid-cols-2 gap-4">
          <Field label={t("llmProviders.modelEdit.contextWindow")}>
            <Input
              type="number"
              min={0}
              step={1}
              inputMode="numeric"
              value={contextWindow || ""}
              placeholder={contextWindowPlaceholder(
                catalogWindow.id === modelId.trim() ? catalogWindow.tokens : 0,
              )}
              onChange={(e) => {
                const n = parseInt(e.currentTarget.value, 10);
                setContextWindow(Number.isFinite(n) && n > 0 ? n : 0);
              }}
              className="h-9 font-mono text-xs"
              aria-label={t("llmProviders.modelEdit.contextWindow")}
            />
          </Field>
          <Field label={t("llmProviders.modelEdit.maxOutput")}>
            <Input
              type="number"
              min={0}
              step={1}
              inputMode="numeric"
              value={maxOutput || ""}
              placeholder="—"
              onChange={(e) => {
                const n = parseInt(e.currentTarget.value, 10);
                setMaxOutput(Number.isFinite(n) && n > 0 ? n : 0);
              }}
              className="h-9 font-mono text-xs"
              aria-label={t("llmProviders.modelEdit.maxOutput")}
            />
          </Field>
        </div>
        <label className="flex cursor-pointer items-center justify-between gap-3">
          <span className="text-xs font-medium text-foreground">
            {t("llmProviders.modelEdit.imageInput")}
          </span>
          <Switch
            checked={!textOnly}
            onCheckedChange={(checked) => setTextOnly(!checked)}
            className="cursor-pointer"
            aria-label={t("llmProviders.modelEdit.imageInput")}
          />
        </label>
        {error ? (
          <p className="text-2xs text-destructive-text">{error}</p>
        ) : null}
      </DialogShellBody>

      <DialogShellFooter>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="h-8 text-xs"
          onClick={onClose}
          disabled={submitting}
        >
          {t("common.cancel")}
        </Button>
        <Button
          type="submit"
          size="sm"
          className="h-8 gap-1.5 text-xs"
          disabled={submitting}
        >
          {submitting ? (
            <Loader2
              className="size-3.5 animate-spin"
              data-icon="inline-start"
              aria-hidden="true"
            />
          ) : (
            <Plus
              className="size-3.5"
              data-icon="inline-start"
              aria-hidden="true"
            />
          )}
          {t("llmProviders.addModel.submit")}
        </Button>
      </DialogShellFooter>
    </DialogShell>
  );
}
