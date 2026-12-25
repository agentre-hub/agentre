import "@testing-library/jest-dom/vitest";

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

const sonnerMocks = vi.hoisted(() => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));
vi.mock("sonner", () => sonnerMocks);

import { LostChangeRow } from "../lost-change-row";
import type { LostChangeView } from "../use-sync-status";

const NOW = 1_700_000_000_000;

function overwrittenRow(originDevice: string): LostChangeView {
  return {
    id: 1,
    entityType: "department",
    entitySyncID: "sync-dept-1",
    reason: "overwritten",
    payloadJSON: JSON.stringify({ name: "工程" }),
    originDevice: originDevice,
    baseVersion: 3,
    occurredAt: NOW - 60_000,
  };
}

function renderRow(row: LostChangeView) {
  return render(
    <LostChangeRow
      row={row}
      expanded={false}
      onToggleExpand={() => {}}
      onRestore={() =>
        Promise.resolve({ Restored: false, TargetDeleted: true })
      }
      onRecreate={() => Promise.resolve()}
      onDiscard={() => Promise.resolve()}
      now={NOW}
    />,
  );
}

/**
 * 覆盖方是**服务端**时的呈现(规格 2026-08-18「server 端的组织管理面」)。
 *
 * server 的组织管理面让浏览器直接建 / 改 / 删组织架构,后端把这样的覆盖方记成
 * 哨兵 `server`;界面不能把它原样说成一台名叫「server」的设备。
 */
describe("LostChangeRow 的覆盖来源", () => {
  it("把来源 server 说成「服务端(浏览器)」", () => {
    renderRow(overwrittenRow("server"));

    expect(
      screen.getByText(/from "the server \(browser\)"/),
    ).toBeInTheDocument();
    expect(screen.queryByText(/from "server"/)).not.toBeInTheDocument();
  });

  it("真的来自某台设备时照旧显示那台设备", () => {
    renderRow(overwrittenRow("Work Mac mini"));

    expect(screen.getByText(/from "Work Mac mini"/)).toBeInTheDocument();
  });

  // 「已被删除」那一支复用同一个来源格:恢复被拒之后的说明里同样要说成服务端。
  it("恢复被拒后的说明里同样译成「服务端(浏览器)」", async () => {
    const user = userEvent.setup();
    render(
      <LostChangeRow
        row={overwrittenRow("server")}
        expanded
        onToggleExpand={() => {}}
        onRestore={() =>
          Promise.resolve({ Restored: false, TargetDeleted: true })
        }
        onRecreate={() => Promise.resolve()}
        onDiscard={() => Promise.resolve()}
        now={NOW}
      />,
    );

    await user.click(screen.getByRole("button", { name: /restore/i }));

    expect(
      await screen.findByText(/deleted on "the server \(browser\)"/),
    ).toBeInTheDocument();
  });
});

