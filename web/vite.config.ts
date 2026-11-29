import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  base: "/",
  plugins: [
    react(),
    {
      // Vite empties dist, and the Go embed needs the folder to hold a file.
      name: "keep-dist",
      generateBundle() {
        this.emitFile({ type: "asset", fileName: ".gitkeep", source: "" });
      },
    },
  ],
  test: {
    // The package imports without file extensions, which only a bundler resolves.
    server: { deps: { inline: ["@material/material-color-utilities"] } },
  },
  server: {
    // Forward /api and /healthz to Go so the SPA can use its normal URLs in development.
    proxy: Object.fromEntries(
      ["/api", "/healthz"].map((p) => [p, "http://localhost:8080"]),
    ),
  },
});
