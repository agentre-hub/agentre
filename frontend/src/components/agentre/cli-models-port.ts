/**
 * 桌面端这一侧的 `ListCliModels` 端口：把 Wails 的 CLI 模型目录绑定裹成共享 Picker
 * 认的目录契约。后端设置、引擎配置与会话 pill 都从这里取，字段映射只有这一份。
 *
 * 查询进程不带会话模型；它的 effectiveModelId 只描述 CLI 默认，绝不作为会话的实际报告。
 */
import type { CliModelCatalog, ListCliModels } from "@agentre-hub/agentre-ui";

import {
  ListCLIModels,
  ListEngineProfileCLIModels,
} from "../../../wailsjs/go/app/App";
import { agent_backend_svc } from "../../../wailsjs/go/models";

function cliModelCatalogView(
  result: agent_backend_svc.ListCLIModelsResponse,
): CliModelCatalog {
  return {
    models: result.models.map((model) => ({
      value: model.value,
      label: model.displayName,
      modelId: model.modelId,
      group: model.group,
      legacy: model.legacy,
    })),
    effectiveValue: result.effectiveValue,
    effectiveModelId: result.effectiveModelId,
    error: result.error,
  };
}

export const listCLIModels: ListCliModels = async (request) =>
  cliModelCatalogView(
    await ListCLIModels({
      backendId: Number(request.backendId),
      refresh: request.refresh,
    }),
  );

// 引擎配置的目录：`backendId` 是配置 id；配置没有设备，按本机查（device 空 = 本机）。
export const listEngineProfileCLIModels: ListCliModels = async (request) =>
  cliModelCatalogView(
    await ListEngineProfileCLIModels(
      new agent_backend_svc.ListEngineProfileCLIModelsRequest({
        engineProfileId: Number(request.backendId),
        device: "",
        refresh: request.refresh,
      }),
    ),
  );
