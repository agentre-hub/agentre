// CLI 引擎在本机 $PATH 里的探测：新建时对几个 CLI 引擎各探一次，给类型选择器上
// 「已安装 / 未安装」徽标。引擎配置不属于某台设备，可执行文件路径是设备事实（设置 ›
// 设备），这里不读也不写路径。
import * as React from "react";

import { engine_profile_svc } from "../port-bridge";
import type { EngineSettingsBridge } from "../port-bridge";
import type { BackendType, CLIProbe } from "../engine-profiles-shared";

import type { EditorState } from "./editor-types";

// 打开新建对话框时会对这几个类型各探一次本机的 $PATH。hermes 不在其中：它连接
// 一个已在运行的 `hermes serve`，没有 CLI 可探。
const CLI_BACKEND_TYPES: BackendType[] = [
  "claudecode",
  "codex",
  "piagent",
  "antigravity",
];

export function useCliProbes(args: {
  stateKind: EditorState["kind"];
  canProbe?: EngineSettingsBridge["canProbeCLIPath"];
  resolveCliPath: EngineSettingsBridge["ResolveEngineProfileCLIPath"];
}) {
  const { stateKind, canProbe, resolveCliPath } = args;
  // 类型选择器右侧徽标的数据源：几个 CLI 引擎在本机 $PATH 里的探测结果。
  const [cliProbes, setCliProbes] = React.useState<
    Partial<Record<BackendType, CLIProbe>>
  >({});

  // 新建时对几个 CLI 引擎各探一次，让「装没装」在选类型这一步就可见。探测不阻塞
  // 选择：飞行中的类型照样可以点。宿主不提供探测端口（例如没有本机的 Web 控制台）
  // 时跳过探测，不闪「探测中」也不渲染探测徽标。
  React.useEffect(() => {
    if (stateKind !== "create") return;
    if (canProbe && !canProbe()) {
      setCliProbes((prev) => (Object.keys(prev).length === 0 ? prev : {}));
      return;
    }
    let cancelled = false;
    setCliProbes(
      Object.fromEntries(
        CLI_BACKEND_TYPES.map((cliType) => [
          cliType,
          { state: "probing", path: "" },
        ]),
      ) as Partial<Record<BackendType, CLIProbe>>,
    );
    for (const cliType of CLI_BACKEND_TYPES) {
      void (async () => {
        let probe: CLIProbe;
        try {
          const r = await resolveCliPath({
            type: cliType,
          } as engine_profile_svc.ResolveCLIPathRequest);
          probe = {
            state: r.found ? "installed" : "missing",
            path: r.found ? r.path : "",
          };
        } catch {
          // 探测本身报错：只能说「探测失败」，不能说「未安装」。
          probe = { state: "failed", path: "" };
        }
        if (cancelled) return;
        setCliProbes((prev) => ({ ...prev, [cliType]: probe }));
      })();
    }
    return () => {
      cancelled = true;
    };
  }, [stateKind, canProbe, resolveCliPath]);

  return { cliProbes };
}
