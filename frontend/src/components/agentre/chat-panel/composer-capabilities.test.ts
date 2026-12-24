import { describe, expect, it } from "vitest";

import { Capabilities, toDeliveryProfile } from "../capability/types";
import { deriveComposerCapabilities } from "./composer-capabilities";

function capsWith(names: string[]) {
  return new Capabilities(new Set(names), {
    allowedModes: [],
    defaultMode: "",
    switchableDuringTurn: false,
    order: [],
  });
}

describe("deriveComposerCapabilities", () => {
  // Hermes 只声明了 abort：steer / permission mode / 反向提问 / 图片 /
  // 思考力度 / 压缩都还没实现，UI 必须诚实地一并关掉。
  it("Given the hermes runtime advertises only abort, Then every unfinished control stays off", () => {
    const caps = deriveComposerCapabilities(capsWith(["abort"]));

    expect(caps).toEqual({
      canSteer: false,
      canSetPermissionMode: false,
      canAnswerUserAsk: false,
      supportsReasoningEffort: false,
      supportsImageInput: false,
      canStopBackgroundTask: false,
      supportsCompact: false,
      supportsForkSession: false,
      runningDelivery: undefined,
    });
  });

  it.each([
    [["insert", "after_turn", "now"], "insert"],
    [["after_turn", "now"], "after_turn"],
  ] as const)(
    "Given a session that delivers by %s, Then a message sent while it runs goes out as %s",
    (modes, mode) => {
      const caps = new Capabilities(
        new Set(["steer"]),
        capsWith([]).permissionModeMeta,
        toDeliveryProfile({ modes: [...modes] }),
      );
      expect(deriveComposerCapabilities(caps)).toMatchObject({
        canSteer: true,
        runningDelivery: mode,
      });
    },
  );

  it("Given a session that takes no message while it runs, Then nothing is queued", () => {
    const caps = new Capabilities(
      new Set(["steer"]),
      capsWith([]).permissionModeMeta,
      toDeliveryProfile({ modes: [] }),
    );
    expect(deriveComposerCapabilities(caps)).toMatchObject({
      canSteer: false,
      runningDelivery: undefined,
    });
  });

  // fork_session 是「重新生成 / 编辑 / 分叉」三个入口的唯一开关（spec 决策 5/6）：
  // 声明了才摆按钮，没声明（ACP / Hermes / OpenClaw）一个都不摆。
  it("Given a backend that advertises fork_session, Then the fork/rerun/edit gate is on", () => {
    expect(
      deriveComposerCapabilities(capsWith(["abort", "fork_session"]))
        .supportsForkSession,
    ).toBe(true);
  });

  it("Given a backend without fork_session, Then the gate stays off", () => {
    expect(
      deriveComposerCapabilities(capsWith(["abort"])).supportsForkSession,
    ).toBe(false);
  });

  // caps 未到位时不凭空断言支持：与其它控件同一条保守规则。
  it("Given capabilities have not loaded yet, Then the fork gate stays off", () => {
    expect(deriveComposerCapabilities(null).supportsForkSession).toBe(false);
    expect(deriveComposerCapabilities(undefined).supportsForkSession).toBe(
      false,
    );
  });

  it("Given a claudecode capability set, Then the controls it implements are on", () => {
    const caps = deriveComposerCapabilities(
      capsWith([
        "abort",
        "steer",
        "set_permission_mode",
        "answer_user_ask",
        "image_input",
        "reasoning_effort",
        "compact",
      ]),
    );

    expect(caps.canSteer).toBe(true);
    expect(caps.canSetPermissionMode).toBe(true);
    expect(caps.canAnswerUserAsk).toBe(true);
    expect(caps.supportsCompact).toBe(true);
  });

  // caps 还没到时不能凭空断言「不支持」：compact 沿用既有回落（codex / piagent
  // 走自家压缩通路），steer 也不拦（确知不支持才拦），其余控件保守关闭。
  it("Given capabilities have not loaded yet, Then compact keeps the codex/piagent fallback", () => {
    expect(deriveComposerCapabilities(null, "codex").supportsCompact).toBe(
      true,
    );
    expect(deriveComposerCapabilities(null, "piagent").supportsCompact).toBe(
      true,
    );
    expect(deriveComposerCapabilities(null, "claudecode").supportsCompact).toBe(
      false,
    );
    expect(deriveComposerCapabilities(null, "claudecode").canSteer).toBe(true);
  });
});
