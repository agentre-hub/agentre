import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Alert, AlertDescription, AlertTitle } from "./alert";

/**
 * 唯一一份 Alert，两端共用；`warning` 一档 agentre-server 在用，不能删。
 */
describe("Alert", () => {
  it("默认档是中性的卡片面", () => {
    render(
      <Alert>
        <AlertTitle>已保存</AlertTitle>
      </Alert>,
    );

    expect(screen.getByRole("alert")).toHaveClass("text-card-foreground");
  });

  it("destructive 档用语义 token 而不是红色字面量", () => {
    render(
      <Alert variant="destructive">
        <AlertDescription>连接失败</AlertDescription>
      </Alert>,
    );

    const alert = screen.getByRole("alert");

    expect(alert).toHaveClass("text-destructive-text");
    expect(alert.className).not.toMatch(/text-red-|bg-red-/);
  });

  it("warning 档在，取色是 status-waiting", () => {
    // 「需要你处理，但还不是故障」这一档：agentre-server 的设备与会话状态在用。
    // 没有它，那些地方只能在「中性」和「红」之间二选一，红色因此变廉价。
    render(
      <Alert variant="warning">
        <AlertDescription>设备已离线</AlertDescription>
      </Alert>,
    );

    expect(screen.getByRole("alert")).toHaveClass("text-status-waiting-text");
  });

  it.each([
    ["destructive" as const, "text-destructive-text"],
    ["warning" as const, "text-status-waiting-text"],
  ])(
    "%s 档的说明文字：亮色用足色的 -text 角色，暗色压低一档 /90",
    (variant, role) => {
      // 亮色去掉 /90 是被对比度逼的：waiting-text 叠 90% 在白卡片上只有 4.36。
      // 暗色没有这个问题（-text 与填充色同值，叠 90% 仍有 4.96 / 8.06），
      // 所以说明比标题低一档的层级在暗色下留着。
      render(
        <Alert variant={variant}>
          <AlertDescription>连接失败</AlertDescription>
        </Alert>,
      );

      const classes = Array.from(screen.getByRole("alert").classList);
      const slot = "*:data-[slot=alert-description]:";

      expect(classes).toContain(`${slot}${role}`);
      expect(classes).toContain(`dark:${slot}${role}/90`);
    },
  );
});
