import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import i18n from "i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";

import { MachineRemovedBanner } from "./machine-removed-banner";

/**
 * 「这条对话钉住的那台机器已被移除」。
 *
 * 与 `MachineOfflineBanner` 是**两档**，不是同一档换了个词：离线是等它回来，移除是
 * 回不来了——会话的上下文留在那台机器上，要么重新配对，要么用同样的开头新建一条。
 * 因此这里一个字都不提「离线」「等它上线」，正文按 spec 2026-11-30
 * 「会话所在设备已移除」逐字给。
 *
 * 名字没有时，标题改用指纹前 12 位，悬停给完整指纹。
 * 出口仍只有「新建一个会话」那一个，按钮本身住在包里，宿主只给「按下去往哪走」。
 */
const FP = `sha256:${"0123456789ab".padEnd(64, "c")}`;

beforeEach(async () => {
  i18n.addResourceBundle(
    "zh-CN",
    AGENTRE_UI_NAMESPACE,
    agentreUiResources["zh-CN"],
  );
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("MachineRemovedBanner", () => {
  it("Given 认得出设备名, When 渲染, Then 标题是「<设备> 已移除」", () => {
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={() => {}}
      />,
    );
    expect(screen.getByText("build-box was removed")).toBeTruthy();
  });

  it("Given 没有设备名, When 渲染, Then 标题用指纹前 12 位, 悬停给完整指纹", () => {
    render(<MachineRemovedBanner fingerprint={FP} onStartNew={() => {}} />);
    const title = screen.getByText("sha256:0123456789ab was removed");
    expect(title).toHaveAttribute("title", FP);
  });

  it("Given 有设备名, When 渲染, Then 不拿指纹当悬停提示", () => {
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={() => {}}
      />,
    );
    expect(screen.getByText("build-box was removed")).not.toHaveAttribute(
      "title",
    );
  });

  it("Given 渲染, When 读正文, Then 是 spec 那句话：历史仍可看、不会换到别处、重新配对或新建", () => {
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={() => {}}
      />,
    );
    expect(screen.getByTestId("status-banner-body").textContent).toBe(
      "History is still readable. The conversation's context lives on that device and will not continue anywhere else. Pair it again to continue, or start a new conversation from the same opening message.",
    );
  });

  it("Given 已移除, When 读标题与正文, Then 一个字都不提离线或等它上线", () => {
    // 移除是既成事实：写「等它上线」等于让人对着一条永远等不回来的横幅干等。
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={() => {}}
      />,
    );
    const text = document.body.textContent ?? "";
    expect(text).not.toMatch(/offline/i);
    expect(text).not.toMatch(/come back/i);
    expect(text).not.toMatch(/wait/i);
  });

  it("Given 渲染, When 看出口, Then 只有「新建一个会话」这一个，且文案来自包", () => {
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={() => {}}
      />,
    );
    const slot = screen.getByTestId("status-banner-action");
    expect(
      within(slot).getByRole("button", { name: "Start a new conversation" }),
    ).toBeTruthy();
  });

  it("Given 按下出口, When 触发, Then 调的是宿主给的那个回调", async () => {
    const onStartNew = vi.fn();
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={onStartNew}
      />,
    );
    await userEvent.click(
      screen.getByRole("button", { name: "Start a new conversation" }),
    );
    expect(onStartNew).toHaveBeenCalledTimes(1);
  });

  it("Given 这一档, When 渲染, Then tone 是 settled（既成事实，不是警报）", () => {
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={() => {}}
      />,
    );
    expect(screen.getByRole("alert").dataset.tone).toBe("settled");
  });

  it("Given 已移除, When 渲染, Then 不挂「最后在线」（那是离线那一档的事实）", () => {
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={() => {}}
      />,
    );
    expect(screen.queryByTestId("status-banner-last-seen")).toBeNull();
  });

  it("Given 界面语言是中文, When 渲染, Then 标题与正文都是 spec 的原文，也没有「离线」「等它上线」", async () => {
    await i18n.changeLanguage("zh-CN");
    render(
      <MachineRemovedBanner
        machineName="build-box"
        fingerprint={FP}
        onStartNew={() => {}}
      />,
    );

    expect(screen.getByText("build-box 已移除")).toBeTruthy();
    expect(screen.getByTestId("status-banner-body").textContent).toBe(
      "历史仍可查看。会话的上下文在那台设备上，不会换到别处继续。重新配对后可以继续，或用同样的开头新建一个会话。",
    );
    const text = document.body.textContent ?? "";
    expect(text).not.toContain("离线");
    expect(text).not.toContain("等它上线");
    expect(screen.getByRole("button", { name: "新建一个会话" })).toBeTruthy();
  });

  it("Given 界面语言是中文且没有设备名, When 渲染, Then 同样用指纹前 12 位", async () => {
    await i18n.changeLanguage("zh-CN");
    render(<MachineRemovedBanner fingerprint={FP} onStartNew={() => {}} />);
    expect(screen.getByText("sha256:0123456789ab 已移除")).toHaveAttribute(
      "title",
      FP,
    );
  });
});
