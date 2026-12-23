import * as React from "react";
import { FolderOpen, GitBranch, Link2, SquareTerminal } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import { Input } from "../ui/input";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { Textarea } from "../ui/textarea";
import {
  PluginErrorText,
  extractClaimConflicts,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import { PluginConfirmDetails } from "./plugin-confirm-details";
import type {
  AddPluginInput,
  PluginClaimConflictView,
  PluginDeviceOption,
  PluginInspectPreview,
  PluginView,
  PluginsPort,
} from "./types";

type AddSourceTab = "remote" | "command" | "git" | "directory";

function parseKeyValueLines(
  text: string,
  separator: ":" | "=",
): Record<string, string> | undefined {
  const result: Record<string, string> = {};
  for (const rawLine of text.split("\n")) {
    const line = rawLine.trim();
    if (!line) continue;
    const idx = line.indexOf(separator);
    if (idx <= 0) continue;
    const key = line.slice(0, idx).trim();
    const val = line.slice(idx + 1).trim();
    if (key) result[key] = val;
  }
  return Object.keys(result).length > 0 ? result : undefined;
}

/** 归不了类的失败不用 plugin_failed 那句：它让人「到插件页检查」，而人就在插件页。 */
function addErrorInfo(err: unknown): ResolvePluginErrorInput {
  const info = extractErrorInfo(err);
  return info.code === "plugin_failed" ? { ...info, code: undefined } : info;
}

export interface AddPluginDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  devices: PluginDeviceOption[];
  port: PluginsPort;
  onAdded: (plugin: PluginView) => void;
}

/**
 * 手动添加插件弹窗：远程服务 / 本机命令 / Git 仓库 / 本地目录四种来源。
 * 当宿主不提供 `pickDirectory`（如网页控制台）时隐藏「本地目录」。
 */
