import { fileURLToPath, URL } from "node:url";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

const backend = process.env.SPLIT_BACKEND_URL ?? "http://localhost:8080";
const srcDir = fileURLToPath(new URL("./src", import.meta.url));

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
    // In development Vite is the front door and serves every page itself. Only
    // the API, and the server-side "create a split and redirect" entry points
    // (GET / and /splits, which handle ?q= imports), go to the Go server.
    proxy: {
      "/api": backend,
      "^/(splits/?)?$": backend,
    },
  },
});
