// 各分区本体。多数是薄壳:取数据 + 交给被设置的那个组件,自己不画 UI。
//
// 它们都只被 SettingsPage 按当前页 id 选中一个渲染,所以按「一页一个函数」放在一起,
// 而不是一页一个文件 —— 每个都不足 40 行。

import { useTranslation } from "react-i18next";

import { EngineProfilesPanel } from "../engine-profiles";
import { CtlSkillPanel } from "../ctl-skill";
import { FileSettingsPanel } from "../file-settings-panel";
import { LlmProvidersPanel } from "../llm-providers";
import { NotificationsPanel } from "../notifications-panel";
import { SettingsProxyPanel } from "../settings-proxy";
import { UnderConstructionPage } from "../under-construction-page";

import { SettingsPageHeader } from "./header";
import { underConstructionSettingsPages, type SettingsPageId } from "./pages";

export function EngineProfileSettings({
  onOpenLlmProviders,
  onOpenProxySettings,
}: {
  onOpenLlmProviders: () => void;
  onOpenProxySettings: () => void;
}) {
  const { t } = useTranslation();

  // 与 LLM 供应商页同一条规则：页级操作（自动识别 / 新建后端）属于 H1 行，卡片里不再
  // 重复一层页头。按钮开的弹窗和扫描进行态归面板自己管，所以页头交给面板渲染，
  // 面板只把按钮塞进 actions 槽，状态不用上提。
  return (
    <EngineProfilesPanel
      onOpenLlmProviders={onOpenLlmProviders}
      onOpenProxySettings={onOpenProxySettings}
      renderHeader={(actions) => (
        <SettingsPageHeader
          title={t("settings.engineProfile.title")}
          description={t("settings.engineProfile.description")}
          actions={actions}
        />
      )}
    />
  );
}

export function LocalProxySettings() {
  const { t } = useTranslation();

  return (
    <>
      <SettingsPageHeader
        title={t("settings.localProxy.title")}
        description={t("settings.localProxy.description")}
      />
      <SettingsProxyPanel />
    </>
  );
}

export function CtlSkillSettings() {
  const { t } = useTranslation();

  return (
    <>
      <SettingsPageHeader
        title={t("settings.ctlSkill.title")}
        description={t("settings.ctlSkill.description")}
      />
      <CtlSkillPanel />
    </>
  );
}

export function NotificationsSettings() {
  const { t } = useTranslation();

  return (
    <>
      <SettingsPageHeader
        title={t("settings.notifications.pageTitle")}
        description={t("settings.notifications.pageDescription")}
      />
      <NotificationsPanel />
    </>
  );
}

export function FileSettings() {
  const { t } = useTranslation();

  return (
    <>
      <SettingsPageHeader
        title={t("settings.files.title")}
        description={t("settings.files.description")}
      />
      <FileSettingsPanel />
    </>
  );
}

export function LlmProviderSettings({
  onOpenEngineProfiles,
}: {
  onOpenEngineProfiles: () => void;
}) {
  const { t } = useTranslation();

  return (
    <LlmProvidersPanel
      onOpenEngineProfiles={onOpenEngineProfiles}
      renderHeader={(actions) => (
        <SettingsPageHeader
          title={t("settings.llmProvider.title")}
          description={t("settings.llmProvider.description")}
          actions={actions}
        />
      )}
    />
  );
}

export function SettingsUnderConstruction({ page }: { page: SettingsPageId }) {
  const { t } = useTranslation();

  if (
    page === "appearance" ||
    page === "engine-profile" ||
    page === "remote-devices" ||
    page === "files" ||
    page === "memory" ||
    page === "keyboard-shortcuts" ||
    page === "llm-providers" ||
    page === "local-proxy" ||
    page === "version-logs" ||
    page === "data-backup" ||
    page === "notifications" ||
    page === "skills-tools" ||
    page === "sync" ||
    page === "usage"
  ) {
    return null;
  }

  const pageConfig = underConstructionSettingsPages[page];

  return (
    <UnderConstructionPage
      className="px-0 py-0"
      description={t(pageConfig.descriptionKey)}
      icon={pageConfig.icon}
      title={t(pageConfig.titleKey)}
    />
  );
}
