import type * as React from "react";

export function indentStyle(depth: number): React.CSSProperties {
  return { paddingLeft: `${8 + depth * 14}px` };
}
