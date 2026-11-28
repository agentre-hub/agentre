import type { BackendType } from "./agent-backends-shared";
import type { ListCliModels } from "./model-target-picker/cli-models";

/**
 * Host boundary for the shared engine-settings panels.
 *
 * Views deliberately contain only displayable account configuration. In
 * particular they never contain an API-key value or an absolute CLI path.
 * Hosts that can edit a local CLI override expose that capability separately
 * through the optional `cliPath` port.
 */
export type EngineID = number;

export type CliStatus = "recognized" | "path" | "unchecked";

export type CliByDeviceView = {
  deviceId: string;
  name?: string;
  status: CliStatus;
};

export type ModelView = {
  id: EngineID;
  providerId?: EngineID;
  providerKey: string;
  modelKey: string;
  modelId: string;
  name: string;
  contextWindow: number;
  maxOutput: number;
  enabled: boolean;
  isDefault?: boolean;
};

export type ProviderView = {
  id: EngineID;
  providerKey: string;
  name: string;
  type: string;
  baseUrl: string;
  /** A tail such as ••••1234; never a credential. */
  maskedApiKey?: string;
  hasApiKey: boolean;
  enabled: boolean;
  defaultModelKey: string;
  modelCount?: number;
};

/** A display DTO. Do not add cliPath, apiKey, envJson, or other secrets here. */
export type BackendView = {
  id: EngineID;
  syncId: string;
  name: string;
  type: string;
  llmProviderKey: string;
  llmModelKey: string;
  llmProviderName?: string;
  llmProviderType?: string;
  llmProviderModel?: string;
  llmProviderActive?: boolean;
  agentCount: number;
  deviceName?: string;
  openClawGatewayUrl?: string;
  openClawAgentId?: string;
  openClawDefaultModel?: string;
  // hermes 独占：一个已在运行的 `hermes serve` 的 Server URL（规范形式 http(s)://host:port）。
  // 这里漏一个字段不会报错，只会让编辑弹窗把已保存的值显示成空。
  hermesUrl?: string;
  // hermes gated serve 的非敏感展示字段（write-read 回归的同一族）。
  hermesAuthProvider?: string;
  hermesUserId?: string;
  hasToken?: boolean;
  /**
   * Engine-profile hosts only: this is the account's default engine profile.
   * Members and departments that reference nothing fall back to it.
   */
  isAccountDefault?: boolean;
  deviceId?: string;
  modelRoutes?: Record<string, { providerKey: string; modelKey: string }>;
  sandbox?: string;
  approval?: string;
  envJson?: string;
  reasoningEffort?: string;
  defaultPermissionMode?: string;
  defaultModel?: string;
  cliByDevice: CliByDeviceView[];
};

export type ReferenceCounts = {
  backends: number;
  sessions: number;
  routes: number;
};

export type TestResult = {
  ok: boolean;
  message: string;
  latencyMs?: number;
  code?: string;
  openClawAgents: Array<{ id: string; name?: string; default?: boolean }>;
  openClawModels: Array<{ id: string; name?: string; available?: boolean }>;
  grantedScopes: string[];
  gatewayVersion?: string;
  protocol?: string | number;
};

export type DiscoveredModel = {
  id: string;
  name?: string;
  vendor: string;
  contextWindow: number;
  maxOutput: number;
};

/** Host-neutral paired-runtime view used only by optional desktop capabilities. */
export type RuntimeDeviceView = {
  id: number;
  name: string;
  online: boolean;
  daemonFingerprint?: string;
  supportsLLMModelTarget?: boolean;
};

export type CliProbeResult = { path: string; found: boolean };

/** One GET /api/auth/providers entry. */
export type HermesAuthProviderView = {
  name: string;
  displayName: string;
  supportsPassword: boolean;
};

export type HermesLoginInput = {
  url: string;
  provider: string;
  username: string;
  password: string;
  /** The backend's bound device to log in on; "" means the host's own local machine. */
  deviceId?: string;
};

