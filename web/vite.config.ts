import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The build is embedded in the Go binary from internal/webui/dist.
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: "../internal/webui/dist",
    emptyOutDir: false,
    chunkSizeWarningLimit: 2500,
  },
  server: {
    proxy: {
      "/v1": "http://localhost:8080",
      "/config.json": "http://localhost:8080",
    },
  },
});
