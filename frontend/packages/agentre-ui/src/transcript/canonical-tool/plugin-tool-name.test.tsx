import { act, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ActivityRow } from "../activity-block/row";
import type { TranscriptBlock } from "../dto";
import type { PluginNameSource, TranscriptPorts } from "../ports";
import { TranscriptPortsProvider } from "../ports-context";
import { RawToolCard } from "./raw/card";

const TOOL = "plugin-e2e-mcp-plugin__write_note";
const toolBlock = {
  type: "tool_use",
  toolUseId: "t1",
  toolName: TOOL,
  toolInput: { note: "x" },
} as unknown as TranscriptBlock;

function nameSource() {
  let names: ReadonlyMap<string, string> = new Map();
  const listeners = new Set<() => void>();
  const source: PluginNameSource = {
    getSnapshot: () => names,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
  return {
    source,
    load: (next: ReadonlyMap<string, string>) => {
      names = next;
      listeners.forEach((listener) => listener());
    },
  };
}

describe("插件工具在转录里的名字", () => {
  it.each([
    [
      "activity row",
      <ActivityRow
        step={{ type: "tool", toolBlock, uiStateKey: "k" }}
        key="row"
      />,
    ],
    ["tool card", <RawToolCard toolBlock={toolBlock} key="card" />],
  ])(
    "Given a plugin tool in the %s, When the host's plugin names arrive, Then the row shows plugin name + tool name and never the internal name",
    (_label, node) => {
      const { source, load } = nameSource();
      render(
        <TranscriptPortsProvider
          ports={
            {
              answerToolPermission: vi.fn(),
              pluginNames: source,
            } as unknown as TranscriptPorts
          }
        >
          {node}
        </TranscriptPortsProvider>,
      );
      expect(
        screen.getByText("e2e-mcp-plugin · write_note"),
      ).toBeInTheDocument();

      act(() => load(new Map([["e2e-mcp-plugin", "E2E Secret MCP"]])));
      expect(
        screen.getByText("E2E Secret MCP · write_note"),
      ).toBeInTheDocument();
      expect(document.body.innerHTML).not.toContain(TOOL);
    },
  );
});
