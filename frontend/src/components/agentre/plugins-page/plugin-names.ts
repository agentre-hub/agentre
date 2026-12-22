import { createPluginNameSource } from "@agentre-hub/agentre-ui";

import { ListPlugins } from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

export const desktopPluginNames = createPluginNameSource({
  list: () => ListPlugins(),
  onChanged: (listener) => EventsOn("plugins:changed", listener),
});
