// 后端列表一侧：空态、单行，以及行内的绑定面包屑与运行位置文案。
// 全部只吃 props，不碰端口，可在测试里单独渲染。
import * as React from "react";
import {
  AlertCircle,
  Ellipsis,
  Lock,
  Pencil,
  Plus,
  Puzzle,
  ScanSearch,
  SendHorizontal,
  Star,
  Trash2,
  X,
} from "lucide-react";

import { useUiTranslation as useTranslation } from "../i18n";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { cn } from "../lib/utils";
import { FailureDetail } from "../transcript/failure-detail";

import {
  isCliBackend,
  requiresAgentreProvider,
  type EngineProfile,
  type BackendType,
  type FailureNotice,
} from "./engine-profiles-shared";
import { BackendLogo, LlmModelLogo, LlmProviderLogo } from "./ai-brand-logo";

export function EngineProfilesEmptyState({
  onCreate,
  onScan,
  onOpenLlmProviders,
  noDeviceOnline = false,
}: {
  onCreate: () => void;
  /** 打开「扫描 CLI」；宿主不会扫描时不给。 */
  onScan?: () => void;
  onOpenLlmProviders?: () => void;
  /** 本该自动扫描添加，但没有在线的设备可问：说明原因，不再引去配供应商。 */
  noDeviceOnline?: boolean;
}) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col items-center justify-center gap-3 px-6 py-10 text-center">
      <div
        aria-hidden="true"
        className="relative flex size-12 items-center justify-center rounded-full bg-primary-soft text-primary-text"
      >
        {noDeviceOnline ? (
          <ScanSearch className="size-5" />
        ) : (
          <Puzzle className="size-5" />
        )}
      </div>
      <div className="flex max-w-md flex-col gap-1">
        <p className="text-sm font-semibold">
          {noDeviceOnline
            ? t("engineProfiles.scan.noDevice.title")
            : t("engineProfiles.profile.empty.title")}
        </p>
        <p className="text-2xs leading-relaxed text-muted-foreground">
          {noDeviceOnline
            ? t("engineProfiles.scan.noDevice.description")
            : t("engineProfiles.profile.empty.description")}
        </p>
      </div>
      <div className="flex flex-wrap items-center justify-center gap-2">
        <Button
          type="button"
          size="sm"
          className="h-[30px] gap-1.5 px-3 text-xs"
          onClick={onCreate}
        >
          <Plus data-icon="inline-start" aria-hidden="true" />
          {noDeviceOnline
            ? t("engineProfiles.scan.noDevice.create")
            : t("engineProfiles.profile.empty.addFirst")}
        </Button>
        {onScan ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-[30px] gap-1.5 px-3 text-xs"
            onClick={onScan}
          >
            <ScanSearch data-icon="inline-start" aria-hidden="true" />
            {t("engineProfiles.scan.title")}
          </Button>
        ) : null}
        {onOpenLlmProviders && !noDeviceOnline ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-[30px] gap-1.5 px-3 text-xs"
            onClick={onOpenLlmProviders}
          >
            {t("engineProfiles.empty.addProvider")}
          </Button>
        ) : null}
      </div>
    </div>
  );
}

// 一行后端的绑定面包屑分五种形态：网关托管 / 走 CLI 自身登录 / 绑定失效 / 正常
// 绑定，以及 Hermes 自带模型配置——它既不走 CLI 登录也不绑 Agentre 供应商。
type BindingVariant = "openclaw" | "hermes" | "cli-login" | "invalid" | "bound";