export type HermesLoginResult = { provider: string; userId: string };

export type HermesLogoutInput = {
  id?: EngineID;
  url?: string;
  /** The backend's bound device to log out on; "" means the host's own local machine. */
  deviceId?: string;
};

/** Input to `backendCredentialStatus`: identifies the backend by type plus
 * whichever key that type uses (OpenClaw by `syncId`, Hermes by `hermesUrl`),
 * on the device named by `deviceId` ("" means the host's own local machine). */
export type BackendCredentialStatusInput = {
  type: string;
  syncId?: string;
  hermesUrl?: string;
  deviceId?: string;
};

/**
 * Credential status as observed on the bound device. Never carries the
 * credential itself — only whether it is present and, for Hermes, who it is
 * signed in as.
 */
export type BackendCredentialStatusView = {
  openClawTokenSaved: boolean;
  hermesLoggedIn: boolean;
  hermesProvider?: string;
  hermesUserId?: string;
};

export type BackendScanResult = {
  name: string;
  found: boolean;
  created: boolean;
  skipped: boolean;
};

/**
 * An account-scoped device row. `kind` and `online` are what a host without a
 * local machine of its own has to go on: the panel keeps only the executable
 * kinds (`desktop` / `agentred`), and marks an offline device in words rather
 * than disabling it.
 */
export type AccountDeviceView = {
  fingerprint: string;
  name: string;
  kind?: string;
  online?: boolean;
};
export type GatewayStatusView = {
  status?: string;
  listenURL?: string;
  reason?: string;
};

export type ProviderInput = {
  providerKey?: string;
  type: string;
  name: string;
  /** Create/update input only; it is never exposed through ProviderView. */
  apiKey?: string;
  baseUrl: string;
  defaultModelKey?: string;
  models?: Array<Partial<ModelView>>;
  [key: string]: unknown;
};

/** Backend input keys that sit at the top level of a backend record. */
export type BackendTopLevelField =
  | "type"
  | "name"
  | "deviceId"
  | "llmProviderKey"
  | "llmModelKey"
  | "cliPath"
  | "envJson"
  | "reasoningEffort";

/** Backend input keys that live inside the backend's type-specific `config`. */
export type BackendConfigField =
  | "modelRoutes"
  | "sandbox"
  | "approval"
  | "defaultPermissionMode"
  | "defaultModel"
  | "openClawGatewayUrl"
  | "openClawAgentId"
  | "openClawDefaultModel"
  | "openClawSessionMode"
  | "hermesUrl"
  | "hermesAuthProvider"
  | "hermesUserId";

/**
 * One field the user changed in the editor session that produced this input.
 * The name after an optional `config.` prefix is the BackendInput key carrying
 * the value, so `config.defaultPermissionMode` is `input.defaultPermissionMode`.
 * The prefix marks keys stored inside `config`: a host whose server replaces
 * `config` wholesale checks `field.startsWith("config.")` and then sends the
 * whole config built from the input.
 */
export type BackendChangedField =
  | BackendTopLevelField
  | `config.${BackendConfigField}`;

export type BackendInput = {
  id?: EngineID;
  syncId?: string;
  type: string;
  name: string;
  llmProviderKey?: string;
  llmModelKey?: string;
  /**
   * Set by the shared editor on create/update. Edit: the fields whose value at
   * save differs from the value when the editor opened (changed then restored
   * is not a change; `cliPath` is compared with the stored path of the device
   * selected at save). Create: every populated field. Ordered as declared by
   * the draft, without duplicates. Hosts that write whole records ignore it.
   */
  changedFields?: BackendChangedField[];
  [key: string]: unknown;
};

/** A member or department that references an engine profile directly. */
export type EngineReferenceView = { id: EngineID; name: string };

export type EngineReferencesView = {
  agents: EngineReferenceView[];
  departments: EngineReferenceView[];
};

