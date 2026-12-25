import { describe, expect, it } from "vitest";

import {
  SurfaceCallSendError,
  createSurfaceCallErrors,
  surfaceCallErrorKind,
} from "./call-errors";
import { SURFACE_CALL_ERROR_KEYS } from "./protocol";

const errors = createSurfaceCallErrors((key) => `文案:${key}`);

describe("插件调用的错误", () => {
  it("Given 认识的结果码, When 归类, Then 就是同名类别；不认识、空的与原型上的名字归为插件出错", () => {
    for (const kind of Object.keys(SURFACE_CALL_ERROR_KEYS)) {
      expect(surfaceCallErrorKind(kind)).toBe(kind);
    }
    expect(surfaceCallErrorKind(" Disabled ")).toBe("disabled");
    for (const unknown of ["result", "whatever", "constructor", "", null]) {
      expect(surfaceCallErrorKind(unknown)).toBe("plugin_error");
    }
  });

  it("Given 非正常结束, When 交给页面, Then 只有类别与本地化说明", () => {
    expect(errors.end("tool_off")).toEqual({
      ok: false,
      error: { kind: "tool_off", message: "文案:surface.callError.tool_off" },
    });
  });

  it("Given 发送被拒, When 交给页面, Then 页面认识的原因原样给出，其余归为调用失败", () => {
    const cause = new Error("dial tcp 10.0.0.1");
    const tooLarge = errors.sendError("call_message_too_large", { cause });
    expect(tooLarge).toBeInstanceOf(SurfaceCallSendError);
    expect(tooLarge.reason).toBe("call_message_too_large");
    expect(tooLarge.message).toBe(
      "文案:surface.callError.call_message_too_large",
    );
    expect(tooLarge.cause).toBe(cause);
    expect(errors.sendError("device_offline").reason).toBe("call_failed");
  });
});
