import type { AskAnswerDTO, AskQuestionDTO } from "../transcript/dto";

export type AttentionQuestion = AskQuestionDTO;

export type AttentionDetail =
  | { kind: "loading" }
  | {
      kind: "permission";
      requestId: string;
      toolName: string;
      toolInput: Record<string, unknown>;
    }
  | {
      kind: "question";
      requestId: string;
      questions: readonly AskQuestionDTO[];
    }
  | { kind: "review"; round: number; unresolved: number }
  | { kind: "offline" }
  | { kind: "failed" }
  | { kind: "inConversation" };

export type AttentionItem = {
  id: string;
  title: string;
  agent: { name: string; color?: string; iconKey?: string };
  projectName?: string;
  deviceName?: string;
  since: number;
  detail: AttentionDetail;
};

export type AttentionOutcome = "done" | "gone";

export type AttentionQueueProps = {
  /**
   * 宿主算好的待处理项。处理成功后宿主可以立刻撤下，卡片自己把结果留在原位。
   * 刚处理完、宿主重读待决清单时，不要把同一条对话报成 inConversation：那会被当成新的事。
   */
  items: readonly AttentionItem[];
  onOpen(item: AttentionItem): void;
  onAnswerPermission(
    item: AttentionItem,
    input: { requestId: string; allow: boolean; alwaysAllowSession: boolean },
  ): Promise<AttentionOutcome>;
  onAnswerQuestion(
    item: AttentionItem,
    input: { requestId: string; answers: AskAnswerDTO[] },
  ): Promise<AttentionOutcome>;
  onRetry?(item: AttentionItem): void;
  readOnly?: boolean;
  touch?: boolean;
  wide?: boolean;
  now?: number;
};
