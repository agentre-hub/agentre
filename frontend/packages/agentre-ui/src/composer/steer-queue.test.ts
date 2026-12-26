import { describe, expect, it } from "vitest";

import { expectedSteerMode, type SteerDeliveryProfile } from "./steer-queue";

describe("expectedSteerMode", () => {
  const profile: SteerDeliveryProfile = {
    modes: ["insert", "after_turn", "now"],
    nowKeepsCommands: true,
    imagesMidTurn: false,
  };
  const image = { name: "a.png", dataUrl: "data:image/png;base64,AQ==" };

  it("给定还不知道能力，则按插入当前轮显示", () => {
    expect(expectedSteerMode(null, { text: "a", images: [image] })).toBe(
      "insert",
    );
  });

  it("给定能插入的引擎，则普通消息插入，带图片而当前轮收不了图片的等轮末", () => {
    expect(expectedSteerMode(profile, { text: "a" })).toBe("insert");
    expect(expectedSteerMode(profile, { text: "a", images: [image] })).toBe(
      "after_turn",
    );
    expect(
      expectedSteerMode(
        { ...profile, imagesMidTurn: true },
        { text: "a", images: [image] },
      ),
    ).toBe("insert");
  });

  it("给定不能插入的引擎，则等轮末", () => {
    expect(
      expectedSteerMode({ ...profile, modes: ["after_turn"] }, { text: "a" }),
    ).toBe("after_turn");
  });

  it("压缩命令自己占一轮；只是以它开头的一句话不算", () => {
    expect(expectedSteerMode(null, { text: " /compact " })).toBe("after_turn");
    expect(expectedSteerMode(profile, { text: "/compact 之前先记下" })).toBe(
      "insert",
    );
  });
});
