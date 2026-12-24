import react from "@vitejs/plugin-react"
import { defineConfig } from "vitest/config"

export default defineConfig({
  plugins: [react()],
  build: {
    assetsInlineLimit: 0, // the CSP allows no data: URL but for images
    modulePreload: { polyfill: false },
  },
  test: {
    environment: "jsdom",
    environmentOptions: { jsdom: { url: "http://127.0.0.1:47999/" } },
    setupFiles: ["src/testsetup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
  },
})
