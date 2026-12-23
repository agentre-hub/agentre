import type { BackendType } from "./engine-profiles-shared";
import type { ListCliModels } from "./model-target-picker/cli-models";

/**
 * Host boundary for the shared engine-settings panels.
 *
 * Views deliberately contain only displayable account configuration. In
 * particular they never contain an API-key value or an absolute CLI path.
 */
export type EngineID = number;

export type ModelView = {
  id: EngineID;
  providerId?: EngineID;
  providerKey: string;
  modelKey: string;
  modelId: string;
  name: string;
  /** What the user filled in; 0 = left empty, i.e. follow the model catalogue. */
  contextWindow: number;
  /**
   * The length used while `contextWindow` is empty, from the host's current
   * model catalogue. 0 or missing = unknown. Display only: a host never saves
   * it. Every list and picker shows `contextWindow || catalogContextWindow`.
   */
  catalogContextWindow?: number;
  maxOutput: number;
  textOnly?: boolean;
  enabled: boolean;
  isDefault?: boolean;
};

/** The context length this model will really be used with; 0 = unknown. */
export function effectiveContextWindow(
  model: Pick<ModelView, "contextWindow" | "catalogContextWindow">,
): number {
  return model.contextWindow || model.catalogContextWindow || 0;
}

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
export type EngineProfileView = {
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
   * This is the account's default engine profile. Members and departments that
   * reference nothing fall back to it.
   */
  isAccountDefault?: boolean;
  modelRoutes?: Record<string, { providerKey: string; modelKey: string }>;
  sandbox?: string;
  approval?: string;
  envJson?: string;
  reasoningEffort?: string;
  defaultPermissionMode?: string;
  defaultModel?: string;
};

export type ReferenceCounts = {
  engineProfiles: number;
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
  /**
   * Length from the host's current model catalogue (0 = unknown). Shown and used
   * as a placeholder, never saved: an imported model is stored empty.
   */
  contextWindow: number;
  maxOutput: number;
  textOnly?: boolean;
  /**
   * `lookupModel` only: false = nothing but `contextWindow` is known about this
   * name, so max output and image input must not be filled in. Missing = true.
   */
  known?: boolean;
};

export type PreviewModelsDraft = {
  type: string;
  apiKey: string;
  baseUrl: string;
};

export type CliProbeResult = { path: string; found: boolean };

/** One device's answer to a CLI scan. */
export type CLIScanDeviceView = {
  name: string;
  /** The host's own machine; shown as "this computer" and may carry paths. */
  isLocal?: boolean;
  /** offline = not asked; failed = asked but it errored or timed out. */
  status: "scanned" | "offline" | "failed";
  /** Only the CLIs that were found. Remote devices never report a path. */
  clis: { type: string; path?: string }[];
};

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
};

export type HermesLoginResult = { provider: string; userId: string };

export type HermesLogoutInput = {
  /** The saved engine profile being signed out of; its shown identity is
   * cleared with the login. Absent for a draft that has not been saved. */
  engineProfileId?: EngineID;
  url: string;
};

/** Input to `engineProfileCredentialStatus`: identifies the engine profile by type
 * plus whichever key that type uses (OpenClaw by `syncId`, Hermes by
 * `hermesUrl`). Credentials live on the host's own local machine. */
export type EngineProfileCredentialStatusInput = {
  type: string;
  syncId?: string;
  hermesUrl?: string;
};

/**
 * Credential status as observed on the host's local machine. Never carries the
 * credential itself — only whether it is present and, for Hermes, who it is
 * signed in as.
 */
