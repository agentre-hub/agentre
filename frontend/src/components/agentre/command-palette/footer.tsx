// 面板底部的操作提示行:几组「按键 → 干什么」的成对提示。

import { Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";

import { cn } from "@agentre-hub/agentre-ui";
import { type PaletteMode } from "@/stores/command-palette-store";

import { formatChord } from "../shortcuts/format";
import {
  CMD_NEW_CHAT_ID,
  PALETTE_COMMANDS_ID,
  getDef,
} from "../shortcuts/registry";
import { useOptionalShortcutsContext } from "../shortcuts/shortcuts-provider";

function usePaletteShortcutHint(id: string): string | null {
  const shortcuts = useOptionalShortcutsContext();
  if (!shortcuts) {
    // 脱离 ShortcutsProvider 的独立渲染（如单测）按 macOS 默认绑定兜底。
    const fallback = getDef(id)?.defaultBinding;
    return fallback ? formatChord(fallback, "darwin") : null;
  }
  const chord = shortcuts.bindings.get(id);
  return chord ? formatChord(chord, shortcuts.platform) : null;
}

export function Footer({
  mode,
  hasFindTags = false,
  findSelectedIsFilter = false,
}: {
  mode: PaletteMode;
  hasFindTags?: boolean;
  findSelectedIsFilter?: boolean;
}) {
  const { t } = useTranslation();
  const isNewChat = mode === "new-chat";
  const isCommands = mode === "commands";
  const newChatShortcut = usePaletteShortcutHint(CMD_NEW_CHAT_ID);
  const commandsShortcut = usePaletteShortcutHint(PALETTE_COMMANDS_ID);

  const confirmLabel = isNewChat
    ? t("commandPalette.footer.create")
    : isCommands
      ? t("commandPalette.footer.run")
      : findSelectedIsFilter
        ? t("commandPalette.footer.filter")
        : t("commandPalette.footer.open");

  return (
    <div className="flex h-9 shrink-0 items-center gap-3 overflow-hidden bg-muted px-4">
      <KbdHint
        className="h-[18px] min-w-[18px] bg-card px-1.5"
        kbd="↑↓"
        label={t("commandPalette.footer.navigate")}
      />
      <KbdHint
        className="h-[18px] min-w-[18px] bg-card px-1.5"
        kbd="↵"
        label={confirmLabel}
      />
      {mode === "find" ? (
        hasFindTags ? (
          <KbdHint
            className="h-[18px] min-w-[18px] bg-card px-1.5"
            kbd="⌫"
            label={t("commandPalette.footer.removeFilter")}
          />
        ) : (
          <KbdHint
            className="h-[18px] min-w-[18px] bg-card px-1.5"
            kbd="@"
            label={t("commandPalette.footer.projectOrAgent")}
          />
        )
      ) : null}
      {isNewChat ? (
        <KbdHint
          className="h-[18px] min-w-[18px] bg-card px-1.5"
          kbd="⌫"
          label={t("commandPalette.footer.clearContext")}
        />
      ) : null}
      {mode !== "find" ? (
        <KbdHint
          className="h-[18px] min-w-[18px] bg-card px-1.5"
          kbd="Esc"
          label={t("common.close")}
        />
      ) : null}
      <div className="flex-1" />
      {isNewChat ? (
        <span className="flex shrink-0 items-center gap-1 text-2xs font-medium text-muted-foreground">
          <Sparkles className="size-[11px] text-primary" aria-hidden="true" />
          {t("commandPalette.search.newChat")}
        </span>
      ) : null}
      {mode === "find" && (newChatShortcut || commandsShortcut) ? (
        <>
          <span className="h-4 w-px shrink-0 bg-border" aria-hidden="true" />
          {newChatShortcut ? (
            <ShortcutModeHint
              kbd={newChatShortcut}
              label={t("commandPalette.footer.newChat")}
            />
          ) : null}
          {commandsShortcut ? (
            <ShortcutModeHint
              kbd={commandsShortcut}
              label={t("commandPalette.footer.commands")}
            />
          ) : null}
        </>
      ) : null}
    </div>
  );
}

// 底部提示行与上下文条共用的一枚「按键胶囊 + 文案」:两者只差胶囊尺寸/底色,
// 由 `className` 透传(tailwind-merge 合并)。
export function KbdHint({
  kbd,
  label,
  className,
}: {
  kbd: string;
  label: string;
  className?: string;
}) {
  return (
    <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap">
      <kbd
        className={cn(
          "inline-flex h-[16px] min-w-[16px] shrink-0 items-center justify-center rounded-sm bg-secondary px-1 font-mono text-2xs font-medium text-muted-foreground",
          className,
        )}
        aria-hidden="true"
      >
        {kbd}
      </kbd>
      <span className="text-2xs text-muted-foreground">{label}</span>
    </span>
  );
}

// find 模式右侧的跨模式快捷入口提示（⌘N 新建对话 / ⌘K 命令）。
// 按键胶囊用轻量品牌色强调，但仍是次级信息，不抢列表焦点；纯教学，无点击行为。
function ShortcutModeHint({ kbd, label }: { kbd: string; label: string }) {
  return (
    <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap">
      <kbd
        className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-sm bg-primary-soft px-1.5 font-mono text-2xs font-semibold text-primary-text"
        aria-hidden="true"
      >
        {kbd}
      </kbd>
      <span className="text-2xs font-semibold text-primary-text">{label}</span>
    </span>
  );
}
