import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { presetForKey } from "@agentre-hub/agentre-ui";

import { Tab } from "../tab";

describe("Tab 组件", () => {
  const baseProps = {
    title: "处理周一例会纪要",
    avatar: { letter: "C", color: "#3b82f6" },
    active: false,
    isPreview: false,
    isPinned: false,
    status: "idle" as const,
    projectColor: null as string | null,
    pillText: null as string | null,
    onActivate: vi.fn(),
    onClose: vi.fn(),
    onDoublePromote: vi.fn(),
  };

  it("渲染 title", () => {
    render(<Tab {...baseProps} />);
    expect(screen.getByText("处理周一例会纪要")).toBeInTheDocument();
  });

  it("填满外壳、自己不设最小 / 最大宽度（宽度由 Tab 条的外壳分配），长标题交给 CSS truncate", () => {
    render(<Tab {...baseProps} />);
    const tab = screen.getByRole("tab");
    expect(tab).toHaveClass("w-full");
    // 自己再设 min-width 会撑出外壳、压到右边那一格上（2026-11-17 截图里的叠压）。
    expect(tab.className).not.toMatch(/(^|\s)min-w-\[/);
    expect(tab.className).not.toMatch(/(^|\s)max-w-\[/);
    expect(screen.getByText("处理周一例会纪要")).toHaveClass("truncate");
  });

  it("分叉出来的对话在标题前有分叉图标，普通对话没有", () => {
    const { rerender } = render(<Tab {...baseProps} forked />);
    expect(
      screen.getByRole("img", { name: "Forked chat" }),
    ).toBeInTheDocument();
    rerender(<Tab {...baseProps} />);
    expect(screen.queryByRole("img", { name: "Forked chat" })).toBeNull();
  });

  it("active=true 时加 data-active=true", () => {
    render(<Tab {...baseProps} active />);
    expect(screen.getByRole("tab")).toHaveAttribute("data-active", "true");
  });

  it("status='running' 时头像右下角画脉冲运行点且保留 close X", () => {
    render(<Tab {...baseProps} status="running" />);
    expect(screen.getByTestId("tab-running-dot")).toBeInTheDocument();
    expect(screen.queryByTestId("tab-spinner")).toBeNull();
    expect(screen.getByLabelText("Close Tab")).toBeInTheDocument();
  });

  it("status='running' 时点 close X 触发 onClose(并 stopPropagation)", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    const onClose = vi.fn();
    render(
      <Tab
        {...baseProps}
        status="running"
        onActivate={onActivate}
        onClose={onClose}
      />,
    );
    await user.click(screen.getByLabelText("Close Tab"));
    expect(onClose).toHaveBeenCalled();
    expect(onActivate).not.toHaveBeenCalled();
  });

  it("鼠标中键点击 Tab 直接触发 onClose 且不激活", () => {
    const onActivate = vi.fn();
    const onClose = vi.fn();
    render(<Tab {...baseProps} onActivate={onActivate} onClose={onClose} />);
    const tab = screen.getByRole("tab");

    tab.dispatchEvent(new MouseEvent("auxclick", { bubbles: true, button: 1 }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onActivate).not.toHaveBeenCalled();

    // 右键 auxclick(button=2) 不误关
    tab.dispatchEvent(new MouseEvent("auxclick", { bubbles: true, button: 2 }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("pillText='审批' 渲染 pill", () => {
    render(<Tab {...baseProps} status="waiting" pillText="审批" />);
    expect(screen.getByText("审批")).toBeInTheDocument();
  });

  it("isPinned=true 显示 pin 图标 + 仍有 close X", () => {
    render(<Tab {...baseProps} isPinned />);
    expect(screen.getByTestId("tab-pin-icon")).toBeInTheDocument();
    expect(screen.getByLabelText("Close Tab")).toBeInTheDocument();
  });

  it("projectColor 设置 data-project-color", () => {
    render(<Tab {...baseProps} projectColor="#5b8def" />);
    expect(screen.getByRole("tab")).toHaveAttribute(
      "data-project-color",
      "#5b8def",
    );
  });

  it("kind='terminal' 显示终端图标(替代头像) + title 用传入的 title", () => {
    const { container } = render(
      <Tab {...baseProps} kind="terminal" title="终端 · MacMini" />,
    );
    expect(
      container.querySelector(".lucide-square-terminal"),
    ).toBeInTheDocument();
    expect(screen.getByText("终端 · MacMini")).toBeInTheDocument();
  });

  it("单击触发 onActivate", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    render(<Tab {...baseProps} onActivate={onActivate} />);
    await user.click(screen.getByRole("tab"));
    expect(onActivate).toHaveBeenCalled();
  });

  it("Cmd+Click 不触发 onActivate (由父级 TabStrip 处理 sidebar 点击, 本地此事件交给父级)", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    render(<Tab {...baseProps} onActivate={onActivate} />);
    await user.keyboard("{Meta>}");
    await user.click(screen.getByRole("tab"));
    await user.keyboard("{/Meta}");
    expect(onActivate).toHaveBeenCalled();
  });

  it("双击触发 onDoublePromote", async () => {
    const user = userEvent.setup();
    const onDoublePromote = vi.fn();
    render(<Tab {...baseProps} isPreview onDoublePromote={onDoublePromote} />);
    await user.dblClick(screen.getByRole("tab"));
    expect(onDoublePromote).toHaveBeenCalled();
  });

  it("点 close X 触发 onClose(并 stopPropagation)", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    const onClose = vi.fn();
    render(<Tab {...baseProps} onActivate={onActivate} onClose={onClose} />);
    await user.click(screen.getByLabelText("Close Tab"));
    expect(onClose).toHaveBeenCalled();
    expect(onActivate).not.toHaveBeenCalled();
  });
});

// ─── 2026-08-23 对话页外壳收口 · tab 条回归共享原语 ──────────────────────────

describe("Tab · 状态点与身份方块来自共享原语", () => {
  const baseProps = {
    title: "处理周一例会纪要",
    avatar: { letter: "C", color: "var(--agent-1)" },
    active: false,
    isPreview: false,
    isPinned: false,
    status: "idle" as const,
    projectColor: null as string | null,
    pillText: null as string | null,
    onActivate: vi.fn(),
    onClose: vi.fn(),
    onDoublePromote: vi.fn(),
  };

  it.each([
    ["waiting", "bg-status-waiting", "Needs you"],
    ["error", "bg-status-error", "Error"],
  ] as const)(
    "Given status=%s, When 渲染, Then 状态点的颜色来自共享 statusConfig 而不是 tab 私有那张表",
    (status, dotClass, name) => {
      render(<Tab {...baseProps} status={status} />);

      const dot = screen.getByTestId("tab-status-dot");
      expect(dot).toHaveClass(dotClass);
      // 共享 StatusDot 连可及名一起带来 —— 状态不再只靠颜色说；名字用界面语言（测试里是 en）。
      expect(dot).toHaveAccessibleName(name);
    },
  );

  it("Given status=running, When 渲染, Then 运行点画在头像右下角（带可及名），不再画行首状态点或尾部转圈", () => {
    render(<Tab {...baseProps} status="running" />);

    const runDot = screen.getByTestId("tab-running-dot");
    expect(runDot).toHaveClass("bg-status-running");
    expect(runDot).toHaveAccessibleName("Running");
    expect(runDot.parentElement).toBe(
      screen.getByTestId("tab-avatar").parentElement,
    );
    expect(screen.queryByTestId("tab-spinner")).toBeNull();
    expect(screen.queryByTestId("tab-status-dot")).toBeNull();
  });

  it("Given status=idle, When 渲染, Then 仍然不摆状态点（tab 条上闲置就是没记号）", () => {
    render(<Tab {...baseProps} status="idle" />);

    expect(screen.queryByTestId("tab-status-dot")).toBeNull();
  });

  it("Given 一个会话 tab, When 渲染, Then 身份方块是共享 AgentAvatar 的最小档而不是手搓的方块", () => {
    render(<Tab {...baseProps} />);

    const avatar = screen.getByTestId("tab-avatar");
    // xs 档的签名：size-3.5 + rounded-[3.5px]。
    expect(avatar).toHaveClass("size-3.5");
    expect(avatar).toHaveClass("rounded-[3.5px]");
    expect(avatar).toHaveTextContent("C");
  });

  describe("Given Agent 有完整身份, When tab 渲染, Then 身份方块按上传图片 ▸ 预设 ▸ 图标 ▸ 首字母显示", () => {
    const renderAvatar = (avatar: {
      letter: string;
      color: string;
      avatarIcon?: string;
      avatarDataUrl?: string;
    }) => {
      render(<Tab {...baseProps} avatar={avatar} />);
      return screen.getByTestId("tab-avatar");
    };

    it("上传图片：画的是图片", () => {
      const glyph = renderAvatar({
        letter: "C",
        color: "#3b82f6",
        avatarDataUrl: "data:image/png;base64,AAAA",
      });

      expect(glyph.querySelector("img")?.getAttribute("src")).toBe(
        "data:image/png;base64,AAAA",
      );
    });

    it("预设 key：画注册表里的预设图", () => {
      const glyph = renderAvatar({
        letter: "C",
        color: "#3b82f6",
        avatarIcon: "preset:agent-assistant",
      });

      expect(glyph.querySelector("img")?.getAttribute("src")).toBe(
        presetForKey("preset:agent-assistant")?.src,
      );
    });

    it("图标 key：画词表里的图标，而不是首字母", () => {
      const glyph = renderAvatar({
        letter: "C",
        color: "#3b82f6",
        avatarIcon: "hammer",
      });

      expect(glyph.querySelector("svg")).not.toBeNull();
      expect(glyph).not.toHaveTextContent("C");
    });

    it("什么都没有：照旧画首字母", () => {
      const glyph = renderAvatar({ letter: "C", color: "#3b82f6" });

      expect(glyph).toHaveTextContent("C");
    });
  });
});

// ─── Tab 的宽度分档 ─────────────────────────────────────────────────────────
// 外壳有下限（非活动 120px、活动 168px，见 tab-strip），放不下就横向滚动，所以 Tab 只剩
// 一档会随宽度变：窄于 140px（外壳是 @container）时理由胶囊让位给方块角标（下面那条）。
// 2026-11-17 不设下限时的 <88 / <56 / <96px 几档（尾部一格收起、spinner 顶替方块、只剩
// 居中方块、活动 tab 收标题）在下限之后到不了，已删。
// happy-dom 不算容器查询，这里守的是类名契约；真机效果见运行期验证。

describe("Tab · 尾部一格与宽度分档", () => {
  const baseProps = {
    title: "处理周一例会纪要",
    avatar: { letter: "C", color: "#3b82f6" },
    active: false,
    isPreview: false,
    isPinned: false,
    status: "idle" as const,
    projectColor: null as string | null,
    pillText: null as string | null,
    onActivate: vi.fn(),
    onClose: vi.fn(),
    onDoublePromote: vi.fn(),
  };
  const closeX = () => screen.getByLabelText("Close Tab");

  it("Given 非活动、闲置, When 静止, Then × 不出；悬停才出", () => {
    render(<Tab {...baseProps} />);

    expect(screen.getByRole("tab")).toHaveClass("group/tab");
    expect(closeX()).toHaveClass("hidden", "group-hover/tab:inline-flex");
  });

  it("Given 活动、闲置, When 渲染, Then × 始终在", () => {
    render(<Tab {...baseProps} active />);

    expect(closeX()).not.toHaveClass("hidden");
  });

  it("Given 非活动、running, When 渲染, Then 运行点常驻头像角标（悬停不消失）、标题提亮、× 仍仅悬停出现", () => {
    render(<Tab {...baseProps} status="running" />);

    const runDot = screen.getByTestId("tab-running-dot");
    expect(runDot).not.toHaveClass("hidden");
    expect(runDot).not.toHaveClass("group-hover/tab:hidden");
    expect(screen.getByText("处理周一例会纪要")).toHaveClass("text-foreground");
    expect(screen.getByText("处理周一例会纪要")).not.toHaveClass(
      "text-muted-foreground",
    );
    expect(closeX()).toHaveClass("hidden", "group-hover/tab:inline-flex");
  });

  it("Given 活动、running, When 渲染, Then 运行点在头像角标且 × 始终常驻（不再互相抢位）", () => {
    render(<Tab {...baseProps} active status="running" />);

    expect(screen.getByTestId("tab-running-dot")).toBeInTheDocument();
    expect(closeX()).toHaveClass("inline-flex");
    expect(closeX()).not.toHaveClass("hidden");
  });

  it("Given running, When 渲染, Then 身份方块照常显示（运行点挂在角上，不顶替方块）", () => {
    render(<Tab {...baseProps} status="running" />);

    expect(screen.queryByTestId("tab-avatar-spinner")).toBeNull();
    expect(screen.getByTestId("tab-avatar")).toBeVisible();
  });

  it.each([
    ["非活动、闲置", {}],
    ["非活动、running", { status: "running" as const }],
    ["活动、running", { active: true, status: "running" as const }],
    [
      "置顶、待批",
      {
        isPinned: true,
        status: "waiting" as const,
        pillText: "审批",
        reason: "needs_attention" as const,
      },
    ],
  ])(
    "Given %s, When 渲染, Then 不再挂 140px 以下的宽度分档（外壳的下限让它们到不了）",
    (_name, over) => {
      const { container } = render(<Tab {...baseProps} {...over} />);

      const classes = [container, ...container.querySelectorAll("*")]
        .map((el) => el.getAttribute("class") ?? "")
        .join(" ");
      const widths = [...classes.matchAll(/@(?:max|min)-\[(\d+)px\]/g)].map(
        (m) => m[1],
      );
      expect(widths.filter((w) => w !== "140")).toEqual([]);
    },
  );

  it("Given 待批胶囊, When 窄于 140px, Then 胶囊与行首状态点一起收起，改由方块角标说（标题多留几个字）", () => {
    render(
      <Tab
        {...baseProps}
        status="waiting"
        pillText="审批"
        reason="needs_attention"
      />,
    );

    expect(screen.getByText("审批")).toHaveClass("@max-[140px]:hidden");
    expect(screen.getByTestId("tab-status-dot")).toHaveClass(
      "@max-[140px]:hidden",
    );
    expect(screen.getByTestId("tab-attention-badge")).toHaveClass(
      "hidden",
      "@max-[140px]:inline-flex",
    );
  });
});

describe("Tab · 窄到放不下胶囊时，需要你的理由画在身份方块角上", () => {
  const baseProps = {
    title: "处理周一例会纪要",
    avatar: { letter: "C", color: "#3b82f6" },
    active: false,
    isPreview: false,
    isPinned: false,
    status: "idle" as const,
    projectColor: null as string | null,
    pillText: null as string | null,
    onActivate: vi.fn(),
    onClose: vi.fn(),
    onDoublePromote: vi.fn(),
  };
  const badge = () => screen.queryByTestId("tab-attention-badge");

  it("Given 待审批, When 渲染, Then 角标是带「!」的亮琥珀徽记，可及名就是胶囊那句话", () => {
    render(
      <Tab
        {...baseProps}
        status="waiting"
        pillText="Approval"
        reason="needs_attention"
      />,
    );

    const b = badge()!;
    expect(b).toHaveAttribute("data-badge", "approval");
    expect(b).toHaveClass("bg-status-waiting-badge");
    expect(b).toHaveTextContent("!");
    // 胶囊收起的那一档只剩它，读屏得能读到；够宽时它 display:none，不会读两遍。
    expect(b).toHaveAccessibleName("Approval");
  });

  it("Given 未读, When 渲染, Then 角标是不带字的实心点（小圆点用状态等待色，够深才看得清）", () => {
    render(<Tab {...baseProps} pillText="Unread" reason="unread" />);

    const b = badge()!;
    expect(b).toHaveAttribute("data-badge", "unread");
    expect(b).toHaveClass("bg-status-waiting");
    expect(b).toHaveTextContent("");
    expect(b).toHaveAccessibleName("Unread");
  });

  it("Given 出错, When 渲染, Then 角标是状态出错色的点", () => {
    render(
      <Tab {...baseProps} status="error" pillText="Error" reason="error" />,
    );

    const b = badge()!;
    expect(b).toHaveAttribute("data-badge", "error");
    expect(b).toHaveClass("bg-status-error");
  });

  it.each([
    ["后台子任务", "bg_running", "idle"],
    ["运行中（spinner 自己说明）", "running", "running"],
    ["没有理由", null, "idle"],
  ] as const)("Given %s, When 渲染, Then 不画角标", (_name, reason, status) => {
    render(<Tab {...baseProps} status={status} reason={reason} />);

    expect(badge()).toBeNull();
  });

  it("Given 非活动且需要你, When 渲染, Then 标题提一档（不读胶囊也能扫出来）", () => {
    render(<Tab {...baseProps} pillText="Unread" reason="unread" />);

    const title = screen.getByText("处理周一例会纪要");
    expect(title).toHaveClass("font-medium", "text-foreground");
    expect(title).not.toHaveClass("text-muted-foreground");
  });

  it("Given 出错胶囊, When 渲染, Then 胶囊使用出错红底红字而不是琥珀黄", () => {
    render(
      <Tab {...baseProps} status="error" pillText="Error" reason="error" />,
    );

    const pill = screen.getByText("Error");
    expect(pill).toHaveClass("bg-destructive-soft", "text-destructive-text");
    expect(pill).not.toHaveClass("bg-status-waiting-bg");
  });

  it("Given 主对话已结束、子代理还在跑, When 渲染, Then 与自己在跑画得一样：头像右下角脉冲绿点、标题提亮", () => {
    render(<Tab {...baseProps} reason="bg_running" />);

    expect(screen.getByTestId("tab-running-dot")).toHaveClass(
      "bg-status-running",
    );
    expect(screen.getByText("处理周一例会纪要")).toHaveClass("text-foreground");
  });
});
