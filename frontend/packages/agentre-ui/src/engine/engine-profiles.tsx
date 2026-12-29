import * as React from "react";
import { useUiTranslation as useTranslation } from "../i18n";
import { ExternalLink, Loader2, Plus, ScanSearch } from "lucide-react";
import { toast } from "sonner";

import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
} from "../ui/dialog-shell";
import { Input } from "../ui/input";
import { cn } from "../lib/utils";
import { PageHeaderAction } from "../ui/page-header-slot";
import { useTouch } from "../ui/touch";

import { failureNotice, messageFromError } from "./engine-profiles-utils";
import { engine_profile_svc, httpgateway } from "./port-bridge";
import { useEngineSettingsBridge } from "./port-bridge";
import type {
  EngineProfilePorts,
  EngineReferencesView,
  EngineSettingsPorts,
  HermesAuthProviderView,
} from "./ports";
import {
  EngineSettingsPortsProvider,
  useEngineSettingsPorts,
} from "./ports-context";
import {
  useAutoAddEngineProfiles,
  type AutoAddResult,
} from "./cli-scan/auto-add";
import { AutoAddedNotice } from "./cli-scan/auto-added-notice";
import { CLIScanDialog } from "./cli-scan/cli-scan-dialog";
import { anyDeviceOnline } from "./cli-scan/scan";
import { LoadFailureNotice } from "./llm-provider-models/load-failure";
import {
  envAfterTypeChange,
  newEngineProfileDefaults,
} from "./engine-profile-defaults";
import {
  EngineProfilesEmptyState,
  EngineProfileRow,
} from "./engine-profiles-list";
import { useModelTargetCatalog } from "./model-target-picker";
import { OPENCLAW_SESSION_MODE } from "./openclaw-validation";
import { isLoopbackHostname, openClawDraftIssue } from "./openclaw-validation";
import {
  BackendTypePicker,
  BackendTypeReadonly,
  EffectiveConfigSummary,
  FlashBanner,
} from "./engine-profiles-badges";
import {
  ApprovalField,
  DefaultPermissionModeField,
  EnvJsonField,
  HermesAuthFields,
  HermesFields,
  ModelBindingSection,
  ReasoningEffortField,
  SandboxField,
} from "./engine-profiles-fields";
import {
  consumesAgentreProvider,
  isCliBackend,
  reservedEnvKeysFor,
  supportsReasoningEffort,
  type ApprovalValue,
  type EngineProfile,
  type BackendType,
  type ClaudeTier,
  type EnvEntry,
  type FailureNotice,
  type FlashState,
  type Provider,
  type ReasoningEffortValue,
  type RouteTarget,
  type SandboxValue,
} from "./engine-profiles-shared";

// EngineProfileEditor 的实现分在 ./engine-profile-editor/ 下：草稿整形是纯函数，CLI 探测 /
// OpenClaw 字段 / 凭据状态各自成 hook，字段组与两个弹窗是只吃 props 的组件。这里只留
// 装配。
import { EngineProfileDevices } from "./engine-profile-devices";
import {
  engineProfileTestErrorMessage,
  buildEngineProfileDraft,
  emptyRoutes,
  hermesErrorMessage,
  matchingProviders,
  openClawProbeErrorMessage,
  parseRoutes,
  safeParseEnv,
  saveEngineProfileDraft,
  supportsCLIModel,
  type EngineProfileDraft,
} from "./engine-profile-editor/draft";
import {
  credentialDeviceGate,
  credentialGateMessage,
} from "./engine-profile-editor/credential-gate";
import { EngineProfileEditorFooter } from "./engine-profile-editor/editor-footer";
import {
  EngineProfileEditorPage,
  type EngineProfileEditorGroup,
} from "./engine-profile-editor/editor-page";
import type { EditorState } from "./engine-profile-editor/editor-types";
import { OpenClawSection } from "./engine-profile-editor/openclaw-section";
import { useEngineProfileCredentialStatus } from "./engine-profile-editor/use-credential-status";
import { computeSaveValidation } from "./engine-profile-editor/save-validation";
import { useCliProbes } from "./engine-profile-editor/use-cli-probes";
import { useOpenClawFields } from "./engine-profile-editor/use-openclaw-fields";
import { useCLIModels } from "./engine-profile-editor/use-cli-models";
import type { ListCliModels } from "./model-target-picker/cli-models";

type EngineProfilesPanelProps = {
  onOpenLlmProviders?: () => void;
  onOpenProxySettings?: () => void;
  // 页头由宿主渲染，面板把自己的页级操作（新建引擎配置）交进去：按钮要落在 H1 行，
  // 而它开的创建弹窗仍归面板持有。
  renderHeader?: (actions: React.ReactNode) => React.ReactNode;
  // 宿主在得知账号数据有同步变化时换一个新值：面板经端口重拉清单，已打开的编辑弹窗
  // 保留用户正在编辑的内容。首次挂载时的值不触发额外拉取。
  refreshSignal?: number | string;
  // 编辑器整页档（手机）：宿主自己管列表页与编辑页之间的导航，面板一次只渲染其中
  // 一层——list 只有清单，「编辑 / 换绑 / 新建」不再开弹窗而是以目标调 onSelect；
  // editor 只有 selectedId 指向的那张整屏编辑页（"new" 为新建），✕ 与保存成功后以
  // null 调 onSelect，目标不在清单里时同样以 null 调。不传 layer 时仍是今天的清单 +
  // 编辑弹窗。
  layer?: "list" | "editor";
  selectedId?: EngineProfileEditorTarget | null;
  onSelect?: (target: EngineProfileEditorTarget | null) => void;
  // 编辑框「各设备上」里点一台设备，宿主打开「设备」页并展开它。缺席时那一节只读。
  onOpenDevice?: (fingerprint: string) => void;
  // 宿主别处的「新建」入口（如组织页引擎选择弹层的「新建引擎配置」）：每个新值开一次
  // 新建编辑框，挂载时带着的值也算；同一个值不重开。不传则没有这条入口。
  createRequest?: number;
  // 账号还没有任何引擎配置时，由面板扫描 CLI 并自动建好。启动时已自己做过这件事的宿主
  // （桌面端）不开它，改用 autoAddResult 把结果交进来，面板只负责显示那条提示。
  autoAdd?: boolean;
  autoAddResult?: AutoAddResult | null;
  onAutoAddDismiss?: () => void;
};

type EngineProfileEditorTarget = number | "new";

// 宿主传进来的那一份端口只覆盖本面板的子树：两个面板同时挂载时各用各的，
// 与谁最后渲染无关。
export function EngineProfilesPanel({
  ports,
  ...props
}: EngineProfilesPanelProps & { ports: EngineSettingsPorts }) {
  return (
    <EngineSettingsPortsProvider ports={ports}>
      <EngineProfilesPanelBody {...props} />
    </EngineSettingsPortsProvider>
  );
}