// S5：同步写失败说中文事实 + 对应出口，不把 String(e) 当正文。
describe("LostChangeRow 失败的呈现", () => {
  function renderFailing(onRestore: () => Promise<never>) {
    sonnerMocks.toast.error.mockClear();
    render(
      <LostChangeRow
        row={overwrittenRow("Work Mac mini")}
        expanded
        onToggleExpand={() => {}}
        onRestore={onRestore}
        onRecreate={() => Promise.resolve()}
        onDiscard={() => Promise.resolve()}
        now={NOW}
      />,
    );
    return userEvent.setup();
  }

  it("连不上同步服务时说连不上，并给「重试」把同一次恢复再跑一遍", async () => {
    const onRestore = vi
      .fn()
      .mockRejectedValue("agentre-code:20301 Server unreachable");
    const user = renderFailing(onRestore);

    await user.click(screen.getByRole("button", { name: /restore/i }));

    await waitFor(() => expect(sonnerMocks.toast.error).toHaveBeenCalled());
    const [title, options] = sonnerMocks.toast.error.mock.calls[0];
    expect(title).toBe("Restore failed");
    const { container } = render(<>{options.description}</>);
    expect(container).toHaveTextContent(
      "Can't reach the sync server. Try again once the network is back.",
    );
    expect(options.action.label).toBe("Retry");
    options.action.onClick();
    await waitFor(() => expect(onRestore).toHaveBeenCalledTimes(2));
  });

  // 规格 S5「unknown：中文标题 + 折叠详情」：原话不当正文，但也不丢 —— 进默认折叠的详情。
  it("没有码的失败不把原话当正文，原话进默认折叠的详情", async () => {
    const user = renderFailing(
      vi.fn().mockRejectedValue(new Error("rpc error: code = Unavailable")),
    );

    await user.click(screen.getByRole("button", { name: /restore/i }));

    await waitFor(() => expect(sonnerMocks.toast.error).toHaveBeenCalled());
    const [, options] = sonnerMocks.toast.error.mock.calls[0];
    const { container } = render(<>{options.description}</>);
    const body = container.querySelector("p");
    expect(body).toHaveTextContent(
      "That didn't go through. You can try again.",
    );
    expect(body).not.toHaveTextContent("rpc error");
    const details = container.querySelector("details");
    expect(details).not.toBeNull();
    expect(details).not.toHaveAttribute("open");
    expect(details).toHaveTextContent("rpc error: code = Unavailable");
  });
});

/** 记忆被另一台设备覆盖:列表里要说出种类名与那一条的摘要,而不是裸的 "memory"。 */
describe("LostChangeRow 的记忆条目", () => {
  it("显示种类名「Memory」和条目摘要", () => {
    renderRow({
      ...overwrittenRow("Work Mac mini"),
      entityType: "memory",
      entitySyncID: "sync-mem-1",
      payloadJSON: JSON.stringify({
        owner_kind: "global",
        summary: "Prefers pnpm over npm",
        detail: "",
      }),
    });

    expect(
      screen.getByText(/Memory · Prefers pnpm over npm/),
    ).toBeInTheDocument();
    expect(screen.queryByText(/^memory/)).not.toBeInTheDocument();
  });

  it("载荷里没有摘要时只显示种类名", () => {
    renderRow({
      ...overwrittenRow("Work Mac mini"),
      entityType: "memory",
      payloadJSON: "{}",
    });

    expect(screen.getByText("Memory")).toBeInTheDocument();
  });
});

describe("LostChangeRow 的对象类型", () => {
  it.each([
    ["engine_profile", "Engine profile"],
    ["device_pref", "Device preference"],
    ["device_cli_path", "CLI path"],
    ["session_issue_link", "Linked task"],
    ["session_dispatch", "Dispatch record"],
  ])("同步对象 %s 显示成「%s」，而不是原始类型串", (entityType, label) => {
    renderRow({ ...overwrittenRow("server"), entityType });
    expect(screen.getByText(label, { exact: false })).toBeInTheDocument();
    expect(screen.queryByText(entityType, { exact: false })).toBeNull();
  });
});

describe("LostChangeRow 的对象名", () => {
  it("把被账号里同标识的另一个插件换掉的那一份说成插件", () => {
    renderRow({
      ...overwrittenRow(""),
      entityType: "plugin",
      payloadJSON: JSON.stringify({ name: "Quill" }),
    });

    expect(screen.getByText("Plugin · Quill")).toBeInTheDocument();
  });

  it("没能同步的单价说得出是哪个模型或系列的单价，不露出内部的类型名", () => {
    renderRow({
      ...overwrittenRow("Work Mac mini"),
      entityType: "model_price",
      payloadJSON: JSON.stringify({ provider_key: "relay", name: "claude-*" }),
    });
    expect(screen.getByText("Model price · claude-*")).toBeInTheDocument();
    expect(screen.queryByText(/model_price/)).not.toBeInTheDocument();
  });
});
