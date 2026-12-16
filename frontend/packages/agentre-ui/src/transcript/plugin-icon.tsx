import { Puzzle } from "lucide-react";

import { cn } from "../lib/utils";
import { hasIcon, iconNode } from "../org/icon-registry";

const SAFE_IMAGE_DATA_URL = /^data:image\/(?:png|jpeg|jpg|webp|gif|svg\+xml);/i;

export interface PluginIconProps {
  icon?: string;
  name?: string;
  size?: "xs" | "sm";
  className?: string;
}

/**
 * 渲染插件图标：支持 `data:image/*`、内置图标键、单个 emoji/字形，缺省回落为插件名首字母或拼图图标。
 * 不加载外部图片地址也不注入原始 SVG 字符串，避免隔离外触发网络或脚本。
 */
export function PluginIcon({
  icon,
  name,
  size = "sm",
  className,
}: PluginIconProps) {
  const trimmed = icon?.trim() ?? "";
  const boxClass = size === "xs" ? "size-4 text-3xs" : "size-4.5 text-2xs";

  if (trimmed && SAFE_IMAGE_DATA_URL.test(trimmed)) {
    return (
      <img
        src={trimmed}
        alt=""
        aria-hidden="true"
        className={cn(boxClass, "shrink-0 rounded-sm object-cover", className)}
      />
    );
  }

  if (trimmed && hasIcon(trimmed)) {
    return (
      <span
        aria-hidden="true"
        className={cn(
          boxClass,
          "inline-flex shrink-0 items-center justify-center rounded-sm bg-secondary text-foreground",
          className,
        )}
      >
        {iconNode(trimmed, size === "xs" ? "size-3" : "size-3.5")}
      </span>
    );
  }

  // 短字形（如 emoji）直接渲染；含路径分隔符或协议头的字符串跳过回落到首字母。
  if (trimmed && !/[:/\\]/.test(trimmed) && Array.from(trimmed).length <= 2) {
    return (
      <span
        aria-hidden="true"
        className={cn(
          boxClass,
          "inline-flex shrink-0 items-center justify-center rounded-sm bg-secondary leading-none",
          className,
        )}
      >
        {trimmed}
      </span>
    );
  }

  const initial = name?.trim().slice(0, 1).toUpperCase();
  if (initial) {
    return (
      <span
        aria-hidden="true"
        className={cn(
          boxClass,
          "inline-flex shrink-0 items-center justify-center rounded-sm bg-secondary font-semibold text-foreground",
          className,
        )}
      >
        {initial}
      </span>
    );
  }

  return (
    <span
      aria-hidden="true"
      className={cn(
        boxClass,
        "inline-flex shrink-0 items-center justify-center rounded-sm bg-secondary text-muted-foreground",
        className,
      )}
    >
      <Puzzle className={size === "xs" ? "size-3" : "size-3.5"} />
    </span>
  );
}
