import { describe, expect, it } from "vitest";

import { deriveOutline } from "../derive";

import type { chat_svc } from "../../../../../wailsjs/go/models";

type Msg = chat_svc.ChatMessage;

function userMsg(id: number, text: string, t = 0): Msg {
  return {
    id,
    role: "user",
    sessionId: 1,
    blocks: [{ type: "text", text }],
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    durationMs: 0,
    errorText: "",
    seq: 0,
    createtime: t,
  } as unknown as Msg;
}

function assistantWithEdits(id: number, files: string[], errored = false): Msg {
  const blocks = files.map((p) => ({
    type: "tool_use",
    toolName: "Edit",
    toolInput: { file_path: p },
  }));
  return {
    id,
    role: "assistant",
    sessionId: 1,
    blocks,
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    durationMs: 0,
    errorText: errored ? "boom" : "",
    seq: 0,
    createtime: 0,
  } as unknown as Msg;
}

function assistantWithBlocks(id: number, blocks: unknown[]): Msg {
  return {
    id,
    role: "assistant",
    sessionId: 1,
    blocks,
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    durationMs: 0,
    errorText: "",
    seq: 0,
    createtime: 0,
  } as unknown as Msg;
}

describe("deriveOutline", () => {
  it("treats each user message as one row in chronological order", () => {
    const msgs = [userMsg(1, "first", 1000), userMsg(2, "second", 2000)];
    const out = deriveOutline(msgs);
    expect(out).toHaveLength(2);
    expect(out[0].turn).toBe(1);
    expect(out[1].turn).toBe(2);
    expect(out[0].text).toBe("first");
  });

  it("counts edits between this user msg and the next", () => {
    const msgs = [
      userMsg(1, "do edits"),
      assistantWithEdits(2, ["a.go", "b.go"]),
      userMsg(3, "next"),
      assistantWithEdits(4, ["c.go"]),
    ];
    const out = deriveOutline(msgs);
    expect(out[0].edits).toBe(2);
    expect(out[1].edits).toBe(1);
  });

  // Hermes 的写文件工具用的是自己那套 wire 形状（`input.path`），与 claudecode 的
  // PascalCase / file_path 不同。read_file 同样是 input.path，但它是只读工具，
  // 不能计进「改动」；terminal 只有 command/workdir，连路径都没有。
  it("counts Hermes write_file and patch as edits but ignores read_file and terminal", () => {
    const msgs = [
      userMsg(1, "do hermes edits"),
      assistantWithBlocks(2, [
        {
          type: "tool_use",
          toolName: "write_file",
          toolInput: { path: "/tmp/a.txt", content: "OK\n" },
        },
        {
          type: "tool_use",
          toolName: "patch",
          toolInput: {
            path: "/tmp/a.txt",
            old_string: "OK",
            new_string: "DONE",
          },
        },
        {
          type: "tool_use",
          toolName: "read_file",
          toolInput: { path: "/tmp/a.txt" },
        },
        {
          type: "tool_use",
          toolName: "terminal",
          toolInput: { command: "ls -l", workdir: "/tmp" },
        },
      ]),
    ];

    expect(deriveOutline(msgs)[0].edits).toBe(2);
  });

  it("marks err=true if the following assistant has errorText", () => {
    const msgs = [userMsg(1, "trigger"), assistantWithEdits(2, [], true)];
    const out = deriveOutline(msgs);
    expect(out[0].err).toBe(true);
  });

  it("returns empty array for empty input", () => {
    expect(deriveOutline([])).toEqual([]);
  });

  it("renders @ mention XML in the message text as readable @label, not raw tags", () => {
    const msgs = [userMsg(1, 'ping <agent id="1">CEO 助手</agent> now')];
    const out = deriveOutline(msgs);
    expect(out[0].text).toBe("ping @CEO 助手 now");
  });
});