function EngineProfilesPanelBody({
  onOpenLlmProviders,
  onOpenProxySettings,
  renderHeader,
  refreshSignal,
  layer,
  selectedId,
  onSelect,
  onOpenDevice,
  createRequest,
  autoAdd = false,
  autoAddResult = null,
  onAutoAddDismiss,
}: EngineProfilesPanelProps) {
  const ports = useEngineSettingsPorts();
  // 引擎配置：行上没有设备，编辑框没有「运行设备」「CLI 路径」、末尾是「各设备上」。
  const engineProfiles = ports.engineProfiles;
  const {
    CancelTestEngineProfile,
    ListEngineProfiles,
    ListLLMProviders,
    TestEngineProfile,
    TestOpenClawEngineProfile,
  } = useEngineSettingsBridge();
  const { t } = useTranslation();
  // 宿主自己是不是一台设备（桌面端）：凭据（Hermes 登录、OpenClaw token）只存在设备
  // 本机上，只有这样的宿主能替本机操作它们。
  const hasLocalDevice = ports.hasLocalDevice === true;
  const [backends, setBackends] = React.useState<EngineProfile[]>([]);
  const visibleBackends = React.useMemo(() => {
    const supported = ports.supportedBackendTypes;
    if (!supported) return backends;
    const allowed = new Set<string>(supported);
    return backends.filter((backend) => allowed.has(backend.type));
  }, [backends, ports.supportedBackendTypes]);
  const backendsRef = React.useRef(backends);
  React.useEffect(() => {
    backendsRef.current = backends;
  });
  // 读失败的新呈现（原位说明 + 重试、条幅不带原文）只在触屏档；桌面保持空态 + 带原文
  // 详情的条幅。回调里读 ref，免得切档位把首屏再拉一次。
  const touch = useTouch();
  const touchRef = React.useRef(touch);
  React.useEffect(() => {
    touchRef.current = touch;
  });
  const [providers, setProviders] = React.useState<Provider[]>([]);
  const [loading, setLoading] = React.useState(true);
  // 读清单失败：清单为空但并非「没有后端」，不画空态。
  const [loadFailed, setLoadFailed] = React.useState(false);
  const [editor, setEditor] = React.useState<EditorState>({ kind: "closed" });
  const [pendingDelete, setPendingDelete] =
    React.useState<EngineProfile | null>(null);
  // 清单顶部的提示条只承载定位不到某一行的失败；成功一律 toast。
  const [flash, setFlash] = React.useState<FailureNotice | null>(null);
  // 行内测试的失败贴在那一行下面，直到这一行再测一次。
  const [rowTestFailure, setRowTestFailure] = React.useState<
    ({ engineProfileId: number } & FailureNotice) | null
  >(null);
  const [testingId, setTestingId] = React.useState<number | null>(null);
  // 当前正在跑的 TestEngineProfile 的 requestId；用户点取消时拿它去后端 CancelTest。
  // 用 ref 而不是 state，避免 await TestEngineProfile 拿到的是闭包里的旧值。
  const testReqIdRef = React.useRef<string | null>(null);

  function reportRowTest(
    res: engine_profile_svc.TestEngineProfileResponse,
    backend: EngineProfile,
  ) {
    if (res.ok) {
      toast.success(
        t("engineProfiles.test.passed", {
          latency: res.latencyMs,
          message: res.message,
        }),
      );
      return;
    }
    const raw = res.message ?? "";
    const text = engineProfileTestErrorMessage(
      backend.type,
      res.code ?? "",
      raw,
      t,
    );
    // 认得错误码的类型给出的是本地化事实句，那一句就是全部（协议原文不上屏）；
    // 认不得时拿回来的就是后端原话，它只进详情，正文用通用句。
    setRowTestFailure(
      text === raw
        ? {
            engineProfileId: backend.id,
            text: t("engineProfiles.flash.testFailed"),
            detail: raw,
          }
        : { engineProfileId: backend.id, text },
    );
  }

  function openEditor(backend: EngineProfile, openBinding = false) {
    if (layer !== undefined) {
      // 整页档由宿主切到编辑层再开编辑器：「换绑定」的意图在这里记下，开页时带上。
      bindingIntentRef.current = openBinding ? backend.id : null;
      onSelect?.(backend.id);
      return;
    }
    setEditor({ kind: "edit", backend, openBinding });
  }

  function openCreate() {
    if (layer !== undefined) {
      onSelect?.("new");
      return;
    }
    setEditor({ kind: "create" });
  }

  function closeEditor() {
    setEditor({ kind: "closed" });
    if (layer !== undefined) onSelect?.(null);
  }

  async function handleTestRow(backend: EngineProfile) {
    if (testingId !== null) return;
    const requestId = newRequestId();
    testReqIdRef.current = requestId;
    setTestingId(backend.id);
    setRowTestFailure(null);
    try {
      // 行内测试没有草稿：带上这份配置的 id，由宿主读出它再测。
      const request = {
        id: backend.id,
        useDraft: false,
        type: "",
        name: "",
        llmProviderKey: "",
        requestId,
      } as engine_profile_svc.TestEngineProfileRequest;
      const res =
        backend.type === "openclaw"
          ? await TestOpenClawEngineProfile(request, "")
          : await TestEngineProfile(request);
      // 用户在等待期间点了取消 → testReqIdRef 已被清掉，丢弃 stale 响应。
      if (testReqIdRef.current !== requestId) return;
      reportRowTest(res, backend);
    } catch (err) {
      if (testReqIdRef.current !== requestId) return;
      setRowTestFailure({
        engineProfileId: backend.id,
        ...failureNotice(t("engineProfiles.flash.testFailed"), err, t),
      });
    } finally {
      if (testReqIdRef.current === requestId) {
        testReqIdRef.current = null;
        setTestingId(null);
      }
    }
  }

  async function handleCancelRow() {
    const requestId = testReqIdRef.current;
    if (!requestId) return;
    // 立刻清前端 in-flight 状态，UI 即时恢复。Backend 收到 cancel 后 prober ctx Done，
    // 那个 await TestEngineProfile 还会返回，但 stale 检测会丢弃它。
    testReqIdRef.current = null;
    setTestingId(null);
    try {
      await CancelTestEngineProfile({
        requestId,
      } as engine_profile_svc.CancelTestEngineProfileRequest);
    } catch {
      // best effort — 后端不响应 cancel 也别刷红 flash。
    }
  }

  async function handleSetAccountDefault(backend: EngineProfile) {
    try {
      await engineProfiles.setAccountDefault(backend.id);
    } catch (err) {
      setFlash(
        failureNotice(
          t("engineProfiles.profile.setAccountDefaultFailed"),
          err,
          t,
        ),
      );
      return;
    }
    await reload({ quiet: true });
  }

  const reload = React.useCallback(
    async (options?: { quiet?: boolean }) => {
      // quiet：后台刷新（同步信号）不把清单换成加载态，免得每次同步都闪一下。
      if (!options?.quiet) setLoading(true);
      try {
        const [b, p] = await Promise.all([
          ListEngineProfiles(),
          ListLLMProviders(),
        ]);
        setBackends(b?.items ?? []);
        setProviders(p?.items ?? []);
        setLoadFailed(false);
      } catch (err) {
        setLoadFailed(true);
        if (!touchRef.current) {
          setFlash(failureNotice(t("engineProfiles.flash.loadFailed"), err, t));
        } else if (backendsRef.current.length > 0) {
          // 清单为空时只靠原位说明；还有旧清单时补一条条幅，且只说人话、不带原文详情。
          setFlash({ text: t("engineProfiles.flash.loadFailed") });
        }
      } finally {
        setLoading(false);
      }
    },
    [ListEngineProfiles, ListLLMProviders, t],
  );

  React.useEffect(() => {
    let mounted = true;
    Promise.all([ListEngineProfiles(), ListLLMProviders()])
      .then(([b, p]) => {
        if (!mounted) return;
        setBackends(b?.items ?? []);
        setProviders(p?.items ?? []);
        setLoadFailed(false);
      })
      .catch((err: unknown) => {
        if (!mounted) return;
        setLoadFailed(true);
        // 触屏档首次读取时清单必为空：只靠原位说明。桌面照旧贴带原文详情的条幅。
        if (!touchRef.current) {
          setFlash(failureNotice(t("engineProfiles.flash.loadFailed"), err, t));
        }
      })
      .finally(() => {
        if (!mounted) return;
        setLoading(false);
      });
    return () => {
      mounted = false;
    };
    // reload is for explicit refreshes only; initial load runs directly.
    // `t` 只在兜底文案里用到，切语言不该把首屏再拉一次。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ListEngineProfiles, ListLLMProviders]);

  const lastRefreshSignalRef = React.useRef(refreshSignal);
  React.useEffect(() => {
    if (Object.is(lastRefreshSignalRef.current, refreshSignal)) return;
    lastRefreshSignalRef.current = refreshSignal;
    void reload({ quiet: true });
  }, [refreshSignal, reload]);

  const autoAddState = useAutoAddEngineProfiles(
    ports,
    autoAdd &&
      layer !== "editor" &&
      !loading &&
      !loadFailed &&
      backends.length === 0,
    (result) => {
      if (result && result.added.length > 0) void reload({ quiet: true });
    },
  );
  const [ownNoticeDismissed, setOwnNoticeDismissed] = React.useState(false);
  const ownAutoAdd =
    autoAddState.status === "done" ? autoAddState.result : null;
  const autoAddNotice =
    autoAddResult ?? (ownNoticeDismissed ? null : ownAutoAdd);
  const [scanOpen, setScanOpen] = React.useState(false);
  const openScan = ports.scanCLIs ? () => setScanOpen(true) : undefined;

  // 宿主的新建请求：清单落定后再开，免得首屏加载把刚开的编辑框盖回清单态。
  const handledCreateRequestRef = React.useRef<number | undefined>(undefined);
  React.useEffect(() => {
    if (createRequest === undefined || loading) return;
    if (handledCreateRequestRef.current === createRequest) return;
    handledCreateRequestRef.current = createRequest;
    openCreate();
    // openCreate 每次渲染都是新身份；这里只该随请求值与加载态触发。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [createRequest, loading]);

  // 整页档的编辑层：编辑器的开合跟着宿主给的 selectedId 走。同一个目标只装一次，
  // 后台刷新换掉清单数组时不重开（那会把正在填的表单换成一份新的初值）。
  const pageTargetRef = React.useRef<EngineProfileEditorTarget | null>(null);
  // 列表层上点的是「换绑定」而不是「编辑」：编辑页开出来时直接弹出模型选择器。
  const bindingIntentRef = React.useRef<number | null>(null);
  React.useEffect(() => {
    if (layer === undefined) return;
    if (layer !== "editor" || selectedId == null) {
      pageTargetRef.current = null;
      setEditor((prev) => (prev.kind === "closed" ? prev : { kind: "closed" }));
      return;
    }
    if (loading || pageTargetRef.current === selectedId) return;
    pageTargetRef.current = selectedId;
    const openBinding = bindingIntentRef.current === selectedId;
    bindingIntentRef.current = null;
    if (selectedId === "new") {
      setEditor({ kind: "create" });
      return;
    }
    const backend = visibleBackends.find((b) => b.id === selectedId);
    if (!backend) {
      setEditor({ kind: "closed" });
      onSelect?.(null);
      return;
    }
    setEditor({ kind: "edit", backend, openBinding });
  }, [layer, selectedId, loading, visibleBackends, onSelect]);

  // 页级操作落在 H1 行。「新建引擎配置」在空态下让位给空态自带的 CTA——全页始终只有
  // 一个新建入口。
  const headerActions = (
    <>
      {loading || visibleBackends.length === 0 ? null : touch ? (
        <>
          {openScan ? (
            <PageHeaderAction
              aria-label={t("engineProfiles.scan.title")}
              onClick={openScan}
            >
              <ScanSearch aria-hidden="true" />
            </PageHeaderAction>
          ) : null}
          <PageHeaderAction
            data-testid="agent-backend-create"
            aria-label={t("engineProfiles.profile.add")}
            onClick={openCreate}
          >
            <Plus aria-hidden="true" />
          </PageHeaderAction>
        </>
      ) : (
        <>
          {openScan ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-[30px] gap-1.5 px-3 text-xs"
              onClick={openScan}
            >
              <ScanSearch data-icon="inline-start" aria-hidden="true" />
              {t("engineProfiles.scan.title")}
            </Button>
          ) : null}
          <Button
            type="button"
            size="sm"
            data-testid="agent-backend-create"
            className="h-[30px] gap-1.5 px-3 text-xs"
            onClick={openCreate}
          >
            <Plus data-icon="inline-start" aria-hidden="true" />
            {t("engineProfiles.profile.add")}
          </Button>
        </>
      )}
    </>
  );

  const editorNode =
    editor.kind !== "closed" ? (
      <EngineProfileEditor
        // 整页档里宿主可以直接从一个目标换到另一个，换目标就是换一张新表。
        key={editor.kind === "edit" ? editor.backend.id : editor.kind}
        listCLIModels={engineProfiles.listCLIModels}
        state={editor}
        providers={providers}
        onClose={closeEditor}
        onSaved={async (message) => {
          closeEditor();
          toast.success(message);
          await reload();
        }}
        onOpenProxySettings={onOpenProxySettings}
        onOpenLlmProviders={onOpenLlmProviders}
        canEditEnvJSON={ports.canEditEnvJSON === true}
        // 编辑不了整张 env 表的宿主靠这个端口补 IS_SANDBOX=1（服务端合并）。
        addIsSandbox={ports.addIsSandbox}
        canCreateBuiltin={ports.canCreateBuiltin === true}
        supportedBackendTypes={ports.supportedBackendTypes}
        // Gateway token 是「只存在于那台机器上」的东西，进的是本机安全存储。宿主没有
        // 对应端口就意味着它既写不进也读不回 —— 那就别把框摆出来让人白填一次。
        canEditOpenClawToken={Boolean(
          editor.kind === "edit"
            ? ports.updateOpenClawEngineProfile
            : ports.createOpenClawEngineProfile,
        )}
        hasLocalDevice={hasLocalDevice}
        onOpenDevice={onOpenDevice}
        presentation={layer === "editor" ? "page" : "dialog"}
      />
    ) : null;

  if (layer === "editor") {
    // 编辑页还没装上（清单在取）时占住整页：宿主在这一层不画自己的页头，空着就是一块
    // 没有出口的白屏。
    return (
      editorNode ?? (
        <div className="flex items-center justify-center gap-2 px-4 py-6 text-xs text-muted-foreground">
          <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
          {t("common.loading")}
        </div>
      )
    );
  }

  return (
    <>
      {renderHeader?.(headerActions)}
      <section className="min-w-0 overflow-hidden rounded-lg bg-field-fill">
        <FlashBanner failure={flash} onDismiss={() => setFlash(null)} />
        {autoAddNotice && autoAddNotice.added.length > 0 ? (
          <AutoAddedNotice
            result={autoAddNotice}
            onOpenScan={openScan}
            onDismiss={() => {
              setOwnNoticeDismissed(true);
              onAutoAddDismiss?.();
            }}
          />
        ) : null}
        <div className="flex min-w-0 flex-col">
          {loading ? (
            <div className="flex items-center justify-center gap-2 px-4 py-6 text-xs text-muted-foreground">
              <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
              {t("common.loading")}
            </div>
          ) : visibleBackends.length === 0 && loadFailed && touch ? (
            <LoadFailureNotice
              testId="backend-load-failure"
              title={t("engineProfiles.loadFailed.title")}
              description={t("engineProfiles.loadFailed.description")}
              onRetry={() => void reload()}
            />
          ) : visibleBackends.length === 0 &&
            // 建完到清单重拉回来之间也算在途，不闪一下空态。
            (autoAddState.status === "running" ||
              (!loadFailed && (ownAutoAdd?.added.length ?? 0) > 0)) ? (
            <div
              role="status"
              className="flex items-center justify-center gap-2 px-4 py-6 text-xs text-muted-foreground"
            >
              <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
              {t("engineProfiles.scan.scanning")}
            </div>
          ) : visibleBackends.length === 0 ? (
            <EngineProfilesEmptyState
              noDeviceOnline={
                ownAutoAdd !== null && !anyDeviceOnline(ownAutoAdd.devices)
              }
              onCreate={openCreate}
              onScan={openScan}
              onOpenLlmProviders={onOpenLlmProviders}
            />
          ) : (
            <div
              role="list"
              aria-label={t("engineProfiles.profile.listAriaLabel")}
              className="flex min-w-0 flex-col"
            >
              {visibleBackends.map((b) => (
                <EngineProfileRow
                  key={b.id}
                  backend={b}
                  testing={testingId === b.id}
                  testDisabled={testingId !== null}
                  testFailure={
                    rowTestFailure?.engineProfileId === b.id
                      ? rowTestFailure
                      : null
                  }
                  onTest={() => handleTestRow(b)}
                  onCancelTest={handleCancelRow}
                  onEdit={() => openEditor(b)}
                  onChangeBinding={() => openEditor(b, true)}
                  onDelete={() => setPendingDelete(b)}
                  touch={layer === "list"}
                  onSetAccountDefault={() => void handleSetAccountDefault(b)}
                />
              ))}
            </div>
          )}
        </div>

        {layer === undefined ? editorNode : null}

        {scanOpen ? (
          <CLIScanDialog
            profiles={backends}
            onClose={() => setScanOpen(false)}
            onChanged={() => reload({ quiet: true })}
          />
        ) : null}

        {pendingDelete ? (
          <DeleteDialog
            backend={pendingDelete}
            engineProfiles={engineProfiles}
            onCancel={() => setPendingDelete(null)}
            onConfirmed={async () => {
              setPendingDelete(null);
              toast.success(t("engineProfiles.flash.deleted"));
              await reload();
            }}
            onError={(failure) => {
              setPendingDelete(null);
              setFlash(failure);
            }}
          />
        ) : null}
      </section>
    </>
  );
}

function EngineProfileEditor({
  listCLIModels,
  state,
  providers,
  onClose,
  onSaved,
  onOpenProxySettings,
  onOpenLlmProviders,
  canEditEnvJSON,
  addIsSandbox,
  canCreateBuiltin,
  supportedBackendTypes,
  canEditOpenClawToken,
  hasLocalDevice,
  onOpenDevice,
  presentation = "dialog",
}: {
  listCLIModels?: ListCliModels;
  state: EditorState;
  providers: Provider[];
  onClose: () => void;
  onSaved: (message: string) => Promise<void> | void;
  onOpenProxySettings?: () => void;
  onOpenLlmProviders?: () => void;
  canEditEnvJSON: boolean;
  addIsSandbox?: (engineProfileSyncId: string) => Promise<void>;
  canCreateBuiltin: boolean;
  supportedBackendTypes?: readonly BackendType[];
  canEditOpenClawToken: boolean;
  hasLocalDevice: boolean;
  onOpenDevice?: (fingerprint: string) => void;
  // page：手机上的整屏编辑页（见 ./engine-profile-editor/editor-page）；字段与保存同一份。
  presentation?: "dialog" | "page";
}) {
  const bridge = useEngineSettingsBridge();
  const {
    CancelTestEngineProfile,
    GetGatewayStatus,
    canProbeCLIPath,
    ResolveEngineProfileCLIPath,
    TestEngineProfile,
    TestOpenClawEngineProfile,
  } = bridge;
  const { t } = useTranslation();
  const editing = state.kind === "edit" ? state.backend : null;
  const firstSupportedType = supportedBackendTypes?.find(
    (backendType) => canCreateBuiltin || backendType !== "builtin",
  );
  const initialType: BackendType =
    (editing?.type as BackendType) ??
    (canCreateBuiltin &&
    (!supportedBackendTypes || supportedBackendTypes.includes("builtin"))
      ? "builtin"
      : (firstSupportedType ?? "claudecode"));

  const [type, setType] = React.useState<BackendType>(initialType);
  // 只有新建才套默认值；编辑既有配置显示库里的原值，空着就是空着。
  const [createDefaults] = React.useState(() =>
    editing ? null : newEngineProfileDefaults(initialType),
  );
  // 新建时默认名就是运行时名（规格「引擎配置」）；切换类型时 handleTypeChange 同样跟着走。
  const [name, setName] = React.useState(
    () => editing?.name ?? t(`engineProfiles.backendType.${initialType}.label`),
  );
  const [llmProviderKey, setLlmProviderKey] = React.useState<string>(
    () =>
      (editing as unknown as { llmProviderKey?: string } | null)
        ?.llmProviderKey ?? "",
  );
  // llmModelKey 主绑定固定模型（空 = provider-default）。
  const [llmModelKey, setLlmModelKey] = React.useState<string>(
    (editing as unknown as { llmModelKey?: string } | null)?.llmModelKey ?? "",
  );
  const [routes, setRoutes] = React.useState<Record<ClaudeTier, RouteTarget>>(
    () =>
      parseRoutes(
        (
          editing as unknown as {
            modelRoutes?: Record<string, RouteTarget>;
          } | null
        )?.modelRoutes,
      ),
  );
  const [sandbox, setSandbox] = React.useState<SandboxValue>(
    createDefaults?.sandbox ?? (editing?.sandbox as SandboxValue) ?? "",
  );
  const [approval, setApproval] = React.useState<ApprovalValue>(
    createDefaults?.approval ?? (editing?.approval as ApprovalValue) ?? "",
  );
  const [envEntries, setEnvEntries] = React.useState<EnvEntry[]>(
    () => createDefaults?.env ?? safeParseEnv(editing?.envJson ?? ""),
  );
  const [reasoningEffort, setReasoningEffort] =
    React.useState<ReasoningEffortValue>(
      (editing?.reasoningEffort as ReasoningEffortValue) || "",
    );
  const [defaultPermissionMode, setDefaultPermissionMode] =
    React.useState<string>(
      createDefaults?.defaultPermissionMode ??
        (editing?.defaultPermissionMode || ""),
    );
  const [defaultModel, setDefaultModel] = React.useState<string>(
    editing?.defaultModel || "",
  );
  // hermes 独占字段：DTO 上的 Server URL，保存时随草稿一并提交。
  const [hermesUrl, setHermesUrl] = React.useState<string>(
    (editing as unknown as { hermesUrl?: string } | null)?.hermesUrl ?? "",
  );
  // hermes gated serve 的认证状态：provider / userId 随草稿落 config_json；
  // username / password 只在这一次登录里存在，成功后清空密码。
  const [hermesAuthProvider, setHermesAuthProvider] = React.useState<string>(
    (editing as unknown as { hermesAuthProvider?: string } | null)
      ?.hermesAuthProvider ?? "",
  );
  const [hermesUserId, setHermesUserId] = React.useState<string>(
    (editing as unknown as { hermesUserId?: string } | null)?.hermesUserId ??
      "",
  );
  const [hermesUsername, setHermesUsername] = React.useState("");
  const [hermesPassword, setHermesPassword] = React.useState("");
  const [hermesProviders, setHermesProviders] = React.useState<
    HermesAuthProviderView[]
  >([]);
  const [hermesProvidersLoading, setHermesProvidersLoading] =
    React.useState(false);
  const [hermesProvidersError, setHermesProvidersError] = React.useState("");
  const [hermesLoggingIn, setHermesLoggingIn] = React.useState(false);
  const [hermesAuthError, setHermesAuthError] = React.useState("");
  const ports = useEngineSettingsPorts();
  const listHermesAuthProviders = ports.listHermesAuthProviders;
  const loginHermes = ports.loginHermes;
  const logoutHermes = ports.logoutHermes;
  const openClaw = useOpenClawFields(editing);
  const cli = useCliProbes({
    stateKind: state.kind,
    canProbe: canProbeCLIPath,
    resolveCliPath: ResolveEngineProfileCLIPath,
  });
  const cliModels = useCLIModels({
    engineProfileId: editing?.id,
    // CLI 自带模型段按 backendType 通用渲染（spec 2026-10-26 决策 7），不再只认 Claude Code。
    enabled: supportsCLIModel(type),
    listCLIModels,
    configurationChanged:
      Boolean(editing) &&
      JSON.stringify(envEntries) !==
        JSON.stringify(safeParseEnv(editing?.envJson ?? "")),
  });
  const [advancedOpen, setAdvancedOpen] = React.useState(false);
  // 走服务端合并那条路的两个本地态：写成了没有、失败的原文。
  const [addedIsSandbox, setAddedIsSandbox] = React.useState(false);
  const [addIsSandboxError, setAddIsSandboxError] = React.useState("");
  const [submitting, setSubmitting] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  const [saveResult, setSaveResult] = React.useState<FlashState>(null);
  const [testResult, setTestResult] = React.useState<FlashState>(null);
  const [gatewayStatus, setGatewayStatus] =
    React.useState<httpgateway.GatewayStatus | null>(null);
  // 名称一旦被用户敲过就不再跟着类型走；编辑态本来就带着既有名字，视同已敲过。
  const nameTouchedRef = React.useRef(state.kind === "edit");

  const filteredProviders = React.useMemo(
    () => matchingProviders(type, providers),
    [type, providers],
  );

  // Picker 目录：每个 provider 的模型目录（供主目标 + Claude tier 路由使用）。
  const {
    catalog: targetCatalog,
    loading: catalogLoading,
    error: catalogError,
  } = useModelTargetCatalog(providers);

  const autoProviderKey =
    state.kind === "create" &&
    type === "builtin" &&
    llmProviderKey === "" &&
    filteredProviders[0]
      ? (filteredProviders[0].providerKey ?? String(filteredProviders[0].id))
      : "";
  const effectiveLlmProviderKey = llmProviderKey || autoProviderKey;

  function handleTypeChange(nextType: BackendType) {
    setSaveResult(null);
    setType(nextType);
    // 没被用户敲过的名称跟着类型走，省掉一次手输。引擎配置不属于某台设备：默认名就是
    // 运行时名（规格「引擎配置」）。
    if (!nameTouchedRef.current) {
      setName(t(`engineProfiles.backendType.${nextType}.label`));
    }
    setLlmProviderKey("");
    setLlmModelKey("");
    setRoutes(emptyRoutes());
    // 选类型只在新建时有，所以清空之后一律套新类型的默认值。
    const defaults = newEngineProfileDefaults(nextType);
    setSandbox(defaults.sandbox);
    setApproval(defaults.approval);
    setDefaultPermissionMode(defaults.defaultPermissionMode);
    setEnvEntries((prev) => envAfterTypeChange(prev, type, nextType));
    setTestResult(null);
    openClaw.resetForType(nextType);
    // 切离 claudecode 时清空 default model。
    if (nextType !== "claudecode") {
      setDefaultModel("");
    }
    // hermes 独占参数不跨类型残留（hermesKind.ValidateExtra 会拒入其它类型）。
    setHermesUrl("");
    setHermesAuthProvider("");
    setHermesUserId("");
    setHermesUsername("");
    setHermesPassword("");
    setHermesAuthError("");
  }

  const cliBased = isCliBackend(type);
  React.useEffect(() => {
    if (!cliBased) return;
    let mounted = true;
    GetGatewayStatus()
      .then((s) => {
        if (mounted) setGatewayStatus(s);
      })
      .catch(() => {});
    return () => {
      mounted = false;
    };
  }, [GetGatewayStatus, cliBased]);

  const reservedOffenders = React.useMemo(() => {
    const reserved = reservedEnvKeysFor(type);
    return envEntries
      .map((e) => e.key.trim())
      .filter((k) => k && reserved.has(k));
  }, [envEntries, type]);

  const open = state.kind !== "closed";

  // 只有形状完整的 http(s)://host:port 才去拉 provider 列表，避免每敲一个字符就发
  // 一次网络请求；loopback 场景用户可能什么都不填，那就不发请求。
  const hermesAuthURL = React.useMemo(() => {
    const raw = hermesUrl.trim();
    if (raw === "") return "";
    try {
      const u = new URL(raw);
      if (
        (u.protocol === "http:" || u.protocol === "https:") &&
        u.port !== "" &&
        !isLoopbackHostname(u.hostname)
      ) {
        return raw;
      }
    } catch {
      // 还没敲完的地址
    }
    return "";
  }, [hermesUrl]);

  // 凭据只存在设备本机上：Hermes 登录/登出/列提供方与 OpenClaw 存 token/测试都读这一个
  // 判据，而不是各自现算一遍。
  const credentialDeviceGateReason = credentialDeviceGate({ hasLocalDevice });
  const credentialGateNote = credentialGateMessage(
    credentialDeviceGateReason,
    t,
  );
  // 打开编辑器时查一次本机上的凭据状态（spec 决策 7：状态不能靠同步字段猜）。
  const credentialStatus = useEngineProfileCredentialStatus({
    type,
    syncId: editing?.syncId ?? "",
    hermesQueryUrl: hermesAuthURL,
    gate: credentialDeviceGateReason,
    engineProfileCredentialStatus: ports.engineProfileCredentialStatus,
  });
  // 查询结果落地时把它当作真相覆盖掉「从同步字段猜的」初始值；重新登录/登出的
  // 乐观更新发生在这次查询之后，不会被它翻回去（这次查询只在打开 / 地址变化时重跑）。
  //
  // provider 只在「登录着」时由这一答说了算：登出态下那一格是登录表单的**输入**
  // （谁来签发这次登录），归零就把提供方目录刚选好的那一项抹了，而目录那条 effect
  // 不会再跑一遍补回来 —— 两条异步应答谁先落地是网络说了算，抹掉的那次登录按钮
  // 按下去没反应（handleHermesLogin 在 provider 为空时直接返回）。
  React.useEffect(() => {
    if (type !== "hermes" || credentialStatus === null) return;
    setHermesUserId(
      credentialStatus.hermesLoggedIn
        ? (credentialStatus.hermesUserId ?? "")
        : "",
    );
    if (credentialStatus.hermesLoggedIn && credentialStatus.hermesProvider) {
      setHermesAuthProvider(credentialStatus.hermesProvider);
    }
  }, [type, credentialStatus]);

  React.useEffect(() => {
    if (type !== "hermes") return;
    if (credentialDeviceGateReason !== "") {
      setHermesProviders([]);
      setHermesProvidersError("");
      return;
    }
    if (!listHermesAuthProviders || hermesAuthURL === "") {
      setHermesProviders([]);
      setHermesProvidersError("");
      return;
    }
    let cancelled = false;
    setHermesProvidersLoading(true);
    setHermesProvidersError("");
    void listHermesAuthProviders(hermesAuthURL)
      .then((providers) => {
        if (cancelled) return;
        const rows = providers ?? [];
        setHermesProviders(rows);
        // 默认选第一个支持密码的 provider（不硬编码 basic）。
        setHermesAuthProvider((current) =>
          current && rows.some((p) => p.name === current)
            ? current
            : (rows.find((p) => p.supportsPassword)?.name ?? ""),
        );
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setHermesProviders([]);
        setHermesProvidersError(messageFromError(err, t));
      })
      .finally(() => {
        if (!cancelled) setHermesProvidersLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [
    type,
    hermesAuthURL,
    listHermesAuthProviders,
    credentialDeviceGateReason,
    t,
  ]);

  async function handleHermesLogin() {
    if (!loginHermes || hermesLoggingIn) return;
    if (hermesAuthURL === "" || hermesAuthProvider === "") return;
    if (credentialDeviceGateReason !== "") return;
    setHermesLoggingIn(true);
    setHermesAuthError("");
    try {
      const result = await loginHermes({
        url: hermesAuthURL,
        provider: hermesAuthProvider,
        username: hermesUsername,
        password: hermesPassword,
      });
      setHermesUserId(result.userId);
      if (result.provider) setHermesAuthProvider(result.provider);
      // 成功后立即清掉密码输入，绝不留在一个可读回的表单里。
      setHermesPassword("");
      setHermesUsername("");
    } catch (err) {
      setHermesAuthError(hermesErrorMessage(err, t));
    } finally {
      setHermesLoggingIn(false);
    }
  }

  async function handleHermesLogout() {
    if (!logoutHermes) return;
    if (credentialDeviceGateReason !== "") return;
    setHermesAuthError("");
    try {
      await logoutHermes({
        ...(editing ? { engineProfileId: editing.id } : {}),
        url: hermesAuthURL || hermesUrl.trim(),
      });
    } catch (err) {
      setHermesAuthError(hermesErrorMessage(err, t));
      return;
    }
    setHermesUserId("");
    setHermesAuthProvider("");
    setHermesPassword("");
  }

  function buildDraft(): EngineProfileDraft {
    return buildEngineProfileDraft({
      type,
      name,
      llmProviderKey: effectiveLlmProviderKey,
      llmModelKey,
      routes,
      sandbox,
      approval,
      envEntries,
      reasoningEffort,
      defaultPermissionMode,
      defaultModel,
      openClawGatewayURL: openClaw.gatewayURL,
      openClawAgentID: openClaw.agentID,
      openClawDefaultModel: openClaw.defaultModel,
      hermesUrl,
      hermesAuthProvider,
      hermesUserId,
    });
  }

  // 编辑态打开那一刻的草稿：此时各字段仍是由既有后端初始化的值，保存时据此算出
  // 用户本次改过哪些字段（changedFields）。新建没有基线。
  const [openedDraft] = React.useState<EngineProfileDraft | null>(() =>
    state.kind === "edit" ? buildDraft() : null,
  );

  // 「有没有草稿」：用户第一次动表单那一刻的表单内容是基线，之后与它不同才算有。
  // 基线不取挂载那一刻 —— 默认名称、凭据状态会在打开后自己填进来，那些不是用户填的；
  // 改了又改回去也不算（没有东西会丢）。
  const draftFingerprint = JSON.stringify([
    buildDraft(),
    openClaw.token,
    hermesUsername,
    hermesPassword,
  ]);
  const [touchedFingerprint, setTouchedFingerprint] = React.useState<
    string | null
  >(null);
  const hasDraft =
    touchedFingerprint !== null && touchedFingerprint !== draftFingerprint;
  function markTouched() {
    if (touchedFingerprint === null) setTouchedFingerprint(draftFingerprint);
  }

  function saveDraft(draft: EngineProfileDraft) {
    return saveEngineProfileDraft({
      draft,
      baseline: openedDraft,
      state,
      editing,
      openClawToken: openClaw.token,
      clearOpenClawToken: openClaw.clearToken,
      bridge,
      onSaved,
      t,
    });
  }

  // 同 handleTestRow：用 ref 跟踪 in-flight requestId，方便点取消时丢弃 stale 响应。
  const testReqIdRef = React.useRef<string | null>(null);

  async function handleTest() {
    if (testing || submitting) return;
    if (
      (type === "hermes" || type === "openclaw") &&
      credentialDeviceGateReason !== ""
    )
      return;
    if (isCliBackend(type) && reservedOffenders.length > 0) {
      setTestResult({
        kind: "err",
        text: t("engineProfiles.env.reservedDisabled", {
          keys: reservedOffenders.join(", "),
        }),
      });
      setAdvancedOpen(true);
      return;
    }
    const requestId = newRequestId();
    testReqIdRef.current = requestId;
    setTesting(true);
    setTestResult(null);
    openClaw.setProbe(null);
    try {
      const draft = buildDraft();
      const request = {
        id: state.kind === "edit" && editing ? editing.id : 0,
        useDraft: true,
        ...draft,
        requestId,
      } as unknown as engine_profile_svc.TestEngineProfileRequest;
      const res =
        type === "openclaw"
          ? await TestOpenClawEngineProfile(request, openClaw.token)
          : await TestEngineProfile(request);
      if (testReqIdRef.current !== requestId) return;
      if (res.ok) {
        if (type === "openclaw") {
          openClaw.applyProbe(res);
        }
        setTestResult({
          kind: "ok",
          text:
            type === "openclaw"
              ? t("engineProfiles.openclaw.probePassed", {
                  latency: res.latencyMs,
                })
              : t("engineProfiles.test.passed", {
                  latency: res.latencyMs,
                  message: res.message,
                }),
        });
      } else {
        setTestResult({
          kind: "err",
          text: engineProfileTestErrorMessage(
            type,
            res.code ?? "",
            res.message ?? "",
            t,
          ),
        });
      }
    } catch (err) {
      if (testReqIdRef.current !== requestId) return;
      setTestResult({
        kind: "err",
        ...failureNotice(t("engineProfiles.flash.testFailed"), err, t),
      });
    } finally {
      if (testReqIdRef.current === requestId) {
        testReqIdRef.current = null;
        setTesting(false);
      }
    }
  }

  async function handleCancelTest() {
    const requestId = testReqIdRef.current;
    if (!requestId) return;
    testReqIdRef.current = null;
    setTesting(false);
    setTestResult(null);
    try {
      await CancelTestEngineProfile({
        requestId,
      } as engine_profile_svc.CancelTestEngineProfileRequest);
    } catch {
      // best effort
    }
  }

  async function handleSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (submitting) return;
    setSaveResult(null);
    if (isCliBackend(type) && reservedOffenders.length > 0) {
      setSaveResult({
        kind: "err",
        text: t("engineProfiles.env.reservedDisabled", {
          keys: reservedOffenders.join(", "),
        }),
      });
      setAdvancedOpen(true);
      return;
    }
    // OpenClaw 的保存路径只能拿到后端错误字符串(Wails 边界无结构化通道),不预校验
    // 的话用户会看到后端 i18n 的中文「参数错误」。规则与服务端一致,服务端仍是权威。
    if (type === "openclaw") {
      const issue = openClawDraftIssue({
        name,
        gatewayURL: openClaw.gatewayURL,
        sessionMode: OPENCLAW_SESSION_MODE,
      });
      if (issue) {
        setSaveResult({
          kind: "err",
          text: openClawProbeErrorMessage(issue, "", t),
        });
        return;
      }
    }
    setSubmitting(true);
    try {
      await saveDraft(buildDraft());
    } catch (err) {
      setSaveResult({
        kind: "err",
        ...failureNotice(t("engineProfiles.flash.saveFailed"), err, t),
      });
    } finally {
      setSubmitting(false);
    }
  }

  const {
    piAgentModelMissing,
    mainTargetInvalid,
    resolvedMainTarget,
    effectiveSaveBlockedReason,
  } = computeSaveValidation({
    type,
    name,
    llmProviderKey: effectiveLlmProviderKey,
    llmModelKey,
    hermesUrl,
    openClawGatewayURL: openClaw.gatewayURL,
    targetCatalog,
    filteredProviders,
    reservedOffenders,
    t,
  });
  const submitDisabled = submitting || effectiveSaveBlockedReason !== null;

  // 类型排在名称之前：它决定了下面出现哪些字段，也决定名称的默认值。
  const typeField =
    state.kind === "edit" ? (
      <BackendTypeReadonly type={type} />
    ) : (
      <div className="flex flex-col gap-1.5 text-xs">
        <span className="font-medium">{t("engineProfiles.fields.type")}</span>
        <BackendTypePicker
          value={type}
          onChange={handleTypeChange}
          probes={cli.cliProbes}
          canCreateBuiltin={canCreateBuiltin}
          supportedBackendTypes={supportedBackendTypes}
        />
      </div>
    );

  const nameField = (
    <label className="flex flex-col gap-1.5 text-xs">
      <span className="font-medium">{t("engineProfiles.fields.name")}</span>
      <Input
        value={name}
        onChange={(e) => {
          nameTouchedRef.current = true;
          setName(e.target.value);
        }}
        placeholder={t("engineProfiles.fields.namePlaceholder")}
        required
        // 整页档在手机上：一进页面就弹键盘会盖住下面的分组。
        autoFocus={presentation !== "page"}
      />
    </label>
  );

  const bindingField = consumesAgentreProvider(type) ? (
    <ModelBindingSection
      type={type}
      providers={filteredProviders}
      value={effectiveLlmProviderKey}
      modelKey={llmModelKey}
      onTargetChange={({ providerKey, modelKey }) => {
        setLlmProviderKey(providerKey);
        setLlmModelKey(modelKey);
      }}
      invalid={mainTargetInvalid}
      piAgentModelMissing={piAgentModelMissing}
      editing={!!editing}
      onOpenLlmProviders={onOpenLlmProviders}
      catalog={targetCatalog}
      catalogLoading={catalogLoading}
      catalogError={catalogError}
      routes={routes}
      onRoutesChange={setRoutes}
      customModel={defaultModel}
      onCustomModelChange={setDefaultModel}
      cliCatalog={cliModels.catalog}
      cliModelsLoading={cliModels.loading}
      onRefreshCLIModels={cliModels.refresh}
      resolvedMainTarget={resolvedMainTarget}
      openPickerOnMount={state.kind === "edit" && !!state.openBinding}
    />
  ) : type === "openclaw" ? (
    <OpenClawSection
      fields={openClaw}
      canEditToken={canEditOpenClawToken && credentialDeviceGateReason === ""}
      hasToken={
        credentialStatus
          ? credentialStatus.openClawTokenSaved
          : (editing?.hasToken ?? false)
      }
      gateMessage={credentialGateNote}
    />
  ) : null;

  const hermesField =
    type === "hermes" ? (
      <HermesFields
        url={hermesUrl}
        onUrlChange={setHermesUrl}
        auth={
          credentialDeviceGateReason !== "" ? (
            <p className="rounded-md bg-field-fill p-3 text-2xs text-muted-foreground">
              {credentialGateNote}
            </p>
          ) : (
            <HermesAuthFields
              provider={hermesAuthProvider}
              onProviderChange={setHermesAuthProvider}
              username={hermesUsername}
              onUsernameChange={setHermesUsername}
              password={hermesPassword}
              onPasswordChange={setHermesPassword}
              userId={hermesUserId}
              providers={hermesProviders}
              providersLoading={hermesProvidersLoading}
              providersError={hermesProvidersError}
              loggingIn={hermesLoggingIn}
              error={hermesAuthError}
              onLogin={() => void handleHermesLogin()}
              onLogout={() => void handleHermesLogout()}
            />
          )
        }
      />
    ) : null;

  const permissionField =
    type === "claudecode" ? (
      <DefaultPermissionModeField
        value={defaultPermissionMode}
        onChange={setDefaultPermissionMode}
        stacked={presentation === "page"}
        // 这颗提示问的是「跑这个 CLI 的是不是另一台机器上的 agentred」。**没有本机的
        // 宿主**（浏览器控制台）从不在本地执行，跑它的一定是别的机器。
        isRemote={!hasLocalDevice}
        // 两条路，宿主有一条就摆按钮：改本地 entries（桌面端手里有 env_json），
        // 或调服务端合并（浏览器读不到 env_json）。后者要有 sync_id，所以只在
        // 编辑既有后端时算数——新建时那条后端还不存在，没得可合。
        canAddIsSandbox={
          canEditEnvJSON || (addIsSandbox != null && editing != null)
        }
        hasIsSandbox={
          addedIsSandbox ||
          envEntries.some(
            (e) => e.key.trim() === "IS_SANDBOX" && e.value.trim() !== "",
          )
        }
        addIsSandboxError={addIsSandboxError}
        onAddIsSandbox={() => {
          if (!canEditEnvJSON) {
            if (!addIsSandbox || !editing) return;
            setAddIsSandboxError("");
            // 服务端合并完只回一句「成了」：env_json 不下发，浏览器读不回这张表，
            // 所以确认态记在本地。它说的是「你刚刚这一下写成了」，那是真的；
            // 重开弹窗回到按钮态，因为那时确实又不知道了。
            void addIsSandbox(editing.syncId)
              .then(() => setAddedIsSandbox(true))
              .catch((err: unknown) =>
                setAddIsSandboxError(messageFromError(err, t)),
              );
            return;
          }
          setEnvEntries((prev) => {
            const idx = prev.findIndex((e) => e.key.trim() === "IS_SANDBOX");
            if (idx >= 0) {
              const next = prev.slice();
              next[idx] = { key: "IS_SANDBOX", value: "1" };
              return next;
            }
            return [...prev, { key: "IS_SANDBOX", value: "1" }];
          });
          // env_json 默认折叠;一键填后展开让用户能看见结果
          setAdvancedOpen(true);
        }}
      />
    ) : null;

  const codexField =
    type === "codex" ? (
      <>
        <SandboxField value={sandbox} onChange={setSandbox} />
        <ApprovalField value={approval} onChange={setApproval} />
      </>
    ) : null;

  const summaryField = (
    <EffectiveConfigSummary
      type={type}
      endpoint={type === "hermes" ? hermesUrl : ""}
      resolvedMainTarget={resolvedMainTarget}
      customModel={defaultModel}
      routes={routes}
      catalog={targetCatalog}
      referenceCount={editing?.agentCount ?? 0}
      saveBlockedReason={effectiveSaveBlockedReason}
      openClawModel={openClaw.defaultModel || openClaw.agentID}
    />
  );

  const reasoningField =
    consumesAgentreProvider(type) && supportsReasoningEffort(type) ? (
      <ReasoningEffortField
        value={reasoningEffort}
        onChange={setReasoningEffort}
      />
    ) : null;

  const envField =
    cliBased && canEditEnvJSON ? (
      <EnvJsonField
        entries={envEntries}
        onChange={setEnvEntries}
        open={advancedOpen}
        onToggle={() => setAdvancedOpen((o) => !o)}
        reservedOffenders={reservedOffenders}
      />
    ) : null;

  const proxyField =
    cliBased && consumesAgentreProvider(type) ? (
      <ProxyNote
        status={gatewayStatus}
        providerLinked={llmProviderKey !== ""}
        onOpenProxySettings={onOpenProxySettings}
      />
    ) : null;

  // 只读的「各设备上」：已存在的配置才有设备情况可判（新建时还没有这份配置）。
  const devicesField = editing ? (
    <EngineProfileDevices
      profileId={editing.id}
      providerName={
        (editing.llmProviderKey ?? "") !== ""
          ? editing.llmProviderName || editing.llmProviderKey
          : undefined
      }
      onOpenDevice={onOpenDevice}
    />
  ) : null;

  const credentialGateBlocked =
    (type === "hermes" || type === "openclaw") &&
    credentialDeviceGateReason !== "";
  const editorTitle =
    state.kind === "edit"
      ? t("engineProfiles.profile.editTitle")
      : t("engineProfiles.profile.createTitle");
  // 字段只列一遍：弹窗按这个顺序平铺，整页档按 group 分进三组（组内保持同一顺序）。
  // 校验摘要不进组 —— 弹窗里它夹在字段中间，整页档压在分组之后。
  const fields: {
    key: string;
    node: React.ReactNode;
    group: EngineProfileEditorGroup["id"] | null;
  }[] = [
    { key: "type", node: typeField, group: "basics" },
    { key: "name", node: nameField, group: "basics" },
    { key: "binding", node: bindingField, group: "basics" },
    { key: "hermes", node: hermesField, group: "basics" },
    { key: "permission", node: permissionField, group: "runtime" },
    { key: "codex", node: codexField, group: "runtime" },
    { key: "summary", node: summaryField, group: null },
    { key: "reasoning", node: reasoningField, group: "runtime" },
    { key: "env", node: envField, group: "advanced" },
    { key: "proxy", node: proxyField, group: "runtime" },
    { key: "devices", node: devicesField, group: "advanced" },
  ];
  const pageGroups: EngineProfileEditorGroup[] = (
    ["basics", "runtime", "advanced"] as const
  ).map((id) => ({
    id,
    fields: fields.filter((field) => field.group === id),
  }));
  const busy = submitting;
  const footer = (
    <EngineProfileEditorFooter
      saveResult={saveResult}
      testResult={testResult}
      testing={testing}
      submitting={submitting}
      piAgentModelMissing={piAgentModelMissing}
      credentialGateBlocked={credentialGateBlocked}
      actionsInHeader={presentation === "page"}
      submitDisabled={submitDisabled}
      onTest={handleTest}
      onCancelTest={handleCancelTest}
      onClose={onClose}
    />
  );

  return (
    <>
      {presentation === "page" ? (
        // 整页档：同一批字段按 基本 / 运行方式 / 高级 分组；校验摘要压在分组之后，
        // 让「为什么存不了」紧挨着底栏的测试结果。
        <EngineProfileEditorPage
          title={editorTitle}
          onClose={onClose}
          onSubmit={handleSubmit}
          busy={busy}
          saveDisabled={submitDisabled}
          saving={submitting}
          groups={pageGroups}
          summary={summaryField}
          footer={footer}
        />
      ) : (
        <DialogShell
          open={open}
          onOpenChange={(o) => (!o ? onClose() : undefined)}
          onSubmit={handleSubmit}
          // 写请求在飞（保存 / 往远端同步供应商）时不可关闭：关掉只会让人以为没提交。
          busy={busy}
          dirty={hasDraft}
        >
          <DialogShellHeader
            title={editorTitle}
            subtitle={t("engineProfiles.editor.description")}
            onClose={onClose}
            busy={busy}
          />
          <DialogShellBody className="flex flex-col gap-4">
            {/* 用户第一次动表单的那一刻记下基线（捕获阶段，早于这次改动落进 state）。 */}
            <div
              className="contents"
              onInputCapture={markTouched}
              onChangeCapture={markTouched}
              onClickCapture={markTouched}
              onKeyDownCapture={markTouched}
            >
              {fields.map((field) => (
                <React.Fragment key={field.key}>{field.node}</React.Fragment>
              ))}
            </div>
          </DialogShellBody>
          <DialogShellFooter stack>{footer}</DialogShellFooter>
        </DialogShell>
      )}
    </>
  );
}

function ProxyNote({
  status,
  providerLinked,
  onOpenProxySettings,
}: {
  status: httpgateway.GatewayStatus | null;
  providerLinked: boolean;
  onOpenProxySettings?: () => void;
}) {
  const { t } = useTranslation();
  // 未关联 provider 时 CLI 走自身登录，本地代理不参与，无需提示其状态。
  if (!providerLinked) {
    return (
      <div className="flex items-center gap-2 rounded-md bg-field-fill px-3 py-2 text-2xs text-muted-foreground">
        <span
          className="size-1.5 shrink-0 rounded-full bg-muted-foreground"
          aria-hidden="true"
        />
        <span className="min-w-0 flex-1 truncate">
          {t("engineProfiles.proxy.unlinked")}
        </span>
      </div>
    );
  }

  const running = status?.status === "running";
  const label = running
    ? status?.listenURL || "127.0.0.1"
    : t("engineProfiles.proxy.notRunning");
  return (
    <div
      className={cn(
        "flex items-center gap-2 rounded-md px-3 py-2 text-2xs",
        running
          ? "bg-primary-soft text-primary-text"
          : "bg-secondary text-muted-foreground",
      )}
    >
      <span
        className={cn(
          "size-1.5 shrink-0 rounded-full",
          running ? "bg-status-running" : "bg-muted-foreground",
        )}
        aria-hidden="true"
      />
      <span className="min-w-0 flex-1 truncate">
        {running
          ? t("engineProfiles.proxy.running", { url: label })
          : t("engineProfiles.proxy.stopped", {
              label,
              reasonSuffix: status?.reason ? ` · ${status.reason}` : "",
            })}
      </span>
      {onOpenProxySettings ? (
        <button
          type="button"
          onClick={onOpenProxySettings}
          className="inline-flex shrink-0 items-center gap-1 font-medium underline-offset-2 hover:underline"
        >
          {t("engineProfiles.proxy.openSettings")}
          <ExternalLink className="size-3" aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
}

// 引擎配置删除确认里「受影响的成员与部门」：它们改为跟随上一级，要在点删除前让人看见。
type ReferencesState =
  | { kind: "loading" }
  | { kind: "ready"; references: EngineReferencesView }
  | { kind: "failed" };

function DeleteReferences({
  engineProfileId,
  references,
}: {
  engineProfileId: number;
  references: EngineProfilePorts["references"];
}) {
  const { t } = useTranslation();
  const [state, setState] = React.useState<ReferencesState>({
    kind: "loading",
  });
  React.useEffect(() => {
    let cancelled = false;
    references(engineProfileId).then(
      (value) => {
        if (!cancelled) setState({ kind: "ready", references: value });
      },
      () => {
        if (!cancelled) setState({ kind: "failed" });
      },
    );
    return () => {
      cancelled = true;
    };
  }, [engineProfileId, references]);

  if (state.kind === "loading") return null;
  if (state.kind === "failed")
    return (
      <p role="alert" className="px-6 text-xs text-destructive-text">
        {t("engineProfiles.profile.deleteDialog.referencesFailed")}
      </p>
    );
  const { agents, departments } = state.references;
  if (agents.length === 0 && departments.length === 0) return null;
  const groups = [
    {
      key: "agents",
      label: t("engineProfiles.profile.deleteDialog.agents"),
      items: agents,
    },
    {
      key: "departments",
      label: t("engineProfiles.profile.deleteDialog.departments"),
      items: departments,
    },
  ].filter((group) => group.items.length > 0);
  return (
    <div className="flex flex-col gap-2 px-6 text-xs">
      <p className="text-muted-foreground">
        {t("engineProfiles.profile.deleteDialog.referencesIntro")}
      </p>
      {groups.map((group) => (
        <div key={group.key} className="flex flex-col gap-1">
          <span className="font-medium">{group.label}</span>
          <ul className="flex flex-col gap-0.5 text-muted-foreground">
            {group.items.map((item) => (
              <li key={item.id} data-selectable-text="true">
                {item.name}
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  );
}

function DeleteDialog({
  backend,
  engineProfiles,
  onCancel,
  onConfirmed,
  onError,
}: {
  backend: EngineProfile;
  engineProfiles: EngineProfilePorts;
  onCancel: () => void;
  onConfirmed: () => Promise<void> | void;
  onError: (failure: FailureNotice) => void;
}) {
  const { DeleteEngineProfile } = useEngineSettingsBridge();
  const { t } = useTranslation();
  const [submitting, setSubmitting] = React.useState(false);
  return (
    <DialogShell
      open
      onOpenChange={(o) => (!o ? onCancel() : undefined)}
      size="sm"
      danger
    >
      <DialogShellHeader
        title={t("engineProfiles.profile.deleteDialog.title")}
        subtitle={t("engineProfiles.profile.deleteDialog.description", {
          name: backend.name,
        })}
        danger
        onClose={onCancel}
      />
      <DialogShellBody>
        <DeleteReferences
          engineProfileId={backend.id}
          references={engineProfiles.references}
        />
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          variant="outline"
          onClick={onCancel}
          disabled={submitting}
        >
          {t("common.cancel")}
        </Button>
        <Button
          type="button"
          variant="destructive"
          disabled={submitting}
          onClick={async () => {
            setSubmitting(true);
            try {
              await DeleteEngineProfile({
                id: backend.id,
              } as engine_profile_svc.DeleteEngineProfileRequest);
              await onConfirmed();
            } catch (err) {
              onError(
                failureNotice(t("engineProfiles.flash.deleteFailed"), err, t),
              );
            } finally {
              setSubmitting(false);
            }
          }}
        >
          {t("common.delete")}
        </Button>
      </DialogShellFooter>
    </DialogShell>
  );
}

// newRequestId 为一次 Test 调用分配 uuid；优先用 crypto.randomUUID，
// 老环境（理论上不会在 wails webview 出现）回落到 Math.random 拼接。
function newRequestId(): string {
  if (
    typeof crypto !== "undefined" &&
    typeof crypto.randomUUID === "function"
  ) {
    return crypto.randomUUID.call(crypto);
  }
  return `req-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

// isLoopbackHostname 与 Go 侧 loopback 形状检查同口径（见 openclaw-validation）。
