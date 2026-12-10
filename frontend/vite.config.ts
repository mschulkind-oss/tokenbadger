import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    host: "127.0.0.1",
    port: 8311,
    strictPort: true,
    proxy: {
      "/api": {
        target: "http://127.0.0.1:8310",
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: "../web/dist",
    emptyOutDir: true,
  },
  test: {
    // Cap worker concurrency so Vitest does not spawn 30+ workers on high-core
    // hosts and thrash under CPU contention.
    maxWorkers: 4,
  },
});
