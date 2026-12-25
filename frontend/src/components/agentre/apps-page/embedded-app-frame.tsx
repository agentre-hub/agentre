import * as React from "react";

import { AppFrame, type AppView } from "@agentre-hub/agentre-ui";

import { createDesktopAppOpener } from "../app-panels/desktop-app-opener";

export interface EmbeddedAppFrameProps {
  app: AppView;
  onOpenExternal: (url: string) => void;
}

/** 程序应用在应用页「界面」页签里的内嵌框。 */
export function EmbeddedAppFrame({
  app,
  onOpenExternal,
}: EmbeddedAppFrameProps) {
  const port = React.useMemo(
    () => createDesktopAppOpener(onOpenExternal),
    [onOpenExternal],
  );
  return <AppFrame variant="page" app={app} port={port} title={app.name} />;
}
