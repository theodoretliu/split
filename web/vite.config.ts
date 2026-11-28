import { fileURLToPath, URL } from "node:url";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

const backend = process.env.SPLIT_BACKEND_URL ?? "http://localhost:8080";
const srcDir = fileURLToPath(new URL("./src", import.meta.url));

// SPA pages that the Go server renders as index.html in production.
const spaPage = /^\/splits\/[^/.]+(\/view)?\/?$/;

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: { "~": srcDir, src: srcDir },
  },
  build: {
    outDir: "dist",
    // dist/ holds a .gitignore that lets `go build` embed it before the first build,
    // so clear only the files Vite produces.
    emptyOutDir: false,
  },
  server: {
    port: 5173,
    strictPort: true,
    // In development Vite is the front door: it serves the SPA and forwards the
    // API (and the "create a split" redirects) to the Go server started by bin/dev.
    proxy: {
      "^/$": backend,
      "^/(splits|api)(/.*)?$": {
        target: backend,
        bypass(req) {
          const path = (req.url ?? "").split("?")[0];
          if (req.method === "GET" && spaPage.test(path) && req.headers.accept?.includes("text/html")) {
            return "/index.html";
          }
        },
      },
    },
  },
});
