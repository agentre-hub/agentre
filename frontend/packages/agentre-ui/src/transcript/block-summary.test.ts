import { describe, expect, it } from "vitest";

import type { TranscriptBlock } from "./dto";
import {
  summarizeTranscriptBlock,
  summarizeTranscriptBlocks,
} from "./block-summary";

describe("summarizeTranscriptBlock", () => {
  it("summarizes a plugin_page block as readable text without raw HTML", () => {
    const block: TranscriptBlock = {
      type: "plugin_page",
      pluginPage: {
        pluginSyncId: "plg-linear",
        pluginName: "Linear",
        tool: "list_issues",
        callId: "c1",
        html: "<script>alert(1)</script><div>Sprint 24</div>",
        resultJson: {
          content: [{ type: "text", text: "2 issues open" }],
        },
      },
    };

    const text = summarizeTranscriptBlock(block);
    expect(text).toContain("Linear");
    expect(text).toContain("list_issues");
    expect(text).toContain("2 issues open");
    expect(text).not.toContain("<script>");
  });

  it("summarizes a plugin_notice block as text", () => {
    const block: TranscriptBlock = {
      type: "plugin_notice",
      pluginNotice: {
        pluginSyncId: "plg-gh",
        pluginName: "GitHub",
        state: "needs_login",
        reason: "OAuth expired",
      },
    };

    const text = summarizeTranscriptBlock(block);
    expect(text).toContain("GitHub");
    expect(text).toContain("needs_login");
  });

  it("summarizes a plugin tool_approval block with plugin name, tool, decision and answeredBy", () => {
    const block: TranscriptBlock = {
      type: "tool_approval",
      toolApproval: {
        toolKey: "plugin",
        requestId: "r1",
        toolName: "create_issue",
        status: "approved",
        pluginName: "GitHub",
        decision: "always",
        answeredBy: "Alice · Telegram",
        result: "Created #128",
      },
    };

    const text = summarizeTranscriptBlock(block);
    expect(text).toContain("GitHub");
    expect(text).toContain("create_issue");
    expect(text).toContain("always");
    expect(text).toContain("Alice · Telegram");
  });

  it("combines multiple blocks for search/export while skipping nested subagent children", () => {
    const blocks: TranscriptBlock[] = [
      { type: "text", text: "Here are the issues:" },
      {
        type: "tool_use",
        toolUseId: "t1",
        parentToolUseId: "parent-1",
        toolName: "Read",
      },
      {
        type: "plugin_page",
        pluginPage: {
          pluginSyncId: "plg-linear",
          pluginName: "Linear",
          tool: "list_issues",
          callId: "c1",
          html: "<div>board</div>",
          resultJson: "LIN-1, LIN-2",
        },
      },
    ];

    const summary = summarizeTranscriptBlocks(blocks);
    expect(summary).toContain("Here are the issues:");
    expect(summary).toContain("LIN-1, LIN-2");
  });

  it("Given text a plugin would take over, When it is summarized for search and export, Then the source is kept as written", () => {
    const text = `先看概览：\n\n<quiz title="存储换算">\n每月读取\n</quiz>\n\n以上是测算。`;

    expect(summarizeTranscriptBlock({ type: "text", text })).toBe(text);
  });
});
