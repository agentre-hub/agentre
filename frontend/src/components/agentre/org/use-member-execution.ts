import * as React from "react";

import type { OrgAvailabilityState } from "@agentre-hub/agentre-ui";

import {
  GetMemberEngine,
  GetMemberSkillCatalog,
  ListDevicePrefs,
  ListMemberAvailability,
} from "../../../../wailsjs/go/app/App";
import type {
  agent_svc,
  device_pref_svc,
  skill_svc,
} from "../../../../wailsjs/go/models";
import { classifyAppError, type AppError } from "@/lib/app-error";

/**
 * 成员详情「执行」栏的读：执行设置（引用 / 约束 / 授权）、派发判定（不带项目）、设备清单
 * （约束的候选标签与设备）、按生效运行时的技能目录。四份各读各的，一份失败不拖累别的。
 *
 * refreshKey 变了（LoadOrg 重拉后这名成员或它继承的配置变了）就全部重读；写口返回的执行
 * 设置用 applyView 就地换上，判定与目录再跟着重读。
 */
export function useMemberExecution(agentId: number, refreshKey: string) {
  const [view, setView] = React.useState<agent_svc.MemberEngineView | null>(
    null,
  );
  const [availability, setAvailability] = React.useState<OrgAvailabilityState>({
    kind: "loading",
  });
  const [providerName, setProviderName] = React.useState<string>();
  const [devices, setDevices] = React.useState<device_pref_svc.DeviceItem[]>(
    [],
  );
  const [catalog, setCatalog] =
    React.useState<skill_svc.MemberSkillCatalogDTO | null>(null);
  const [catalogLoading, setCatalogLoading] = React.useState(false);
  const [catalogError, setCatalogError] = React.useState<AppError | null>(null);
  // 只认最新一次读：切成员或连续写入时，慢的那次应答不能盖掉新的。
  const seq = React.useRef({ view: 0, availability: 0, catalog: 0 });

  const loadView = React.useCallback(async () => {
    const id = ++seq.current.view;
    try {
      const v = await GetMemberEngine({ agentId });
      if (id === seq.current.view) setView(v);
    } catch {
      // 读不到执行设置时引擎卡回落到 LoadOrg 里的生效配置，不另起一条错误。
    }
  }, [agentId]);

  const loadAvailability = React.useCallback(async () => {
    const id = ++seq.current.availability;
    setAvailability((s) => (s.kind === "ready" ? s : { kind: "loading" }));
    try {
      const plan = await ListMemberAvailability(agentId);
      if (id !== seq.current.availability) return;
      setProviderName(
        plan?.engine?.modelSource === "provider"
          ? plan.engine.providerName || undefined
          : undefined,
      );
      setAvailability({ kind: "ready", devices: plan?.devices ?? [] });
    } catch {
      if (id === seq.current.availability) setAvailability({ kind: "failed" });
    }
  }, [agentId]);

  const loadCatalog = React.useCallback(
    async (refresh: boolean): Promise<AppError | null> => {
      const id = ++seq.current.catalog;
      setCatalogLoading(true);
      setCatalogError(null);
      try {
        const c = await GetMemberSkillCatalog(agentId, refresh);
        if (id === seq.current.catalog) setCatalog(c);
        return null;
      } catch (err) {
        const failure = classifyAppError(err);
        if (id === seq.current.catalog) setCatalogError(failure);
        return failure;
      } finally {
        if (id === seq.current.catalog) setCatalogLoading(false);
      }
    },
    [agentId],
  );

  const loadDevices = React.useCallback(async () => {
    try {
      const res = await ListDevicePrefs();
      setDevices(res?.items ?? []);
    } catch {
      // 设备清单只给约束提供候选；读不到就是没有候选。
    }
  }, []);

  React.useEffect(() => {
    void loadView();
    void loadAvailability();
    void loadCatalog(false);
    void loadDevices();
  }, [loadView, loadAvailability, loadCatalog, loadDevices, refreshKey]);

  const applyView = React.useCallback(
    (v: agent_svc.MemberEngineView | void | null) => {
      if (!v) return;
      seq.current.view++;
      setView(v);
    },
    [],
  );

  return {
    view,
    availability,
    providerName,
    devices,
    catalog,
    catalogLoading,
    catalogError,
    applyView,
    reloadAvailability: loadAvailability,
    reloadCatalog: loadCatalog,
  };
}