export type EngineProfileCredentialStatusView = {
  openClawTokenSaved: boolean;
  hermesLoggedIn: boolean;
  hermesProvider?: string;
  hermesUserId?: string;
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

/** Engine profile input keys that sit at the top level of a profile record. */
export type EngineProfileTopLevelField =
  | "type"
  | "name"
  | "llmProviderKey"
  | "llmModelKey"
  | "envJson"
  | "reasoningEffort";

/** Engine profile input keys that live inside the profile's type-specific `config`. */
export type EngineProfileConfigField =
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
 * The name after an optional `config.` prefix is the EngineProfileInput key carrying
 * the value, so `config.defaultPermissionMode` is `input.defaultPermissionMode`.
 * The prefix marks keys stored inside `config`: a host whose server replaces
 * `config` wholesale checks `field.startsWith("config.")` and then sends the
 * whole config built from the input.
 */
export type EngineProfileChangedField =
  | EngineProfileTopLevelField
  | `config.${EngineProfileConfigField}`;

export type EngineProfileInput = {
  id?: EngineID;
  syncId?: string;
  type: string;
  name: string;
  llmProviderKey?: string;
  llmModelKey?: string;
  /**
   * Set by the shared editor on create/update. Edit: the fields whose value at
   * save differs from the value when the editor opened (changed then restored
   * is not a change). Create: every populated field. Ordered as declared by
   * the draft, without duplicates. Hosts that write whole records ignore it.
   */
  changedFields?: EngineProfileChangedField[];
  [key: string]: unknown;
};

/** A member or department that references an engine profile directly. */
export type EngineReferenceView = { id: EngineID; name: string };

export type EngineReferencesView = {
  agents: EngineReferenceView[];
  departments: EngineReferenceView[];
};

/**
 * Why a device cannot run an engine profile. `code` is a dispatch reason code
 * (`DISPATCH_REASON_CODES`); the other fields are the values its copy
 * interpolates. The shared package owns the wording.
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
 * Engine-profile capabilities: account-default mark, delete confirmation
 * listing the members and departments it affects, and the editor's read-only
 * per-device section. Run device and CLI path are device facts, not profile
 * fields.
 */
export interface EngineProfilePorts {
  references(id: EngineID): Promise<EngineReferencesView>;
  setAccountDefault(id: EngineID): Promise<void>;
  /** Per-device verdict for this profile; the editor renders it read-only. */
  deviceStatus(id: EngineID): Promise<EngineDeviceStatusView[]>;
  /**
   * The CLI's own model catalog for a profile (`engineProfileId` is the profile id).
   * Missing = the editor's CLI model list says it is unavailable.
   */
  listCLIModels?: ListCliModels;
}

export type ProviderReachMode = "any" | "devices";

export type ProviderReachView = {
  mode: ProviderReachMode;
  /**
   * Device fingerprints; only meaningful when mode is "devices". Empty means no
   * device can reach the provider. A host maps a stored mode it does not know
   * to that, never to "any".
   */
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
  lookupModel?(modelId: string): Promise<DiscoveredModel | null>;

  /** Provider "who can reach" control; missing = the host hides it. */
  providerReach?: ProviderReachPorts;
  engineProfiles: EngineProfilePorts;

  listEngineProfiles(): Promise<EngineProfileView[]>;
  /**
   * Runtime types whose full read/write/test contract this host implements.
   * Missing means every shared-package type is supported.
   */
  supportedBackendTypes?: readonly BackendType[];
  createEngineProfile(input: EngineProfileInput): Promise<EngineProfileView>;
  updateEngineProfile(
    id: EngineID,
    input: EngineProfileInput,
  ): Promise<EngineProfileView>;
  deleteEngineProfile(id: EngineID): Promise<void>;
  testEngineProfile?(input: EngineProfileInput): Promise<TestResult>;

  /** Optional device-only actions. Missing means hide the action. */
  testProvider?(providerKey: string, modelKey?: string): Promise<TestResult>;
  discoverModels?(providerKey: string): Promise<DiscoveredModel[]>;
  /** 用未保存草稿的凭证拉取上游模型列表；缺席时新建表单隐藏「拉取模型」按钮。 */
  previewModels?(draft: PreviewModelsDraft): Promise<DiscoveredModel[]>;
  /** Host may expose the desktop-only EnvJSON editor. */
  canEditEnvJSON?: boolean;
  /**
   * Add `IS_SANDBOX=1` to an existing engine profile's env table, server-side.
   *
   * Only for hosts that cannot edit the env table themselves. The desktop owns
   * env_json locally and mutates its own entries instead; a browser host never
   * receives env_json, so the merge has to happen behind this call. Missing
   * means the host offers no way to set the key and the hint stays read-only.
   */
  addIsSandbox?(engineProfileSyncId: string): Promise<void>;
  /** Browser hosts disable local-only built-in backend creation. */
  canCreateBuiltin?: boolean;
  /**
   * Desktop-only runtime capabilities. Browser hosts omit these methods.
   * `resolveBackendCLIPath` probes the host's own $PATH for the type picker.
   */
  resolveBackendCLIPath?(backendType: string): Promise<CliProbeResult>;
  cancelEngineProfileTest?(requestId: string): Promise<void>;
  /**
   * Look for installed CLIs on the account's devices. One device failing is
   * reported in its own entry and never rejects the whole scan. `localOnly`
   * limits a host that is itself a device to its own machine; a browser host
   * has none and ignores it. Missing = the host cannot scan; the panel hides
   * the entry and never adds profiles by itself.
   */
  scanCLIs?(options?: { localOnly?: boolean }): Promise<CLIScanDeviceView[]>;
  createOpenClawEngineProfile?(
    input: EngineProfileInput,
    token: string,
  ): Promise<EngineProfileView>;
  updateOpenClawEngineProfile?(
    id: EngineID,
    input: EngineProfileInput,
    token: string,
    clearToken: boolean,
  ): Promise<EngineProfileView>;
  testOpenClawEngineProfile?(
    input: EngineProfileInput,
    token: string,
  ): Promise<TestResult>;
  /** Hermes gated-serve login on this machine. Missing means the host cannot sign in. */
  listHermesAuthProviders?(url: string): Promise<HermesAuthProviderView[]>;
  loginHermes?(input: HermesLoginInput): Promise<HermesLoginResult>;
  logoutHermes?(input: HermesLogoutInput): Promise<void>;
  /**
   * Queried when the editor opens. Missing means the host cannot report
   * credential status; callers must not guess it from synced fields.
   */
  engineProfileCredentialStatus?(
    input: EngineProfileCredentialStatusInput,
  ): Promise<EngineProfileCredentialStatusView>;
  gatewayStatus?(): Promise<GatewayStatusView>;
  /**
   * The host is itself a device (the desktop): credential actions (Hermes
   * login, OpenClaw token) act on this machine. Missing = a browser host that
   * cannot hold device-local credentials.
   */
  hasLocalDevice?: boolean;
}
