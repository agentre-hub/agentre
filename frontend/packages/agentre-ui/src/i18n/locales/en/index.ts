// `agentreUi` remains one i18next namespace. These files are physical domain
// modules only, so callers keep using the existing keys without a module prefix.
import attention from "./attention.json";
import automation from "./automation.json";
import chat from "./chat.json";
import common from "./common.json";
import device from "./device.json";
import filePreview from "./file-preview.json";
import llm from "./llm.json";
import memory from "./memory.json";
import newConversation from "./new-conversation.json";
import onboarding from "./onboarding.json";
import org from "./org.json";
import portForward from "./port-forward.json";
import projects from "./projects.json";
import review from "./review.json";
import sessionCleanup from "./session-cleanup.json";
import session from "./session.json";
import transcript from "./transcript.json";
import sandbox from "./sandbox.json";
import plugins from "./plugins.json";
import apps from "./apps.json";
import usage from "./usage.json";
import toolWindow from "./tool-window.json";
import workspace from "./workspace.json";
import sessionWindows from "./session-windows.json";
import sessionTerminal from "./session-terminal.json";
import webPreview from "./web-preview.json";
import appPanels from "./app-panels.json";
import toolWindowSheet from "./tool-window-sheet.json";
import embeddedPage from "./embedded-page.json";

export default {
  ...attention,
  ...automation,
  ...chat,
  ...common,
  ...device,
  ...filePreview,
  ...llm,
  ...memory,
  ...newConversation,
  ...onboarding,
  ...org,
  ...portForward,
  ...projects,
  ...review,
  ...sessionCleanup,
  ...session,
  ...transcript,
  ...sandbox,
  ...plugins,
  ...apps,
  ...usage,
  ...toolWindow,
  ...workspace,
  ...sessionWindows,
  ...sessionTerminal,
  ...webPreview,
  ...appPanels,
  ...toolWindowSheet,
  ...embeddedPage,
};
