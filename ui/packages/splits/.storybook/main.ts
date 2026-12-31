import { defineConfig } from "@amber/storybook-config";

const config = defineConfig({
  stories: ["./**/*.stories.ts"],
});

export default {
  ...config,
  stories: ["./**/*.stories.ts"],
};
