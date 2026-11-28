import {
  CancelTestAgentBackend,
  CreateEngineProfile,
  CreateOpenClawEngineProfile,
  CreateLLMProvider,
  DeleteEngineProfile,
  DeleteLLMModel,
  DeleteLLMProvider,
  GetBackendCredentialStatus,
  GetEngineProfile,
  GetGatewayStatus,
  GetLLMProviderReach,
  ImportLLMModels,
  LLMModelRefCounts,
  LLMProviderRefCounts,
  ListDeviceFacts,
  ListEngineProfileAvailability,
  ListEngineProfileReferences,
  ListEngineProfiles,
  ListHermesAuthProviders,
  ListLLMModels,
  ListLLMProviders,
  LoginHermesBackend,
  LookupLLMModel,
  PreviewLLMModels,
  RemoteDeviceFingerprint,
  RemoteDeviceList,
  RemoteDeviceListProviders,
  ResolveAgentBackendCLIPath,
  ServerListDevices,
  SetAccountDefaultEngineProfile,
  SetLLMModelDefault,
  SetLLMModelEnabled,
  SetLLMProviderEnabled,
  SetLLMProviderReach,
  TestAgentBackend,
  TestLLMProvider,
  TestOpenClawEngineProfile,
  UpdateEngineProfile,
  UpdateOpenClawEngineProfile,
  UpdateLLMModel,
  UpdateLLMProvider,
  LogoutHermesBackend,
} from "../../../wailsjs/go/app/App";
import {
  agent_backend_svc,
  dispatch_svc,
  llm_provider_svc,
} from "../../../wailsjs/go/models";
import type {
  BackendView,
  EngineDeviceStatusView,
  EngineSettingsPorts,
  ModelView,
  ProviderView,
} from "@agentre-hub/agentre-ui";

import { listEngineProfileCLIModels } from "./cli-models-port";

function required<T>(value: T | undefined, label: string): T {
  if (value === undefined)
    throw new Error(`${label} was missing from the response`);
  return value;
}

function emptyTestResult(ok: boolean, message: string, latencyMs?: number) {
  return {
    ok,
    message,
    latencyMs,
    openClawAgents: [],
    openClawModels: [],
    grantedScopes: [],
  };
}

function providerView(item: llm_provider_svc.ProviderItem): ProviderView {
  return {
    id: item.id,
    providerKey: item.providerKey,
    name: item.name,
    type: item.type,
    baseUrl: item.baseUrl,
    maskedApiKey: item.maskedApiKey,
    hasApiKey: item.hasApiKey,
    enabled: item.enabled,
    defaultModelKey: item.defaultModelKey,
    modelCount: item.modelCount,
  };
}

function modelView(item: llm_provider_svc.ModelItem): ModelView {
  return {
    id: item.id,
    providerId: item.providerId,
    providerKey: item.providerKey,
    modelKey: item.modelKey,
    modelId: item.modelId,
    name: item.name,
    contextWindow: item.contextWindow,
    maxOutput: item.maxOutput,
    enabled: item.enabled,
    isDefault: item.isDefault,
  };
}

// 引擎配置不属于某台设备：视图里没有设备与 CLI 路径（那是设备事实，在设备页里改）。
function profileView(item: agent_backend_svc.EngineProfileItem): BackendView {
  return {
    id: item.id,
    syncId: item.syncId,
    name: item.name,
    type: item.type,
    llmProviderKey: item.llmProviderKey ?? "",
    llmModelKey: item.llmModelKey ?? "",
    llmProviderName: item.llmProviderName,
    llmProviderType: item.llmProviderType,
    llmProviderModel: item.llmProviderModel,
    llmProviderActive: item.llmProviderActive,
    agentCount: item.agentCount,
    isAccountDefault: item.isAccountDefault,
    modelRoutes: item.modelRoutes,
    sandbox: item.sandbox,
    approval: item.approval,
    envJson: item.envJson,
    reasoningEffort: item.reasoningEffort,
    defaultPermissionMode: item.defaultPermissionMode,
    defaultModel: item.defaultModel,
    openClawGatewayUrl: item.openClawGatewayUrl,
    openClawAgentId: item.openClawAgentId,
    openClawDefaultModel: item.openClawDefaultModel,
    hermesUrl: item.hermesUrl,
    hermesAuthProvider: item.hermesAuthProvider,
    hermesUserId: item.hermesUserId,
    hasToken: item.hasToken,
    cliByDevice: [],
  };
}