// 绑定长在元数据行上（供应商 › 模型 + 跟随默认/固定），不再独立成块 —— 一眼看清绑了什么。
function EngineProfileRowBinding({
  backend,
  variant,
}: {
  backend: EngineProfile;
  variant: BindingVariant;
}) {
  const { t } = useTranslation();
  const providerKey =
    (backend as unknown as { llmProviderKey?: string }).llmProviderKey ?? "";
  const modelKey =
    (backend as unknown as { llmModelKey?: string }).llmModelKey ?? "";
  const follow = modelKey === "";
  return (
    <span
      data-testid="backend-binding"
      className={cn(
        "inline-flex min-w-0 shrink items-center gap-1 rounded-md px-1.5 py-0.5",
        variant === "invalid"
          ? "bg-status-waiting-bg text-status-waiting-text"
          : "bg-secondary text-foreground",
      )}
    >
      {variant === "openclaw" ? (
        <>
          <LlmModelLogo
            providerType="openclaw"
            model={
              backend.openClawDefaultModel ||
              backend.openClawAgentId ||
              "openclaw"
            }
            className="size-3.5 shrink-0"
          />
          <span className="truncate">
            {backend.openClawDefaultModel ||
              backend.openClawAgentId ||
              t("engineProfiles.openclaw.modelGatewayDefault")}
          </span>
        </>
      ) : variant === "hermes" ? (
        <>
          <Lock className="size-3 shrink-0" aria-hidden="true" />
          <span className="truncate">
            {t("engineProfiles.row.bindingHermes")}
          </span>
        </>
      ) : variant === "cli-login" ? (
        <>
          <Lock className="size-3 shrink-0" aria-hidden="true" />
          <span className="truncate">
            {t("engineProfiles.row.bindingCliLogin")}
          </span>
        </>
      ) : variant === "invalid" ? (
        <>
          <AlertCircle className="size-3 shrink-0" aria-hidden="true" />
          <span className="shrink-0 font-medium">
            {t("engineProfiles.row.bindingInvalid")}
          </span>
          <span className="text-decorative-foreground" aria-hidden="true">
            ·
          </span>
          <span className="truncate">
            {t("engineProfiles.row.bindingInvalidReason", {
              provider: backend.llmProviderName || providerKey,
              model: backend.llmProviderModel || modelKey,
            })}
          </span>
        </>
      ) : (
        <>
          <LlmProviderLogo
            providerType={backend.llmProviderType ?? ""}
            providerName={backend.llmProviderName ?? ""}
            className="size-3.5 shrink-0"
          />
          <span className="truncate">{backend.llmProviderName}</span>
          <span
            className="shrink-0 text-decorative-foreground"
            aria-hidden="true"
          >
            ›
          </span>
          <span className="truncate">
            {backend.llmProviderModel || t("engineProfiles.provider.noModel")}
          </span>
          <Badge
            variant="secondary"
            className={cn(
              "shrink-0 rounded-sm px-1 py-0 text-2xs font-normal",
              follow && "bg-primary-soft text-primary-text",
            )}
          >
            {follow
              ? t("engineProfiles.binding.modeFollow")
              : t("engineProfiles.binding.modeFixed")}
          </Badge>
        </>
      )}
    </span>
  );
}

