import { LoadFailure } from "../ui/load-failure";
import type { AutomationLoadError } from "./types";

/** 列表或运行记录读取失败：把宿主给的原因与原文交给共用的那一屏。 */
export function AutomationFailureNotice({
  title,
  error,
  onRetry,
}: {
  title: string;
  error?: AutomationLoadError | null;
  onRetry?: () => void;
}) {
  return (
    <LoadFailure
      title={title}
      reason={error?.message}
      detail={error?.detail}
      onRetry={onRetry}
      className="p-0"
    />
  );
}