// 引擎配置没有运行设备与 CLI 路径：编辑器的草稿里就算带着，也不进请求。
function profileInput<T extends Record<string, unknown>>(input: T) {
  const rest: Record<string, unknown> = { ...input };
  delete rest.deviceId;
  delete rest.cliPath;
  delete rest.changedFields;
  return rest;
}

// 引擎配置的「测试连接」仍走后端探测通道，那条通道只认草稿：配置 id 与旧后端 id 不是
// 同一个空间，不能把它当 id 传下去。行内测试没有草稿，先把这份配置读出来当草稿。
async function testDraftFromProfile(
  id: number,
): Promise<agent_backend_svc.TestBackendRequest> {
  const item = required(
    (
      await GetEngineProfile(
        new agent_backend_svc.GetEngineProfileRequest({ id }),
      )
    ).item,
    "Engine profile",
  );
  return new agent_backend_svc.TestBackendRequest({
    id: 0,
    useDraft: true,
    type: item.type,
    name: item.name,
    llmProviderKey: item.llmProviderKey,
    llmModelKey: item.llmModelKey,
    modelRoutes: item.modelRoutes,
    sandbox: item.sandbox,
    approval: item.approval,
    envJson: item.envJson,
    reasoningEffort: item.reasoningEffort,
    defaultPermissionMode: item.defaultPermissionMode,
    defaultModel: item.defaultModel,
    openClawGatewayUrl: item.openClawGatewayUrl,
    openClawAgentId: item.openClawAgentId,
    openClawDefaultModel: item.openClawDefaultModel,
    openClawSessionMode: item.openClawSessionMode,
    hermesUrl: item.hermesUrl,
    hermesAuthProvider: item.hermesAuthProvider,
    hermesUserId: item.hermesUserId,
  });
}

async function draftTestRequest(
  input: Parameters<NonNullable<EngineSettingsPorts["testBackend"]>>[0],
): Promise<agent_backend_svc.TestBackendRequest> {
  const id = Number(input.id ?? 0);
  if (id > 0 && input.useDraft !== true) return testDraftFromProfile(id);
  return new agent_backend_svc.TestBackendRequest({ ...input, id: 0 });
}

// 「各设备上」：一份引擎配置在每台设备上能不能跑。判定只有 Go 那一份（dispatch_svc 调共享
// 派发函数），这里只把结果投影成共享面板的视图。
function deviceStatusView(
  device: dispatch_svc.DeviceResult,
): EngineDeviceStatusView {
  const reason = device.reason;
  return {
    fingerprint: device.fingerprint,
    name: device.name,
    kind: device.kind,
    isSelf: device.isSelf,
    version: device.version || undefined,
    eligible: device.eligible,
    reason: reason
      ? {
          code: reason.code,
          lastSeen: reason.lastSeen,
          runtime: reason.runtime,
          labels: reason.labels ?? [],
          project: reason.project,
          provider: reason.provider,
          engine: reason.engine,
        }
      : undefined,
  };
}

async function engineProfileDeviceStatus(
  id: number,
): Promise<EngineDeviceStatusView[]> {
  const plan = await ListEngineProfileAvailability(id);
  return (plan.devices ?? []).map(deviceStatusView);
}

