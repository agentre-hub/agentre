// 本机会话排队条背后的动作：规则归共享包的 messageQueueActions，这里只接上 Wails 绑定。

import {
  messageQueueActions,
  type MessageQueueActions,
} from "@agentre-hub/agentre-ui";

import { messageQueueStore } from "@/stores/message-queue-store";

import {
  ChangeQueuedChatMessageMode,
  ClaimQueuedChatMessages,
  EnqueueChatMessage,
} from "../../../../wailsjs/go/app/App";
import { chat_svc } from "../../../../wailsjs/go/models";
import { queueFailure } from "./queue-failure";

export function desktopQueueActions(sessionId: number): MessageQueueActions {
  return messageQueueActions(messageQueueStore(sessionId), {
    steer: ({ queuedId, text, images, surfaceReply }) =>
      EnqueueChatMessage(
        chat_svc.EnqueueRequest.createFrom({
          sessionId,
          queuedId,
          text,
          ...(images.length > 0
            ? {
                images: images.map(({ name, dataUrl }) => ({ name, dataUrl })),
              }
            : {}),
          ...(surfaceReply ? { surfaceReplies: [surfaceReply] } : {}),
        }),
      ),
    changeMode: (queuedId, mode) =>
      ChangeQueuedChatMessageMode({ sessionId, queuedId, mode }),
    claim: async (request) => {
      const { messages } = await ClaimQueuedChatMessages({
        sessionId,
        ...request,
      });
      return messages ?? [];
    },
    failure: queueFailure,
  });
}
