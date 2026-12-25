import { deriveOutline as sharedDeriveOutline } from "@agentre-hub/agentre-ui";

import type { chat_svc } from "../../../../wailsjs/go/models";

type Msg = chat_svc.ChatMessage;

export type OutlineItem = {
  messageId: number;
  turn: number;
  text: string;
  time: number;
  edits: number;
  err: boolean;
};

export function deriveOutline(messages: Msg[]): OutlineItem[] {
  return sharedDeriveOutline(messages).map((it) => ({
    ...it,
    messageId: Number(it.messageId),
  }));
}