function reachView(response: llm_provider_svc.ProviderReachResponse) {
  return {
    mode: response.mode === "devices" ? ("devices" as const) : ("any" as const),
    devices: response.devices ?? [],
  };
}

/** Wails-only wiring for the shared engine UI. */
export function createDesktopEngineSettingsPorts(
  options: {
    onRuntimeDeviceState?: (listener: (payload: unknown) => void) => () => void;
  } = {},
): EngineSettingsPorts {
  return {
    canEditEnvJSON: true,
    canCreateBuiltin: true,
    async listProviders() {
      return ((await ListLLMProviders()).items ?? []).map(providerView);
    },
    async listModels(providerID) {
      return (
        (
          await ListLLMModels(
            new llm_provider_svc.ListModelsRequest({ id: Number(providerID) }),
          )
        ).items ?? []
      ).map(modelView);
    },
    async createProvider(input) {
      const response = await CreateLLMProvider(
        new llm_provider_svc.CreateProviderRequest(input),
      );
      return providerView(required(response.item, "Created provider"));
    },
    async updateProvider(id, input) {
      const response = await UpdateLLMProvider(
        new llm_provider_svc.UpdateProviderRequest({
          ...input,
          id: Number(id),
        }),
      );
      return providerView(required(response.item, "Updated provider"));
    },
    async deleteProvider(id) {
      await DeleteLLMProvider(
        new llm_provider_svc.DeleteProviderRequest({ id: Number(id) }),
      );
    },
    async setProviderEnabled(id, enabled) {
      const response = await SetLLMProviderEnabled(
        new llm_provider_svc.SetProviderEnabledRequest({
          id: Number(id),
          enabled,
        }),
      );
      return providerView(required(response.item, "Updated provider"));
    },
    async setModelEnabled(id, enabled) {
      const response = await SetLLMModelEnabled(
        new llm_provider_svc.SetModelEnabledRequest({
          id: Number(id),
          enabled,
        }),
      );
      return modelView(required(response.item, "Updated model"));
    },
    async createModels(providerID, models) {
      const response = await ImportLLMModels(
        new llm_provider_svc.ImportModelsRequest({
          providerId: Number(providerID),
          models: models.map((model) => new llm_provider_svc.ModelInput(model)),
        }),
      );
      return (response.items ?? []).map(modelView);
    },
    async updateModel(id, input) {
      const response = await UpdateLLMModel(
        new llm_provider_svc.UpdateModelRequest({ ...input, id: Number(id) }),
      );
      return modelView(required(response.item, "Updated model"));
    },
    async deleteModel(id) {
      await DeleteLLMModel(
        new llm_provider_svc.DeleteModelRequest({ id: Number(id) }),
      );
    },
    async setDefaultModel(providerID, modelID) {
      const model = (
        await ListLLMModels(
          new llm_provider_svc.ListModelsRequest({ id: Number(providerID) }),
        )
      ).items?.find((item) => item.id === Number(modelID));
      if (!model) throw new Error("Model not found");
      const response = await SetLLMModelDefault(
        new llm_provider_svc.SetModelDefaultRequest({
          providerId: Number(providerID),
          modelKey: model.modelKey,
        }),
      );
      return providerView(required(response.item, "Updated provider"));
    },
    async providerReferenceCounts(providerKey) {
      return (
        (
          await LLMProviderRefCounts(
            new llm_provider_svc.ProviderRefCountsRequest({ providerKey }),
          )
        ).counts ?? { backends: 0, sessions: 0, routes: 0 }
      );
    },
    async modelReferenceCounts(modelKey) {
      return (
        (
          await LLMModelRefCounts(
            new llm_provider_svc.ModelRefCountsRequest({ modelKey }),
          )
        ).counts ?? { backends: 0, sessions: 0, routes: 0 }
      );
    },
    async lookupModel(providerID, modelID) {
      const response = await LookupLLMModel(
        new llm_provider_svc.LookupModelRequest({
          id: Number(providerID),
          modelId: modelID,
        }),
      );
      return response.known
        ? {
            id: modelID,
            name: response.vendor,
            vendor: response.vendor,
            contextWindow: response.contextWindow,
            maxOutput: response.maxOutput,
          }
        : null;
    },
    async listBackends() {
      return ((await ListEngineProfiles()).items ?? []).map(profileView);
    },
    async createBackend(input) {
      const response = await CreateEngineProfile(
        new agent_backend_svc.CreateEngineProfileRequest(profileInput(input)),
      );
      return profileView(required(response.item, "Created engine profile"));
    },
    async updateBackend(id, input) {
      const response = await UpdateEngineProfile(
        new agent_backend_svc.UpdateEngineProfileRequest({
          ...profileInput(input),
          id: Number(id),
        }),
      );
      return profileView(required(response.item, "Updated engine profile"));
    },
    async deleteBackend(id) {
      await DeleteEngineProfile(
        new agent_backend_svc.DeleteEngineProfileRequest({ id: Number(id) }),
      );
    },
    engineProfiles: {
      async references(id) {
        const response = await ListEngineProfileReferences(
          new agent_backend_svc.ListEngineProfileReferencesRequest({
            id: Number(id),
          }),
        );
        return {
          agents: (response.agents ?? []).map(({ id, name }) => ({ id, name })),
          departments: (response.departments ?? []).map(({ id, name }) => ({
            id,
            name,
          })),
        };
      },
      async setAccountDefault(id) {
        await SetAccountDefaultEngineProfile(
          new agent_backend_svc.SetAccountDefaultEngineProfileRequest({
            id: Number(id),
          }),
        );
      },
      deviceStatus: (id) => engineProfileDeviceStatus(Number(id)),
      listCLIModels: listEngineProfileCLIModels,
    },
    providerReach: {
      async get(providerId) {
        const response = await GetLLMProviderReach(
          new llm_provider_svc.GetProviderReachRequest({
            id: Number(providerId),
          }),
        );
        return reachView(response);
      },
      async set(providerId, reach) {
        const response = await SetLLMProviderReach(
          new llm_provider_svc.SetProviderReachRequest({
            id: Number(providerId),
            mode: reach.mode,
            devices: reach.devices,
          }),
        );
        return reachView(response);
      },
      async devices() {
        return ((await ListDeviceFacts()) ?? [])
          .filter(
            (device) => device.kind === "desktop" || device.kind === "agentred",
          )
          .map((device) => ({
            fingerprint: device.fingerprint,
            name: device.name,
            kind: device.kind,
          }));
      },
    },
    async testProvider(providerKey, modelKey) {
      const provider = (await ListLLMProviders()).items?.find(
        (item) => item.providerKey === providerKey,
      );
      if (!provider) throw new Error("Provider not found");
      const response = await TestLLMProvider(
        new llm_provider_svc.TestConnectionRequest({
          id: provider.id,
          useDraft: false,
          type: provider.type,
          apiKey: "",
          baseUrl: "",
          modelKey: modelKey ?? "",
          modelId: "",
        }),
      );
      return emptyTestResult(response.ok, response.message);
    },
    async discoverModels(providerKey) {
      const provider = (await ListLLMProviders()).items?.find(
        (item) => item.providerKey === providerKey,
      );
      if (!provider) throw new Error("Provider not found");
      const response = await PreviewLLMModels(
        new llm_provider_svc.PreviewModelsRequest({
          id: provider.id,
          type: provider.type,
          apiKey: "",
          baseUrl: provider.baseUrl,
        }),
      );
      return (response.items ?? []).map((item) => ({
        id: item.id,
        name: item.vendor,
        vendor: item.vendor,
        contextWindow: item.contextWindow,
        maxOutput: item.maxOutput,
      }));
    },
    async testBackend(input) {
      const response = await TestAgentBackend(await draftTestRequest(input));
      return emptyTestResult(response.ok, response.message, response.latencyMs);
    },
    async resolveBackendCLIPath(backendType, deviceId) {
      return ResolveAgentBackendCLIPath({
        type: backendType,
        deviceId,
      } as agent_backend_svc.ResolveCLIPathRequest);
    },
    async cancelBackendTest(requestId) {
      await CancelTestAgentBackend({
        requestId,
      } as agent_backend_svc.CancelTestBackendRequest);
    },
    // OpenClaw 的 token 是一次性的单独参数，只进本机 keychain 里这份配置的槽位，从不进
    // 请求模型与同步载荷。
    async createOpenClawBackend(input, token) {
      const response = await CreateOpenClawEngineProfile(
        new agent_backend_svc.CreateEngineProfileRequest(profileInput(input)),
        token,
      );
      return profileView(
        required(response.item, "Created OpenClaw engine profile"),
      );
    },
    async updateOpenClawBackend(id, input, token, clearToken) {
      const response = await UpdateOpenClawEngineProfile(
        new agent_backend_svc.UpdateEngineProfileRequest({
          ...profileInput(input),
          id: Number(id),
        }),
        token,
        clearToken,
      );
      return profileView(
        required(response.item, "Updated OpenClaw engine profile"),
      );
    },
    // 带上配置 id：token 留空时用这份配置在本机存着的那一份（草稿里没有 sync_id）。
    async testOpenClawBackend(input, token) {
      const response = await TestOpenClawEngineProfile(
        Number(input.id ?? 0),
        new agent_backend_svc.TestBackendRequest({
          ...profileInput(input),
          id: 0,
          useDraft: true,
        }),
        token,
      );
      return {
        ...response,
        openClawAgents: response.openClawAgents ?? [],
        openClawModels: response.openClawModels ?? [],
        grantedScopes: response.grantedScopes ?? [],
      };
    },
    async listHermesAuthProviders(url, deviceId) {
      const response = await ListHermesAuthProviders(
        new agent_backend_svc.ListHermesAuthProvidersRequest({
          url,
          deviceId: deviceId ?? "",
        }),
      );
      return response.providers ?? [];
    },
    async loginHermesBackend(input) {
      const response = await LoginHermesBackend(
        new agent_backend_svc.LoginHermesRequest({
          ...input,
          deviceId: input.deviceId ?? "",
        }),
      );
      return { provider: response.provider, userId: response.userId };
    },
    async logoutHermesBackend(input) {
      await LogoutHermesBackend(
        new agent_backend_svc.LogoutHermesRequest({
          // 引擎配置 id 与旧后端 id 不是同一个空间：只按 URL 退出登录。
          id: 0,
          url: input.url ?? "",
          deviceId: input.deviceId ?? "",
        }),
      );
    },
    async backendCredentialStatus(input) {
      const response = await GetBackendCredentialStatus(
        new agent_backend_svc.BackendCredentialStatusRequest({
          type: input.type,
          syncId: input.syncId ?? "",
          hermesUrl: input.hermesUrl ?? "",
          deviceId: input.deviceId ?? "",
        }),
      );
      return {
        openClawTokenSaved: response.openClawTokenSaved,
        hermesLoggedIn: response.hermesLoggedIn,
        hermesProvider: response.hermesProvider,
        hermesUserId: response.hermesUserId,
      };
    },
    async gatewayStatus() {
      return (await GetGatewayStatus()) as unknown as Record<string, unknown>;
    },
    async localDeviceFingerprint() {
      return await RemoteDeviceFingerprint();
    },
    async listAccountDevices() {
      return await ServerListDevices();
    },
    async listRuntimeDevices() {
      return await RemoteDeviceList();
    },
    async listRuntimeDeviceProviders(deviceID) {
      return await RemoteDeviceListProviders(deviceID);
    },
    onRuntimeDeviceState: options.onRuntimeDeviceState,
  };
}
