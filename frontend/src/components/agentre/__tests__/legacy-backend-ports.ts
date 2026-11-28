// 旧的「后端 × 设备」端口适配（拷自改造前的桌面端口）。桌面宿主已改接引擎配置，
// 这份只服务 agent-backends.test.tsx：共享面板在没有 engineProfiles 端口时仍是旧的
// 设备绑定形态（server 控制台暂时还在用），这个文件继续经 Wails 夹具覆盖它。
// 共享面板的旧形态随控制台迁移一起删除时，这份与那个测试一并删。
import {
  CancelTestAgentBackend,
  CreateAgentBackend,
  CreateLLMProvider,
  CreateOpenClawAgentBackend,
  DeleteAgentBackend,
  DeleteLLMModel,
  DeleteLLMProvider,
  GetAgentBackendCLIOverlay,
  GetBackendCredentialStatus,
  GetGatewayStatus,
  ImportLLMModels,
  LLMModelRefCounts,
  LLMProviderRefCounts,
  ListAgentBackendCLIOverlays,
  ListAgentBackends,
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
  ScanAndCreateAgentBackends,
  ServerListDevices,
  SetLLMModelDefault,
  SetAgentBackendCLIOverlay,
  SetLLMModelEnabled,
  SetLLMProviderEnabled,
  TestAgentBackend,
  TestLLMProvider,
  TestOpenClawAgentBackend,
  UpdateAgentBackend,
  UpdateOpenClawAgentBackend,
  UpdateLLMModel,
  UpdateLLMProvider,
  LogoutHermesBackend,
} from "../../../../wailsjs/go/app/App";
import {
  agent_backend_svc,
  llm_provider_svc,
} from "../../../../wailsjs/go/models";
import type {
  BackendView,
  EngineSettingsPorts,
  ModelView,
  ProviderView,
} from "@agentre-hub/agentre-ui";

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

function backendView(item: agent_backend_svc.BackendItem): BackendView {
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
    deviceName: item.deviceName,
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
    deviceId: item.deviceId,
    cliByDevice: [],
  };
}

// listBackendsWithOverlays 列出全部 backend,并把每台的 CLI overlay 合并进
// cliByDevice(缺本机那行时补一行 path 档)。listBackends / scanBackends 只差
// scan 前是否先跑一次 ScanAndCreate。
async function listBackendsWithOverlays(): Promise<BackendView[]> {
  const [backendResponse, overlayResponse, localFingerprint] =
    await Promise.all([
      ListAgentBackends(),
      ListAgentBackendCLIOverlays(),
      RemoteDeviceFingerprint(),
    ]);
  const overlaysByBackend = new Map<
    string,
    Array<{
      fingerprint: string;
      status: "recognized" | "path" | "unchecked";
    }>
  >();
  for (const overlay of overlayResponse.items ?? []) {
    const rows = overlaysByBackend.get(overlay.backendSyncId) ?? [];
    rows.push({
      fingerprint: overlay.fingerprint,
      status: overlay.status as "recognized" | "path" | "unchecked",
    });
    overlaysByBackend.set(overlay.backendSyncId, rows);
  }
  return (backendResponse.items ?? []).map((item) => ({
    ...backendView(item),
    cliByDevice: (() => {
      const rows = (overlaysByBackend.get(item.syncId) ?? []).map(
        (overlay) => ({
          deviceId: overlay.fingerprint,
          status: overlay.status,
        }),
      );
      if (!rows.some((row) => row.deviceId === localFingerprint))
        rows.push({
          deviceId: localFingerprint || "desktop",
          status: "path",
        });
      return rows;
    })(),
  }));
}

/** Wails-only wiring for the shared engine UI. */
export function createLegacyBackendEnginePorts(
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
      return listBackendsWithOverlays();
    },
    async createBackend(input) {
      const response = await CreateAgentBackend(
        new agent_backend_svc.CreateBackendRequest(input),
      );
      return backendView(required(response.item, "Created backend"));
    },
    async updateBackend(id, input) {
      const response = await UpdateAgentBackend(
        new agent_backend_svc.UpdateBackendRequest({
          ...input,
          id: Number(id),
        }),
      );
      return backendView(required(response.item, "Updated backend"));
    },
    async deleteBackend(id) {
      await DeleteAgentBackend(
        new agent_backend_svc.DeleteBackendRequest({ id: Number(id) }),
      );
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
    async scanBackends() {
      await ScanAndCreateAgentBackends();
      return listBackendsWithOverlays();
    },
    async scanBackendResults() {
      return (await ScanAndCreateAgentBackends()).results ?? [];
    },
    async testBackend(input) {
      const response = await TestAgentBackend(
        new agent_backend_svc.TestBackendRequest({
          ...input,
          id: Number(input.id),
        }),
      );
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
    async createOpenClawBackend(input, token) {
      const response = await CreateOpenClawAgentBackend(
        new agent_backend_svc.CreateBackendRequest(input),
        token,
      );
      return backendView(required(response.item, "Created OpenClaw backend"));
    },
    async updateOpenClawBackend(id, input, token, clearToken) {
      const response = await UpdateOpenClawAgentBackend(
        new agent_backend_svc.UpdateBackendRequest({
          ...input,
          id: Number(id),
        }),
        token,
        clearToken,
      );
      return backendView(required(response.item, "Updated OpenClaw backend"));
    },
    async testOpenClawBackend(input, token) {
      const response = await TestOpenClawAgentBackend(
        new agent_backend_svc.TestBackendRequest({
          ...input,
          id: Number(input.id),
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
          id: Number(input.id ?? 0),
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
    cliPath: {
      async get(backendSyncID, deviceId) {
        const response = await GetAgentBackendCLIOverlay(
          new agent_backend_svc.GetCLIOverlayRequest({
            backendSyncId: backendSyncID,
            deviceId,
          }),
        );
        return response.cliPath || null;
      },
      async set(backendSyncID, deviceId, path) {
        await SetAgentBackendCLIOverlay(
          new agent_backend_svc.SetCLIOverlayRequest({
            backendSyncId: backendSyncID,
            deviceId,
            cliPath: path,
          }),
        );
      },
    },
  };
}
