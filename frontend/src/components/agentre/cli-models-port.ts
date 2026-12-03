/**
 * 桌面端这一侧的 `ListCliModels` 端口：把 Wails 的 CLI 模型目录绑定裹成共享 Picker
 * 认的目录契约。引擎配置编辑框与会话 pill 都从这里取，字段映射只有这一份。
 *
 * 查询进程不带会话模型；它的 effectiveModelId 只描述 CLI 默认，绝不作为会话的实际报告。
 */
import type { CliModelCatalog, ListCliModels } from "@agentre-hub/agentre-ui";

import { ListEngineProfileCLIModels } from "../../../wailsjs/go/app/App";
import { engine_profile_svc } from "../../../wailsjs/go/models";

function cliModelCatalogView(
  result: engine_profile_svc.ListCLIModelsResponse,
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

// 引擎配置在某台设备上的目录：`engineProfileId` 是配置 id，device 是执行它的设备指纹（空 = 本机）。
// 会话 pill 按会话所在的设备取。
export function engineProfileCLIModelsOn(device: string): ListCliModels {
  return async (request) =>
    cliModelCatalogView(
      await ListEngineProfileCLIModels(
        new engine_profile_svc.ListEngineProfileCLIModelsRequest({
          engineProfileId: Number(request.engineProfileId),
          device,
          refresh: request.refresh,
        }),
      ),
    );
}

// 引擎配置编辑框的目录：配置本身没有设备，按本机查。
export const listEngineProfileCLIModels: ListCliModels =
  engineProfileCLIModelsOn("");
