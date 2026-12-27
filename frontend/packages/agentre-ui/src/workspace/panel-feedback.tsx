import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";

import type { WorkspaceFailureKind } from "./ports";

export function PanelNotice({ text, hint }: { text: string; hint?: string }) {
  return (
    <div className="px-3 py-6 text-center text-xs leading-relaxed text-muted-foreground">
      {text}
      {hint ? (
        <span className="mt-1.5 block text-2xs opacity-80">{hint}</span>
      ) : null}
    </div>
  );
}

export function PanelSkeleton({ label }: { label: string }) {
  return (
    <div className="flex flex-col gap-2 px-3 py-3">
      <span role="status" className="sr-only">
        {label}
      </span>
      {[70, 52, 81, 44].map((width) => (
        <Skeleton
          key={width}
          className="h-2.5"
          style={{ width: `${width}%` }}
        />
      ))}
    </div>
  );
}

export function PanelError({
  kind,
  userMessage,
  fallbackText,
  onRetry,
}: {
  kind: WorkspaceFailureKind;
  userMessage?: string;
  fallbackText: string;
  onRetry: () => void;
}) {
  const { t } = useUiTranslation();
  const text =
    kind === "offline"
      ? t("workspace.deviceOffline")
      : userMessage || fallbackText;
  return (
    <div className="px-3 py-6 text-center text-xs leading-relaxed text-muted-foreground">
      <p>{text}</p>
      <Button
        type="button"
        variant="outline"
        size="sm"
        className="mt-2.5 h-7 text-2xs"
        onClick={onRetry}
      >
        {t("workspace.retry")}
      </Button>
    </div>
  );
}
