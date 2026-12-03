import { describe, expect, it } from "vitest";

import * as pkg from "../index";

/** 已移除这一档桌面端与 agentre-server 都要用，所以视图和名称规则都必须从 barrel 出得去。 */
describe("已移除设备视图的对外契约", () => {
  it("视图从 barrel 出得去", () => {
    expect("MachineRemovedBanner" in pkg).toBe(true);
  });

  it("有名称用名称，没有名称（含只有空白）用指纹前 12 位并给出完整指纹", () => {
    const fp = `sha256:${"0123456789ab".padEnd(64, "c")}`;
    expect(pkg.removedMachineLabel("build-box", fp)).toEqual({
      text: "build-box",
    });
    for (const name of ["", "  ", undefined]) {
      expect(pkg.removedMachineLabel(name, fp)).toEqual({
        text: "sha256:0123456789ab",
        title: fp,
      });
    }
  });
});
