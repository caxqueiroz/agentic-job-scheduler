import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// Run the tests west of UTC, where reading a civil date ("2026-12-25") as UTC
// midnight shows the day before; test workers inherit this.
process.env.TZ = "America/Sao_Paulo";

export default defineConfig({
  plugins: [react()],
  test: {
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
    css: false,
  },
});