/**
 * Why a device cannot run an engine profile. `code` is the dispatch reason code
 * (offline, app_not_running, not_paired, label_missing, not_in_devices,
 * runtime_desktop_only, runtime_missing, runtime_too_old, not_logged_in,
 * provider_unreachable, no_credential, no_project_path); the other fields are
 * the values its copy interpolates. The shared package owns the wording.
 */
export type EngineDeviceReasonView = {
  code: string;
  /** Unix milliseconds the device was last seen; 0 or missing = never. */
  lastSeen?: number;
  runtime?: string;
  labels?: string[];
  project?: string;
  provider?: string;
  engine?: string;
};

/** One row of the editor's read-only "On each device" section. */
export type EngineDeviceStatusView = {
  fingerprint: string;
  name: string;
  /** desktop | agentred */
  kind?: string;
  isSelf?: boolean;
  /** The profile's runtime version as the device reported it. */
  version?: string;
  eligible: boolean;
  reason?: EngineDeviceReasonView;
};

/**
 * Engine-profile capabilities. A host that provides this port gets the
 * engine-profile experience: account-default mark, delete confirmation listing
 * the members and departments it affects, and a per-device section in the
 * editor, with no run-device or CLI-path fields (those are device facts).
 */
export interface EngineProfilePorts {
  references(id: EngineID): Promise<EngineReferencesView>;
  setAccountDefault(id: EngineID): Promise<void>;
  /** Per-device verdict for this profile; the editor renders it read-only. */
  deviceStatus(id: EngineID): Promise<EngineDeviceStatusView[]>;
  /**
   * The CLI's own model catalog for a profile (`backendId` is the profile id).
   * Missing = the editor's CLI model list says it is unavailable.
   */
  listCLIModels?: ListCliModels;
}

export type ProviderReachMode = "any" | "devices";

export type ProviderReachView = {
  mode: ProviderReachMode;
  /** Device fingerprints; only meaningful when mode is "devices". */
  devices: string[];
};

export type ReachDeviceView = {
  fingerprint: string;
  name: string;
  kind?: string;
};

/** "Who can reach" a provider (spec decision 14). Absent = hide the control. */
export interface ProviderReachPorts {
  get(providerId: EngineID): Promise<ProviderReachView>;
  set(
    providerId: EngineID,
    reach: ProviderReachView,
  ): Promise<ProviderReachView>;
  /** Devices that take part in dispatch, for the picker. */
  devices(): Promise<ReachDeviceView[]>;
}

/**
 * All mandatory CRUD operations are account-safe. Optional operations are
 * device capabilities: their absence is a feature signal, not an invitation
 * for a disabled button. Panels therefore do not render their affordance.
 */
export interface EngineSettingsPorts {
  listProviders(): Promise<ProviderView[]>;
  listModels(providerId: EngineID): Promise<ModelView[]>;
  createProvider(input: ProviderInput): Promise<ProviderView>;
  updateProvider(id: EngineID, input: ProviderInput): Promise<ProviderView>;
  deleteProvider(id: EngineID): Promise<void>;
  setProviderEnabled(id: EngineID, enabled: boolean): Promise<ProviderView>;
  setModelEnabled(id: EngineID, enabled: boolean): Promise<ModelView>;
  createModels(
    providerId: EngineID,
    models: Array<Partial<ModelView>>,
  ): Promise<ModelView[]>;
  updateModel(id: EngineID, input: Partial<ModelView>): Promise<ModelView>;
  deleteModel(id: EngineID): Promise<void>;
  setDefaultModel(
    providerId: EngineID,
    modelId: EngineID,
  ): Promise<ProviderView>;
  providerReferenceCounts?(providerKey: string): Promise<ReferenceCounts>;
  modelReferenceCounts?(modelKey: string): Promise<ReferenceCounts>;
  lookupModel?(
    providerId: EngineID,
    modelId: string,
  ): Promise<DiscoveredModel | null>;

