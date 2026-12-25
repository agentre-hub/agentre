import React from "react";
import { createRoot } from "react-dom/client";

import { AppRoot } from "./app-root";
import "./i18n";
import { attachDesktopPluginCallPage } from "./lib/desktop-surfaces";
import { installNativeClipboard } from "./lib/native-clipboard";
import { installNewTabPlacement } from "./stores/new-tab-placement-wiring";
import "./styles/globals.css";

installNativeClipboard();
installNewTabPlacement();
void attachDesktopPluginCallPage().catch(() => {});

const container = document.getElementById("root");

if (!container) {
  throw new Error("root element not found");
}

const root = createRoot(container);

root.render(
  <React.StrictMode>
    <AppRoot />
  </React.StrictMode>,
);
