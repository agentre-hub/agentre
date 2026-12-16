import { describe, expect, it } from "vitest";

import {
  buildFrameHtml,
  buildInnerCsp,
  buildOuterCsp,
  buildThemeStyle,
  isAllowedMessageSource,
  MAX_SANDBOX_MESSAGE_LENGTH,
  MCP_APPS_PROTOCOL_VERSION,
  parseAllowedLinkUrl,
  parseFrameMessage,
  SANDBOX_ATTRIBUTES,
  SandboxFrame,
  validateAllowedDomains,
} from "../index";

describe("sandbox public API", () => {
  it("exports SandboxFrame, buildFrameHtml, CSP helpers, and protocol parsers from the package barrel", () => {
    expect(typeof SandboxFrame).toBe("object"); // forwardRef
    expect(typeof buildFrameHtml).toBe("function");
    expect(typeof buildOuterCsp).toBe("function");
    expect(typeof buildInnerCsp).toBe("function");
    expect(typeof buildThemeStyle).toBe("function");
    expect(typeof validateAllowedDomains).toBe("function");
    expect(typeof parseFrameMessage).toBe("function");
    expect(typeof parseAllowedLinkUrl).toBe("function");
    expect(typeof isAllowedMessageSource).toBe("function");
    expect(SANDBOX_ATTRIBUTES).toBe("allow-scripts allow-forms");
    expect(MCP_APPS_PROTOCOL_VERSION).toBe("2026-01-26");
    expect(MAX_SANDBOX_MESSAGE_LENGTH).toBe(8000);
  });
});
