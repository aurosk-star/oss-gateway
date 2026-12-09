import { defineConfig, devices } from "@playwright/test"

const baseURL = process.env.WEB_E2E_BASE_URL ?? "http://127.0.0.1:18300"

export default defineConfig({
  testDir: "./e2e",
  use: {
    ...devices["Desktop Chrome"],
    baseURL,
    trace: "retain-on-failure",
  },
  webServer: process.env.WEB_E2E_BASE_URL
    ? undefined
    : { command: "bun run dev --port 18300 --strictPort", url: baseURL },
})
