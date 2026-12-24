import { defineConfig } from "@playwright/test"

export default defineConfig({
  testDir: "e2e",
  globalSetup: "./e2e/build.ts",
  outputDir: ".e2e/results",
  fullyParallel: true,
  workers: 4,
  timeout: 30_000,
  reporter: "list",
  use: { channel: "msedge", headless: true, locale: "id-ID" },
})
