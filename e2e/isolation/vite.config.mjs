import { fileURLToPath, pathToFileURL, URL } from "node:url";
import { createRequire } from "node:module";
import { defineConfig } from "../../frontend/node_modules/vite/dist/node/index.js";

const require = createRequire(new URL("../../frontend/package.json", import.meta.url));
const react = require("@vitejs/plugin-react").default ?? require("@vitejs/plugin-react");
const tailwindcss = (
  await import(pathToFileURL(require.resolve("@tailwindcss/vite")).href)
).default;

const repoRoot = fileURLToPath(new URL("../..", import.meta.url));
const isolationRoot = fileURLToPath(new URL(".", import.meta.url));

export default defineConfig({
  root: isolationRoot,
  plugins: [react(), tailwindcss()],
  server: {
    fs: {
      allow: [repoRoot],
    },
  },
  resolve: {
    dedupe: ["react", "react-dom", "i18next", "react-i18next"],
    alias: {
      "@agentre-hub/agentre-ui/i18n": fileURLToPath(
        new URL("../../frontend/packages/agentre-ui/src/i18n/index.ts", import.meta.url),
      ),
      "@agentre-hub/agentre-ui": fileURLToPath(
        new URL("../../frontend/packages/agentre-ui/src/index.ts", import.meta.url),
      ),
      react: fileURLToPath(new URL("../../frontend/node_modules/react", import.meta.url)),
      "react-dom": fileURLToPath(new URL("../../frontend/node_modules/react-dom", import.meta.url)),
      i18next: fileURLToPath(new URL("../../frontend/node_modules/i18next", import.meta.url)),
      "react-i18next": fileURLToPath(
        new URL("../../frontend/node_modules/react-i18next", import.meta.url),
      ),
      "lucide-react": fileURLToPath(
        new URL("../../frontend/node_modules/lucide-react", import.meta.url),
      ),
      "radix-ui": fileURLToPath(
        new URL("../../frontend/node_modules/radix-ui", import.meta.url),
      ),
    },
  },
  optimizeDeps: {
    entries: [fileURLToPath(new URL("./index.html", import.meta.url))],
  },
  cacheDir: fileURLToPath(new URL("../../frontend/node_modules/.vite-e2e-isolation", import.meta.url)),
});
