import type { Plugin } from "vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// A live hub in the LAN (CHESHIRE_HUB_URL); without it a placeholder; with mocks (VITE_MOCK=1) no proxy is
// needed. Development only reads: readOnlyHub below cuts POSTs to it, otherwise a button
// in the dev server would talk out loud through the speakers.
const hub = process.env.CHESHIRE_HUB_URL ?? "http://hub.example.lan:9090";

function readOnlyHub(): Plugin {
  return {
    name: "cheshire-read-only-hub",
    configureServer(server) {
      // Middleware added right in configureServer runs before Vite's proxy.
      server.middlewares.use((req, res, next) => {
        const write = req.method !== "GET" && req.method !== "HEAD";
        if (write && req.url?.startsWith("/ui/api/") && process.env.VITE_MOCK !== "1") {
          res.statusCode = 403;
          res.setHeader("Content-Type", "application/json");
          res.end(JSON.stringify({ error: "dev-сервер не пропускает POST в живой хаб; запустите VITE_MOCK=1 npm run dev" }));
          return;
        }
        next();
      });
    },
  };
}

export default defineConfig({
  plugins: [react(), readOnlyHub()],
  base: "/",
  build: {
    outDir: "../internal/hub/ui/dist",
    emptyOutDir: true,
    assetsDir: "assets",
    target: "es2022",
    sourcemap: false,
  },
  server: {
    proxy: {
      "/ui/api": { target: hub, changeOrigin: true, secure: true },
      "/metrics": { target: hub, changeOrigin: true, secure: true },
    },
  },
  test: {
    environment: "node",
    include: ["src/**/*.test.{ts,tsx}"],
  },
});
