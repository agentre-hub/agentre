import * as React from "react";
import type { CardMessages } from "simple-intelligent-ui/react";

import { useUiTranslation } from "../i18n";

/** 把卡片库的全部提示词接入共享包 i18n（显式静态 key，供单测机械核对双语覆盖）。 */
export function useCardMessages(): CardMessages {
  const { t, i18n } = useUiTranslation();

  return React.useMemo<CardMessages>(
    () => ({
      empty: t("cards.messages.empty"),
      on: t("cards.messages.on"),
      off: t("cards.messages.off"),
      minCharsHint: t("cards.messages.minCharsHint"),
      choose: t("cards.messages.choose"),
      untitled: t("cards.messages.untitled"),
      showPassword: t("cards.messages.showPassword"),
      processing: t("cards.messages.processing"),
      generate: t("cards.messages.generate"),
      multipleAllowed: t("cards.messages.multipleAllowed"),
      dateMonthDayWeekday: t("cards.messages.dateMonthDayWeekday"),
      required: t("cards.messages.required"),
      minLength: t("cards.messages.minLength"),
      maxLength: t("cards.messages.maxLength"),
      minValue: t("cards.messages.minValue"),
      maxValue: t("cards.messages.maxValue"),
      selectDate: t("cards.messages.selectDate"),
      submitted: t("cards.messages.submitted"),
      ended: t("cards.messages.ended"),
      writingCard: t("cards.messages.writingCard"),
      selectedCount: t("cards.messages.selectedCount"),
      errorsSummary: t("cards.messages.errorsSummary"),
      total: t("cards.messages.total"),
      trendChart: t("cards.messages.trendChart"),
      barChart: t("cards.messages.barChart"),
      other: t("cards.messages.other"),
      otherItems: t("cards.messages.otherItems"),
      retry: t("cards.messages.retry"),
      done: t("cards.messages.done"),
      cancel: t("cards.messages.cancel"),
      submit: t("cards.messages.submit"),
      customOption: t("cards.messages.customOption"),
      customPlaceholder: t("cards.messages.customPlaceholder"),
      invalidLink: t("cards.messages.invalidLink"),
      invalidLinkTitle: t("cards.messages.invalidLinkTitle"),
      loadImage: t("cards.messages.loadImage"),
      prevStep: t("cards.messages.prevStep"),
      nextStep: t("cards.messages.nextStep"),
      stepOf: t("cards.messages.stepOf"),
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- i18n.language 切换时刷新整份文案映射
    [t, i18n.language],
  );
}
