import { mentionsToDisplayText } from "@agentre-hub/agentre-ui";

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

// 工具名按后端各自的原样大小写收录:claudecode 用 PascalCase,codex 用
// file_change 或 apply_patch,pi agent 全小写(edit / write / read),
// hermes 是 write_file / patch(路径都在 input.path)。read_file 同样带 input.path,
// 但它是只读工具，绝不能计进「改动」。
const EDIT_TOOLS = new Set([
  "Edit",
  "Write",
  "MultiEdit",
  "file_change",
  "apply_patch",
  "edit",
  "write",
  "write_file",
  "patch",
]);

function textOf(m: Msg): string {
  for (const b of m.blocks ?? []) {
    if ((b as { type?: string }).type === "text") {
      return (b as { text?: string }).text ?? "";
    }
  }
  return "";
}

function extractToolPaths(
  block: chat_svc.ChatBlock,
): { name: string; paths: string[] } | null {
  if (block.type !== "tool_use" || !block.toolName) return null;
  const input = block.toolInput ?? {};
  const paths: string[] = [];
  if (typeof input.file_path === "string" && input.file_path !== "") {
    paths.push(input.file_path);
  }
  if (typeof input.path === "string" && input.path !== "") {
    paths.push(input.path);
  }
  const changes = (input as { changes?: Array<{ path?: string }> }).changes;
  if (Array.isArray(changes)) {
    for (const c of changes) {
      if (typeof c?.path === "string" && c.path !== "") paths.push(c.path);
    }
  }
  return paths.length > 0 ? { name: block.toolName, paths } : null;
}

export function deriveOutline(messages: Msg[]): OutlineItem[] {
  const out: OutlineItem[] = [];
  let turn = 0;
  for (let i = 0; i < messages.length; i++) {
    const m = messages[i];
    if (m.role !== "user") continue;
    turn += 1;
    let edits = 0;
    let err = false;
    for (
      let j = i + 1;
      j < messages.length && messages[j].role !== "user";
      j++
    ) {
      const peer = messages[j];
      if (peer.errorText) err = true;
      for (const block of peer.blocks ?? []) {
        const ext = extractToolPaths(block);
        if (ext && EDIT_TOOLS.has(ext.name)) edits += 1;
      }
    }
    out.push({
      messageId: m.id,
      turn,
      text: mentionsToDisplayText(textOf(m)).slice(0, 200),
      time: m.createtime ?? 0,
      edits,
      err,
    });
  }
  return out;
}
