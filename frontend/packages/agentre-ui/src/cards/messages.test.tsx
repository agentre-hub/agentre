import { renderHook } from "@testing-library/react";
import { createInstance } from "i18next";
import * as React from "react";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { DEFAULT_CARD_MESSAGES } from "simple-intelligent-ui/react";
import { describe, expect, it } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import { useCardMessages } from "./messages";

function makeWrapper(lng: "zh-CN" | "en") {
  const instance = createInstance();
  void instance.use(initReactI18next).init({
    lng,
    fallbackLng: "en",
    resources: {
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
    },
    interpolation: { escapeValue: false },
  });
  return function Wrapper({ children }: { children: React.ReactNode }) {
    return <I18nextProvider i18n={instance}>{children}</I18nextProvider>;
  };
}

describe("useCardMessages — 卡片库文案全量覆盖守卫", () => {
  it.each(["zh-CN", "en"] as const)(
    "Given simple-intelligent-ui DEFAULT_CARD_MESSAGES, When useCardMessages runs in %s, Then every library key has a translated non-empty string and no obsolete keys remain",
    (lng) => {
      const { result } = renderHook(() => useCardMessages(), {
        wrapper: makeWrapper(lng),
      });
      const provided = result.current as Record<string, string | undefined>;
      const libraryKeys = Object.keys(DEFAULT_CARD_MESSAGES).sort();
      const providedKeys = Object.keys(provided).sort();

      const missing = libraryKeys.filter(
        (key) =>
          typeof provided[key] !== "string" || provided[key]!.trim() === "",
      );
      expect(missing, `missing keys in ${lng}`).toEqual([]);

      // 不允许回退成未翻译的 i18n key 字面量（如 "cards.messages.foo"）。
      const untranslated = libraryKeys.filter((key) =>
        provided[key]?.startsWith("cards.messages."),
      );
      expect(untranslated, `untranslated keys in ${lng}`).toEqual([]);

      // 也不留库里已经删除的过时键名。
      const extra = providedKeys.filter(
        (key) =>
          !Object.prototype.hasOwnProperty.call(DEFAULT_CARD_MESSAGES, key),
      );
      expect(extra, `obsolete keys in ${lng}`).toEqual([]);
    },
  );
});
