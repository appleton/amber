/// <reference types="vite/client" />
import config from "@camber/vite-config";
import { defineConfig, mergeConfig } from "vitest/config";

export default defineConfig((env) =>
  mergeConfig(config(env), {
    test: {
      projects: [
        {
          extends: true,
          resolve: { conditions: ["browser", "development", "svelte", "module"] },
          optimizeDeps: {
            esbuildOptions: { conditions: ["browser", "development", "svelte", "module"] },
          },
          test: {
            include: ["tests/**/*.chromium.ts"],
            browser: {
              enabled: true,
              provider: "playwright",
              headless: true,
              instances: [{ browser: "chromium", name: "transcript" }],
              viewport: { width: 900, height: 700 },
              screenshotFailures: false,
            },
          },
        },
      ],
    },
  }),
);
