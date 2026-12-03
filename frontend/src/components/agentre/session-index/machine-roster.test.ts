import { describe, expect, it } from "vitest";

import {
  buildMachineRoster,
  machineRosterRank,
  withMachineRosterLabels,
  LOCAL_DEVICE_ID,
} from "./machine-roster";

const local = "本机";

describe("buildMachineRoster", () => {
  it("本机恒在，且排最前 —— 绝大多数会话都落在它上面", () => {
    const roster = buildMachineRoster([], local);

    expect(roster).toEqual([
      {
        deviceId: LOCAL_DEVICE_ID,
        name: local,
        online: true,
        kind: "desktop",
      },
    ]);
  });

  it("一台都没配对时机器轴仍然成立：只有本机一组", () => {
    expect(buildMachineRoster(undefined, local)).toHaveLength(1);
  });

  it("配对的 daemon 跟在本机之后，在线的排前面，同段内按名字", () => {
    const roster = buildMachineRoster(
      [
        { id: 3, name: "zeta", online: false },
        { id: 1, name: "beta", online: true },
        { id: 2, name: "alpha", online: false },
        { id: 4, name: "gamma", online: true },
      ],
      local,
    );

    expect(roster.map((m) => m.name)).toEqual([
      local,
      "beta",
      "gamma",
      "alpha",
      "zeta",
    ]);
  });

  it("本机用 deviceId 0 —— 与 chat_entity.Session.ExecDeviceID 的约定同源", () => {
    // 0 不是「没有机器」：机器轴按 exec_device_id 取数，本机那一组发的就是 0。
    expect(LOCAL_DEVICE_ID).toBe(0);
  });

  it("没有名字的机器不占用别人的名字，如实留空", () => {
    const roster = buildMachineRoster(
      [{ id: 5, name: "", online: true }],
      local,
    );

    expect(roster[1]).toEqual({
      deviceId: 5,
      name: "",
      online: true,
      kind: "agentred",
      fingerprint: undefined,
    });
  });

  it("Given the local machine and a paired agentred without a fingerprint sharing a name, Then both get their kind and no invented fingerprint", () => {
    const roster = buildMachineRoster(
      [{ id: 5, name: local, online: true }],
      local,
    );
    const [machine, paired] = withMachineRosterLabels(roster);

    expect(machine.label).toEqual({
      name: local,
      kind: "desktop",
      fingerprint: "",
    });
    expect(paired.label).toEqual({
      name: local,
      kind: "agentred",
      fingerprint: "",
    });
    expect(JSON.stringify([machine, paired])).not.toContain("device:");
  });

  it("Given two paired agentreds without fingerprints sharing a name, Then both get only their kind — a device id never stands in for a fingerprint", () => {
    const roster = buildMachineRoster(
      [
        { id: 5, name: "box", online: true },
        { id: 6, name: "box", online: true },
      ],
      local,
    );

    expect(
      withMachineRosterLabels(roster)
        .slice(1)
        .map((machine) => machine.label),
    ).toEqual([
      { name: "box", kind: "agentred", fingerprint: "" },
      { name: "box", kind: "agentred", fingerprint: "" },
    ]);
  });

  it("Given the local machine alone, Then its label carries the plain local name and no made-up fingerprint", () => {
    const [machine] = withMachineRosterLabels(buildMachineRoster([], local));

    expect(machine.label).toEqual({
      name: local,
      kind: "",
      fingerprint: "",
    });
    expect(JSON.stringify(machine)).not.toContain("device:");
  });
});

describe("machineRosterRank", () => {
  it("本机是第一（位次 0），其余按 roster 顺序——共享投影的在线优先名次压不过本机", () => {
    // “aaa” 在共享默认顺序里排在本机名前面;桌面端的 rank 必须把它换回本机第一。
    const roster = buildMachineRoster(
      [
        { id: 3, name: "aaa", online: true },
        { id: 4, name: "bbb", online: true },
      ],
      local,
    );

    const rank = machineRosterRank(roster);
    expect(rank.get(LOCAL_DEVICE_ID)).toBe(0);
    expect(rank.get(3)).toBe(1);
    expect(rank.get(4)).toBe(2);
  });

  it("名单外的设备没有位次——由调用方自己决定把它摆到最后，而不是撞上一个同号的位次", () => {
    const rank = machineRosterRank(buildMachineRoster([], local));

    expect(rank.get(9)).toBeUndefined();
  });
});
