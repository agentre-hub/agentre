import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "../ui/dialog";

export interface OpenLinkConfirmDialogProps {
  /** 待确认打开的完整 http(s) URL；为 null 时关闭对话框。 */
  url: string | null;
  onCancel: () => void;
  onConfirm: (url: string) => void;
}

/** 隔离框与对话卡片共用的外链打开确认框：完整展示目标 URL，用户确认后再交宿主打开。 */
export function OpenLinkConfirmDialog({
  url,
  onCancel,
  onConfirm,
}: OpenLinkConfirmDialogProps) {
  const { t } = useUiTranslation();

  return (
    <Dialog
      open={url !== null}
      onOpenChange={(open) => {
        if (!open) onCancel();
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("sandbox.openLinkTitle")}</DialogTitle>
          <DialogDescription>
            {t("sandbox.openLinkDescription")}
          </DialogDescription>
        </DialogHeader>
        <DialogBody>
          <code className="block break-all rounded-md bg-secondary px-3 py-2 text-xs text-foreground select-all">
            {url}
          </code>
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="ghost" size="sm" onClick={onCancel}>
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            size="sm"
            onClick={() => {
              if (url) onConfirm(url);
            }}
          >
            {t("sandbox.openLinkConfirm")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
