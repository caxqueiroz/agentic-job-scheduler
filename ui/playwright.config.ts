import { defineConfig, devices } from "@playwright/test";

// The flow runs against the local compose stack: deploy/smoke.sh e2e starts
// it on Docker-assigned ports and sets AJS_E2E_UI_URL, AJS_E2E_API_URL and
// AJS_E2E_TOKEN.
export default defineConfig({
  testDir: "./e2e",
  timeout: 60_000,
  retries: 0,
  reporter: [["list"]],
  use: {
    baseURL: process.env.AJS_E2E_UI_URL ?? "http://127.0.0.1:3000",
    trace: "retain-on-failure",
  },
  projects: [
    { name: "laptop", use: { ...devices["Desktop Chrome"] } },
    { name: "laptop-dark", use: { ...devices["Desktop Chrome"], colorScheme: "dark" } },
    { name: "phone", use: { ...devices["Pixel 7"] } },
  ],
});
