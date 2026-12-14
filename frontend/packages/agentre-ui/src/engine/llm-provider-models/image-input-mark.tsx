// 模型图片输入能力的展示与行内切换：列表只标例外（仅文本），新建行内提供图标开关。
import { Image, ImageOff } from "lucide-react";

import { useUiTranslation as useTranslation } from "../../i18n";
import { cn } from "../../lib/utils";
import { Button } from "../../ui/button";

export function TextOnlyBadge({ textOnly }: { textOnly?: boolean }) {
  const { t } = useTranslation();
  if (!textOnly) return null;
  return (
    <span className="shrink-0 rounded-sm bg-foreground/[0.07] px-1.5 py-px text-2xs text-muted-foreground">
      {t("llmProviders.modelsTable.textOnly")}
    </span>
  );
}

export function ImageInputToggle({
  model,
  textOnly,
  onChange,
}: {
  model: string;
  textOnly?: boolean;
  onChange: (nextTextOnly: boolean) => void;
}) {
  const { t } = useTranslation();
  const supportsImage = !textOnly;
  const Icon = supportsImage ? Image : ImageOff;
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-xs"
      className={cn(
        "size-7 shrink-0 cursor-pointer",
        supportsImage ? "text-foreground" : "text-muted-foreground/60",
      )}
      aria-pressed={supportsImage}
      title={
        supportsImage
          ? t("llmProviders.modelEdit.imageInput")
          : t("llmProviders.modelsTable.textOnly")
      }
      aria-label={t("llmProviders.fields.imageInputAria", { model })}
      onClick={() => onChange(!textOnly)}
    >
      <Icon className="size-3.5" aria-hidden="true" />
    </Button>
  );
}
