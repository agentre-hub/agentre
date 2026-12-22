import * as React from "react";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import {
  installClipboard,
  restoreClipboardEnv,
} from "../lib/__testing__/clipboard";
import { AutomationEditor } from "./automation-editor";
import type {
  AutomationDraft,
  AutomationDryRunResult,
  AutomationEditorProps,
  AutomationWebhookPort,
} from "./editor-types";

const NOW = new Date(2026, 11, 10, 10, 0, 0).getTime();

function makeDraft(overrides: Partial<AutomationDraft> = {}): AutomationDraft {
  return {
    name: "PR Review",
    execDeviceFingerprint: "fp-mac",
    schedule: {
      enabled: true,
      cron: "0 9 * * 1-5",
      timezone: "Asia/Shanghai",
    },
    webhookEnabled: false,
    source: {
      enabled: true,
      interpreter: "python",
      commandPath: "",
      script: "print('{\"items\": []}')",
      env: [{ key: "GH_TOKEN", value: "secret-val", secret: true }],
    },
    projectId: 1,
    agentId: 10,
    engineProfileId: null,
    deviceFingerprint: "",
    modelTarget: "",
    permissionMode: "",
    prompt: "Review these PRs:\n",
    ...overrides,
  };
}

function makeProps(
  overrides: Partial<AutomationEditorProps> = {},
): AutomationEditorProps {
  const webhook: AutomationWebhookPort = {
    status: "ready",
    url: "https://app.agentrehub.com/v1/automations/hook/tok_abc123",
    hasSecret: false,
    onRetry: vi.fn(),
    onRegenerate: vi.fn(),
    onSetSecret: vi.fn(),
    onClearSecret: vi.fn(),
  };
  return {
    draft: makeDraft(),
    onChange: vi.fn(),
    onSave: vi.fn(),
    execDevices: [
      {
        fingerprint: "fp-mac",
        name: "MacBook Pro",
        online: true,
        isCurrent: true,
      },
      {
        fingerprint: "fp-mini",
        name: "Mac mini",
        online: false,
        isCurrent: false,
      },
    ],
    interpreters: [
      { key: "bash", path: "/bin/bash", installed: true },
      { key: "python", path: "/opt/homebrew/bin/python3", installed: true },
      { key: "pwsh", path: "", installed: false },
    ],
    projects: [{ id: 1, name: "demo-app", depth: 0, color: "agent-1" }],
    agentOptions: [{ id: 10, name: "Reviewer", color: "agent-2" }],
    enginePort: (ctx) => (
      <button type="button" data-testid="engine-pill" className={ctx.className}>
        Engine
      </button>
    ),
    devicePort: (ctx) => (
      <button type="button" data-testid="device-pill" className={ctx.className}>
        Device
      </button>
    ),
    modelTargetPort: (ctx) => (
      <button type="button" data-testid="model-pill" className={ctx.className}>
        Model
      </button>
    ),
    webhook,
    dryRun: {
      available: true,
      onRun: vi.fn(),
    },
    secretsEditable: true,
    nextRunAt: new Date(2026, 11, 11, 9, 0, 0).getTime(),
    lastCheckedAt: NOW - 30 * 60_000,
    now: NOW,
    ...overrides,
  };
}

function renderEditor(
  overrides: Partial<AutomationEditorProps> = {},
  language: "en" | "zh-CN" = "zh-CN",
) {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    lng: language,
    fallbackLng: "en",
    defaultNS: AGENTRE_UI_NAMESPACE,
    resources: {
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
    },
    interpolation: { escapeValue: false },
  });

  const props = makeProps(overrides);
  const view = render(
    <I18nextProvider i18n={i18n}>
      <AutomationEditor {...props} />
    </I18nextProvider>,
  );
  return { ...view, props };
}

afterEach(() => {
  restoreClipboardEnv();
});

