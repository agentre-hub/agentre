// Minimal mocks for wailsjs/go/models used in tests.
// Wails-generated model classes are just plain-object pass-through constructors.
//
// **凡是生产代码当值用到的 `<ns>.<Request>.createFrom(...)`，这里都得有一条。**
// 漏一条不会报「找不到模块」：那个 namespace 直接是 `undefined`，读它的属性抛
// TypeError，而调用点通常裹在 try/catch 里 —— 表现是「点了保存什么都没发生」，
// 只在测试里出现，排查成本远高于在这里多写一行。

class ModelClass {
  static createFrom(source: Record<string, unknown> = {}) {
    return new this(source);
  }

  constructor(init?: Record<string, unknown>) {
    if (init) Object.assign(this, init);
  }
}

export const llm_provider_svc = {
  CreateProviderRequest: ModelClass,
  UpdateProviderRequest: ModelClass,
  DeleteProviderRequest: ModelClass,
  DeleteModelRequest: ModelClass,
  SetProviderEnabledRequest: ModelClass,
  SetModelEnabledRequest: ModelClass,
  ProviderRefCountsRequest: ModelClass,
  ModelRefCountsRequest: ModelClass,
  TestConnectionRequest: ModelClass,
  ListModelsRequest: ModelClass,
  PreviewModelsRequest: ModelClass,
  LookupModelRequest: ModelClass,
  GetProviderReachRequest: ModelClass,
  SetProviderReachRequest: ModelClass,
};

export const engine_profile_svc = {
  TestEngineProfileRequest: ModelClass,
  CancelTestEngineProfileRequest: ModelClass,
  ResolveCLIPathRequest: ModelClass,
  ListHermesAuthProvidersRequest: ModelClass,
  LoginHermesRequest: ModelClass,
  LogoutHermesRequest: ModelClass,
  EngineProfileCredentialStatusRequest: ModelClass,
  CreateEngineProfileRequest: ModelClass,
  UpdateEngineProfileRequest: ModelClass,
  DeleteEngineProfileRequest: ModelClass,
  GetEngineProfileRequest: ModelClass,
  ListEngineProfileReferencesRequest: ModelClass,
  SetAccountDefaultEngineProfileRequest: ModelClass,
  ListEngineProfileCLIModelsRequest: ModelClass,
};

export const agent_svc = {
  CreateAgentRequest: ModelClass,
  UpdateAgentRequest: ModelClass,
  DeleteAgentRequest: ModelClass,
  MoveAgentRequest: ModelClass,
  UploadAvatarRequest: ModelClass,
  DeleteAvatarRequest: ModelClass,
  SetMemberModelOverrideRequest: ModelClass,
  SetMemberReasoningEffortOverrideRequest: ModelClass,
  // 成员执行设置视图里的覆盖与生效值（形状同 Go 的 json tag）。
  MemberModelOverrideDTO: ModelClass,
  MemberModelView: ModelClass,
};

export const department_svc = {
  AgentSkillDTO: ModelClass,
  // LoadOrg 成员行上适用的模型覆盖（spec 2026-12-10「组织索引」）。
  AgentModelOverrideView: ModelClass,
  AgentToolDTO: ModelClass,
  CreateDepartmentRequest: ModelClass,
  UpdateDepartmentRequest: ModelClass,
  DeleteDepartmentRequest: ModelClass,
  MoveDepartmentRequest: ModelClass,
};

export const httpgateway = {};

export const chat_svc = {
  SendRequest: ModelClass,
  EnqueueRequest: ModelClass,
  AnswerToolApprovalRequest: ModelClass,
  AnswerToolApprovalResponse: ModelClass,
  ReadDroppedImagesRequest: ModelClass,
};

export const automation_svc = {
  SaveAutomationRequest: ModelClass,
  DryRunRequest: ModelClass,
};

export const app = {
  MemoryCreateRequest: ModelClass,
};

export const plugin_svc = {
  AddPluginInput: ModelClass,
  AddSourceInput: ModelClass,
  CallPluginPageInput: ModelClass,
  InspectPluginSourceInput: ModelClass,
  InstallMarketInput: ModelClass,
  OpenPluginCallInput: ModelClass,
  OpenPluginCallResult: ModelClass,
  PluginCallSurface: ModelClass,
  PluginPatchInput: ModelClass,
  SetPluginSecretsInput: ModelClass,
};

export const plugingate = {
  CallMessage: ModelClass,
};

export const app_svc = {
  AppUpdateInput: ModelClass,
  AppShareUpdateInput: ModelClass,
  AppRegisterDirectoryInput: ModelClass,
  CreateWebAppInput: ModelClass,
  UpdateWebAppInput: ModelClass,
  InstallMarketAppInput: ModelClass,
};
