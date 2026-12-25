import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import type { TranscriptMessage, TranscriptTurnOrigin } from "./dto";

type Translate = ReturnType<typeof useUiTranslation>["t"];

/** 按来源类型格式化「来自「<应用>」」「来自 agrctl」或「来自 <插件> · <人>」。 */
export function formatTurnOrigin(
  origin: TranscriptTurnOrigin,
  t: Translate,
): string {
  if (origin.kind === "app") {
    return t("chat.message.originApp", { name: origin.name });
  }
  if (origin.kind === "agrctl") return t("chat.message.originAgrctl");
  if (origin.person) {
    return t("chat.message.originPluginPerson", {
      plugin: origin.name,
      person: origin.person,
    });
  }
  return t("chat.message.originPlugin", { plugin: origin.name });
}

/** 从一条用户消息的块上读出外部发起来源（没有时为 undefined）。 */
export function messageTurnOrigin(
  message: Pick<TranscriptMessage, "role" | "blocks">,
): TranscriptTurnOrigin | undefined {
  if (message.role !== "user") return undefined;
  for (const block of message.blocks ?? []) {
    if (block.origin?.name && block.origin.kind) {
      return block.origin;
    }
  }
  return undefined;
}

/** 找出会话里首条带外部发起来源的用户消息，供会话顶栏与对话列表标注来源。 */
export function sessionTurnOrigin(
  messages: readonly Pick<TranscriptMessage, "role" | "blocks">[],
): TranscriptTurnOrigin | undefined {
  for (const msg of messages) {
    const origin = messageTurnOrigin(msg);
    if (origin) return origin;
  }
  return undefined;
}

export interface TurnOriginLabelProps {
  origin: TranscriptTurnOrigin;
  className?: string;
}

/** 用户消息行与会话顶栏共用的外部来源标记。 */
export function TurnOriginLabel({ origin, className }: TurnOriginLabelProps) {
  const { t } = useUiTranslation();
  return (
    <span
      data-testid="turn-origin-label"
      className={cn(
        "inline-flex items-center rounded-full bg-muted px-1.5 text-meta text-muted-foreground",
        className,
      )}
    >
      {formatTurnOrigin(origin, t)}
    </span>
  );
}
