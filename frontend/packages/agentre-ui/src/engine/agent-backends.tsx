import * as React from "react";
import { useUiTranslation as useTranslation } from "../i18n";
import { ExternalLink, Loader2, Plus, Radar } from "lucide-react";
import { toast } from "sonner";

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
} from "../ui/dialog-shell";
import { Input } from "../ui/input";
import { StatusMark } from "../ui/status-mark";
import { cn } from "../lib/utils";
import { useTouch } from "../ui/touch";

import {
  accountDeviceOptions,
  failureNotice,
  messageFromError,
  type DeviceOption,
} from "./agent-backends-utils";
import { agent_backend_svc, httpgateway } from "./port-bridge";
import { useEngineSettingsBridge } from "./port-bridge";
import type {
  AccountDeviceView,
  EngineProfilePorts,
  EngineReferencesView,
  EngineSettingsPorts,
  HermesAuthProviderView,
} from "./ports";
import {
  EngineSettingsPortsProvider,
  useEngineSettingsPorts,
} from "./ports-context";
import { LoadFailureNotice } from "./llm-provider-models/load-failure";
import { AgentBackendsEmptyState, BackendRow } from "./agent-backends-list";
import { useModelTargetCatalog } from "./model-target-picker";
import { OPENCLAW_SESSION_MODE } from "./openclaw-validation";
import { isLoopbackHostname, openClawDraftIssue } from "./openclaw-validation";
import {
  BackendTypePicker,
  BackendTypeReadonly,
  EffectiveConfigSummary,
  FlashBanner,
} from "./agent-backends-badges";
import {
  ApprovalField,
  CliPathField,
  DefaultPermissionModeField,
  EnvJsonField,
  HermesAuthFields,
  HermesFields,
  ModelBindingSection,
  ReasoningEffortField,
  SandboxField,
} from "./agent-backends-fields";
import {
  consumesAgentreProvider,
  isCLIPathBackend,
  isCliBackend,
  reservedEnvKeysFor,
  supportsReasoningEffort,
  type ApprovalValue,
  type Backend,
  type BackendType,
  type ClaudeTier,
  type EnvEntry,
  type FailureNotice,
  type FlashState,
  type Provider,
  type ReasoningEffortValue,
  type RouteTarget,
  type SandboxValue,
} from "./agent-backends-shared";
import { persistedDeviceIdForSelection } from "./device-identity";

// BackendEditor 的实现分在 ./backend-editor/ 下：草稿整形与远端体检是纯函数，
// 三族状态（CLI 探测 / 运行设备 / OpenClaw 字段）各自成 hook，字段组与两个弹窗是
// 只吃 props 的组件。这里只留装配。
import { DeviceField } from "./backend-editor/device-field";
import { EngineProfileDevices } from "./engine-profile-devices";
import {
  backendTestErrorMessage,
  buildBackendDraft,
  emptyRoutes,
  hermesErrorMessage,
  matchingProviders,
  openClawProbeErrorMessage,
  parseRoutes,
  safeParseEnv,
  saveBackendDraft,
  supportsCLIModel,
  type BackendDraft,
} from "./backend-editor/draft";
import {
  credentialDeviceGate,
  credentialGateMessage,
} from "./backend-editor/credential-gate";
import { BackendEditorFooter } from "./backend-editor/editor-footer";
import {
  BackendEditorPage,
  type BackendEditorGroup,
} from "./backend-editor/editor-page";
import type { EditorState } from "./backend-editor/editor-types";
import { OpenClawSection } from "./backend-editor/openclaw-section";
import { useBackendCredentialStatus } from "./backend-editor/use-credential-status";
import {
  inspectRemoteDraft,
  remoteTargetIssueMessage,
} from "./backend-editor/remote-draft-inspection";
import { computeSaveValidation } from "./backend-editor/save-validation";
import { useBackendDevices } from "./backend-editor/use-backend-devices";
import { useCliProbes } from "./backend-editor/use-cli-probes";
import { useOpenClawFields } from "./backend-editor/use-openclaw-fields";
import { useRemoteProviderCatalog } from "./backend-editor/use-remote-provider-catalog";
import { useCLIModels } from "./backend-editor/use-cli-models";
import type { ListCliModels } from "./model-target-picker/cli-models";

type AgentBackendsPanelProps = {
  // CLI 目录的宿主查询端口，传输与设备路由不进入共享组件。
  listCLIModels?: ListCliModels;
  onOpenLlmProviders?: () => void;
  onOpenProxySettings?: () => void;
  // 页头由宿主渲染，面板把自己的页级操作（自动识别 / 新建后端）交进去：按钮要落在
  // H1 行，而它们开的创建弹窗、扫描进行态仍归面板持有。
  renderHeader?: (actions: React.ReactNode) => React.ReactNode;
  // 宿主在得知账号数据有同步变化时换一个新值：面板经端口重拉清单，已打开的编辑弹窗
  // 保留用户正在编辑的内容。首次挂载时的值不触发额外拉取。
  refreshSignal?: number | string;
  // 编辑器整页档（手机）：宿主自己管列表页与编辑页之间的导航，面板一次只渲染其中
  // 一层——list 只有清单，「编辑 / 换绑 / 新建」不再开弹窗而是以目标调 onSelect；
  // editor 只有 selectedId 指向的那张整屏编辑页（"new" 为新建），✕ 与保存成功后以
  // null 调 onSelect，目标不在清单里时同样以 null 调。不传 layer 时仍是今天的清单 +
  // 编辑弹窗。宿主在两层之间保持同一个面板实例，编辑页读不到 CLI 路径而退回清单时，
  // 清单上的失败提示条才留得住。
  layer?: "list" | "editor";
  selectedId?: BackendEditorTarget | null;
  onSelect?: (target: BackendEditorTarget | null) => void;
  // 编辑弹窗的草稿保护，宿主显式开启：表单被改过之后点遮罩不关窗（Esc 与 × 照常）。
  // 不传时点遮罩照旧关窗。保存 / 同步供应商期间不可关闭与它无关，那是默认行为。
  guardDraft?: boolean;
  // 引擎配置宿主：编辑框「各设备上」里点一台设备，宿主打开「设备」页并展开它。
  // 缺席时那一节只读。
  onOpenDevice?: (fingerprint: string) => void;
  // 宿主别处的「新建」入口（如组织页引擎选择弹层的「新建引擎配置」）：每个新值开一次
  // 新建编辑框，挂载时带着的值也算；同一个值不重开。不传则没有这条入口。
  createRequest?: number;
};

