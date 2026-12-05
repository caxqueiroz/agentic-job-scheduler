import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// The UI calls the API on its own origin. In development Vite forwards
// /ajs.v1.* and /auth/* to AJS_API_URL (default: the API of `make dev`); in
// the container nginx does the same (nginx.conf).
const api = process.env.AJS_API_URL ?? "http://127.0.0.1:8080";

export default defineConfig({
  plugins: [react()],
  server: {
    host: "127.0.0.1",
    port: 5173,
    proxy: {
      "/ajs.v1.": { target: api, changeOrigin: true },
      "/auth/": { target: api, changeOrigin: true },
    },
  },
});
