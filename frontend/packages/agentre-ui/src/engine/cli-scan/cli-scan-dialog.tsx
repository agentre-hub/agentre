// 「扫描 CLI」对话框：在各设备上找 claude / codex / pi，勾选后各建一份引擎配置。
import * as React from "react";
import { Loader2, Plus, RefreshCw } from "lucide-react";
import { toast } from "sonner";

import { useUiTranslation as useTranslation } from "../../i18n";
import { Button } from "../../ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "../../ui/dialog";
import { messageFromError } from "../engine-profiles-utils";
import type { CLIScanDeviceView, EngineProfileView } from "../ports";
import { useEngineSettingsPorts } from "../ports-context";
import { CLIScanList } from "./cli-scan-list";
import { deviceNames } from "./device-names";
import {
  anyDeviceOnline,
  cliScanRows,
  createScannedProfile,
  type ScannableRuntime,
} from "./scan";

type ScanState =
  | { status: "scanning" }
  | { status: "failed"; reason: string }
  | { status: "done"; devices: CLIScanDeviceView[] };

/** 打开时才挂载：挂载就扫一遍。 */
export function CLIScanDialog({
  profiles,
  onClose,
  onChanged,
}: {
  profiles: EngineProfileView[];
  onClose: () => void;
  /** 建出了新配置，宿主重拉清单。 */
  onChanged: () => Promise<void>;
}) {
  const ports = useEngineSettingsPorts();
  const { t } = useTranslation();
  const [scan, setScan] = React.useState<ScanState>({ status: "scanning" });
  // 记「取消勾选的」：新出现的可建项默认就是勾上的。
  const [unticked, setUnticked] = React.useState<ReadonlySet<ScannableRuntime>>(
    new Set(),
  );
  const [adding, setAdding] = React.useState(false);
  const [failures, setFailures] = React.useState<
    Partial<Record<ScannableRuntime, string>>
  >({});
  // 这个对话框里已经建出来的：清单重拉失败时 profiles 还是旧的，不能再建第二份。
  const [created, setCreated] = React.useState<EngineProfileView[]>([]);
  // 只认最后一次扫描的结果。
  const scanSeq = React.useRef(0);

  const load = React.useCallback(async () => {
    const seq = ++scanSeq.current;
    try {
      const devices = (await ports.scanCLIs?.()) ?? [];
      if (seq === scanSeq.current) setScan({ status: "done", devices });
    } catch (err) {
      if (seq === scanSeq.current)
        setScan({ status: "failed", reason: messageFromError(err, t) });
    }
  }, [ports, t]);

  React.useEffect(() => {
    void load();
    // 只在打开时自动扫；端口或语言变化不该重扫一遍。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const devices = scan.status === "done" ? scan.devices : [];
  const online = anyDeviceOnline(devices);
  // 在线的全都没答上来就是整次扫描失败：没问到，不能说成没装。
  const answered = devices.some((device) => device.status === "scanned");
  const rows = answered ? cliScanRows(devices, [...profiles, ...created]) : [];
  const selected = rows
    .filter((row) => row.status === "new" && !unticked.has(row.type))
    .map((row) => row.type);
  const count = (status: string) =>
    rows.filter((row) => row.status === status).length;

  function rescan() {
    setFailures({});
    setScan({ status: "scanning" });
    void load();
  }

  function toggle(type: ScannableRuntime) {
    setUnticked((prev) => {
      const next = new Set(prev);
      if (!next.delete(type)) next.add(type);
      return next;
    });
  }

  async function add() {
    setAdding(true);
    setFailures({});
    const failed: Partial<Record<ScannableRuntime, string>> = {};
    for (const type of selected) {
      try {
        const profile = await createScannedProfile(
          ports,
          type,
          t(`engineProfiles.backendType.${type}.label`),
        );
        setCreated((prev) => [...prev, profile]);
      } catch (err) {
        failed[type] = messageFromError(err, t);
      }
    }
    const failedCount = Object.keys(failed).length;
    if (failedCount < selected.length) await onChanged();
    setAdding(false);
    if (failedCount > 0) {
      setFailures(failed);
      return;
    }
    toast.success(t("engineProfiles.scan.added", { count: selected.length }));
    onClose();
  }

  const names = (status: CLIScanDeviceView["status"]) =>
    deviceNames(
      devices.filter((device) => device.status === status),
      t,
    );
  const noReply =
    names("failed") &&
    t("engineProfiles.scan.noReply", { names: names("failed") });
  const failure =
    scan.status === "failed"
      ? scan.reason
      : online && !answered
        ? noReply
        : null;
  const coverage = [
    names("scanned") &&
      t("engineProfiles.scan.scanned", { names: names("scanned") }),
    names("offline") &&
      t("engineProfiles.scan.offline", {
        names: names("offline"),
        count: devices.filter((d) => d.status === "offline").length,
      }),
    failure === null && noReply,
  ].filter(Boolean);

  return (
    <Dialog open onOpenChange={(next) => !next && !adding && onClose()}>
      {/* 底栏有自己的底色，不裁切会露出圆角外的直角。 */}
      <DialogContent className="max-w-[640px] overflow-hidden">
        <DialogHeader>
          <div className="flex items-start justify-between gap-3 pr-8">
            <div className="min-w-0 flex-1">
              <DialogTitle>{t("engineProfiles.scan.title")}</DialogTitle>
              <DialogDescription>
                {t(
                  ports.hasLocalDevice
                    ? "engineProfiles.scan.descriptionLocal"
                    : "engineProfiles.scan.descriptionAccount",
                )}
              </DialogDescription>
            </div>
            {rows.length > 0 ? (
              <span className="shrink-0 rounded-sm bg-status-running/10 px-1.5 py-0.5 text-2xs font-medium text-status-running-text">
                {t("engineProfiles.scan.done")}
              </span>
            ) : null}
          </div>
        </DialogHeader>
        {coverage.length > 0 ? (
          <div className="flex flex-wrap items-center justify-between gap-2 px-5 py-3 text-2xs text-muted-foreground">
            <span className="min-w-0">{coverage.join(" · ")}</span>
            {rows.length > 0 ? (
              <span className="shrink-0 font-mono">
                {t("engineProfiles.scan.counts", {
                  found: count("new") + count("existing"),
                  fresh: count("new"),
                  existing: count("existing"),
                })}
              </span>
            ) : null}
          </div>
        ) : null}
        <DialogBody className="space-y-2">
          {scan.status === "scanning" ? (
            <div
              role="status"
              className="flex items-center gap-2 py-6 text-2xs text-muted-foreground"
            >
              <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
              {t("engineProfiles.scan.scanning")}
            </div>
          ) : failure !== null ? (
            <p role="alert" className="py-4 text-xs text-destructive-text">
              {t("engineProfiles.scan.failed", { reason: failure })}
            </p>
          ) : !online ? (
            <p className="py-6 text-center text-xs font-semibold">
              {t("engineProfiles.scan.noDevice.title")}
            </p>
          ) : (
            <CLIScanList
              rows={rows}
              isSelected={(type) => !unticked.has(type)}
              onToggle={toggle}
              disabled={adding}
              failures={failures}
            />
          )}
        </DialogBody>
        <DialogFooter className="flex-wrap justify-between gap-2">
          <span className="text-2xs leading-relaxed text-muted-foreground">
            {rows.length > 0
              ? t("engineProfiles.scan.willAdd", { count: selected.length })
              : null}
          </span>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-8 text-xs"
              disabled={adding}
              onClick={onClose}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              disabled={adding || scan.status === "scanning"}
              onClick={rescan}
            >
              <RefreshCw data-icon="inline-start" aria-hidden="true" />
              {t("engineProfiles.scan.rescan")}
            </Button>
            <Button
              type="button"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              disabled={adding || selected.length === 0}
              onClick={() => void add()}
            >
              {adding ? (
                <Loader2
                  data-icon="inline-start"
                  className="animate-spin"
                  aria-hidden="true"
                />
              ) : (
                <Plus data-icon="inline-start" aria-hidden="true" />
              )}
              {t("engineProfiles.scan.add")}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