export function AddPluginDialog({
  open,
  onOpenChange,
  devices,
  port,
  onAdded,
}: AddPluginDialogProps) {
  const { t } = useUiTranslation();
  const canPickDirectory = typeof port.pickDirectory === "function";

  const [sourceTab, setSourceTab] = React.useState<AddSourceTab>("git");
  const [step, setStep] = React.useState<"form" | "review">("form");
  const [preview, setPreview] = React.useState<PluginInspectPreview | null>(
    null,
  );
  const [conflicts, setConflicts] = React.useState<PluginClaimConflictView[]>(
    [],
  );
  const [localConflictOverride, setLocalConflictOverride] =
    React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  // Remote fields
  const [remoteName, setRemoteName] = React.useState("");
  const [remoteUrl, setRemoteUrl] = React.useState("");
  const [remoteHeaders, setRemoteHeaders] = React.useState("");

  // Command fields
  const [cmdName, setCmdName] = React.useState("");
  const [cmdText, setCmdText] = React.useState("");
  const [cmdEnv, setCmdEnv] = React.useState("");

  // Git fields
  const [gitUrl, setGitUrl] = React.useState("");
  const [gitRef, setGitRef] = React.useState("");
  const [gitPath, setGitPath] = React.useState("");

  // Local directory
  const [dirPath, setDirPath] = React.useState("");

  // Mandatory device placement when inspected plugin requires device pin
  const onlineDevices = React.useMemo(
    () => devices.filter((d) => d.online),
    [devices],
  );
  const [pinnedDevice, setPinnedDevice] = React.useState("");

  React.useEffect(() => {
    if (!open) return;
    setStep("form");
    setPreview(null);
    setConflicts([]);
    setLocalConflictOverride(false);
    setError(null);
    setRemoteName("");
    setRemoteUrl("");
    setRemoteHeaders("");
    setCmdName("");
    setCmdText("");
    setCmdEnv("");
    setGitUrl("");
    setGitRef("");
    setGitPath("");
    setDirPath("");
    setPinnedDevice(
      onlineDevices.find((d) => d.isCurrent)?.fingerprint ??
        onlineDevices[0]?.fingerprint ??
        "",
    );
  }, [open, onlineDevices]);

  const needsInspect =
    (sourceTab === "git" || sourceTab === "directory") &&
    typeof port.inspectPluginSource === "function";

  const isFormValid = React.useMemo(() => {
    switch (sourceTab) {
      case "remote":
        return remoteName.trim().length > 0 && remoteUrl.trim().length > 0;
      case "command":
        return cmdName.trim().length > 0 && cmdText.trim().length > 0;
      case "git":
        return gitUrl.trim().length > 0;
      case "directory":
        return dirPath.trim().length > 0;
    }
  }, [sourceTab, remoteName, remoteUrl, cmdName, cmdText, gitUrl, dirPath]);

  const needsDeviceChoice =
    step === "review" &&
    Boolean(
      preview?.placementRequired === "device" ||
      (preview?.events && preview.events.length > 0) ||
      (preview?.callbacks && preview.callbacks.length > 0),
    );

  const canConfirmReview =
    !busy && (!needsDeviceChoice || pinnedDevice.length > 0);

  const buildInput = (): AddPluginInput => {
    const placement = needsDeviceChoice
      ? { mode: "device" as const, deviceFingerprint: pinnedDevice }
      : undefined;
    const replaceSyncIds =
      conflicts.length > 0 ? conflicts.map((c) => c.syncId) : undefined;
    switch (sourceTab) {
      case "remote":
        return {
          type: "remote",
          name: remoteName.trim(),
          url: remoteUrl.trim(),
          headers: parseKeyValueLines(remoteHeaders, ":"),
        };
      case "command":
        return {
          type: "command",
          name: cmdName.trim(),
          command: cmdText.trim(),
          env: parseKeyValueLines(cmdEnv, "="),
        };
      case "git":
        return {
          type: "git",
          url: gitUrl.trim(),
          ref: gitRef.trim() || undefined,
          path: gitPath.trim() || undefined,
          commit: preview?.commit,
          placement,
          replaceSyncIds,
        };
      case "directory":
        return {
          type: "directory",
          path: dirPath.trim(),
          placement,
          replaceSyncIds,
        };
    }
  };

  const handleBrowseDirectory = async () => {
    if (!port.pickDirectory) return;
    setError(null);
    try {
      const picked = await port.pickDirectory();
      if (picked) setDirPath(picked);
    } catch (err) {
      setError(extractErrorInfo(err));
    }
  };

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (busy) return;
    setError(null);

    if (step === "form" && needsInspect && port.inspectPluginSource) {
      if (!isFormValid) return;
      setBusy(true);
      try {
        const inspectInput =
          sourceTab === "git"
            ? {
                type: "git" as const,
                url: gitUrl.trim(),
                ref: gitRef.trim() || undefined,
                path: gitPath.trim() || undefined,
              }
            : {
                type: "directory" as const,
                path: dirPath.trim(),
              };
        const inspected = await port.inspectPluginSource(inspectInput);
        setPreview(inspected);
        setConflicts(inspected.conflicts ?? []);
        setLocalConflictOverride(
          sourceTab === "directory" && (inspected.conflicts?.length ?? 0) > 0,
        );
        setStep("review");
      } catch (err) {
        setError(addErrorInfo(err));
      } finally {
        setBusy(false);
      }
      return;
    }

    if (step === "form" && !isFormValid) return;
    if (step === "review" && !canConfirmReview) return;

    setBusy(true);
    try {
      const created = await port.addPlugin(buildInput());
      onAdded(created);
      onOpenChange(false);
    } catch (err) {
      const conflict = extractClaimConflicts(err);
      if (conflict) {
        setConflicts(conflict.conflicts);
        setLocalConflictOverride(Boolean(conflict.localOverride));
      } else {
        setError(addErrorInfo(err));
      }
    } finally {
      setBusy(false);
    }
  };

  // 分两步、三个来源页签，输入框会随之卸载，只能按状态判断填没填过。
  const hasDraft = [
    remoteName,
    remoteUrl,
    remoteHeaders,
    cmdName,
    cmdText,
    cmdEnv,
    gitUrl,
    gitRef,
    gitPath,
    dirPath,
  ].some((value) => value.trim() !== "");

  const reviewTitle = preview
    ? t("plugins.add.confirmTitle", { name: preview.name })
    : t("plugins.add.title");

  return (
    <DialogShell
      open={open}
      onOpenChange={onOpenChange}
      size="md"
      busy={busy}
      dirty={hasDraft}
      onSubmit={handleSubmit}
    >
      <DialogShellHeader
        title={step === "review" ? reviewTitle : t("plugins.add.title")}
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        {step === "review" && preview ? (
          <div className="flex flex-col gap-4">
            <PluginConfirmDetails
              description={preview.description}
              version={preview.version}
              commit={preview.commit}
              publisher={preview.publisher}
              official={preview.official}
              localOnly={sourceTab === "directory" || preview.source.localOnly}
              runsSummary={preview.runsSummary}
              runsSubprocess={preview.runsSubprocess}
              needsConfig={preview.needsConfig}
              permissions={preview.permissions}
              domains={preview.domains}
              callbacks={preview.callbacks}
              ui={preview.ui}
              conflicts={conflicts}
              localConflictOverride={localConflictOverride}
            />

            {needsDeviceChoice ? (
              <div className="flex flex-col gap-1.5">
                <span className="text-xs font-medium text-foreground">
                  {t("plugins.confirm.pickDevice")}
                </span>
                {onlineDevices.length === 0 ? (
                  <p role="alert" className="text-xs text-destructive-text">
                    {t("plugins.error.noOnlineDevice")}
                  </p>
                ) : (
                  <Select value={pinnedDevice} onValueChange={setPinnedDevice}>
                    <SelectTrigger
                      size="sm"
                      className="h-8 w-full text-xs"
                      aria-label={t("plugins.confirm.pickDevice")}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {devices.map((device) => (
                        <SelectItem
                          key={device.fingerprint}
                          value={device.fingerprint}
                          disabled={!device.online}
                        >
                          {device.online
                            ? device.name
                            : `${device.name} (${t("plugins.deviceState.offline")})`}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                )}
              </div>
            ) : null}

            {error ? (
              <div role="alert" className="text-destructive-text">
                <PluginErrorText code={error.code} raw={error.raw} />
              </div>
            ) : null}
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            <SegmentedControl
              value={sourceTab}
              onValueChange={(next) => {
                setSourceTab(next as AddSourceTab);
                setError(null);
              }}
              aria-label={t("plugins.add.sourceLabel")}
            >
              <SegmentedControlItem value="remote">
                <Link2 className="size-3.5" aria-hidden="true" />
                {t("plugins.add.tabs.remote")}
              </SegmentedControlItem>
              <SegmentedControlItem value="command">
                <SquareTerminal className="size-3.5" aria-hidden="true" />
                {t("plugins.add.tabs.command")}
              </SegmentedControlItem>
              <SegmentedControlItem value="git">
                <GitBranch className="size-3.5" aria-hidden="true" />
                {t("plugins.add.tabs.git")}
              </SegmentedControlItem>
              {canPickDirectory ? (
                <SegmentedControlItem value="directory">
                  <FolderOpen className="size-3.5" aria-hidden="true" />
                  {t("plugins.add.tabs.directory")}
                </SegmentedControlItem>
              ) : null}
            </SegmentedControl>

            {sourceTab === "remote" ? (
              <div className="flex flex-col gap-3">
                <AddField label={t("plugins.add.name")}>
                  <Input
                    value={remoteName}
                    onChange={(e) => setRemoteName(e.target.value)}
                    placeholder="Linear"
                    className="h-8 text-xs"
                  />
                </AddField>
                <AddField label={t("plugins.add.url")}>
                  <Input
                    value={remoteUrl}
                    onChange={(e) => setRemoteUrl(e.target.value)}
                    placeholder="https://mcp.example.com/mcp"
                    className="h-8 font-mono text-xs"
                  />
                </AddField>
                <AddField
                  label={t("plugins.add.headers")}
                  optionalLabel={t("plugins.add.optional")}
                >
                  <Textarea
                    value={remoteHeaders}
                    onChange={(e) => setRemoteHeaders(e.target.value)}
                    placeholder="Authorization: Bearer ..."
                    className="min-h-16 font-mono text-xs"
                  />
                </AddField>
              </div>
            ) : sourceTab === "command" ? (
              <div className="flex flex-col gap-3">
                <AddField label={t("plugins.add.name")}>
                  <Input
                    value={cmdName}
                    onChange={(e) => setCmdName(e.target.value)}
                    placeholder="My MCP"
                    className="h-8 text-xs"
                  />
                </AddField>
                <AddField label={t("plugins.add.command")}>
                  <Input
                    value={cmdText}
                    onChange={(e) => setCmdText(e.target.value)}
                    placeholder="node server.mjs"
                    className="h-8 font-mono text-xs"
                  />
                </AddField>
                <AddField
                  label={t("plugins.add.env")}
                  optionalLabel={t("plugins.add.optional")}
                >
                  <Textarea
                    value={cmdEnv}
                    onChange={(e) => setCmdEnv(e.target.value)}
                    placeholder="API_KEY=..."
                    className="min-h-16 font-mono text-xs"
                  />
                </AddField>
              </div>
            ) : sourceTab === "git" ? (
              <div className="flex flex-col gap-3">
                <AddField label={t("plugins.add.repoUrl")}>
                  <Input
                    value={gitUrl}
                    onChange={(e) => setGitUrl(e.target.value)}
                    placeholder="https://github.com/owner/repo"
                    className="h-8 font-mono text-xs"
                  />
                </AddField>
                <AddField
                  label={t("plugins.add.ref")}
                  optionalLabel={t("plugins.add.optional")}
                >
                  <Input
                    value={gitRef}
                    onChange={(e) => setGitRef(e.target.value)}
                    placeholder="main"
                    className="h-8 font-mono text-xs"
                  />
                </AddField>
                <AddField
                  label={t("plugins.add.subdir")}
                  optionalLabel={t("plugins.add.optional")}
                >
                  <Input
                    value={gitPath}
                    onChange={(e) => setGitPath(e.target.value)}
                    placeholder="plugins/my-plugin"
                    className="h-8 font-mono text-xs"
                  />
                </AddField>
              </div>
            ) : (
              <div className="flex flex-col gap-2">
                <AddField label={t("plugins.add.directory")}>
                  <div className="flex gap-2">
                    <Input
                      value={dirPath}
                      onChange={(e) => setDirPath(e.target.value)}
                      placeholder="/path/to/plugin"
                      className="h-8 flex-1 font-mono text-xs"
                    />
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={handleBrowseDirectory}
                    >
                      {t("plugins.add.chooseDirectory")}
                    </Button>
                  </div>
                </AddField>
                <p className="text-2xs text-muted-foreground">
                  {t("plugins.add.localOnlyHint")}
                </p>
              </div>
            )}

            {error ? (
              <div role="alert" className="text-destructive-text">
                <PluginErrorText code={error.code} raw={error.raw} />
              </div>
            ) : null}
          </div>
        )}
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={() => {
            if (step === "review") {
              setStep("form");
              setConflicts([]);
              setLocalConflictOverride(false);
              setError(null);
            } else {
              onOpenChange(false);
            }
          }}
        >
          {step === "review" ? t("plugins.actions.back") : t("common.cancel")}
        </Button>
        <DialogShellSubmit
          type="submit"
          size="sm"
          busy={busy}
          disabled={step === "review" ? !canConfirmReview : !isFormValid}
        >
          {step === "review"
            ? conflicts.length > 0
              ? t("plugins.actions.installAndReplace")
              : t("plugins.actions.install")
            : needsInspect
              ? t("plugins.add.next")
              : t("plugins.actions.add")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}

function AddField({
  label,
  optionalLabel,
  children,
}: {
  label: string;
  optionalLabel?: string;
  children: React.ReactNode;
}) {
  return (
    <label className="flex flex-col gap-1.5">
      <span className="text-xs font-medium text-foreground">
        {label}
        {optionalLabel ? (
          <span className="font-normal text-muted-foreground">
            {" · "}
            {optionalLabel}
          </span>
        ) : null}
      </span>
      {children}
    </label>
  );
}
