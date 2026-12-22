import { describe, expect, it } from "vitest";

import { discoverFailure } from "./discover-failure";

// 左边是执行端（internal/pkg/llmurl）真正会返回的原文。
describe("discoverFailure", () => {
  it.each([
    [
      "拉取模型列表失败: upstream returned HTTP status 401",
      { kind: "auth", code: "401" },
    ],
    ["upstream returned HTTP status 404", { kind: "endpoint", code: "404" }],
    ["upstream returned HTTP status 502", { kind: "server", code: "502" }],
    ["upstream returned HTTP status 429", { kind: "status", code: "429" }],
    [
      'upstream request failed: Get "http://127.0.0.1:9/v1/models": dial tcp 127.0.0.1:9: connect: connection refused',
      { kind: "network" },
    ],
    [
      'upstream request failed: Get "https://x/v1/models": context deadline exceeded',
      { kind: "network" },
    ],
    [
      'upstream request failed: Get "https://x/v1/models": tls: failed to verify certificate: x509: certificate signed by unknown authority',
      { kind: "network" },
    ],
    // 地址通了，回来的却不是模型列表：多半是 Base URL 填错。
    ["invalid upstream response", { kind: "badAddress" }],
    ["invalid upstream URL", { kind: "badAddress" }],
    [
      'upstream request failed: Get "ollama:11434/v1/models": unsupported protocol scheme "ollama"',
      { kind: "badAddress" },
    ],
    ["unsupported provider type", { kind: "unsupported" }],
    ["something else entirely", { kind: "generic" }],
  ])("Given %s, Then it is classified as %o", (raw, want) => {
    expect(discoverFailure(new Error(raw), (key) => key)).toEqual(want);
  });
});
