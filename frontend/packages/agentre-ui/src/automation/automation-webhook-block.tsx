import * as React from "react";
import { Copy, KeyRound, Loader2, RefreshCw, Webhook } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { Button } from "../ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "../ui/dialog";
import { Input } from "../ui/input";
import { Switch } from "../ui/switch";
import type { AutomationWebhookPort } from "./editor-types";

export interface AutomationWebhookBlockProps {
  enabled: boolean;
  onEnabledChange: (next: boolean) => void;
  webhook: AutomationWebhookPort;
  disabled?: boolean;
}

/**
 * 触发卡内的 Webhook 子区块：
 * - logged_out：开关禁用 + 原因
 * - unsaved：提示保存后生成地址
 * - loading：加载态
 * - failed：错误原因 + 重试
 * - ready：可选中完整地址 + 复制按钮 + 重新生成（二次确认）+ 签名密钥设置/替换/清除
 */
export function AutomationWebhookBlock({
  enabled,
  onEnabledChange,
  webhook,
  disabled = false,
}: AutomationWebhookBlockProps) {
  const { t } = useUiTranslation();
  const [confirmRegen, setConfirmRegen] = React.useState(false);
  const [editingSecret, setEditingSecret] = React.useState(false);
  const [secretInput, setSecretInput] = React.useState("");
  const secretInputId = React.useId();

  const isLoggedOut = webhook.status === "logged_out";
  const controlsDisabled = disabled || Boolean(webhook.busy);

  const handleCopy = () => {
    if (!webhook.url) return;
    void copyTextWithToast(webhook.url, {
      successTitle: t("automation.editor.webhook.copied"),
      errorTitle: t("automation.editor.webhook.copyFailed"),
    });
  };

  const handleSaveSecret = async () => {
    const trimmed = secretInput.trim();
    if (!trimmed || !webhook.onSetSecret) return;
    await webhook.onSetSecret(trimmed);
    setSecretInput("");
    setEditingSecret(false);
  };

  return (
    <div className="flex flex-col gap-2.5">
      <div className="flex items-center justify-between gap-2">
        <span className="flex items-center gap-1.5 text-xs font-medium text-foreground">
          <Webhook className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />
          {t("automation.trigger.webhook")}
        </span>
        <Switch
          checked={enabled && !isLoggedOut}
          disabled={controlsDisabled || isLoggedOut}
          aria-label={t("automation.trigger.webhook")}
          onCheckedChange={onEnabledChange}
        />
      </div>

      {isLoggedOut ? (
        <p className="text-2xs text-muted-foreground">
          {webhook.loggedOutReason ||
            t("automation.editor.webhook.loginRequired")}
        </p>
      ) : null}

      {!isLoggedOut && enabled ? (
        <>
          {webhook.status === "unsaved" ? (
            <p className="text-2xs text-muted-foreground">
              {t("automation.editor.webhook.unsavedHint")}
            </p>
          ) : null}

          {webhook.status === "loading" ? (
            <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden />
              {t("automation.editor.webhook.loading")}
            </div>
          ) : null}

          {webhook.status === "failed" ? (
            <div className="flex items-center justify-between gap-2 rounded-md bg-sheet px-3 py-2 text-xs">
              <span className="min-w-0 truncate text-destructive-text">
                {webhook.error?.message ||
                  t("automation.editor.webhook.loadFailed")}
              </span>
              {webhook.onRetry ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-7 shrink-0 cursor-pointer text-2xs"
                  onClick={webhook.onRetry}
                >
                  {t("common.retry")}
                </Button>
              ) : null}
            </div>
          ) : null}

          {webhook.status === "ready" ? (
            <div className="flex flex-col gap-2.5 rounded-md bg-sheet p-3">
              <div className="flex flex-wrap items-center gap-2">
                <code
                  data-selectable-text="true"
                  className="min-w-0 flex-1 select-text break-all rounded-md bg-field-fill px-2.5 py-1.5 font-mono text-2xs text-foreground"
                >
                  {webhook.url}
                </code>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-7 shrink-0 cursor-pointer text-2xs"
                  disabled={!webhook.url}
                  onClick={handleCopy}
                >
                  <Copy className="h-3 w-3" aria-hidden />
                  {t("common.copy")}
                </Button>
                {webhook.onRegenerate ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="h-7 shrink-0 cursor-pointer text-2xs"
                    disabled={controlsDisabled}
                    onClick={() => setConfirmRegen(true)}
                  >
                    <RefreshCw className="h-3 w-3" aria-hidden />
                    {t("automation.editor.webhook.regenerate")}
                  </Button>
                ) : null}
              </div>

              <div className="flex flex-wrap items-center gap-2 text-2xs">
                <KeyRound
                  className="h-3.5 w-3.5 shrink-0 text-muted-foreground"
                  aria-hidden
                />
                <span className="text-muted-foreground">
                  {t("automation.editor.webhook.signingSecret")}
                </span>
                <span className="font-mono text-foreground">
                  {webhook.hasSecret
                    ? t("automation.editor.webhook.secretSet")
                    : t("automation.editor.webhook.secretUnset")}
                </span>
                <span className="flex-1" />
                {!editingSecret ? (
                  <>
                    {webhook.onSetSecret ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="h-7 cursor-pointer text-2xs"
                        disabled={controlsDisabled}
                        onClick={() => {
                          setSecretInput("");
                          setEditingSecret(true);
                        }}
                      >
                        {webhook.hasSecret
                          ? t("automation.editor.webhook.replaceSecret")
                          : t("automation.editor.webhook.setSecret")}
                      </Button>
                    ) : null}
                    {webhook.hasSecret && webhook.onClearSecret ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="h-7 cursor-pointer text-2xs text-destructive-text"
                        disabled={controlsDisabled}
                        onClick={() => void webhook.onClearSecret?.()}
                      >
                        {t("automation.editor.webhook.clearSecret")}
                      </Button>
                    ) : null}
                  </>
                ) : null}
              </div>

              {editingSecret ? (
                <div className="flex flex-wrap items-center gap-2">
                  <label htmlFor={secretInputId} className="sr-only">
                    {t("automation.editor.webhook.signingSecret")}
                  </label>
                  <Input
                    id={secretInputId}
                    type="password"
                    value={secretInput}
                    onChange={(e) => setSecretInput(e.target.value)}
                    placeholder={t(
                      "automation.editor.webhook.secretPlaceholder",
                    )}
                    disabled={controlsDisabled}
                    className="h-8 min-w-44 flex-1 font-mono text-xs"
                  />
                  <Button
                    type="button"
                    size="sm"
                    className="h-8 cursor-pointer text-2xs"
                    disabled={controlsDisabled || !secretInput.trim()}
                    onClick={() => void handleSaveSecret()}
                  >
                    {t("automation.editor.webhook.saveSecret")}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="h-8 cursor-pointer text-2xs"
                    disabled={controlsDisabled}
                    onClick={() => {
                      setSecretInput("");
                      setEditingSecret(false);
                    }}
                  >
                    {t("common.cancel")}
                  </Button>
                </div>
              ) : null}
            </div>
          ) : null}
        </>
      ) : null}

      <Dialog open={confirmRegen} onOpenChange={setConfirmRegen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("automation.editor.webhook.regenerateDialogTitle")}
            </DialogTitle>
            <DialogDescription>
              {t("automation.editor.webhook.regenerateDialogDesc")}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              className="cursor-pointer"
              onClick={() => setConfirmRegen(false)}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              className="cursor-pointer"
              onClick={() => {
                setConfirmRegen(false);
                void webhook.onRegenerate?.();
              }}
            >
              {t("automation.editor.webhook.regenerate")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