type BackendEditorTarget = number | "new";

// 宿主传进来的那一份端口只覆盖本面板的子树：两个面板同时挂载时各用各的，
// 与谁最后渲染无关。
export function AgentBackendsPanel({
  ports,
  ...props
}: AgentBackendsPanelProps & { ports: EngineSettingsPorts }) {
  return (
    <EngineSettingsPortsProvider ports={ports}>
      <AgentBackendsPanelBody {...props} />
    </EngineSettingsPortsProvider>
  );
}

function AgentBackendsPanelBody({
  listCLIModels,
  onOpenLlmProviders,
  onOpenProxySettings,
  renderHeader,
  refreshSignal,
  layer,
  selectedId,
  onSelect,
  guardDraft = false,
  onOpenDevice,
  createRequest,
}: AgentBackendsPanelProps) {
  const ports = useEngineSettingsPorts();
  // 宿主接了 engineProfiles 端口 = 引擎配置形态：行上没有设备，不做 CLI 自动识别，
  // 编辑框去掉「运行设备」「CLI 路径」、补「各设备上」。
  const engineProfiles = ports.engineProfiles;
  const profileMode = engineProfiles !== undefined;
  const {
    CancelTestAgentBackend,
    ListAgentBackends,
    ListLLMProviders,
    ScanAndCreateAgentBackends,
    ServerListDevices,
    TestAgentBackend,
    TestOpenClawAgentBackend,
  } = useEngineSettingsBridge();
  const { t } = useTranslation();
  // 宿主有没有「本机」这个指代对象，全靠 localDeviceFingerprint 端口在不在席
  // （规格决策 4）。桌面端接了它：本地是一个可选项，页级扫描默认就扫本机；浏览器
  // 没接：既没有「本地」项，扫描也必须先点名一台机器。
  const hasLocalDevice = Boolean(ports.localDeviceFingerprint);
  const [backends, setBackends] = React.useState<Backend[]>([]);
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
  const [pendingDelete, setPendingDelete] = React.useState<Backend | null>(
    null,
  );
  // 清单顶部的提示条只承载定位不到某一行的失败；成功一律 toast。
  const [flash, setFlash] = React.useState<FailureNotice | null>(null);
  // 行内测试的失败贴在那一行下面，直到这一行再测一次。
  const [rowTestFailure, setRowTestFailure] = React.useState<
    ({ backendId: number } & FailureNotice) | null
  >(null);
  const [testingId, setTestingId] = React.useState<number | null>(null);
  const [scanning, setScanning] = React.useState(false);
  // 页级扫描的候选机器；只有没有本机可扫的宿主才需要它。
  const [scanTargets, setScanTargets] = React.useState<DeviceOption[]>([]);
  // 当前正在跑的 TestAgentBackend 的 requestId；用户点取消时拿它去后端 CancelTest。
  // 用 ref 而不是 state，避免 await TestAgentBackend 拿到的是闭包里的旧值。
  const testReqIdRef = React.useRef<string | null>(null);

  function reportRowTest(
    res: agent_backend_svc.TestBackendResponse,
    backend: Backend,
  ) {
    if (res.ok) {
      toast.success(
        t("agentBackends.test.passed", {
          latency: res.latencyMs,
          message: res.message,
        }),
      );
      return;
    }
    const raw = res.message ?? "";
    const text = backendTestErrorMessage(backend.type, res.code ?? "", raw, t);
    // 认得错误码的类型给出的是本地化事实句，那一句就是全部（协议原文不上屏）；
    // 认不得时拿回来的就是后端原话，它只进详情，正文用通用句。
    setRowTestFailure(
      text === raw
        ? {
            backendId: backend.id,
            text: t("agentBackends.flash.testFailed"),
            detail: raw,
          }
        : { backendId: backend.id, text },
    );
  }

  async function openEditor(backend: Backend, openBinding = false) {
    if (layer !== undefined) {
      // 整页档由宿主切到编辑层再开编辑器：「换绑定」的意图在这里记下，开页时带上。
      bindingIntentRef.current = openBinding ? backend.id : null;
      onSelect?.(backend.id);
      return;
    }
    const cliPath =
      (await ports.cliPath?.get(backend.syncId, backend.deviceId ?? "")) ?? "";
    setEditor({ kind: "edit", backend, cliPath, openBinding });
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

  async function handleTestRow(backend: Backend) {
    if (testingId !== null) return;
    const requestId = newRequestId();
    testReqIdRef.current = requestId;
    setTestingId(backend.id);
    setRowTestFailure(null);
    try {
      const request = {
        id: backend.id,
        useDraft: false,
        type: "",
        name: "",
        llmProviderKey: "",
        cliPath: "",
        requestId,
      } as agent_backend_svc.TestBackendRequest;
      const res =
        backend.type === "openclaw"
          ? await TestOpenClawAgentBackend(request, "")
          : await TestAgentBackend(request);
      // 用户在等待期间点了取消 → testReqIdRef 已被清掉，丢弃 stale 响应。
      if (testReqIdRef.current !== requestId) return;
      reportRowTest(res, backend);
    } catch (err) {
      if (testReqIdRef.current !== requestId) return;
      setRowTestFailure({
        backendId: backend.id,
        ...failureNotice(t("agentBackends.flash.testFailed"), err, t),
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
    // 那个 await TestAgentBackend 还会返回，但 stale 检测会丢弃它。
    testReqIdRef.current = null;
    setTestingId(null);
    try {
      await CancelTestAgentBackend({
        requestId,
      } as agent_backend_svc.CancelTestBackendRequest);
    } catch {
      // best effort — 后端不响应 cancel 也别刷红 flash。
    }
  }

  // 扫的是哪台机器不能由巧合决定：没有本机可扫时，device 是用户当场点名的那台，
  // 结论也就按 (设备, 类型) 来读——同一类型在别的机器上已有后端，不构成在这台上
  // 跳过的理由（规格决策 13，跳过的判定在宿主侧）。
  async function handleSetAccountDefault(backend: Backend) {
    if (!engineProfiles) return;
    try {
      await engineProfiles.setAccountDefault(backend.id);
    } catch (err) {
      setFlash(
        failureNotice(
          t("agentBackends.profile.setAccountDefaultFailed"),
          err,
          t,
        ),
      );
      return;
    }
    await reload({ quiet: true });
  }

  async function handleAutoScan(device?: DeviceOption) {
    if (scanning) return;
    setScanning(true);
    setFlash(null);
    const onDevice = (text: string) =>
      device
        ? t("agentBackends.autoScan.onDevice", {
            device: device.name,
            message: text,
          })
        : text;
    try {
      const res = await ScanAndCreateAgentBackends(device?.value);
      const results = res?.results ?? [];

      const created = results.filter((r) => r.created);
      const skipped = results.filter((r) => r.skipped);
      const foundAny = results.some((r) => r.found);

      if (created.length > 0) {
        const createdNames = created.map((r) => r.name).join(", ");
        if (skipped.length > 0) {
          const skippedNames = skipped.map((r) => r.name).join(", ");
          toast.success(
            onDevice(
              t("agentBackends.autoScan.partialFound", {
                createdCount: created.length,
                createdNames,
                skippedCount: skipped.length,
                skippedNames,
              }),
            ),
          );
        } else {
          toast.success(
            onDevice(
              t("agentBackends.autoScan.created", {
                count: created.length,
                names: createdNames,
              }),
            ),
          );
        }
        await reload();
      } else if (skipped.length > 0) {
        const names = skipped.map((r) => r.name).join(", ");
        toast.success(
          onDevice(
            t("agentBackends.autoScan.skipped", {
              count: skipped.length,
              names,
            }),
          ),
        );
      } else if (!foundAny) {
        setFlash({ text: onDevice(t("agentBackends.autoScan.nothingFound")) });
      }
    } catch (err) {
      setFlash(
        failureNotice(onDevice(t("agentBackends.flash.scanFailed")), err, t),
      );
    } finally {
      setScanning(false);
    }
  }

  const reload = React.useCallback(
    async (options?: { quiet?: boolean }) => {
      // quiet：后台刷新（同步信号）不把清单换成加载态，免得每次同步都闪一下。
      if (!options?.quiet) setLoading(true);
      try {
        const [b, p] = await Promise.all([
          ListAgentBackends(),
          ListLLMProviders(),
        ]);
        setBackends(b?.items ?? []);
        setProviders(p?.items ?? []);
        setLoadFailed(false);
      } catch (err) {
        setLoadFailed(true);
        if (!touchRef.current) {
          setFlash(failureNotice(t("agentBackends.flash.loadFailed"), err, t));
        } else if (backendsRef.current.length > 0) {
          // 清单为空时只靠原位说明；还有旧清单时补一条条幅，且只说人话、不带原文详情。
          setFlash({ text: t("agentBackends.flash.loadFailed") });
        }
      } finally {
        setLoading(false);
      }
    },
    [ListAgentBackends, ListLLMProviders, t],
  );

  React.useEffect(() => {
    let mounted = true;
    Promise.all([ListAgentBackends(), ListLLMProviders()])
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
          setFlash(failureNotice(t("agentBackends.flash.loadFailed"), err, t));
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
  }, [ListAgentBackends, ListLLMProviders]);

  const lastRefreshSignalRef = React.useRef(refreshSignal);
  React.useEffect(() => {
    if (Object.is(lastRefreshSignalRef.current, refreshSignal)) return;
    lastRefreshSignalRef.current = refreshSignal;
    void reload({ quiet: true });
  }, [refreshSignal, reload]);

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
  const getCliPath = ports.cliPath?.get;
  const pageTargetRef = React.useRef<BackendEditorTarget | null>(null);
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
    void (async () => {
      let cliPath: string;
      try {
        cliPath =
          (await getCliPath?.(backend.syncId, backend.deviceId ?? "")) ?? "";
      } catch (err) {
        // 读不到这台机器上的 CLI 路径覆盖就不开编辑页：按空值开的话，一次保存会把
        // 原有的覆盖清掉。退回清单，由清单上的 flash 说明原因。
        if (pageTargetRef.current !== backend.id) return;
        pageTargetRef.current = null;
        setFlash(
          failureNotice(t("agentBackends.flash.cliPathReadFailed"), err, t),
        );
        onSelect?.(null);
        return;
      }
      // 等待期间宿主换了目标：丢弃这次应答。
      if (pageTargetRef.current !== backend.id) return;
      setEditor({ kind: "edit", backend, cliPath, openBinding });
    })();
  }, [layer, selectedId, loading, visibleBackends, getCliPath, onSelect, t]);

  // 没有本机可扫的宿主要先点名一台机器，候选就是账号里的执行端设备。
  // 有本机的宿主不拉这份清单：桌面端的 ServerListDevices 内部会写库收编设备，
  // 为了一个用不上的菜单在页面挂载时触发那次写入是没有道理的。
  React.useEffect(() => {
    if (hasLocalDevice) return;
    let cancelled = false;
    void (async () => {
      const rows = await ServerListDevices().catch(
        () => [] as AccountDeviceView[],
      );
      if (!cancelled) setScanTargets(accountDeviceOptions(rows ?? []));
    })();
    return () => {
      cancelled = true;
    };
  }, [ServerListDevices, hasLocalDevice]);

  const scanButton = (
    <Button
      type="button"
      size="sm"
      variant="outline"
      className="h-[30px] gap-1.5 px-3 text-xs"
      onClick={hasLocalDevice ? () => void handleAutoScan() : undefined}
      disabled={scanning}
      title={t("agentBackends.autoScan.buttonTitle")}
    >
      {scanning ? (
        <Loader2
          className="size-3.5 animate-spin"
          data-icon="inline-start"
          aria-hidden="true"
        />
      ) : (
        <Radar
          className="size-3.5"
          data-icon="inline-start"
          aria-hidden="true"
        />
      )}
      {scanning
        ? t("agentBackends.autoScan.scanning")
        : t("agentBackends.autoScan.button")}
    </Button>
  );

  // 页级操作落在 H1 行。「新建后端」在空态下让位给空态自带的 CTA——全页始终只有一个
  // 新建入口；「自动识别」恰恰在空态最有用，所以一直留在标题行。
  const headerActions = (
    <>
      {profileMode ? null : hasLocalDevice ? (
        scanButton
      ) : (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>{scanButton}</DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuLabel>
              {t("agentBackends.autoScan.pickDevice")}
            </DropdownMenuLabel>
            {scanTargets.length === 0 ? (
              <DropdownMenuItem disabled>
                {t("agentBackends.device.noneAvailable")}
              </DropdownMenuItem>
            ) : (
              scanTargets.map((device) => (
                <DropdownMenuItem
                  key={device.value}
                  onSelect={() => void handleAutoScan(device)}
                >
                  {device.name}
                  {device.online ? null : (
                    <StatusMark state="offline" className="size-3" />
                  )}
                </DropdownMenuItem>
              ))
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      {loading || visibleBackends.length === 0 ? null : (
        <Button
          type="button"
          size="sm"
          data-testid="agent-backend-create"
          className="h-[30px] gap-1.5 px-3 text-xs"
          onClick={openCreate}
        >
          <Plus data-icon="inline-start" aria-hidden="true" />
          {profileMode
            ? t("agentBackends.profile.add")
            : t("agentBackends.page.add")}
        </Button>
      )}
    </>
  );

  const editorNode =
    editor.kind !== "closed" ? (
      <BackendEditor
        // 整页档里宿主可以直接从一个目标换到另一个，换目标就是换一张新表。
        key={editor.kind === "edit" ? editor.backend.id : editor.kind}
        // 引擎配置的 id 与旧后端不是同一个空间：配置形态只走配置自己的目录端口。
        listCLIModels={
          profileMode ? engineProfiles.listCLIModels : listCLIModels
        }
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
        // CLI 路径与 Gateway token 都是「只存在于那台机器上」的东西：前者是
        // 按设备的可执行文件覆盖，后者进的是本机安全存储。宿主没有对应端口就
        // 意味着它既写不进也读不回 —— 那就别把框摆出来让人白填一次。
        canEditCliPath={Boolean(ports.cliPath)}
        canEditOpenClawToken={Boolean(
          editor.kind === "edit"
            ? ports.updateOpenClawBackend
            : ports.createOpenClawBackend,
        )}
        hasLocalDevice={hasLocalDevice}
        profileMode={profileMode}
        onOpenDevice={onOpenDevice}
        presentation={layer === "editor" ? "page" : "dialog"}
        guardDraft={guardDraft}
      />
    ) : null;

  if (layer === "editor") {
    // 编辑页还没装上（清单在取、或这台机器的 CLI 路径在读）时占住整页：宿主在这一层
    // 不画自己的页头，空着就是一块没有出口的白屏。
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
        <div className="flex min-w-0 flex-col">
          {loading ? (
            <div className="flex items-center justify-center gap-2 px-4 py-6 text-xs text-muted-foreground">
              <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
              {t("common.loading")}
            </div>
          ) : visibleBackends.length === 0 && loadFailed && touch ? (
            <LoadFailureNotice
              testId="backend-load-failure"
              title={t("agentBackends.loadFailed.title")}
              description={t("agentBackends.loadFailed.description")}
              onRetry={() => void reload()}
            />
          ) : visibleBackends.length === 0 ? (
            <AgentBackendsEmptyState
              onCreate={openCreate}
              onOpenLlmProviders={onOpenLlmProviders}
              engineProfile={profileMode}
            />
          ) : (
            <div
              role="list"
              aria-label={
                profileMode
                  ? t("agentBackends.profile.listAriaLabel")
                  : t("agentBackends.list.ariaLabel")
              }
              className="flex min-w-0 flex-col"
            >
              {visibleBackends.map((b) => (
                <BackendRow
                  key={b.id}
                  backend={b}
                  hasLocalDevice={hasLocalDevice}
                  testing={testingId === b.id}
                  testDisabled={testingId !== null}
                  testFailure={
                    rowTestFailure?.backendId === b.id ? rowTestFailure : null
                  }
                  onTest={() => handleTestRow(b)}
                  onCancelTest={handleCancelRow}
                  onEdit={() => void openEditor(b)}
                  onChangeBinding={() => void openEditor(b, true)}
                  onDelete={() => setPendingDelete(b)}
                  touch={layer === "list"}
                  engineProfile={profileMode}
                  onSetAccountDefault={() => void handleSetAccountDefault(b)}
                />
              ))}
            </div>
          )}
        </div>

        {layer === undefined ? editorNode : null}

        {pendingDelete ? (
          <DeleteDialog
            backend={pendingDelete}
            engineProfiles={engineProfiles}
            onCancel={() => setPendingDelete(null)}
            onConfirmed={async () => {
              setPendingDelete(null);
              toast.success(t("agentBackends.flash.deleted"));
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

function BackendEditor({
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
  canEditCliPath,
  canEditOpenClawToken,
  hasLocalDevice,
  profileMode,
  onOpenDevice,
  presentation = "dialog",
  guardDraft = false,
}: {
  listCLIModels?: ListCliModels;
  state: EditorState;
  providers: Provider[];
  onClose: () => void;
  onSaved: (message: string) => Promise<void> | void;
  onOpenProxySettings?: () => void;
  onOpenLlmProviders?: () => void;
  canEditEnvJSON: boolean;
  addIsSandbox?: (backendSyncId: string) => Promise<void>;
  canCreateBuiltin: boolean;
  supportedBackendTypes?: readonly BackendType[];
  canEditCliPath: boolean;
  canEditOpenClawToken: boolean;
  hasLocalDevice: boolean;
  // 引擎配置形态：没有「运行设备」「CLI 路径」两个字段，编辑已有配置时末尾补「各设备上」。
  profileMode: boolean;
  onOpenDevice?: (fingerprint: string) => void;
  // page：手机上的整屏编辑页（见 ./backend-editor/editor-page）；字段与保存同一份。
  presentation?: "dialog" | "page";
  // 弹窗档的草稿保护（宿主开启）：表单被改过之后点遮罩不关窗。
  guardDraft?: boolean;
}) {
  const bridge = useEngineSettingsBridge();
  const {
    CancelTestAgentBackend,
    GetGatewayStatus,
    RemoteDeviceListProviders,
    ResolveAgentBackendCLIPath,
    TestAgentBackend,
    TestOpenClawAgentBackend,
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
  const [name, setName] = React.useState(editing?.name ?? "");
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
    (editing?.sandbox as SandboxValue) ?? "",
  );
  const [approval, setApproval] = React.useState<ApprovalValue>(
    (editing?.approval as ApprovalValue) ?? "",
  );
  const [envEntries, setEnvEntries] = React.useState<EnvEntry[]>(() =>
    safeParseEnv(editing?.envJson ?? ""),
  );
  const [reasoningEffort, setReasoningEffort] =
    React.useState<ReasoningEffortValue>(
      (editing?.reasoningEffort as ReasoningEffortValue) || "",
    );
  const [defaultPermissionMode, setDefaultPermissionMode] =
    React.useState<string>(editing?.defaultPermissionMode || "");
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
  const loginHermesBackend = ports.loginHermesBackend;
  const logoutHermesBackend = ports.logoutHermesBackend;
  const openClaw = useOpenClawFields(editing);
  const deviceState = useBackendDevices({
    stateKind: state.kind,
    hasLocalDevice,
    initialDeviceId: editing?.deviceId ?? "",
    bridge,
    t,
  });
  const deviceId = deviceState.deviceId;
  const remoteExecution = deviceState.remoteExecution;
  // CLI 探测吃的是「当前选中的运行设备」，所以必须排在设备那一族之后。
  const cli = useCliProbes({
    stateKind: state.kind,
    initialCliPath: state.kind === "edit" ? (state.cliPath ?? "") : "",
    type,
    deviceId,
    backendSyncId: editing?.syncId,
    getCliOverlay: ports.cliPath?.get,
    resolveCliPath: ResolveAgentBackendCLIPath,
    t,
  });
  const cliModels = useCLIModels({
    backendId: editing?.id,
    // CLI 自带模型段按 backendType 通用渲染（spec 2026-10-26 决策 7），不再只认 Claude Code。
    enabled: supportsCLIModel(type),
    listCLIModels,
    configurationChanged:
      Boolean(editing) &&
      (deviceId !== (editing?.deviceId ?? "") ||
        cli.cliPath !== cli.storedCliPath ||
        JSON.stringify(envEntries) !==
          JSON.stringify(safeParseEnv(editing?.envJson ?? ""))),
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

  // 没被用户敲过的名称跟着「设备 · 类型」走，省掉一次手输。
  // 只有 CLI 引擎带设备前缀 —— 它们才能派到远端；内置 / 网关直接用类型名。
  function defaultBackendName(bt: BackendType, dev: string): string {
    // 引擎配置不属于某台设备：默认名就是运行时名（规格「引擎配置」）。
    if (profileMode || !isCliBackend(bt))
      return t(`agentBackends.backendType.${bt}.label`);
    // 还没点名机器、宿主又没有本机可指代：名字里不塞一台不存在的机器。
    if (dev === "" && !hasLocalDevice)
      return t(`agentBackends.backendType.${bt}.label`);
    const deviceName = deviceState.deviceDisplayName(dev);
    return t("agentBackends.name.deviceDefault", {
      device: deviceName,
      name: t(`agentBackends.backendType.${bt}.shortLabel`),
    });
  }

  function handleDeviceChange(nextDeviceId: string) {
    deviceState.setDeviceId(nextDeviceId);
    if (!nameTouchedRef.current) {
      setName(defaultBackendName(type, nextDeviceId));
    }
  }

  function handleTypeChange(nextType: BackendType) {
    setSaveResult(null);
    setType(nextType);
    if (!nameTouchedRef.current) {
      setName(defaultBackendName(nextType, deviceId));
    }
    setLlmProviderKey("");
    setLlmModelKey("");
    setRoutes(emptyRoutes());
    setSandbox("");
    setApproval("");
    setTestResult(null);
    openClaw.resetForType(nextType);
    // 切离 claudecode 时清空 default permission mode / default model：
    // entity.Check 仅放行 claudecode + 非空。
    if (nextType !== "claudecode") {
      setDefaultPermissionMode("");
      setDefaultModel("");
    }
    // hermes 独占参数不跨类型残留（hermesKind.ValidateExtra 会拒入其它类型）。
    setHermesUrl("");
    setHermesAuthProvider("");
    setHermesUserId("");
    setHermesUsername("");
    setHermesPassword("");
    setHermesAuthError("");
    // 切类型时清空 cliPath，避免 claude / codex 两个不同的可执行文件串台。
    cli.setCliPath("");
    cli.setCliProbeMiss(null);
    // create 模式下切到 CLI 类型要把识别到的路径自动填进去；用户随时可手改/清空。
    // edit 模式不渲染选择器，所以这里不会跑；编辑场景只靠 Input 旁的「自动识别」按钮。
    if (state.kind === "create" && isCLIPathBackend(nextType)) {
      const probed = cli.cliProbes[nextType];
      if (probed?.state === "installed") {
        // 打开对话框时那一轮探测已经给出结论，直接复用 —— 远端设备上这能省掉一次真实往返，
        // 而方向键换选项会逐个触发本函数，代价按键盘步数累加。
        cli.setCliPath(probed.path);
      } else if (probed?.state !== "missing") {
        // 只有「还没探完 / 探测失败」才补一发；已知未安装就不用再问一次。
        void (async () => {
          // 新建流程的隐式自动填：静默吞错，远端不可达就当没识别到。
          const path = await cli
            .detectCLIPath(nextType, deviceId)
            .catch(() => null);
          if (path) cli.setCliPath(path);
        })();
      }
    }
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

  const { remoteSupportsFixedModel, remotePickerCatalog } =
    useRemoteProviderCatalog({
      stateKind: state.kind,
      remoteDeviceID: deviceState.remoteDeviceID,
      devices: deviceState.devices,
      listRemoteProviders: RemoteDeviceListProviders,
    });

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

  // 三种否决（未选设备 / 已知但离线 / 不在账号内）在这里收敛成一个判据；Hermes
  // 登录/登出/列提供方与 OpenClaw 存 token/测试都读它，而不是各自现算一遍。
  const credentialDeviceGateReason = credentialDeviceGate({
    hasLocalDevice,
    deviceId,
    selectedDeviceValue: deviceState.selectedDeviceValue,
    localSelectValue: deviceState.localSelectValue,
    deviceOptions: deviceState.deviceOptions,
  });
  const credentialGateNote = credentialGateMessage(
    credentialDeviceGateReason,
    t,
  );
  // 打开编辑器或换绑设备时查一次凭据状态（spec 决策 7：状态不能靠同步字段猜）。
  const credentialStatus = useBackendCredentialStatus({
    type,
    syncId: editing?.syncId ?? "",
    hermesQueryUrl: hermesAuthURL,
    deviceId,
    gate: credentialDeviceGateReason,
    backendCredentialStatus: ports.backendCredentialStatus,
  });
  // 查询结果落地时把它当作真相覆盖掉「从同步字段猜的」初始值；重新登录/登出的
  // 乐观更新发生在这次查询之后，不会被它翻回去（这次查询只在打开/换设备时重跑）。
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
    void listHermesAuthProviders(hermesAuthURL, deviceId)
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
    deviceId,
    credentialDeviceGateReason,
    t,
  ]);

  async function handleHermesLogin() {
    if (!loginHermesBackend || hermesLoggingIn) return;
    if (hermesAuthURL === "" || hermesAuthProvider === "") return;
    if (credentialDeviceGateReason !== "") return;
    setHermesLoggingIn(true);
    setHermesAuthError("");
    try {
      const result = await loginHermesBackend({
        url: hermesAuthURL,
        provider: hermesAuthProvider,
        username: hermesUsername,
        password: hermesPassword,
        deviceId,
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
    if (!logoutHermesBackend) return;
    if (credentialDeviceGateReason !== "") return;
    setHermesAuthError("");
    try {
      await logoutHermesBackend({
        ...(editing ? { id: editing.id } : {}),
        url: hermesAuthURL || hermesUrl.trim(),
        deviceId,
      });
    } catch (err) {
      setHermesAuthError(hermesErrorMessage(err, t));
      return;
    }
    setHermesUserId("");
    setHermesAuthProvider("");
    setHermesPassword("");
  }

  function buildDraft(): BackendDraft {
    return buildBackendDraft({
      type,
      name,
      deviceId,
      llmProviderKey: effectiveLlmProviderKey,
      llmModelKey,
      cliPath: cli.cliPath,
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
  const [openedDraft] = React.useState<BackendDraft | null>(() =>
    state.kind === "edit" ? buildDraft() : null,
  );

  // 「有没有草稿」：用户第一次动表单那一刻的表单内容是基线，之后与它不同才算有。
  // 基线不取挂载那一刻 —— 运行设备、CLI 路径、默认名称都会在打开后自己填进来，
  // 那些不是用户填的；改了又改回去也不算（没有东西会丢）。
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

  function inspectDraft(draft: BackendDraft) {
    return inspectRemoteDraft({
      draft,
      localFingerprint: deviceState.localFingerprint,
      devices: deviceState.devices,
      targetCatalog,
      listRemoteProviders: RemoteDeviceListProviders,
    });
  }

  function saveDraft(draft: BackendDraft) {
    return saveBackendDraft({
      draft,
      baseline: openedDraft && {
        ...openedDraft,
        cliPath: isCLIPathBackend(openedDraft.type)
          ? cli.storedCliPath.trim()
          : "",
      },
      state,
      editing,
      openClawToken: openClaw.token,
      clearOpenClawToken: openClaw.clearToken,
      bridge,
      setCliOverlay: ports.cliPath?.set,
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
        text: t("agentBackends.env.reservedDisabled", {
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
      } as unknown as agent_backend_svc.TestBackendRequest;
      const res =
        type === "openclaw"
          ? await TestOpenClawAgentBackend(request, openClaw.token)
          : await TestAgentBackend(request);
      if (testReqIdRef.current !== requestId) return;
      if (res.ok) {
        if (type === "openclaw") {
          openClaw.applyProbe(res);
        }
        setTestResult({
          kind: "ok",
          text:
            type === "openclaw"
              ? t("agentBackends.openclaw.probePassed", {
                  latency: res.latencyMs,
                })
              : t("agentBackends.test.passed", {
                  latency: res.latencyMs,
                  message: res.message,
                }),
        });
      } else {
        setTestResult({
          kind: "err",
          text: backendTestErrorMessage(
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
        ...failureNotice(t("agentBackends.flash.testFailed"), err, t),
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
      await CancelTestAgentBackend({
        requestId,
      } as agent_backend_svc.CancelTestBackendRequest);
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
        text: t("agentBackends.env.reservedDisabled", {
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
      const draft = buildDraft();
      const inspection = await inspectDraft(draft);
      if (inspection.targetIssue) {
        setSaveResult({
          kind: "err",
          text: remoteTargetIssueMessage(inspection.targetIssue, t),
        });
        return;
      }
      await saveDraft(draft);
    } catch (err) {
      setSaveResult({
        kind: "err",
        ...failureNotice(t("agentBackends.flash.saveFailed"), err, t),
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
    cliPath: cli.cliPath,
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
        <span className="font-medium">{t("agentBackends.fields.type")}</span>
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
      <span className="font-medium">{t("agentBackends.fields.name")}</span>
      <Input
        value={name}
        onChange={(e) => {
          nameTouchedRef.current = true;
          setName(e.target.value);
        }}
        placeholder={t("agentBackends.fields.namePlaceholder")}
        required
        // 整页档在手机上：一进页面就弹键盘会盖住下面的分组。
        autoFocus={presentation !== "page"}
      />
    </label>
  );

  const deviceField = profileMode ? null : (
    <DeviceField
      type={type}
      value={deviceState.selectedDeviceValue}
      onSelect={(v) =>
        handleDeviceChange(
          persistedDeviceIdForSelection(
            v,
            deviceState.localSelectValue,
            deviceState.localFingerprint,
          ),
        )
      }
      hasLocalDevice={hasLocalDevice}
      deviceOptions={deviceState.deviceOptions}
      selectedDeviceKnown={deviceState.selectedDeviceKnown}
      deviceId={deviceId}
      revokedFallbackName={
        editing?.deviceName ||
        deviceState.accountDeviceNames.get(deviceId) ||
        t("agentBackends.device.revoked")
      }
    />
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
      executionLocation={remoteExecution ? deviceId : ""}
      supportsFixedModel={remoteExecution ? remoteSupportsFixedModel : true}
      remoteCatalog={remoteExecution ? remotePickerCatalog : undefined}
      routes={routes}
      onRoutesChange={setRoutes}
      customModel={defaultModel}
      onCustomModelChange={setDefaultModel}
      cliCatalog={cliModels.catalog}
      cliModelsLoading={cliModels.loading}
      onRefreshCLIModels={cliModels.refresh}
      deviceLabel={
        remoteExecution
          ? deviceState.deviceOptions.find(
              (device) => device.value === deviceId,
            )?.name
          : undefined
      }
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

  const cliPathField =
    !profileMode && isCLIPathBackend(type) && canEditCliPath ? (
      <CliPathField
        type={type}
        value={cli.cliPath}
        onChange={(v) => {
          cli.setCliPath(v);
          if (cli.cliProbeMiss) cli.setCliProbeMiss(null);
        }}
        onDetect={cli.handleDetectCli}
        detecting={cli.cliProbing}
        missMessage={cli.cliProbeMiss}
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
        // 这颗提示问的是「跑这个 CLI 的是不是另一台机器上的 agentred」。桌面端
        // 靠 remoteExecution 判；而**没有本机的宿主**（浏览器控制台）从不在本地
        // 执行，选中的任何一台都是远端——那里 localFingerprint 恒为空，而
        // resolveExecutionDevice 把空读作「还不知道自己是谁」（桌面端 RPC 未答），
        // 于是 remoteExecution 恒假。只在这一处纠偏，不动执行目标与模型目录那几处
        // 的口径：它们问的是别的问题，改口径会波及远端 Picker 的门控。
        isRemote={remoteExecution || !hasLocalDevice}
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
      deviceName={
        profileMode ? undefined : deviceState.deviceDisplayName(deviceId)
      }
      cliPath={
        type === "hermes"
          ? hermesUrl
          : isCLIPathBackend(type) && !profileMode
            ? cli.cliPath
            : ""
      }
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
  const devicesField =
    profileMode && editing ? (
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
  const editorTitle = profileMode
    ? state.kind === "edit"
      ? t("agentBackends.profile.editTitle")
      : t("agentBackends.profile.createTitle")
    : state.kind === "edit"
      ? t("agentBackends.editor.editTitle")
      : t("agentBackends.editor.createTitle");
  // 字段只列一遍：弹窗按这个顺序平铺，整页档按 group 分进三组（组内保持同一顺序）。
  // 校验摘要不进组 —— 弹窗里它夹在字段中间，整页档压在分组之后。
  const fields: {
    key: string;
    node: React.ReactNode;
    group: BackendEditorGroup["id"] | null;
  }[] = [
    { key: "type", node: typeField, group: "basics" },
    { key: "name", node: nameField, group: "basics" },
    { key: "device", node: deviceField, group: "basics" },
    { key: "binding", node: bindingField, group: "basics" },
    { key: "cliPath", node: cliPathField, group: "advanced" },
    { key: "hermes", node: hermesField, group: "basics" },
    { key: "permission", node: permissionField, group: "runtime" },
    { key: "codex", node: codexField, group: "runtime" },
    { key: "summary", node: summaryField, group: null },
    { key: "reasoning", node: reasoningField, group: "runtime" },
    { key: "env", node: envField, group: "advanced" },
    { key: "proxy", node: proxyField, group: "runtime" },
    { key: "devices", node: devicesField, group: "advanced" },
  ];
  const pageGroups: BackendEditorGroup[] = (
    ["basics", "runtime", "advanced"] as const
  ).map((id) => ({
    id,
    fields: fields.filter((field) => field.group === id),
  }));
  const busy = submitting;
  const footer = (
    <BackendEditorFooter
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
        <BackendEditorPage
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
          dirty={guardDraft && hasDraft}
        >
          <DialogShellHeader
            title={editorTitle}
            subtitle={t("agentBackends.editor.description")}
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
          {t("agentBackends.proxy.unlinked")}
        </span>
      </div>
    );
  }

  const running = status?.status === "running";
  const label = running
    ? status?.listenURL || "127.0.0.1"
    : t("agentBackends.proxy.notRunning");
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
          ? t("agentBackends.proxy.running", { url: label })
          : t("agentBackends.proxy.stopped", {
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
          {t("agentBackends.proxy.openSettings")}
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
  backendId,
  references,
}: {
  backendId: number;
  references: EngineProfilePorts["references"];
}) {
  const { t } = useTranslation();
  const [state, setState] = React.useState<ReferencesState>({
    kind: "loading",
  });
  React.useEffect(() => {
    let cancelled = false;
    references(backendId).then(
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
  }, [backendId, references]);

  if (state.kind === "loading") return null;
  if (state.kind === "failed")
    return (
      <p role="alert" className="px-6 text-xs text-destructive-text">
        {t("agentBackends.profile.deleteDialog.referencesFailed")}
      </p>
    );
  const { agents, departments } = state.references;
  if (agents.length === 0 && departments.length === 0) return null;
  const groups = [
    {
      key: "agents",
      label: t("agentBackends.profile.deleteDialog.agents"),
      items: agents,
    },
    {
      key: "departments",
      label: t("agentBackends.profile.deleteDialog.departments"),
      items: departments,
    },
  ].filter((group) => group.items.length > 0);
  return (
    <div className="flex flex-col gap-2 px-6 text-xs">
      <p className="text-muted-foreground">
        {t("agentBackends.profile.deleteDialog.referencesIntro")}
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
  backend: Backend;
  engineProfiles?: EngineProfilePorts;
  onCancel: () => void;
  onConfirmed: () => Promise<void> | void;
  onError: (failure: FailureNotice) => void;
}) {
  const { DeleteAgentBackend } = useEngineSettingsBridge();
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
        title={
          engineProfiles
            ? t("agentBackends.profile.deleteDialog.title")
            : t("agentBackends.deleteDialog.title")
        }
        subtitle={
          engineProfiles
            ? t("agentBackends.profile.deleteDialog.description", {
                name: backend.name,
              })
            : t("agentBackends.deleteDialog.description", {
                name: backend.name,
              })
        }
        danger
        onClose={onCancel}
      />
      {engineProfiles ? (
        <DialogShellBody>
          <DeleteReferences
            backendId={backend.id}
            references={engineProfiles.references}
          />
        </DialogShellBody>
      ) : null}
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
              await DeleteAgentBackend({
                id: backend.id,
              } as agent_backend_svc.DeleteBackendRequest);
              await onConfirmed();
            } catch (err) {
              onError(
                failureNotice(t("agentBackends.flash.deleteFailed"), err, t),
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
