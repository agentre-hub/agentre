import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import {
  PLUGIN_ERROR_CODES,
  PluginErrorText,
  formatPluginErrorText,
  resolvePluginError,
  type PluginErrorCode,
} from "./error-text";

describe("PluginErrorText", () => {
  it("Given a needs_config code with missing fields, When rendered, Then it names the missing items and gives the next step", () => {
    render(
      <PluginErrorText
        code="needs_config"
        missingConfig={["GITHUB_TOKEN", "ORG_SLUG"]}
      />,
    );

    expect(screen.getByText(/GITHUB_TOKEN/)).toBeInTheDocument();
    expect(screen.getByText(/ORG_SLUG/)).toBeInTheDocument();
  });

  it("Given a missing_runtime code with command name, When rendered, Then it names the command without narrating the adjacent button", () => {
    render(<PluginErrorText code="missing_runtime" missingCommand="node" />);

    expect(screen.getByText(/node/)).toBeInTheDocument();
    expect(screen.queryByText(/re-check/i)).not.toBeInTheDocument();
  });

  it("Given a needs_login code, When rendered, Then it states the fact without narrating the Sign in button", () => {
    render(<PluginErrorText code="needs_login" />);

    expect(screen.getByText(/Not signed in/i)).toBeInTheDocument();
    expect(screen.queryByText(/click/i)).not.toBeInTheDocument();
  });

  it("Given a raw English backend error alongside a reason code, When rendered, Then friendly guidance shows first and raw text is expandable", async () => {
    const raw = "dial tcp 127.0.0.1:9999: connect: connection refused";
    render(<PluginErrorText code="connect_failed" raw={raw} />);

    expect(screen.getByText(/Failed to connect/i)).toBeInTheDocument();
    expect(screen.queryByText(/click retry/i)).not.toBeInTheDocument();
    expect(screen.queryByText(raw)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /details/i }));
    expect(screen.getByText(raw)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /hide/i }));
    expect(screen.queryByText(raw)).not.toBeInTheDocument();
  });

  it("Given an unrecognized raw error without a code, When resolved, Then it classifies known patterns or falls back to a safe generic hint", () => {
    expect(
      resolvePluginError({ raw: "ECONNREFUSED 127.0.0.1:8080" }).code,
    ).toBe("connect_failed");
    expect(
      resolvePluginError({ raw: "duplicate plugin key: github" }).code,
    ).toBe("duplicate_key");
    expect(resolvePluginError({ raw: "something totally custom" }).code).toBe(
      "unknown",
    );
  });

  it("Given subject='app', When every known error code is rendered in en and zh-CN, Then neither language mentions 插件 or plugin", () => {
    const allCodes: readonly PluginErrorCode[] = PLUGIN_ERROR_CODES;

    for (const lng of ["en", "zh-CN"] as const) {
      const instance = createInstance();
      void instance.use(initReactI18next).init({
        lng,
        fallbackLng: lng,
        resources: {
          [lng]: {
            [AGENTRE_UI_NAMESPACE]: agentreUiResources[lng],
          },
        },
        interpolation: { escapeValue: false },
      });

      const t = instance.getFixedT(lng, AGENTRE_UI_NAMESPACE);

      for (const code of allCodes) {
        if (code !== "unknown") {
          expect(resolvePluginError({ code }).code).toBe(code);
        }

        const helperText = formatPluginErrorText(code, t, { subject: "app" });
        expect(
          helperText.trim().length,
          `${lng}:${code} helper should return text`,
        ).toBeGreaterThan(0);
        expect(
          helperText,
          `${lng}:${code} helper must not contain 插件`,
        ).not.toMatch(/插件/);
        expect(
          helperText,
          `${lng}:${code} helper must not contain plugin`,
        ).not.toMatch(/plugin/i);

        const { container, unmount } = render(
          <I18nextProvider i18n={instance}>
            <PluginErrorText code={code} subject="app" />
          </I18nextProvider>,
        );
        const text = container.textContent ?? "";
        expect(text).toBe(helperText);
        unmount();
      }
    }
  });

  it("Given an account server that cannot install from a source, When formatted, Then the text says why and that a local directory in the desktop app works instead", () => {
    const instance = createInstance();
    void instance.use(initReactI18next).init({
      lng: "zh-CN",
      resources: {
        "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
        en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
      },
      interpolation: { escapeValue: false },
    });
    const en = instance.getFixedT("en", AGENTRE_UI_NAMESPACE);
    const zh = instance.getFixedT("zh-CN", AGENTRE_UI_NAMESPACE);

    for (const code of ["source_refused", "source_unavailable"]) {
      expect(formatPluginErrorText(code, en)).toMatch(/local directory/i);
      expect(formatPluginErrorText(code, zh)).toMatch(/本地目录/);
    }
    expect(formatPluginErrorText("source_refused", en)).toMatch(/HTTPS/);
    const texts = [
      "account_server_unreachable",
      "account_version_mismatch",
      "account_changed",
      "source_refused",
      "source_unavailable",
      "source_too_large",
      "preview_stale",
      "storage_full",
    ].map((code) => formatPluginErrorText(code, en));
    expect(new Set(texts).size).toBe(texts.length);
    expect(texts).not.toContain(formatPluginErrorText("unknown", en));
  });

  it("Given specific plugin, app, and sharing codes, When formatted via formatPluginErrorText, Then each states its true fact and next step in en and zh-CN", () => {
    const createFixedT = (lng: "en" | "zh-CN") => {
      const instance = createInstance();
      void instance.use(initReactI18next).init({
        lng,
        fallbackLng: lng,
        resources: {
          [lng]: {
            [AGENTRE_UI_NAMESPACE]: agentreUiResources[lng],
          },
        },
        interpolation: { escapeValue: false },
      });
      return instance.getFixedT(lng, AGENTRE_UI_NAMESPACE);
    };

    const tEn = createFixedT("en");
    const tZh = createFixedT("zh-CN");

    expect(formatPluginErrorText("update_confirm_required", tEn)).toMatch(
      /confirm/i,
    );
    expect(formatPluginErrorText("official_source_protected", tEn)).toMatch(
      /official source/i,
    );
    expect(formatPluginErrorText("device_placement_required", tEn)).toMatch(
      /device/i,
    );
    expect(formatPluginErrorText("plugin_starting", tEn)).toMatch(/starting/i);
    expect(formatPluginErrorText("plugin_stopped", tEn)).toMatch(
      /not running/i,
    );
    expect(formatPluginErrorText("plugin_disabled", tEn)).toMatch(/disabled/i);
    expect(formatPluginErrorText("plugin_not_found", tEn)).toMatch(
      /not installed/i,
    );
    expect(formatPluginErrorText("wrong_device", tEn)).toMatch(
      /another device/i,
    );
    expect(formatPluginErrorText("tool_not_found", tEn)).toMatch(/tool/i);
    expect(formatPluginErrorText("tool_off", tEn)).toMatch(/turned off/i);
    expect(formatPluginErrorText("agent_not_granted", tEn)).toMatch(
      /not authorized/i,
    );
    expect(formatPluginErrorText("page_call_mismatch", tEn)).toMatch(
      /no longer matches/i,
    );
    expect(formatPluginErrorText("download_failed", tEn)).toMatch(/download/i);
    expect(formatPluginErrorText("catalog_invalid_source", tEn)).toMatch(
      /source/i,
    );
    expect(formatPluginErrorText("invalid_params", tEn)).toMatch(/invalid/i);
    expect(formatPluginErrorText("secret_too_large", tEn)).toMatch(/64 KiB/i);
    expect(formatPluginErrorText("payload_too_large", tEn)).toMatch(
      /size limit/i,
    );
    expect(formatPluginErrorText("bind_invalid", tEn)).toMatch(/invalid/i);

    expect(formatPluginErrorText("app_not_found", tEn)).toMatch(/not found/i);
    expect(formatPluginErrorText("app_not_running", tEn)).toMatch(
      /not running/i,
    );
    expect(formatPluginErrorText("app_already_exists", tEn)).toMatch(
      /already exists/i,
    );
    expect(formatPluginErrorText("app_start_timeout", tEn)).toMatch(/30/i);
    expect(formatPluginErrorText("app_start_failed", tEn)).toMatch(
      /failed to start/i,
    );
    expect(formatPluginErrorText("app_unsupported_kind", tEn)).toMatch(/kind/i);
    expect(formatPluginErrorText("app_install_unsupported", tEn)).toMatch(
      /desktop/i,
    );
    expect(formatPluginErrorText("web_app_too_large", tEn)).toMatch(/1 MiB/i);

    expect(formatPluginErrorText("share_not_logged_in", tEn)).toMatch(
      /sign in/i,
    );
    expect(formatPluginErrorText("share_domain_not_configured", tEn)).toMatch(
      /domain/i,
    );
    expect(formatPluginErrorText("share_not_found", tEn)).toMatch(/not found/i);
    expect(formatPluginErrorText("share_agent_ack_required", tEn)).toMatch(
      /risk/i,
    );
    expect(formatPluginErrorText("share_not_allowed", tEn)).toMatch(
      /can't be shared/i,
    );
    expect(formatPluginErrorText("share_password_too_short", tEn)).toMatch(/6/);
    expect(formatPluginErrorText("share_password_too_long", tEn)).toMatch(
      /too long/i,
    );
    expect(formatPluginErrorText("share_content_too_large", tEn)).toMatch(
      /size limit/i,
    );
    expect(formatPluginErrorText("share_content_required", tEn)).toMatch(
      /empty/i,
    );
    expect(formatPluginErrorText("share_invalid_expiry", tEn)).toMatch(
      /expiry/i,
    );
    expect(formatPluginErrorText("share_failed", tEn)).toMatch(/sharing/i);

    // zh-CN spot checks + unknown fallback
    expect(formatPluginErrorText("app_start_timeout", tZh)).toContain("30");
    expect(formatPluginErrorText("share_password_too_short", tZh)).toContain(
      "6",
    );
    expect(formatPluginErrorText("web_app_too_large", tZh)).toContain("1 MiB");
    expect(formatPluginErrorText("not_a_real_code", tEn)).toBe(
      formatPluginErrorText("unknown", tEn),
    );
  });
});