export function EngineProfileRow({
  backend,
  testing,
  testDisabled,
  testFailure = null,
  onTest,
  onCancelTest,
  onEdit,
  onChangeBinding,
  onDelete,
  touch = false,
  onSetAccountDefault,
}: {
  backend: EngineProfile;
  testing: boolean;
  testDisabled: boolean;
  // 这一行上一次「测试连接」的失败：贴在行下面，不上页面顶部。
  testFailure?: FailureNotice | null;
  onTest: () => void;
  onCancelTest: () => void;
  onEdit: () => void;
  onChangeBinding: () => void;
  onDelete: () => void;
  // 手机逐层页的排法（宿主 layer="list"）：整行点进编辑，右侧只留一颗 44px「⋯」，
  // 测试 / 换绑 / 删除收进菜单；元数据拆成「绑定」「网关地址 · 引用数」两行。390 宽里
  // 塞不下桌面那一行加四颗 26px 键——名称会被压到 0 宽。
  touch?: boolean;
  // 行上没有设备（设备是事实，由「各设备上」回答）；账号默认那一份带标记且不可删，
  // 其余的可在行菜单里改设成账号默认。
  onSetAccountDefault?: () => void;
}) {
  const { t } = useTranslation();
  const typ = (backend.type as BackendType) ?? "builtin";
  const isAccountDefault = backend.isAccountDefault === true;
  const canSetDefault = !isAccountDefault && onSetAccountDefault !== undefined;
  const deleteBlockedReason = isAccountDefault
    ? t("engineProfiles.profile.defaultUndeletable")
    : undefined;
  const defaultBadge = isAccountDefault ? (
    <Badge
      data-testid="backend-account-default"
      variant="secondary"
      className="shrink-0 rounded-sm bg-primary-soft px-1.5 py-0 text-2xs font-normal text-primary-text"
    >
      {t("engineProfiles.profile.accountDefault")}
    </Badge>
  ) : null;
  const cliBased = isCliBackend(typ);
  const openClaw = typ === "openclaw";
  // 未关联 provider 的 CLI 后端 = 走 CLI 自身 login，不算需处理；必须绑定
  // provider 的（antigravity）没有这条退路，未关联就是失效。
  const providerKey =
    (backend as unknown as { llmProviderKey?: string }).llmProviderKey ?? "";
  const unlinkedCli =
    cliBased && !requiresAgentreProvider(typ) && providerKey === "";
  const warning = !openClaw && !unlinkedCli && !backend.llmProviderActive;
  const bindingVariant: BindingVariant = openClaw
    ? "openclaw"
    : typ === "hermes"
      ? "hermes"
      : unlinkedCli
        ? "cli-login"
        : warning
          ? "invalid"
          : "bound";

  // 类型回到名字旁的 chip;元数据行只留「绑定面包屑 · 网关地址 · 引用数」，一行说清
  // 「绑了谁、连哪、谁在用」。
  const locationPart =
    openClaw && backend.openClawGatewayUrl ? backend.openClawGatewayUrl : null;
  const metaTail: string[] = [
    ...(locationPart ? [locationPart] : []),
    backend.agentCount > 0
      ? t("engineProfiles.row.agentCount", { count: backend.agentCount })
      : t("engineProfiles.row.noDirectReferences"),
  ];

  const canChangeBinding = !openClaw && typ !== "hermes";
  const failureNode = testFailure ? (
    // 与名称左对齐（28px logo + 10px 间距）。
    <div
      role="alert"
      className="min-w-0 pl-[38px] text-xs text-destructive-text"
    >
      <p className="break-words">{testFailure.text}</p>
      <FailureDetail detail={testFailure.detail} className="mt-1" />
    </div>
  ) : null;

  if (touch) {
    return (
      <div
        role="listitem"
        className={cn(
          "relative flex min-w-0 flex-col gap-1.5 py-3 pr-1 pl-4",
          warning && "shadow-[inset_3px_0_0_0_var(--status-waiting)]",
        )}
      >
        <div className="flex min-w-0 items-center gap-2.5">
          {/* 整行就是「编辑」：透明按钮铺满行，⋯ 叠在它上面单独接点按。 */}
          <button
            type="button"
            aria-label={t("engineProfiles.actions.editNamed", {
              name: backend.name,
            })}
            className="absolute inset-0 cursor-pointer outline-none transition-colors focus-visible:focus-outline active:bg-accent/45"
            onClick={onEdit}
          />
          <BackendLogo
            backendType={typ}
            className="pointer-events-none relative size-7 rounded-md"
          />
          <div className="pointer-events-none relative flex min-w-0 flex-1 flex-col gap-1">
            <div className="flex min-w-0 items-center gap-1.5">
              <span className="max-w-full min-w-0 shrink-0 truncate text-sm font-semibold">
                {backend.name}
              </span>
              <Badge
                data-testid="backend-type-chip"
                variant="secondary"
                className="min-w-0 shrink justify-start truncate rounded-sm px-1.5 py-0 text-2xs font-normal"
              >
                {t(`engineProfiles.backendType.${typ}.label`)}
              </Badge>
              {defaultBadge}
              {warning ? (
                <Badge
                  variant="secondary"
                  className="shrink-0 rounded-sm bg-status-waiting-bg px-1.5 py-0 font-mono text-2xs text-status-waiting-text"
                >
                  {t("engineProfiles.row.needsAction")}
                </Badge>
              ) : null}
            </div>
            <div
              data-testid="backend-meta"
              className="flex min-w-0 text-2xs text-muted-foreground"
            >
              <EngineProfileRowBinding
                backend={backend}
                variant={bindingVariant}
              />
            </div>
            <span
              data-testid="backend-place"
              className="min-w-0 truncate text-2xs text-muted-foreground"
            >
              {metaTail.join(" · ")}
            </span>
          </div>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={t("engineProfiles.actions.moreNamed", {
                  name: backend.name,
                })}
                className={cn(
                  "relative size-11 shrink-0",
                  testing ? "text-status-error" : "text-muted-foreground",
                )}
              >
                <Ellipsis className="size-5" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-[160px]">
              <DropdownMenuItem
                disabled={testDisabled && !testing}
                onSelect={testing ? onCancelTest : onTest}
              >
                {testing ? (
                  <X aria-hidden="true" />
                ) : (
                  <SendHorizontal aria-hidden="true" />
                )}
                {testing
                  ? t("engineProfiles.actions.cancelTest")
                  : t("engineProfiles.actions.test")}
              </DropdownMenuItem>
              {canChangeBinding ? (
                <DropdownMenuItem onSelect={onChangeBinding}>
                  <Pencil aria-hidden="true" />
                  {warning
                    ? t("engineProfiles.actions.rebind")
                    : t("engineProfiles.actions.changeBinding")}
                </DropdownMenuItem>
              ) : null}
              {canSetDefault ? (
                <DropdownMenuItem onSelect={onSetAccountDefault}>
                  <Star aria-hidden="true" />
                  {t("engineProfiles.profile.setAccountDefault")}
                </DropdownMenuItem>
              ) : null}
              <DropdownMenuItem
                variant="destructive"
                disabled={isAccountDefault}
                title={deleteBlockedReason}
                onSelect={onDelete}
              >
                <Trash2 aria-hidden="true" />
                {t("common.delete")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
        {failureNode}
      </div>
    );
  }

  return (
    <div
      role="listitem"
      className={cn(
        "flex min-w-0 flex-col gap-1.5 px-4 py-3 transition-colors hover:bg-accent/45 hover:on-accent",
        // 需处理的行用琥珀色左缘标记，一眼可扫；用 inset 阴影避免改变行宽。
        warning && "shadow-[inset_3px_0_0_0_var(--status-waiting)]",
      )}
    >
      <div className="flex min-w-0 items-center gap-2.5">
        <BackendLogo backendType={typ} className="size-7 rounded-md" />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex min-w-0 items-center gap-1.5">
            <span
              data-selectable-text="true"
              className="min-w-0 truncate text-sm font-semibold"
            >
              {backend.name}
            </span>
            <Badge
              data-testid="backend-type-chip"
              variant="secondary"
              className="shrink-0 rounded-sm px-1.5 py-0 text-2xs font-normal"
            >
              {t(`engineProfiles.backendType.${typ}.label`)}
            </Badge>
            {defaultBadge}
            {warning ? (
              <Badge
                variant="secondary"
                className="shrink-0 rounded-sm bg-status-waiting-bg px-1.5 py-0 font-mono text-2xs text-status-waiting-text"
              >
                {t("engineProfiles.row.needsAction")}
              </Badge>
            ) : null}
          </div>
          <div
            data-testid="backend-meta"
            className="flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground"
          >
            <EngineProfileRowBinding
              backend={backend}
              variant={bindingVariant}
            />
            <span className="min-w-0 truncate">
              {metaTail.map((part, i) => (
                <React.Fragment key={i}>
                  <span
                    className="mx-1 text-decorative-foreground"
                    aria-hidden="true"
                  >
                    ·
                  </span>
                  {part}
                </React.Fragment>
              ))}
            </span>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {!openClaw && typ !== "hermes" ? (
            <Button
              type="button"
              variant={warning ? "default" : "outline"}
              size="xs"
              // 绑定已失效时这不是「换一个」而是「必须重选」，动词跟着状态走。
              aria-label={
                warning
                  ? t("engineProfiles.actions.rebindNamed", {
                      name: backend.name,
                    })
                  : t("engineProfiles.actions.changeBindingNamed", {
                      name: backend.name,
                    })
              }
              onClick={onChangeBinding}
            >
              {warning
                ? t("engineProfiles.actions.rebind")
                : t("engineProfiles.actions.changeBinding")}
            </Button>
          ) : null}
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            // testing 时按钮变成"取消测试"，必须保持可点击；其它行 testDisabled 仍 disable。
            aria-label={
              testing
                ? t("engineProfiles.actions.cancelTestNamed", {
                    name: backend.name,
                  })
                : t("engineProfiles.actions.testNamed", { name: backend.name })
            }
            title={
              testing
                ? t("engineProfiles.actions.cancelTest")
                : t("engineProfiles.actions.test")
            }
            className={cn(
              "size-[26px]",
              testing ? "text-status-error" : "text-muted-foreground",
            )}
            disabled={testDisabled && !testing}
            onClick={testing ? onCancelTest : onTest}
          >
            {testing ? (
              <X data-icon="only" aria-hidden="true" />
            ) : (
              <SendHorizontal data-icon="only" aria-hidden="true" />
            )}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("engineProfiles.actions.editNamed", {
              name: backend.name,
            })}
            title={t("common.edit")}
            className="size-[26px] text-muted-foreground"
            onClick={onEdit}
          >
            <Pencil data-icon="only" aria-hidden="true" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("engineProfiles.actions.deleteNamed", {
              name: backend.name,
            })}
            title={deleteBlockedReason ?? t("common.delete")}
            className="size-[26px] text-status-error"
            disabled={isAccountDefault}
            onClick={onDelete}
          >
            <Trash2 data-icon="only" aria-hidden="true" />
          </Button>
          {canSetDefault ? (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("engineProfiles.actions.moreNamed", {
                    name: backend.name,
                  })}
                  className="size-[26px] text-muted-foreground"
                >
                  <Ellipsis data-icon="only" aria-hidden="true" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="min-w-[160px]">
                <DropdownMenuItem onSelect={onSetAccountDefault}>
                  <Star aria-hidden="true" />
                  {t("engineProfiles.profile.setAccountDefault")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          ) : null}
        </div>
      </div>
      {failureNode}
    </div>
  );
}
