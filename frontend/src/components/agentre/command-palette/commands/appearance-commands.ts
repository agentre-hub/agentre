import type { TFunction } from "i18next";
import { SunMoon } from "lucide-react";
import type { AppTheme, AppThemePreference } from "@agentre-hub/agentre-ui";

import type { CommandGroup } from "./types";

export type AppearanceGroupInput = {
  t: TFunction;
  effectiveTheme: AppTheme;
  setThemePreference: (next: AppThemePreference) => void;
};

/**
 * 构建「外观」分组：按当前解析后的主题（含跟随系统解析出的浅/深色）在浅色与深色之间切换。
 */
export function buildAppearanceGroup({
  t,
  effectiveTheme,
  setThemePreference,
}: AppearanceGroupInput): CommandGroup {
  return {
    id: "appearance",
    heading: t("commandPalette.commands.groups.appearance"),
    items: [
      {
        key: "cmd-toggle-theme",
        label: t("commandPalette.commands.items.toggleTheme"),
        icon: SunMoon,
        run: (ctx) => {
          ctx.close();
          const next: AppTheme = effectiveTheme === "dark" ? "light" : "dark";
          setThemePreference(next);
        },
      },
    ],
  };
}
