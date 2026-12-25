import * as React from "react";

import { OutlineView as SharedOutlineView } from "@agentre-hub/agentre-ui";

import type { OutlineItem } from "../derive";

type Props = {
  items: OutlineItem[];
  activeMessageId: number | null;
  onSelect: (messageId: number) => void;
};

export function OutlineView({ items, activeMessageId, onSelect }: Props) {
  const sharedItems = React.useMemo(
    () =>
      items.map((it) => ({
        ...it,
        messageId: String(it.messageId),
      })),
    [items],
  );
  const handleSelect = React.useCallback(
    (id: string) => onSelect(Number(id)),
    [onSelect],
  );

  return (
    <SharedOutlineView
      items={sharedItems}
      activeMessageId={activeMessageId != null ? String(activeMessageId) : null}
      onSelect={handleSelect}
    />
  );
}
