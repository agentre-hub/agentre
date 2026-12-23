import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";

vi.mock("../../../../wailsjs/go/app/App", () => ({
  PeerListSessions: vi.fn(),
}));

import { PeerListSessions } from "../../../../wailsjs/go/app/App";
import { DESKTOP_SESSIONS_PAGE_SIZE } from "./desktop-device-row";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import type { server_svc } from "../../../../wailsjs/go/models";
import { DesktopDeviceRow } from "./desktop-device-row";

// conv 是这些用例里第 n 条对话的身份（uuid 字符串）——设备页列出的会话按它寻址。
const conv = (n: number) =>
  `0198f4c1-a000-7c0d-8b21-${String(n).padStart(12, "0")}`;

const mockList = PeerListSessions as unknown as ReturnType<typeof vi.fn>;

const runningDesktop = (
  over: Partial<server_svc.Device> = {},
): server_svc.Device => ({
  id: 2,
  name: "MacBook Pro",
  kind: "desktop",
  platform: "darwin",
  version: "v0.1.0",
  fingerprint: "sha256:desktop-b",
  status: 1,
  online: true,
  lastSeenAt: 1_700_000_000_000,
  isThisDevice: false,
  ...over,
});

beforeEach(() => {
  mockList.mockReset();
  useChatTabsStore.setState({ tabs: [], activeTabId: null });
});

