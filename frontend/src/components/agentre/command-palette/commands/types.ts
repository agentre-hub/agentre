import type { LucideIcon } from "lucide-react";
import type { NavigateFunction } from "react-router-dom";

export type CommandGroupId =
  | "current-chat"
  | "jump"
  | "chat-list"
  | "new"
  | "appearance";

export type CommandRunContext = {
  pathname: string;
  navigate: NavigateFunction;
  /** 关闭命令面板；打开新弹窗的命令传 suppressAutoFocus=true，避免面板回焦把焦点从新弹窗抢走。 */
  close: (opts?: { suppressAutoFocus?: boolean }) => void;
  /** 直接切到新建对话模式（不先关闭面板、不闪烁）。 */
  switchToNewChat: () => void;
};

export type CommandEntry = {
  key: string;
  label: string;
  icon: LucideIcon;
  shortcutId?: string;
  disabled?: boolean;
  run: (ctx: CommandRunContext) => void;
};

export type CommandGroup = {
  id: CommandGroupId;
  heading: string;
  items: CommandEntry[];
};

export type RankedCommandGroup = {
  id: CommandGroupId;
  heading: string;
  items: CommandEntry[];
};
