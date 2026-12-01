import { ArrowRight, Info } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import {
  Alert,
  AlertTitle,
  Button,
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@agentre-hub/agentre-ui";
import type { AgentSlim } from "@/hooks/use-chat-agents";
import { openAgentSetup } from "@/lib/agent-setup-link";
import { openSettings } from "@/stores/settings-dialog-store";

type NotChattableAgent = Pick<AgentSlim, "id" | "name">;

type NotChattableDialogProps = {
  agent: NotChattableAgent;
  onOpenChange: (open: boolean) => void;
  open: boolean;
};

type ChainState = "missing" | "possible";

// 不能对话只有一种原因：成员没有生效的引擎配置。供应商能否使用由派发在开跑时判断，
// 不再进入这里。
function NotChattableDialog({
  agent,
  onOpenChange,
  open,
}: NotChattableDialogProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  // 先关弹窗再去修：它不能和设置对话框叠在一起，也不能带着自己落到组织页上。
  const closeThen = (action: () => void) => {
    onOpenChange(false);
    action();
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {t("chatPage.notChattable.reasons.noBackend.title", {
              name: agent.name,
            })}
          </DialogTitle>
          <DialogDescription>
            {t("chatPage.notChattable.reasons.noBackend.description", {
              name: agent.name,
            })}
          </DialogDescription>
        </DialogHeader>
        <DialogBody className="space-y-4">
          <div
            aria-label={t("chatPage.notChattable.chain.aria")}
            className="flex items-center gap-2 rounded-lg bg-field-fill p-3 text-xs"
            data-testid="not-chattable-chain"
          >
            <ChainNode
              label={t("chatPage.notChattable.chain.backend")}
              state="missing"
              stateLabel={t("chatPage.notChattable.chain.states.missing")}
            />
            <ArrowRight
              className="size-4 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
            <ChainNode
              label={t("chatPage.notChattable.chain.provider")}
              state="possible"
              stateLabel={t("chatPage.notChattable.chain.states.possible")}
            />
          </div>
          <Alert className="border-primary/30 bg-primary-soft/60">
            <Info aria-hidden="true" />
            <AlertTitle>{t("chatPage.notChattable.info.title")}</AlertTitle>
          </Alert>
        </DialogBody>
        <DialogFooter>
          <Button
            type="button"
            variant="ghost"
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            variant="outline"
            onClick={() => closeThen(() => openSettings("engine-profile"))}
          >
            {t("chatPage.notChattable.actions.backendSettings")}
          </Button>
          <Button
            type="button"
            onClick={() => closeThen(() => openAgentSetup(navigate, agent.id))}
          >
            {t("chatPage.notChattable.actions.configureBackend")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ChainNode({
  label,
  state,
  stateLabel,
}: {
  label: string;
  state: ChainState;
  stateLabel: string;
}) {
  return (
    <span
      className={
        state === "possible"
          ? "rounded-md bg-sheet px-2 py-1 text-muted-foreground"
          : "rounded-md bg-status-waiting-bg px-2 py-1 font-medium text-foreground"
      }
      data-chain-state={state}
    >
      {label} · {stateLabel}
    </span>
  );
}

export { NotChattableDialog };
export type { NotChattableAgent, NotChattableDialogProps };
