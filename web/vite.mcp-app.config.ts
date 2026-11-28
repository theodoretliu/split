// Builds the MCP App card (src/mcp-app) into one self-contained file,
// dist/mcp-app.html, which the Go server serves as a ui:// resource. Hosts
// render it from a string in a sandboxed iframe with no origin to load assets
// from, so its JS and CSS are inlined.
import { fileURLToPath, URL } from "node:url";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";

const srcDir = fileURLToPath(new URL("./src", import.meta.url));

function inlineAssets(): Plugin {
  return {
    name: "split:inline-assets",
    enforce: "post",
    generateBundle(_, bundle) {
      const page = bundle["mcp-app.html"];
      if (!page || page.type !== "asset") {
        this.error("mcp-app.html wasn't built");
      }
      let html = String(page.source);
      for (const [fileName, file] of Object.entries(bundle)) {
        const ref = new RegExp(`<(script|link)\\b[^>]*\\b(?:src|href)="[^"]*/${fileName.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}"[^>]*>(?:</script>)?`);
        if (file.type === "chunk" && file.isEntry) {
          // Keep "</script" in the code from closing the tag early.
          const code = file.code.replace(/<\/(script)/gi, "<\\/$1");
          html = html.replace(ref, () => `<script type="module">${code}</script>`);
        } else if (file.type === "asset" && fileName.endsWith(".css")) {
          html = html.replace(ref, () => `<style>${String(file.source)}</style>`);
        } else {
          continue;
        }
        delete bundle[fileName];
      }
      if (/<(script|link)\b[^>]*\b(src|href)=/.test(html)) {
        this.error("mcp-app.html still references a separate file; everything must be inlined");
      }
      page.source = html;
    },
  };
}

export default defineConfig({
  plugins: [react(), inlineAssets()],
  // public/ is the SPA's; the SPA's build copies it.
  publicDir: false,
  resolve: {
    alias: { "~": srcDir, src: srcDir },
  },
  build: {
    outDir: "dist",
    // Shares dist/ with the SPA's build.
    emptyOutDir: false,
    assetsInlineLimit: Number.MAX_SAFE_INTEGER,
    cssCodeSplit: false,
    modulePreload: false,
    rolldownOptions: {
      input: fileURLToPath(new URL("./mcp-app.html", import.meta.url)),
    },
  },
});
