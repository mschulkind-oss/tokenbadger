import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    environment: "jsdom",
    css: false,
    // Cap worker concurrency so Vitest does not spawn 30+ workers on high-core
    // hosts and thrash under CPU contention.
    maxWorkers: 4,
    setupFiles: ["./src/test/setup.ts"],
    restoreMocks: true,
    clearMocks: true,
    // Cap worker concurrency so Vitest does not spawn 30+ workers on high-core
    // hosts and thrash under CPU contention.
    maxWorkers: 4,
    testTimeout: 15_000,
  },
});
