// SPDX-License-Identifier: BSD-2-Clause
import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

const webPort = Number(process.env.UB_WEB_PORT ?? 5173);
const adminPort = process.env.UB_ADMIN_PORT ?? "18000";
const target = `http://127.0.0.1:${adminPort}`;

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { "@": path.resolve(import.meta.dirname, "./src") },
  },
  server: {
    port: webPort,
    strictPort: true,
    proxy: {
      "/unibridge.": { target, changeOrigin: false },
      "/healthz": { target, changeOrigin: false },
    },
  },
  preview: {
    port: webPort,
    strictPort: true,
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
    css: false,
  },
});
