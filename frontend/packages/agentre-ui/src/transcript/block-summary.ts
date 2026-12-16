import { mayHaveInlineCards } from "simple-intelligent-ui";

import { cardReplyPlainText } from "../cards/parse";
import type { TranscriptBlock } from "./dto";

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/**
 * 从插件工具的 `resultJson` 里抽取可读文字（搜索、复制、导出与超限降级共用）：
 * 优先取 MCP `content` 里的文本项，其余原样序列化，从不包含 HTML 源码。
 */
export function extractPluginResultText(resultJson: unknown): string {
  if (resultJson == null) return "";

  let parsed: unknown = resultJson;
  if (typeof resultJson === "string") {
    const trimmed = resultJson.trim();
    if (!trimmed) return "";
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return trimmed;
    }
  }

  if (typeof parsed === "string") return parsed.trim();
  if (typeof parsed === "number" || typeof parsed === "boolean") {
    return String(parsed);
  }

  if (isRecord(parsed)) {
    if (Array.isArray(parsed.content)) {
      const texts: string[] = [];
      for (const item of parsed.content) {
        if (
          isRecord(item) &&
          item.type === "text" &&
          typeof item.text === "string" &&
          item.text.trim()
        ) {
          texts.push(item.text.trim());
        }
      }
      if (texts.length > 0) return texts.join("\n");
    }
    if (parsed.structuredContent !== undefined) {
      try {
        return JSON.stringify(parsed.structuredContent);
      } catch {
        return "";
      }
    }
  }

  try {
    return JSON.stringify(parsed);
  } catch {
    return "";
  }
}

/** 把单条转录块转成纯文本摘要，供搜索索引、消息复制与文本导出使用。 */
export function summarizeTranscriptBlock(block: TranscriptBlock): string {
  switch (block.type) {
    case "text": {
      const text = block.text ?? "";
      return mayHaveInlineCards(text) ? cardReplyPlainText(text) : text;
    }

    case "plugin_page": {
      const page = block.pluginPage;
      if (!page) return "";
      const header = [page.pluginName, page.tool].filter(Boolean).join(" · ");
      const resultText = extractPluginResultText(page.resultJson);
      if (header && resultText) return `[${header}] ${resultText}`;
      return header ? `[${header}]` : resultText;
    }

    case "plugin_notice": {
      const notice = block.pluginNotice;
      if (!notice) return "";
      const head = [notice.pluginName, notice.state]
        .filter(Boolean)
        .join(" · ");
      return notice.reason ? `${head}: ${notice.reason}` : head;
    }

    case "tool_approval": {
      const approval = block.toolApproval;
      if (!approval) return "";
      const parts = [
        [approval.pluginName, approval.toolName].filter(Boolean).join(" · "),
        approval.decision || approval.status,
        approval.answeredBy,
        approval.result,
      ].filter(Boolean);
      return parts.join(" — ");
    }

    case "plan":
      return block.canonical?.planUpdate?.text ?? block.text ?? "";

    case "notice":
      return block.text ?? "";

    default:
      return "";
  }
}

/** 汇总一组转录块的可读文本（跳过子代理内层块）。 */
export function summarizeTranscriptBlocks(
  blocks: readonly TranscriptBlock[],
): string {
  return blocks
    .filter((block) => !block.parentToolUseId)
    .map((block) => summarizeTranscriptBlock(block).trim())
    .filter(Boolean)
    .join("\n\n");
}
