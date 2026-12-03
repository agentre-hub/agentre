import * as React from "react";

import { OrgEngineField } from "@agentre-hub/agentre-ui";

import { GetDepartmentEngine } from "../../../../wailsjs/go/app/App";
import type {
  engine_profile_svc,
  department_svc,
} from "../../../../wailsjs/go/models";

import { openEngineProfileCreate } from "../settings/engine-profile-create";
import {
  departmentFollow,
  effectiveOption,
  engineProfileOption,
  type DepartmentEngineWrite,
} from "./member-engine";
import type { OrgDepartment } from "./types";

type Wrap = <R>(fn: () => Promise<R>) => Promise<R | null>;

/**
 * 部门详情「成员默认引擎」（规格 2026-11-25「部门」）：与成员同一张引擎卡；第一项跟随上级
 * 部门（顶层部门跟随账号默认）。部门自己的设置与「跟随」会落到哪份由 GetDepartmentEngine
 * 读；LoadOrg 重拉后（本页写入、别处同步）跟着重读。
 */
export function OrgDepartmentEngine({
  department,
  engineProfiles,
  onSetEngine,
  wrap,
}: {
  department: OrgDepartment;
  engineProfiles: engine_profile_svc.EngineProfileItem[];
  onSetEngine: DepartmentEngineWrite;
  wrap: Wrap;
}) {
  const [view, setView] =
    React.useState<department_svc.DepartmentEngineView | null>(null);
  const seq = React.useRef(0);
  const refreshKey = [
    department.updatetime,
    department.parentId,
    department.defaultEngineProfileId,
  ].join(":");

  React.useEffect(() => {
    const id = ++seq.current;
    void (async () => {
      try {
        const v = await GetDepartmentEngine({ departmentId: department.id });
        if (id === seq.current) setView(v);
      } catch {
        // 读不到时卡按 LoadOrg 带的引用画、「跟随」那一项没有配置名。
      }
    })();
  }, [department.id, refreshKey]);

  const options = React.useMemo(
    () => engineProfiles.map(engineProfileOption),
    [engineProfiles],
  );
  const value = view?.engineProfileId ?? department.defaultEngineProfileId ?? 0;

  const pick = (engineProfileId: number) =>
    void wrap(() =>
      onSetEngine({ departmentId: department.id, engineProfileId }),
    ).then((v) => {
      if (!v) return;
      seq.current++;
      setView(v);
    });

  return (
    <OrgEngineField
      scope="department"
      value={value}
      profiles={options}
      inherited={effectiveOption(view?.inherited, options)}
      follow={departmentFollow(department.parentId)}
      onChange={pick}
      onCreateProfile={openEngineProfileCreate}
    />
  );
}
