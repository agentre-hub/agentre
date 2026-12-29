import * as React from "react";
import {
  ExternalLink,
  Filter,
  Monitor,
  Pencil,
  Square,
  Trash2,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { MatchHighlight } from "../board/match-highlight";
import { splitMatch } from "../board/scope-tree";
import { statusConfig } from "../transcript/agent-status";
import type { AgentStatus } from "../transcript/agent-status";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "../ui/context-menu";
import { AgentAvatar } from "../ui/agent-avatar";
import type { AgentAvatarProps } from "../ui/agent-avatar";
import { StatusDot } from "../ui/status-dot";
import { StatusMark } from "../ui/status-mark";
import { useTouch } from "../ui/touch";
import { SessionForkMark } from "./session-fork-mark";
import type { SessionTrailingMark } from "./types";

/**
 * 宿主的路由链接渲染器收到的一组 props。包负责**长什么样**（className / 内容 /
 * aria），宿主只负责**用什么元素跳**（react-router 的 `<Link to>`、Next 的
 * `<Link href>`、或者什么都不给用原生 `<a>`）。
 */
type SessionRowLinkProps = {
  /**
   * 这一行的**原始字符串身份**（`SessionRowModel.id`）。宿主用它算自己的导航目标
   * （server 的 `device:3/session:42` 复合键就是这个形状）；包不认识它的语义，
   * 只把它原样落到 `data-session-id` 供宿主按行定位（滚入视图），原生 `<a>` 同样带上。
   */
  sessionId: string;
  href: string;
  className: string;
  children: React.ReactNode;
  "data-session-id"?: string;
  "data-revealed"?: "true";
  "aria-current"?: "true";
  "aria-hidden"?: React.AriaAttributes["aria-hidden"];
  "aria-disabled"?: "true";
  tabIndex?: number;
  onClick?: React.MouseEventHandler<HTMLElement>;
};

type SessionRowLinkRenderer = (props: SessionRowLinkProps) => React.ReactNode;

type SessionRowProps = Omit<React.ComponentProps<"button">, "onClick"> & {
  /**
   * 这一行的原始字符串身份。桌面端从数字主键投影成字符串，server 直接用复合键。
   * 有 `href` 时它会随 `renderLink` 交给宿主，让宿主编得出自己的路由地址。
   */
  sessionId?: string;
  selected?: boolean;
  /** 定位到该行时的瞬时高亮，与项目组头的 data-revealed 一致，不移动焦点。 */
  revealed?: boolean;
  status: AgentStatus;
  title: string;
  /** 从别的对话分出来的：标题前画分叉图标。 */
  forked?: boolean;
  /**
   * 行尾的短标签，按状态着色。不给就**不渲染** —— 给一个空串会留下一个占位的空
   * span，让行尾的间距凭空多一段。
   */
  trailingLabel?: string;
  /** 行尾状态图标（运行中 / 出错），桌面行用；手机行的状态图标由 `status` 画。 */
  trailingMark?: SessionTrailingMark;
  onClick?: React.MouseEventHandler<HTMLElement>;
  /**
   * 行首插槽，紧跟在状态点之后。索引按一维分组时用它放**另一维**：按项目分组时是
   * agent 头像，按 Agent 分组时是项目色文件夹字形（宿主决定放什么，包只留位置）。
   *
   * 不传就**不占位** —— 给一个空槽会让不需要它的那些档凭空多一段左边距。
   */
  leading?: React.ReactNode;
  /**
   * 第二行小字。给了行就变成两行：第一行状态 + 标题 + 尾标，第二行是它。
   *
   * 两端都要：桌面索引的「按时间」档没有组头，两维只能落在行里；agentre-server 的
   * 会话行第二行是「设备 · 后端」。内容由宿主拼，包不认识它的语义。
   *
   * 收 `ReactNode` 而不是 `string`：桌面端那一行是 `〔头像〕agent · 〔文件夹〕项目`，
   * 两维各自带着和其它档同一个字形。只收字符串宿主就只能退回纯文字。
   */
  secondaryLabel?: React.ReactNode;
  /**
   * 标题**之上**的一行（排版里的 overline / kicker）。
   *
   * 与 `leading` 的分别是「另起一行 vs 行内」，不是风格偏好：`leading` 挤在状态点
   * 和标题之间，内容一长就把标题压没。agentre-server 的移动端行把 Agent 名放在
   * 这里正是这个原因（设计稿 48b / 屏 20）；桌面端按 Agent 分组，名字在组头上，
   * 不用这一槽。
   */
  overline?: React.ReactNode;
  /**
   * 行尾插槽，在 `trailingLabel` 之后、**仍在链接/按钮之内**。
   *
   * 与 `trailingLabel` 的分工是「字符串 vs 元素」：桌面端行尾只有一个按状态着色的
   * 短标签，agentre-server 要的是 `<time dateTime>`（保住语义标签与 hover 完整时刻）
   * 加一枚移动端状态徽标。放在链接内 = 点它和点行其余部分一样跳转。
   */
  trailing?: React.ReactNode;
  /**
   * 行尾的**可交互**元素，渲染在链接/按钮**之外**。
   *
   * 这一条和 `trailing` 分成两个槽的原因是硬的：`<button>` 不能嵌在 `<a>` 里 ——
   * HTML 不允许，浏览器对嵌套可交互元素的行为也说不清。agentre-server 的关注开关
   * 因此必须是链接的兄弟节点（它自己的 SessionList 本来就是这么排的）。
   *
   * 不传时行的 DOM 一层不多 —— 桌面端的行由 SessionGroup 直接排列，凭空多一层
   * flex 容器会改掉它的间距。
   */
  rowActions?: React.ReactNode;
  /**
   * 行的目标地址。给了就渲染成链接而不是按钮。
   *
   * 桌面端不给：点一行是「开一个标签页」，没有地址可言。浏览器宿主必须给 ——
   * 否则中键 / ⌘ 点击 / 右键「复制链接地址」会**静默**失效（点得动，只是少了
   * 三件事，不报任何错）。
   */
  href?: string;
  /** 见 `SessionRowLinkRenderer`。只在 `href` 存在时起作用；不给就用原生 `<a>`。 */
  renderLink?: SessionRowLinkRenderer;
  // 会话行右键菜单（可选）：任一 handler 存在即在行上渲染 ContextMenu；
  // 不传时保持纯按钮 —— 项目页（SessionGroup 不传这些 props）沿用旧行为。
  onOpenInNewTab?: () => void;
  onRenameSession?: () => void;
  onDeleteSession?: () => void;
  /**
   * 手机档（不传 = 今天的桌面密度）：44px Agent 头像、两行（标题 + 时间 / 第二行 +
   * 状态牌或未读点）、行高不低于 64px、按压态。时间取 `trailingLabel`，第二行取
   * `secondaryLabel`（「Agent · 项目路径」由宿主拼）。
   */
  variant?: "phone";
  /** 手机档的头像身份；尺寸由行定（44px），不接受 `size`。 */
  agent?: Omit<AgentAvatarProps, "size">;
  /** 手机档：没有状态牌（空闲）时，未读画成一枚点。判据由宿主按包里那一处未读判断给。 */
  unread?: boolean;
  /** 手机档：标题里命中的这段关键词高亮（大小写不敏感）。 */
  highlight?: string;
  /** 行菜单追加项；各自回调存在时才出现。 */
  onStopTurn?: () => void;
  onFilterAgent?: () => void;
  onFilterMachine?: () => void;
  /**
   * 触屏档：长按菜单锚定到本行（贴行下方右对齐，放不下翻上方，行完整露出），菜单行
   * 44px / 15px。不传则跟随最近的 `TouchProvider`，再不然与桌面一致。菜单由行自己
   * 渲染，宿主传不进 `anchorRef`，所以锚点由行自己登记。
   */
  touch?: boolean;
  /**
   * 行菜单（长按 / 右键）打开与关闭时回调，无论怎么关的（选项、点外面、Esc、宿主
   * 经 `menuOpen` 关）。宿主据此登记「系统返回先关浮层」的历史记号。
   */
  onMenuOpenChange?: (open: boolean) => void;
  /**
   * 宿主**只能关**菜单：Radix ContextMenu 没有受控的 `open`，菜单只能由用户手势打开。
   * 菜单开着时收到 `menuOpen={false}`（先前是 `true` 或未传都算）就关掉它，并回调
   * `onMenuOpenChange(false)`；`true` / 不传不会打开任何东西。典型接法：
   * `menuOpen={open}` + `onMenuOpenChange={setOpen}`，返回键里 `setOpen(false)`。
   */
  menuOpen?: boolean;
};

function SessionRow({
  "aria-hidden": ariaHidden,
  className,
  disabled,
  sessionId,
  selected = false,
  revealed = false,
  status,
  title,
  forked = false,
  trailingLabel,
  trailingMark,
  href,
  renderLink,
  leading,
  overline,
  secondaryLabel,
  trailing,
  rowActions,
  onClick,
  onOpenInNewTab,
  onRenameSession,
  onDeleteSession,
  variant,
  agent,
  unread = false,
  highlight,
  onStopTurn,
  onFilterAgent,
  onFilterMachine,
  touch: touchProp,
  onMenuOpenChange,
  menuOpen,
  ...props
}: SessionRowProps) {
  const { t } = useUiTranslation();
  const touch = useTouch(touchProp);
  // 菜单锚点：Trigger 的 ref 会落到行元素上（按钮、原生 <a>、宿主 renderLink 的元素）。
  const rowRef = React.useRef<HTMLElement>(null);
  // Radix 不让外部控制 open，镜像一份内部状态，宿主要求关时才知道有没有东西可关。
  const menuIsOpenRef = React.useRef(false);
  const handleMenuOpenChange = (open: boolean) => {
    menuIsOpenRef.current = open;
    onMenuOpenChange?.(open);
  };
  React.useEffect(() => {
    if (menuOpen !== false || !menuIsOpenRef.current) return;
    // 菜单层只听 document 上的 Esc（DismissableLayer），模拟一下即走它自己的关闭路径
    // （焦点归还、onOpenChange(false)），行 DOM 不重建。
    document.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
    );
  }, [menuOpen]);
  const config = statusConfig[status];
  const hiddenFromAccessibility = ariaHidden === true || ariaHidden === "true";
  const hasContextMenu = Boolean(
    onOpenInNewTab ||
    onRenameSession ||
    onDeleteSession ||
    onStopTurn ||
    onFilterAgent ||
    onFilterMachine,
  );
  const phone = variant === "phone";

  // 两行行的状态点与尾标跟**第一行**对齐，而不是跟两行整块居中 —— 居中会把点压到
  // 两行的缝里，读起来像它属于第二行。单行行照旧居中。
  const twoLine = Boolean(secondaryLabel);

  const rowClassName = cn(
    "flex cursor-pointer gap-2 rounded-md px-2 py-1.5 text-left text-xs outline-none transition-colors focus-visible:focus-outline-inset",
    phone
      ? "min-h-16 items-center gap-3 py-2.5 active:bg-field-fill-hover"
      : twoLine
        ? "items-start"
        : "items-center",
    // 有行尾操作时行成为 flex 子项，宽度交给容器；否则照旧独占一行。手机行的操作叠在
    // 第二行右端，行仍占满整宽。
    rowActions && !phone ? "min-w-0 flex-1" : "w-full",
    // hover 只发给**未选中**的行。同时挂两个类时 `hover:` 那个在编译产物里排在后面
    // 且多一个伪类，级联上必胜 —— 鼠标一停，选中底色就整块被顶掉。已经落在的那一行
    // 不需要再用底色告诉你「可以点」，所以是不发，而不是调色去压它。
    !selected && "hover:bg-field-fill-hover",
    // 选中面是外框上的「抬起」一档（--raised）；hover 是字段填充的悬停档，离外框比
    // raised 近、又与 raised 分得开（见 chrome-row-hover.test.tsx）。不复用
    // --primary-soft（品牌信息面，落在外框上几乎看不出）。竖条撤掉后满足 WCAG 1.4.1
    // 的非色相线索由标题字重与 aria-current 承担。
    selected && "bg-raised text-primary-text",
    // 定位后的瞬时高亮：用淡品牌色底，盖过选中行的 bg-raised，两种行都能认出来；
    // 会话索引不画描边（见桌面端 borderless-shell 守卫）。
    revealed && "bg-primary/15",
    className,
  );

  // 在标题这一格里跟着文字走，标题照旧自己截断。
  const forkMark = forked ? (
    <SessionForkMark className="mr-1 align-[-0.125em]" />
  ) : null;

  const titleColumn = (
    <span
      className={cn(
        "min-w-0 flex-1",
        selected ? "font-medium text-primary-text" : "text-foreground",
      )}
    >
      {overline}
      <span className="block truncate">
        {forkMark}
        {title}
      </span>
      {secondaryLabel ? (
        <span className="mt-0.5 block truncate text-2xs text-muted-foreground">
          {secondaryLabel}
        </span>
      ) : null}
    </span>
  );

  const statusBadgeText =
    status === "waiting" ? t("sessionRow.status.waiting") : null;
  const phoneTitle = (
    <span className="block truncate text-sm">
      {forkMark}
      {highlight ? (
        <MatchHighlight segments={splitMatch(title, highlight)} />
      ) : (
        title
      )}
    </span>
  );

  const phoneContent = (
    <>
      {agent ? (
        <AgentAvatar {...agent} size="md" className="size-11 rounded-xl" />
      ) : null}
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="flex items-baseline gap-2">
          <span
            className={cn(
              "min-w-0 flex-1",
              selected ? "font-medium text-primary-text" : "text-foreground",
            )}
          >
            {phoneTitle}
          </span>
          {trailingLabel === undefined ? null : (
            <span className="shrink-0 text-2xs text-muted-foreground">
              {trailingLabel}
            </span>
          )}
        </span>
        <span className={cn("flex items-center gap-2", rowActions && "pr-16")}>
          <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
            {secondaryLabel}
          </span>
          {statusBadgeText ? (
            <span
              className={cn(
                "shrink-0 rounded-full px-2 py-0.5 text-2xs font-medium",
                config.pillClassName,
              )}
            >
              {statusBadgeText}
            </span>
          ) : status === "running" || status === "error" ? (
            <StatusMark state={status} className="shrink-0" />
          ) : unread ? (
            <span
              role="img"
              aria-label={t("attention.unread")}
              className="size-2 shrink-0 rounded-full bg-status-waiting"
            />
          ) : null}
        </span>
      </span>
      {trailing}
    </>
  );

  const content = phone ? (
    phoneContent
  ) : (
    <>
      <StatusDot
        status={status}
        size="xs"
        // 点高 6px、第一行的行盒 16px：(16 - 6) / 2 = 5。
        className={twoLine ? "mt-[5px]" : undefined}
        {...(hiddenFromAccessibility
          ? { "aria-hidden": true, "aria-label": undefined }
          : {})}
      />
      {leading}
      {titleColumn}
      {trailingMark === undefined ? null : <StatusMark state={trailingMark} />}
      {trailingLabel === undefined ? null : (
        <span
          className={cn(
            "shrink-0 font-mono text-2xs",
            selected ? "text-primary-text" : config.textClassName,
          )}
        >
          {trailingLabel}
        </span>
      )}
      {trailing}
    </>
  );

  let row: React.ReactNode;
  if (href === undefined) {
    row = (
      <button
        type="button"
        data-session-id={sessionId || undefined}
        data-revealed={revealed ? "true" : undefined}
        aria-hidden={ariaHidden}
        disabled={disabled}
        aria-current={selected ? "true" : undefined}
        className={rowClassName}
        onClick={onClick}
        {...props}
      >
        {content}
      </button>
    );
  } else {
    // 链接没有 `disabled` 可倚靠：折叠分组里的行必须靠 aria-disabled + tabIndex=-1
    // 退出可达性与 Tab 序，否则一条看不见的行照样能被键盘走到、被回车激活。
    const linkProps: SessionRowLinkProps = {
      sessionId: sessionId ?? "",
      href,
      className: rowClassName,
      children: content,
      "data-session-id": sessionId || undefined,
      "data-revealed": revealed ? "true" : undefined,
      "aria-current": selected ? "true" : undefined,
      "aria-hidden": ariaHidden,
      ...(disabled
        ? {
            "aria-disabled": "true" as const,
            tabIndex: -1,
            onClick: (e: React.MouseEvent<HTMLElement>) => e.preventDefault(),
          }
        : { onClick }),
    };
    row = renderLink ? (
      renderLink(linkProps)
    ) : (
      <a
        href={linkProps.href}
        data-session-id={linkProps["data-session-id"]}
        data-revealed={linkProps["data-revealed"]}
        className={linkProps.className}
        aria-current={linkProps["aria-current"]}
        aria-hidden={linkProps["aria-hidden"]}
        aria-disabled={linkProps["aria-disabled"]}
        tabIndex={linkProps.tabIndex}
        onClick={linkProps.onClick}
      >
        {linkProps.children}
      </a>
    );
  }

  const withMenu = hasContextMenu ? (
    <ContextMenu onOpenChange={handleMenuOpenChange}>
      <ContextMenuTrigger asChild ref={rowRef}>
        {row}
      </ContextMenuTrigger>
      {/* 只摆宿主真的给了 handler 的能力：没有 rename 就没这一项，而不是摆一个
          按下去什么都不发生的死项。分隔线只在它真的隔开两项时才画 —— delete 是
          第一项时，那条线只是凭空多出来的一行。 */}
      <ContextMenuContent touch={touch} anchorRef={touch ? rowRef : undefined}>
        {onRenameSession ? (
          <ContextMenuItem onSelect={onRenameSession}>
            <Pencil className="size-4" aria-hidden="true" />
            <span>{t("sessionRow.menu.rename")}</span>
          </ContextMenuItem>
        ) : null}
        {onStopTurn ? (
          <ContextMenuItem onSelect={onStopTurn}>
            <Square className="size-4" aria-hidden="true" />
            <span>{t("sessionRow.menu.stopTurn")}</span>
          </ContextMenuItem>
        ) : null}
        {onFilterAgent ? (
          <ContextMenuItem onSelect={onFilterAgent}>
            <Filter className="size-4" aria-hidden="true" />
            <span>{t("sessionRow.menu.filterAgent")}</span>
          </ContextMenuItem>
        ) : null}
        {onFilterMachine ? (
          <ContextMenuItem onSelect={onFilterMachine}>
            <Monitor className="size-4" aria-hidden="true" />
            <span>{t("sessionRow.menu.filterMachine")}</span>
          </ContextMenuItem>
        ) : null}
        {onOpenInNewTab ? (
          <ContextMenuItem onSelect={onOpenInNewTab}>
            <ExternalLink className="size-4" aria-hidden="true" />
            <span>{t("sessionRow.menu.openInNewTab")}</span>
          </ContextMenuItem>
        ) : null}
        {onDeleteSession ? (
          <>
            {onRenameSession ||
            onOpenInNewTab ||
            onStopTurn ||
            onFilterAgent ||
            onFilterMachine ? (
              <ContextMenuSeparator />
            ) : null}
            <ContextMenuItem variant="destructive" onSelect={onDeleteSession}>
              <Trash2 className="size-4" aria-hidden="true" />
              <span>{t("sessionRow.menu.delete")}</span>
            </ContextMenuItem>
          </>
        ) : null}
      </ContextMenuContent>
    </ContextMenu>
  ) : (
    row
  );

  if (!rowActions) return withMenu;

  // 手机行：操作放在第二行右端、与时间同一条右沿（行自己的 16px 内边距），时间列因此与
  // 没有操作的行对齐。它仍是链接的兄弟，叠在行上面；第二行的 pr-16 给这 56px 让位。
  if (phone) {
    return (
      <div className="relative w-full">
        {withMenu}
        <div className="absolute right-4 bottom-2 flex h-6 w-14 items-center justify-end">
          {rowActions}
        </div>
      </div>
    );
  }

  return (
    <div className="flex w-full items-center gap-1">
      {withMenu}
      {rowActions}
    </div>
  );
}

export { SessionRow };
export type { SessionRowLinkProps, SessionRowLinkRenderer, SessionRowProps };
