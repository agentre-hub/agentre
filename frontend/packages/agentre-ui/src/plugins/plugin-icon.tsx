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

function isSafeImageSrc(icon?: string): boolean {
  if (!icon) return false;
  const trimmed = icon.trim();
  return (
    trimmed.startsWith("https://") ||
    trimmed.startsWith("http://") ||
    trimmed.startsWith("data:image/")
  );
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

  if (isSafeImageSrc(icon) && !broken) {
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
          src={icon}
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
