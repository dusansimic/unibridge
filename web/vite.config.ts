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
  build: {
    rolldownOptions: {
      output: {
        // Vendor chunks by library family. They change rarely, so browsers keep them cached.
        codeSplitting: {
          groups: [
            {
              name: "vendor-react",
              test: /node_modules[\\/](react|react-dom|scheduler|react-router)[\\/]/,
              priority: 40,
            },
            {
              name: "vendor-radix",
              test: /node_modules[\\/](@radix-ui|radix-ui|@floating-ui|aria-hidden|react-remove-scroll[^\\/]*|react-style-singleton|use-callback-ref|use-sidecar)[\\/]/,
              priority: 30,
            },
            {
              name: "vendor-rpc",
              test: /node_modules[\\/](@connectrpc|@bufbuild)[\\/]|src[\\/]gen[\\/]/,
              priority: 30,
            },
            {
              name: "vendor-query",
              test: /node_modules[\\/](@tanstack|zustand)[\\/]/,
              priority: 20,
            },
            {
              name: "vendor-ui",
              test: /node_modules[\\/](lucide-react|sonner|date-fns|class-variance-authority|clsx|tailwind-merge)[\\/]/,
              priority: 10,
            },
          ],
        },
      },
    },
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