describe("AutomationEditor", () => {
  it("Given a logged-out host (execDevices=null), When rendered, Then execution device field is hidden", () => {
    renderEditor({ execDevices: null });

    expect(screen.getByLabelText("名称")).toHaveValue("PR Review");
    expect(screen.queryByLabelText("执行设备")).not.toBeInTheDocument();
  });

  it("Given a draft whose execution device is no longer listed, When rendered, Then the select shows its placeholder with a hint and the draft stays untouched", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    renderEditor({
      draft: makeDraft({ execDeviceFingerprint: "fp-gone" }),
      onChange,
    });

    const trigger = screen.getByLabelText("执行设备");
    expect(trigger).toHaveTextContent("选择执行设备");
    expect(
      screen.getByText("原执行设备已移除，请重新选择"),
    ).toBeInTheDocument();
    expect(onChange).not.toHaveBeenCalled();

    // 选一台：这时才脏。
    await user.click(trigger);
    await user.click(await screen.findByRole("option", { name: /Mac mini/ }));
    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({ execDeviceFingerprint: "fp-mini" }),
    );
  });

  it("Given the removed-device hint together with a field error, Then the error takes its place; en copy matches", () => {
    const { unmount } = renderEditor({
      draft: makeDraft({ execDeviceFingerprint: "fp-gone" }),
      errors: { execDevice: "执行设备已从账号移除" },
    });
    expect(screen.getByText("执行设备已从账号移除")).toBeInTheDocument();
    expect(
      screen.queryByText("原执行设备已移除，请重新选择"),
    ).not.toBeInTheDocument();
    unmount();

    renderEditor(
      { draft: makeDraft({ execDeviceFingerprint: "fp-gone" }) },
      "en",
    );
    expect(
      screen.getByText("The execution device was removed. Choose another one."),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Execution device")).toHaveTextContent(
      "Select execution device",
    );
  });

  it("Given a logged-in host with desktop devices, When rendered, Then execution device field is shown with current device", () => {
    renderEditor();

    const trigger = screen.getByLabelText("执行设备");
    expect(trigger).toBeInTheDocument();
    expect(trigger).toHaveTextContent("MacBook Pro");
  });

  it("Given schedule enabled with valid vs invalid cron, When rendered, Then trigger subtitle shows next run or invalid", () => {
    const { rerender, props } = renderEditor({ cronValid: true });
    expect(screen.getByText(/下次 12-11 09:00/)).toBeInTheDocument();

    const i18n = createInstance();
    void i18n.use(initReactI18next).init({
      lng: "zh-CN",
      fallbackLng: "en",
      defaultNS: AGENTRE_UI_NAMESPACE,
      resources: {
        en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
        "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
      },
      interpolation: { escapeValue: false },
    });

    rerender(
      <I18nextProvider i18n={i18n}>
        <AutomationEditor {...props} cronValid={false} />
      </I18nextProvider>,
    );
    expect(screen.getByText("无效")).toBeInTheDocument();
  });

  it("Given a cron expression, When rendered, Then it is explained in words next to the field only while it can be read", () => {
    const withCron = (cron: string) =>
      makeDraft({
        schedule: { enabled: true, cron, timezone: "America/New_York" },
      });
    const zh = renderEditor({ draft: withCron("0 9 * * 1-5") });
    // 时区就在旁边的下拉里，这里不再重复。
    expect(screen.getByLabelText("cron 表达式")).toHaveAccessibleDescription(
      "工作日 9:00",
    );
    zh.unmount();

    const en = renderEditor({ draft: withCron("*/15 * * * *") }, "en");
    expect(screen.getByText("Every 15 minutes")).toBeInTheDocument();
    en.unmount();

    const unknown = renderEditor({ draft: withCron("0 9 1 1 *") });
    expect(
      screen.getByLabelText("cron 表达式"),
    ).not.toHaveAccessibleDescription();
    unknown.unmount();

    // 保存被拒绝时位置让给错误。
    renderEditor({
      draft: withCron("0 9 * * 1-5"),
      errors: { cron: "cron 表达式无效" },
    });
    expect(screen.queryByText("工作日 9:00")).not.toBeInTheDocument();
  });

  it("Given the next run is unknown, When rendered, Then nothing is said about it", () => {
    renderEditor({ nextRunAt: 0 });
    expect(screen.queryByText(/下次/)).not.toBeInTheDocument();
    expect(screen.queryByText(/—/)).not.toBeInTheDocument();
  });

  it("Given schedule disabled, When rendered, Then cron and timezone inputs are hidden", () => {
    renderEditor({
      draft: makeDraft({
        schedule: { enabled: false, cron: "0 9 * * 1-5", timezone: "UTC" },
      }),
    });

    expect(screen.queryByLabelText("cron 表达式")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("时区")).not.toBeInTheDocument();
  });

  it("Given webhook logged_out state, When rendered, Then webhook switch is disabled with reason", () => {
    renderEditor({
      webhook: {
        status: "logged_out",
        loggedOutReason: "需要登录账号才能启用 Webhook",
      },
    });

    const sw = screen.getByRole("switch", { name: "Webhook" });
    expect(sw).toBeDisabled();
    expect(
      screen.getByText("需要登录账号才能启用 Webhook"),
    ).toBeInTheDocument();
  });

  it("Given webhook enabled in unsaved, loading, and failed states, When rendered, Then each state shows its factual copy and retry", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();

    const { unmount } = renderEditor({
      draft: makeDraft({ webhookEnabled: true }),
      webhook: { status: "unsaved" },
    });
    expect(screen.getByText(/保存后/)).toBeInTheDocument();
    unmount();

    const loadingView = renderEditor({
      draft: makeDraft({ webhookEnabled: true }),
      webhook: { status: "loading" },
    });
    expect(screen.getByText(/加载/)).toBeInTheDocument();
    loadingView.unmount();

    renderEditor({
      draft: makeDraft({ webhookEnabled: true }),
      webhook: {
        status: "failed",
        error: { message: "网络超时" },
        onRetry,
      },
    });
    expect(screen.getByText("网络超时")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "重试" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("Given webhook ready state, When copying, regenerating, and managing signing secret, Then all actions work and confirm dialog warns old URL stops working", async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockResolvedValue(undefined);
    installClipboard(writeText);

    const onRegenerate = vi.fn();
    const onSetSecret = vi.fn();
    const onClearSecret = vi.fn();

    const { unmount } = renderEditor({
      draft: makeDraft({ webhookEnabled: true }),
      webhook: {
        status: "ready",
        url: "https://app.agentrehub.com/v1/automations/hook/tok_abc123",
        hasSecret: false,
        onRegenerate,
        onSetSecret,
        onClearSecret,
      },
    });

    const urlNode = screen.getByText(
      "https://app.agentrehub.com/v1/automations/hook/tok_abc123",
    );
    expect(urlNode).toHaveClass("select-text");

    await user.click(screen.getByRole("button", { name: "复制" }));
    expect(writeText).toHaveBeenCalledWith(
      "https://app.agentrehub.com/v1/automations/hook/tok_abc123",
    );

    await user.click(screen.getByRole("button", { name: "重新生成" }));
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText(/旧地址.*立即失效/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "重新生成" }));
    expect(onRegenerate).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole("button", { name: "设置签名密钥" }));
    const secretInput = screen.getByLabelText("签名密钥");
    await user.type(secretInput, "whsec_new");
    await user.click(screen.getByRole("button", { name: "保存密钥" }));
    expect(onSetSecret).toHaveBeenCalledWith("whsec_new");

    unmount();

    renderEditor({
      draft: makeDraft({ webhookEnabled: true }),
      webhook: {
        status: "ready",
        url: "https://app.agentrehub.com/v1/automations/hook/tok_abc123",
        hasSecret: true,
        onRegenerate,
        onSetSecret,
        onClearSecret,
      },
    });
    expect(screen.getByText("已设置")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "清除" }));
    expect(onClearSecret).toHaveBeenCalledTimes(1);
  });

  it("Given data source is off (null or enabled=false with kept contents), When rendered, Then only header row with 未启用 is shown", () => {
    const { unmount } = renderEditor({
      draft: makeDraft({ source: null }),
    });

    expect(screen.getByText("未启用")).toBeInTheDocument();
    expect(screen.queryByLabelText("脚本")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "试运行" }),
    ).not.toBeInTheDocument();
    unmount();

    renderEditor({
      draft: makeDraft({
        source: {
          enabled: false,
          interpreter: "python",
          commandPath: "/opt/bin/python3",
          script: "print('kept')",
          env: [{ key: "GH_TOKEN", value: "********", secret: true }],
        },
      }),
    });

    expect(screen.getByText("未启用")).toBeInTheDocument();
    expect(
      screen.getByRole("switch", { name: "数据源脚本" }),
    ).not.toBeChecked();
    expect(screen.queryByLabelText("脚本")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "试运行" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "{{items}}" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "{{date}}" }),
    ).toBeInTheDocument();
  });

  it("Given data source has script, interpreter, path and env, When toggled off then on, Then all contents are preserved", async () => {
    const user = userEvent.setup();
    const initialSource = {
      enabled: true,
      interpreter: "python",
      commandPath: "/opt/bin/python3",
      script: "print('{\"items\": []}')",
      env: [
        { key: "GH_TOKEN", value: "********", secret: true },
        { key: "REPO", value: "agentre", secret: false },
      ],
    };
    const onOff = vi.fn();
    const { unmount } = renderEditor({
      onChange: onOff,
      draft: makeDraft({ source: initialSource }),
    });

    await user.click(screen.getByRole("switch", { name: "数据源脚本" }));
    expect(onOff).toHaveBeenCalledWith(
      expect.objectContaining({
        source: { ...initialSource, enabled: false },
      }),
    );
    unmount();

    const onBackOn = vi.fn();
    renderEditor({
      onChange: onBackOn,
      draft: makeDraft({ source: { ...initialSource, enabled: false } }),
    });

    await user.click(screen.getByRole("switch", { name: "数据源脚本" }));
    expect(onBackOn).toHaveBeenCalledWith(
      expect.objectContaining({
        source: { ...initialSource, enabled: true },
      }),
    );
  });

  it("Given a secret missing on the execution device, When rendered, Then shows hint naming that execution device", () => {
    renderEditor({
      draft: makeDraft({
        execDeviceFingerprint: "fp-mini",
        source: {
          enabled: true,
          interpreter: "python",
          commandPath: "",
          script: "pass",
          env: [{ key: "API_KEY", value: "", secret: true, missing: true }],
        },
      }),
    });

    expect(screen.getByText("需在 Mac mini 上填写")).toBeInTheDocument();
  });

  it("Given a missing secret while this device is the execution device, When rendered logged in or out, Then it just says it is not filled in", () => {
    const draft = makeDraft({
      source: {
        enabled: true,
        interpreter: "python",
        commandPath: "",
        script: "pass",
        env: [{ key: "API_KEY", value: "", secret: true, missing: true }],
      },
    });
    const loggedIn = renderEditor({ draft });
    expect(screen.getByText("还没填")).toBeInTheDocument();
    expect(screen.queryByText(/上填写/)).not.toBeInTheDocument();
    loggedIn.unmount();

    const loggedOut = renderEditor({
      draft: { ...draft, execDeviceFingerprint: "" },
      execDevices: null,
    });
    expect(screen.getByText("还没填")).toBeInTheDocument();
    loggedOut.unmount();

    // 网页端没读到设备清单：不知道是哪台，但肯定不是这里。
    renderEditor({ draft, execDevices: null, secretsEditable: false });
    expect(screen.getByText("需在执行设备上填写")).toBeInTheDocument();
  });

  it("Given cards in the editor, When rendered, Then they appear in spec order: Name/ExecDevice, Trigger, Data Source, Invoke Agent, Save", () => {
    renderEditor();

    const name = screen.getByLabelText("名称");
    const trigger = screen.getByText("触发");
    const source = screen.getByText("数据源脚本");
    const agent = screen.getByText("调用 Agent");
    const save = screen.getByRole("button", { name: "保存" });

    expect(
      name.compareDocumentPosition(trigger) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      trigger.compareDocumentPosition(source) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      source.compareDocumentPosition(agent) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      agent.compareDocumentPosition(save) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("Given data source is off, When toggled on, Then selects first installed interpreter; and env add/remove/secret toggle update draft", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const { unmount } = renderEditor({
      onChange,
      draft: makeDraft({ source: null }),
      interpreters: [
        { key: "pwsh", path: "", installed: false },
        { key: "python", path: "/usr/bin/python3", installed: true },
      ],
    });

    await user.click(screen.getByRole("switch", { name: "数据源脚本" }));
    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        source: {
          enabled: true,
          interpreter: "python",
          commandPath: "",
          script: "",
          env: [],
        },
      }),
    );
    unmount();

    const onEnvChange = vi.fn();
    renderEditor({
      onChange: onEnvChange,
      secretsEditable: false,
      draft: makeDraft({
        source: {
          enabled: true,
          interpreter: "python",
          commandPath: "",
          script: "pass",
          env: [{ key: "TOKEN", value: "", secret: true }],
        },
      }),
    });

    // Non-execution-device secret shows neutral stored-on-device notice, secret switch still toggleable
    expect(screen.getByText("仅保存在 MacBook Pro 上")).toBeInTheDocument();
    expect(screen.queryByText("未设置")).not.toBeInTheDocument();
    await user.click(screen.getByRole("switch", { name: "密钥" }));
    expect(onEnvChange).toHaveBeenCalledWith(
      expect.objectContaining({
        source: expect.objectContaining({
          env: [{ key: "TOKEN", value: "", secret: false }],
        }),
      }),
    );

    await user.click(screen.getByRole("button", { name: "添加" }));
    expect(onEnvChange).toHaveBeenLastCalledWith(
      expect.objectContaining({
        source: expect.objectContaining({
          env: [
            { key: "TOKEN", value: "", secret: true },
            { key: "", value: "", secret: false },
          ],
        }),
      }),
    );

    await user.click(screen.getByRole("button", { name: "删除环境变量" }));
    expect(onEnvChange).toHaveBeenLastCalledWith(
      expect.objectContaining({
        source: expect.objectContaining({
          env: [],
        }),
      }),
    );
  });

  it("Given agent-call card with defaultPermissionMode and board ports, When rendered, Then pills and shared permission-mode label appear", () => {
    renderEditor({ defaultPermissionMode: "acceptEdits" });

    expect(screen.getByTestId("task-pill-project")).toBeInTheDocument();
    expect(screen.getByTestId("task-pill-agent")).toBeInTheDocument();
    expect(screen.getByTestId("engine-pill")).toBeInTheDocument();
    expect(screen.getByTestId("device-pill")).toBeInTheDocument();
    expect(screen.getByTestId("model-pill")).toBeInTheDocument();
    expect(screen.getByLabelText("权限模式")).toHaveTextContent(
      "跟随引擎配置 · Accept Edits",
    );
  });

  it("Given saving=true, When rendered, Then save button is disabled and shows saving state", () => {
    renderEditor({ saving: true });

    const saveBtn = screen.getByRole("button", { name: "保存中..." });
    expect(saveBtn).toBeDisabled();
  });

  it("Given secretsEditable=false and dryRun unavailable, When rendered with or without execDeviceName, Then secret values show neutral stored-only notice in zh and en while key and secret toggle stay editable", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const { unmount } = renderEditor({
      onChange,
      secretsEditable: false,
      dryRun: {
        available: false,
        unavailableReason: "只能在执行设备上试运行",
        onRun: vi.fn(),
      },
      draft: makeDraft({
        execDeviceFingerprint: "fp-mini",
        source: {
          enabled: true,
          interpreter: "python",
          commandPath: "",
          script: "pass",
          env: [
            { key: "GH_TOKEN", value: "", secret: true },
            { key: "REPO", value: "agentre", secret: false },
          ],
        },
      }),
    });

    const dryRunBtn = screen.getByRole("button", { name: "试运行" });
    expect(dryRunBtn).toBeDisabled();
    expect(screen.getByText("只能在执行设备上试运行")).toBeInTheDocument();

    // Secret row shows neutral device-named notice rather than 已设置 / 未设置
    expect(screen.getByText("仅保存在 Mac mini 上")).toBeInTheDocument();
    expect(screen.queryByText("已设置")).not.toBeInTheDocument();
    expect(screen.queryByText("未设置")).not.toBeInTheDocument();
    // Key input for GH_TOKEN is still editable
    const keyInput = screen.getByDisplayValue("GH_TOKEN");
    expect(keyInput).not.toBeDisabled();
    await user.type(keyInput, "2");
    expect(onChange).toHaveBeenCalled();

    // Non-secret value input is still editable
    expect(screen.getByDisplayValue("agentre")).not.toBeDisabled();
    unmount();

    // Unknown exec device name falls back to generic execution-device wording (zh + en)
    const zhGeneric = renderEditor({
      secretsEditable: false,
      execDevices: null,
      draft: makeDraft({
        source: {
          enabled: true,
          interpreter: "python",
          commandPath: "",
          script: "pass",
          env: [{ key: "GH_TOKEN", value: "", secret: true }],
        },
      }),
    });
    expect(screen.getByText("仅保存在执行设备上")).toBeInTheDocument();
    zhGeneric.unmount();

    const enNamed = renderEditor(
      {
        secretsEditable: false,
        draft: makeDraft({
          execDeviceFingerprint: "fp-mini",
          source: {
            enabled: true,
            interpreter: "python",
            commandPath: "",
            script: "pass",
            env: [{ key: "GH_TOKEN", value: "", secret: true }],
          },
        }),
      },
      "en",
    );
    expect(screen.getByText("Stored only on Mac mini")).toBeInTheDocument();
    expect(screen.queryByText("Not set")).not.toBeInTheDocument();
    enNamed.unmount();

    renderEditor(
      {
        secretsEditable: false,
        execDevices: null,
        draft: makeDraft({
          source: {
            enabled: true,
            interpreter: "python",
            commandPath: "",
            script: "pass",
            env: [{ key: "GH_TOKEN", value: "", secret: true }],
          },
        }),
      },
      "en",
    );
    expect(
      screen.getByText("Stored only on the execution device"),
    ).toBeInTheDocument();
  });

  it("Given dry run success and failure results, When rendered, Then displays exit code, duration, items with already-handled marker, prompt, and failure details", () => {
    const { unmount } = renderEditor({
      dryRun: {
        available: true,
        onRun: vi.fn(),
        result: {
          ok: true,
          exitCode: 0,
          durationMs: 2_300,
          items: [
            { title: "#418 Dark mode", dedupeKey: "418", isNew: true },
            { title: "#410 Old PR", dedupeKey: "410", isNew: false },
          ],
          prompt: "Review #418 Dark mode",
        },
      },
    });

    expect(screen.getByText(/退出码 0/)).toBeInTheDocument();
    expect(screen.getByText("2s")).toBeInTheDocument();
    expect(screen.getByText("#418 Dark mode")).toBeInTheDocument();
    expect(screen.getByText("#410 Old PR")).toBeInTheDocument();
    expect(screen.getByText("已处理过")).toBeInTheDocument();
    expect(screen.getByText("Review #418 Dark mode")).toBeInTheDocument();
    unmount();

    renderEditor({
      dryRun: {
        available: true,
        onRun: vi.fn(),
        result: {
          ok: false,
          exitCode: 124,
          durationMs: 30_000,
          items: [],
          prompt: "",
          timedOut: true,
          stderr: "Traceback: timeout",
          parseError: "invalid JSON",
        },
      },
    });

    expect(screen.getByText(/退出码 124/)).toBeInTheDocument();
    expect(screen.getByText(/超时/)).toBeInTheDocument();
    expect(screen.getByText("Traceback: timeout")).toBeInTheDocument();
    expect(screen.getByText("invalid JSON")).toBeInTheDocument();
  });

  it("Given variable chips, When neither source nor webhook is enabled, Then only {{date}} is shown; when either is enabled, all three chips insert at caret", async () => {
    const user = userEvent.setup();
    const { unmount } = renderEditor({
      draft: makeDraft({ source: null, webhookEnabled: false }),
    });

    expect(
      screen.getByRole("button", { name: "{{date}}" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "{{items}}" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "{{itemCount}}" }),
    ).not.toBeInTheDocument();
    unmount();

    const onChange = vi.fn();
    renderEditor({
      onChange,
      draft: makeDraft({
        source: null,
        webhookEnabled: true,
        prompt: "Hello world",
      }),
    });

    expect(
      screen.getByRole("button", { name: "{{items}}" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "{{itemCount}}" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "{{date}}" }),
    ).toBeInTheDocument();

    const textarea = screen.getByLabelText("提示词") as HTMLTextAreaElement;
    textarea.focus();
    textarea.setSelectionRange(6, 6);

    await user.click(screen.getByRole("button", { name: "{{items}}" }));
    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({ prompt: "Hello {{items}}world" }),
    );
  });

  it("Given field errors and save click, When rendered, Then errors are announced next to fields and onSave is called", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn();
    renderEditor({
      onSave,
      errors: {
        name: "名称不能为空",
        prompt: "提示词不能为空",
      },
    });

    expect(screen.getByLabelText("名称")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    expect(screen.getByText("名称不能为空")).toHaveAttribute("role", "alert");
    expect(screen.getByText("提示词不能为空")).toHaveAttribute("role", "alert");

    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(onSave).toHaveBeenCalledTimes(1);
  });

  it("Given data source is enabled, When rendered in zh-CN and en, Then script textarea shows the exact stdout contract placeholder without brace mangling", () => {
    const { unmount } = renderEditor({}, "zh-CN");
    expect(screen.getByLabelText("脚本")).toHaveAttribute(
      "placeholder",
      '# 向 stdout 打印 {"items":[{"title":"…","dedupeKey":"…"}],"state":{}}',
    );
    unmount();

    renderEditor({}, "en");
    expect(screen.getByLabelText("Script")).toHaveAttribute(
      "placeholder",
      '# Print {"items":[{"title":"…","dedupeKey":"…"}],"state":{}} to stdout',
    );
  });

  describe("dry-run result scrollIntoView", () => {
    let originalScrollIntoView: Element["scrollIntoView"] | undefined;
    let originalMatchMedia: typeof window.matchMedia;

    function installScrollStub(reducedMotion = false) {
      originalScrollIntoView = Element.prototype.scrollIntoView;
      originalMatchMedia = window.matchMedia;
      const scrollIntoView = vi.fn();
      Element.prototype.scrollIntoView = scrollIntoView;
      Object.defineProperty(window, "matchMedia", {
        configurable: true,
        writable: true,
        value: vi.fn((query: string) => ({
          matches:
            reducedMotion && query === "(prefers-reduced-motion: reduce)",
          media: query,
          onchange: null,
          addEventListener: vi.fn(),
          removeEventListener: vi.fn(),
          addListener: vi.fn(),
          removeListener: vi.fn(),
          dispatchEvent: vi.fn(() => true),
        })),
      });
      return scrollIntoView;
    }

    function restoreScrollStub() {
      if (originalScrollIntoView === undefined) {
        delete (Element.prototype as Partial<Element>).scrollIntoView;
      } else {
        Element.prototype.scrollIntoView = originalScrollIntoView;
      }
      Object.defineProperty(window, "matchMedia", {
        configurable: true,
        writable: true,
        value: originalMatchMedia,
      });
    }

    function makeI18n() {
      const i18n = createInstance();
      void i18n.use(initReactI18next).init({
        lng: "zh-CN",
        fallbackLng: "en",
        defaultNS: AGENTRE_UI_NAMESPACE,
        resources: {
          en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
          "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
        },
        interpolation: { escapeValue: false },
      });
      return i18n;
    }

    it("Given a user-started dry run finishes with success, script failure, or request error, Then scrolls the result block into view and respects prefers-reduced-motion", async () => {
      const user = userEvent.setup();
      const scrollIntoView = installScrollStub(false);
      try {
        const i18n = makeI18n();
        let finishRun!: (res: AutomationDryRunResult) => void;

        function Harness() {
          const [running, setRunning] = React.useState(false);
          const [result, setResult] =
            React.useState<AutomationDryRunResult | null>(null);
          const [draft, setDraft] = React.useState(() => makeDraft());
          finishRun = (res) => {
            setResult(res);
            setRunning(false);
          };
          return (
            <I18nextProvider i18n={i18n}>
              <AutomationEditor
                {...makeProps({
                  draft,
                  onChange: setDraft,
                  dryRun: {
                    available: true,
                    running,
                    result,
                    onRun: () => setRunning(true),
                  },
                })}
              />
            </I18nextProvider>
          );
        }

        const { unmount } = render(<Harness />);
        expect(scrollIntoView).not.toHaveBeenCalled();

        // 1. 成功结果
        await user.click(screen.getByRole("button", { name: "试运行" }));
        expect(scrollIntoView).not.toHaveBeenCalled();
        act(() => {
          finishRun({
            ok: true,
            exitCode: 0,
            durationMs: 1200,
            items: [{ title: "PR #1", dedupeKey: "1", isNew: true }],
            prompt: "Review PR #1",
          });
        });
        expect(scrollIntoView).toHaveBeenCalledTimes(1);
        expect(scrollIntoView).toHaveBeenLastCalledWith({
          block: "nearest",
          behavior: "smooth",
        });
        expect(
          (scrollIntoView.mock.contexts[0] as HTMLElement).textContent,
        ).toContain("退出码 0");

        // 后续无关编辑重渲染不得再次滚动
        await user.type(screen.getByLabelText("名称"), "!");
        expect(scrollIntoView).toHaveBeenCalledTimes(1);

        // 2. 脚本失败结果
        await user.click(screen.getByRole("button", { name: "试运行" }));
        act(() => {
          finishRun({
            ok: false,
            exitCode: 1,
            durationMs: 500,
            items: [],
            prompt: "",
            stderr: "boom",
          });
        });
        expect(scrollIntoView).toHaveBeenCalledTimes(2);
        expect(scrollIntoView).toHaveBeenLastCalledWith({
          block: "nearest",
          behavior: "smooth",
        });

        // 3. 请求错误显示在结果块中
        await user.click(screen.getByRole("button", { name: "试运行" }));
        act(() => {
          finishRun({
            ok: false,
            exitCode: -1,
            durationMs: 0,
            items: [],
            prompt: "",
            error: "execution device disconnected",
          });
        });
        expect(scrollIntoView).toHaveBeenCalledTimes(3);
        unmount();
      } finally {
        restoreScrollStub();
      }

      // 偏好减少动态效果时不能用 smooth
      const reducedScroll = installScrollStub(true);
      try {
        const i18n = makeI18n();
        let finishRun!: (res: AutomationDryRunResult) => void;
        function ReducedHarness() {
          const [running, setRunning] = React.useState(false);
          const [result, setResult] =
            React.useState<AutomationDryRunResult | null>(null);
          finishRun = (res) => {
            setResult(res);
            setRunning(false);
          };
          return (
            <I18nextProvider i18n={i18n}>
              <AutomationEditor
                {...makeProps({
                  dryRun: {
                    available: true,
                    running,
                    result,
                    onRun: () => setRunning(true),
                  },
                })}
              />
            </I18nextProvider>
          );
        }
        render(<ReducedHarness />);
        await user.click(screen.getByRole("button", { name: "试运行" }));
        act(() => {
          finishRun({
            ok: true,
            exitCode: 0,
            durationMs: 300,
            items: [],
            prompt: "",
          });
        });
        expect(reducedScroll).toHaveBeenCalledTimes(1);
        expect(reducedScroll).toHaveBeenLastCalledWith({
          block: "nearest",
          behavior: "auto",
        });
      } finally {
        restoreScrollStub();
      }
    });

    it("Given dryRun.result already exists on mount, changes from switching automations/tabs, or a run finishes without a new result, Then never scrolls", async () => {
      const user = userEvent.setup();
      const scrollIntoView = installScrollStub(false);
      try {
        const i18n = makeI18n();
        const resultA: AutomationDryRunResult = {
          ok: true,
          exitCode: 0,
          durationMs: 100,
          items: [],
          prompt: "",
        };
        const resultB: AutomationDryRunResult = {
          ok: false,
          exitCode: 2,
          durationMs: 200,
          items: [],
          prompt: "",
          stderr: "other automation error",
        };

        // 1. 挂载时已有结果不滚
        const { rerender, unmount } = render(
          <I18nextProvider i18n={i18n}>
            <AutomationEditor
              {...makeProps({
                dryRun: { available: true, result: resultA, onRun: vi.fn() },
              })}
            />
          </I18nextProvider>,
        );
        expect(scrollIntoView).not.toHaveBeenCalled();

        // 2. 切换自动化导致 result 换了（用户没点试运行）不滚
        rerender(
          <I18nextProvider i18n={i18n}>
            <AutomationEditor
              {...makeProps({
                draft: makeDraft({ name: "Another Automation" }),
                dryRun: { available: true, result: resultB, onRun: vi.fn() },
              })}
            />
          </I18nextProvider>,
        );
        expect(scrollIntoView).not.toHaveBeenCalled();

        // 3. 切页签卸载再挂载（仍带着旧结果）不滚
        unmount();
        const remounted = render(
          <I18nextProvider i18n={i18n}>
            <AutomationEditor
              {...makeProps({
                dryRun: { available: true, result: resultB, onRun: vi.fn() },
              })}
            />
          </I18nextProvider>,
        );
        expect(scrollIntoView).not.toHaveBeenCalled();
        remounted.unmount();
      } finally {
        restoreScrollStub();
      }

      // 4. 点试运行后取消/未产出新结果（running true→false, result 不变），不滚旧结果也不污染后续切换
      const scrollCancel = installScrollStub(false);
      try {
        const i18n = makeI18n();
        const prevResult: AutomationDryRunResult = {
          ok: true,
          exitCode: 0,
          durationMs: 100,
          items: [],
          prompt: "",
        };
        const nextAutoResult: AutomationDryRunResult = {
          ok: true,
          exitCode: 0,
          durationMs: 300,
          items: [],
          prompt: "other",
        };
        const props = makeProps({
          dryRun: {
            available: true,
            running: false,
            result: prevResult,
            onRun: vi.fn(),
          },
        });
        const { rerender } = render(
          <I18nextProvider i18n={i18n}>
            <AutomationEditor {...props} />
          </I18nextProvider>,
        );

        await user.click(screen.getByRole("button", { name: "试运行" }));
        rerender(
          <I18nextProvider i18n={i18n}>
            <AutomationEditor
              {...props}
              dryRun={{ ...props.dryRun, running: true }}
            />
          </I18nextProvider>,
        );
        // 结束但沿用旧 result（例如请求错误只弹 toast）
        rerender(
          <I18nextProvider i18n={i18n}>
            <AutomationEditor
              {...props}
              dryRun={{ ...props.dryRun, running: false, result: prevResult }}
            />
          </I18nextProvider>,
        );
        expect(scrollCancel).not.toHaveBeenCalled();

        // 之后切换自动化换上另一条的 result，仍不得误滚
        rerender(
          <I18nextProvider i18n={i18n}>
            <AutomationEditor
              {...props}
              dryRun={{
                ...props.dryRun,
                running: false,
                result: nextAutoResult,
              }}
            />
          </I18nextProvider>,
        );
        expect(scrollCancel).not.toHaveBeenCalled();
      } finally {
        restoreScrollStub();
      }
    });
  });
});