  /** Provider "who can reach" control; missing = the host hides it. */
  providerReach?: ProviderReachPorts;
  /** Engine-profile experience; missing = the legacy backend panel. */
  engineProfiles?: EngineProfilePorts;

  listBackends(): Promise<BackendView[]>;
  /**
   * Backend types whose full read/write/test contract this host implements.
   * Missing means every shared-package type is supported.
   */
  supportedBackendTypes?: readonly BackendType[];
  createBackend(input: BackendInput): Promise<BackendView>;
  updateBackend(id: EngineID, input: BackendInput): Promise<BackendView>;
  deleteBackend(id: EngineID): Promise<void>;
  testBackend?(input: BackendInput): Promise<TestResult>;

  /** Optional device-only actions. Missing means hide the action. */
  testProvider?(providerKey: string, modelKey?: string): Promise<TestResult>;
  discoverModels?(providerKey: string): Promise<DiscoveredModel[]>;
  scanBackends?(): Promise<BackendView[]>;
  /** `deviceId` names the machine to scan; hosts with a local machine omit it. */
  scanBackendResults?(deviceId?: string): Promise<BackendScanResult[]>;
  /** Host may expose the desktop-only EnvJSON editor. */
  canEditEnvJSON?: boolean;
  /**
   * Add `IS_SANDBOX=1` to an existing backend's env table, server-side.
   *
   * Only for hosts that cannot edit the env table themselves. The desktop owns
   * env_json locally and mutates its own entries instead; a browser host never
   * receives env_json, so the merge has to happen behind this call. Missing
   * means the host offers no way to set the key and the hint stays read-only.
   */
  addIsSandbox?(backendSyncId: string): Promise<void>;
  /** Browser hosts disable local-only built-in backend creation. */
  canCreateBuiltin?: boolean;
  /**
   * Per-(backend, device) CLI executable override. deviceId is the same value
   * as BackendView.deviceId / the editor's selected runtime device ("" = the
   * host's own local machine); switching device reads/writes a different row.
   */
  cliPath?: {
    get(backendSyncId: string, deviceId: string): Promise<string | null>;
    set(backendSyncId: string, deviceId: string, path: string): Promise<void>;
  };

  /** Desktop-only runtime capabilities. Browser hosts omit these methods. */
  resolveBackendCLIPath?(
    backendType: string,
    deviceId?: string,
  ): Promise<CliProbeResult>;
  cancelBackendTest?(requestId: string): Promise<void>;
  createOpenClawBackend?(
    input: BackendInput,
    token: string,
  ): Promise<BackendView>;
  updateOpenClawBackend?(
    id: EngineID,
    input: BackendInput,
    token: string,
    clearToken: boolean,
  ): Promise<BackendView>;
  testOpenClawBackend?(input: BackendInput, token: string): Promise<TestResult>;
  /** Hermes gated-serve login. Missing means the host cannot sign in. */
  listHermesAuthProviders?(
    url: string,
    deviceId?: string,
  ): Promise<HermesAuthProviderView[]>;
  loginHermesBackend?(input: HermesLoginInput): Promise<HermesLoginResult>;
  logoutHermesBackend?(input: HermesLogoutInput): Promise<void>;
  /**
   * Queried once when the editor opens and again whenever the bound device
   * changes (spec "Editor behaviour on both hosts"). Missing means the host
   * cannot report credential status; callers must not guess it from synced
   * fields.
   */
  backendCredentialStatus?(
    input: BackendCredentialStatusInput,
  ): Promise<BackendCredentialStatusView>;
  gatewayStatus?(): Promise<GatewayStatusView>;
  localDeviceFingerprint?(): Promise<string>;
  listAccountDevices?(): Promise<AccountDeviceView[]>;
  listRuntimeDevices?(): Promise<RuntimeDeviceView[]>;
  listRuntimeDeviceProviders?(deviceID: number): Promise<unknown[]>;
  onRuntimeDeviceState?(listener: (payload: unknown) => void): () => void;
}
