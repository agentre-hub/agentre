// 新建对话页的共用件（规格 2026-12-23-home-redesign）。对外只经这一份导出。
export { loadRecentCombos, recordRecentCombo } from "./recents";
export type { RecentCombo } from "./recents";
export { resolveInitialSelection, visibleRecentCombos } from "./selection";
export type { NewConversationAgent, NewConversationProject } from "./selection";
export { AgentPickerChip, ProjectPickerChip } from "./pickers";
export { RecentComboChips } from "./recent-combo-chips";
export { ComposerOptionsButton } from "./composer-options-button";
export {
  NewSessionDeviceChip,
  NewSessionDeviceProblem,
} from "../composer/new-session-device";