describe("DesktopDeviceRow", () => {
  // 展开一台远端桌面端此前把它的**整张**会话表要回来：几千条对话就是几千份摘要过
  // Wails 桥，展开那一下等在解码上。按页要，其余的滚到底再续。
  it("given more sessions than fit one page, loads the next page on demand", async () => {
    mockList
      .mockResolvedValueOnce({
        sessions: [
          {
            conversationId: conv(1),
            title: "first page",
            lifecycleState: "idle",
          },
        ],
        cursor: "20",
        hasMore: true,
        total: 44,
      })
      .mockResolvedValueOnce({
        sessions: [
          {
            conversationId: conv(2),
            title: "second page",
            lifecycleState: "idle",
          },
        ],
        hasMore: false,
      });
    render(
      <MemoryRouter>
        <DesktopDeviceRow device={runningDesktop()} now={1_700_000_100_000} />
      </MemoryRouter>,
    );

    await userEvent.click(screen.getByRole("button", { name: /expand/i }));
    await waitFor(() => expect(screen.getByText("first page")).toBeTruthy());
    expect(screen.queryByText("second page")).toBeNull();

    await userEvent.click(screen.getByTestId("peer-sessions-load-more"));

    await waitFor(() => expect(screen.getByText("second page")).toBeTruthy());
    expect(mockList).toHaveBeenLastCalledWith({
      fingerprint: "sha256:desktop-b",
      cursor: "20",
      limit: DESKTOP_SESSIONS_PAGE_SIZE,
    });
    // 翻完了就不再摆入口。
    expect(screen.queryByTestId("peer-sessions-load-more")).toBeNull();
  });

  it("given a running desktop, expands into its session list and opens a Peer Tab on click", async () => {
    mockList.mockResolvedValue({
      sessions: [
        {
          conversationId: conv(7),
          title: "Ship the release",
          lifecycleState: "running",
          waitingForInput: true,
        },
        {
          conversationId: conv(8),
          title: "",
          lifecycleState: "idle",
          waitingForInput: false,
        },
      ],
    });
    render(
      <MemoryRouter>
        <DesktopDeviceRow device={runningDesktop()} now={1_700_000_100_000} />
      </MemoryRouter>,
    );

    await userEvent.click(screen.getByRole("button", { name: /expand/i }));
    await waitFor(() => {
      expect(screen.getByText("Ship the release")).toBeTruthy();
    });
    expect(mockList).toHaveBeenCalledWith({
      fingerprint: "sha256:desktop-b",
      cursor: "",
      limit: DESKTOP_SESSIONS_PAGE_SIZE,
    });

    await userEvent.click(screen.getByText("Ship the release"));
    const tabs = useChatTabsStore.getState().tabs;
    expect(tabs).toHaveLength(1);
    expect(tabs[0].meta).toMatchObject({
      kind: "peer",
      fingerprint: "sha256:desktop-b",
      conversationId: conv(7),
    });
  });

  it("given an idle session whose agents still work in the background, shows it as running", async () => {
    mockList.mockResolvedValue({
      sessions: [
        {
          conversationId: conv(9),
          title: "Agents at work",
          lifecycleState: "idle",
          backgroundWork: { agents: 1, commands: 0 },
        },
        {
          conversationId: conv(10),
          title: "Only a command",
          lifecycleState: "idle",
          backgroundWork: { agents: 0, commands: 1 },
        },
      ],
    });
    render(
      <MemoryRouter>
        <DesktopDeviceRow device={runningDesktop()} now={1_700_000_100_000} />
      </MemoryRouter>,
    );

    await userEvent.click(screen.getByRole("button", { name: /expand/i }));
    const working = await screen.findByRole("button", {
      name: /Agents at work/,
    });
    expect(working).toHaveTextContent("Running");
    expect(
      screen.getByRole("button", { name: /Only a command/ }),
    ).toHaveTextContent("Idle");
  });

  // 跑挂的那一轮在这张表上必须看得出来。`failed` 是 wire 上新开的一档
  // （见 remote/wire 的生命周期常量）：桌面端的 AgentStatus="error" 此前编码成
  // `interrupted`，那个值是自锁终态、消费方对它一律不 attach。改成 `failed` 之后，
  // 这里若不认它就会落进 default 分支被冒充成「Idle」——失败静默消失，正是这一轮
  // 要修的那件事本身。
  it("given a session whose last turn failed, shows a failed badge instead of Idle", async () => {
    mockList.mockResolvedValue({
      sessions: [
        {
          conversationId: conv(9),
          title: "Investigate timeout",
          lifecycleState: "failed",
          waitingForInput: false,
        },
      ],
    });
    render(
      <MemoryRouter>
        <DesktopDeviceRow device={runningDesktop()} now={1_700_000_100_000} />
      </MemoryRouter>,
    );

    await userEvent.click(screen.getByRole("button", { name: /expand/i }));
    await waitFor(() => {
      expect(screen.getByText("Investigate timeout")).toBeTruthy();
    });
    expect(screen.getByText("Failed")).toBeTruthy();
    expect(screen.queryByText("Idle")).toBeNull();
  });

  /**
   * 红只留给 `failed`。`interrupted` 说的是「这条会话此刻接不回实时流」，而 daemon
   * 每次启动都按 R10 把全部非终态会话整批标成它——那是重启后的**常态**，不是任何一
   * 次故障。判定住在共享包（`lifecycleToAgentStatus`），本行只是把它画出来；这条钉
   * 的是画法，控制台那边另有一条钉同一个判定。
   */
  it("given an interrupted session, names it but does not paint it as an error", async () => {
    mockList.mockResolvedValue({
      sessions: [
        {
          conversationId: conv(11),
          title: "Refactor the parser",
          lifecycleState: "interrupted",
          waitingForInput: false,
        },
      ],
    });
    render(
      <MemoryRouter>
        <DesktopDeviceRow device={runningDesktop()} now={1_700_000_100_000} />
      </MemoryRouter>,
    );

    await userEvent.click(screen.getByRole("button", { name: /expand/i }));
    const badge = await screen.findByText("Interrupted");
    // 状态说得出来（不冒充成「Idle」），但不带错误色。
    expect(badge.className).not.toContain("status-error");
  });

  // spec 2026-11-25「设备页」:离线的设备照样展开看它最后一次上报的情况,但那台电脑上的
  // Agentre 没开,就没有会话列表可取。
  it("given a desktop whose Agentre is not running, says so and expands to its last report without asking it for sessions", async () => {
    render(
      <MemoryRouter>
        <DesktopDeviceRow
          device={runningDesktop({ online: false })}
          now={1_700_000_100_000}
        />
      </MemoryRouter>,
    );
    expect(screen.getByText(/Agentre isn't running/)).toBeTruthy();

    await userEvent.click(screen.getByRole("button", { name: /expand/i }));

    expect(screen.getByTestId("device-facts-detail")).toBeTruthy();
    expect(screen.queryByTestId("desktop-session-list")).toBeNull();
    expect(mockList).not.toHaveBeenCalled();
  });

  it("single-desktop account: the self desktop row renders as this device (R22 one-device regression)", () => {
    render(
      <MemoryRouter>
        <DesktopDeviceRow
          device={runningDesktop({ isThisDevice: true, online: true })}
          now={1_700_000_100_000}
        />
      </MemoryRouter>,
    );
    expect(screen.getByText("This computer")).toBeTruthy();
    // 本机也可展开，看它上报的情况；本机的会话就在这个应用里，不再经 peer 列一遍。
    expect(screen.getByRole("button", { name: /expand/i })).toBeTruthy();
  });

  // 刚走完设备流登录的那一刻，服务端还没把这台机器登记成在线，而设备清单也不会
  // 自己再拉一次 —— 于是自己那一行会说「这台电脑上的 Agentre 没有运行」，可它正
  // 由这台桌面端渲染着。本机那一行不拿服务端的在线登记当判据。
  it("given this device not yet registered online by the server, still renders it as running", () => {
    render(
      <MemoryRouter>
        <DesktopDeviceRow
          device={runningDesktop({ isThisDevice: true, online: false })}
          now={1_700_000_100_000}
        />
      </MemoryRouter>,
    );
    expect(screen.queryByText(/Agentre isn't running/)).toBeNull();
    // 本机在跑，照常展得开。
    expect(screen.getByRole("button", { name: /expand/i })).toBeTruthy();
  });

  // 在线徽标来自服务端 30 秒 TTL 的中继在线登记，「上次在线」却取自一个中继保持
  // 着连接期间根本不刷新的库字段 —— 两者并排就成了「正在运行 · 1 小时前」这种自相
  // 矛盾的说法。在线时只说在线，不报时间。
  it("given a running desktop, does not pair Running with a stale last-seen time", () => {
    render(
      <MemoryRouter>
        <DesktopDeviceRow
          device={runningDesktop({ online: true })}
          now={1_700_003_700_000}
        />
      </MemoryRouter>,
    );
    expect(screen.queryByText(/Last online/)).toBeNull();
  });

  // 反过来，离线时「上次在线」是这一行仅有的时间线索，必须还在。
  it("given a desktop that is not running, still says when it was last seen", () => {
    render(
      <MemoryRouter>
        <DesktopDeviceRow
          device={runningDesktop({ online: false })}
          now={1_700_003_700_000}
        />
      </MemoryRouter>,
    );
    expect(screen.getByText(/Last online/)).toBeTruthy();
  });
});
