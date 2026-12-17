import * as React from "react";

import { agentColorOrder, type AgentColor } from "../lib/agent-color";
import { cn } from "../lib/utils";
import { AgentAvatar, type AgentAvatarSize } from "../ui/agent-avatar";

function stableColorForKey(seed: string): AgentColor {
  let hash = 0;
  for (let i = 0; i < seed.length; i += 1) {
    hash = (hash * 31 + seed.charCodeAt(i)) >>> 0;
  }
  return agentColorOrder[hash % agentColorOrder.length] ?? "agent-1";
}

// 仅允许后端校验落盘的图片 data URI，不加载外部 http/https 地址，避免隔离外触发网络请求。
const SAFE_IMAGE_DATA_URL = /^data:image\/(?:png|jpeg|jpg|webp|gif|svg\+xml);/i;

function safeImageDataUrl(icon?: string): string | null {
  if (!icon) return null;
  const trimmed = icon.trim();
  return SAFE_IMAGE_DATA_URL.test(trimmed) ? trimmed : null;
}

export interface PluginIconProps {
  name: string;
  seed?: string;
  icon?: string;
  size?: AgentAvatarSize;
  className?: string;
}

const IMAGE_SIZE_CLASS: Record<AgentAvatarSize, string> = {
  xs: "size-3.5 rounded-[3.5px]",
  sm: "size-6 rounded-md",
  md: "size-8 rounded-lg",
  lg: "size-10 rounded-lg",
};

/**
 * 插件 / 市场条目图标：有合法图片地址时展示图片，否则复用共享的 AgentAvatar 身份块，
 * 不手写原始色值或内联 SVG。
 */
export function PluginIcon({
  name,
  seed,
  icon,
  size = "sm",
  className,
}: PluginIconProps) {
  const [broken, setBroken] = React.useState(false);

  React.useEffect(() => {
    setBroken(false);
  }, [icon]);

  const safeSrc = safeImageDataUrl(icon);

  if (safeSrc && !broken) {
    return (
      <span
        aria-hidden="true"
        className={cn(
          "inline-flex shrink-0 items-center justify-center overflow-hidden bg-field-fill",
          IMAGE_SIZE_CLASS[size],
          className,
        )}
      >
        <img
          src={safeSrc}
          alt=""
          className="size-full object-cover"
          onError={() => setBroken(true)}
        />
      </span>
    );
  }

  return (
    <AgentAvatar
      name={name}
      color={stableColorForKey(seed ?? name)}
      size={size}
      className={className}
    />
  );
}
