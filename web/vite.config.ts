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
    // the API, MCP, QR codes and ?q= import links (GET / or /splits with ?q=, which the Go
    // server turns into a split and a redirect) go to the Go server.
    proxy: {
      "/api": backend,
      "/mcp": backend,
      "^/splits/[^/]+/qr": backend,
      "^/(splits/?)?\\?(.*&)?q=": backend,
    },
  },
});
